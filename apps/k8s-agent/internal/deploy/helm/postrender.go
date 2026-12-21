package helm

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/kustomize/kyaml/kio"
	kyaml "sigs.k8s.io/kustomize/kyaml/yaml"

	"github.com/ivaldibuild/ivaldi-k8s-agent/internal/deploy"
	"github.com/ivaldibuild/ivaldi-k8s-agent/internal/rbac"
)

// podTemplatePaths are where each workload kind keeps its Pod template's
// metadata.
var podTemplatePaths = map[string][]string{
	"Deployment":  {"spec", "template", "metadata"},
	"StatefulSet": {"spec", "template", "metadata"},
	"DaemonSet":   {"spec", "template", "metadata"},
	"ReplicaSet":  {"spec", "template", "metadata"},
	"Job":         {"spec", "template", "metadata"},
	"CronJob":     {"spec", "jobTemplate", "spec", "template", "metadata"},
}

// postRenderer labels and annotates what a chart renders, hooks included,
// so the agent can find it and tell which Deployment applied it. It refuses
// cluster-scoped objects, because the agent is never granted cluster-wide
// writes, and objects in any namespace but the Target's. Before Helm
// applies anything, it checks RBAC lets the agent apply every resource the
// chart creates, custom resources included, which the Target refresh cannot:
// it does not know a chart's resources until the chart is rendered.
type postRenderer struct {
	// ctx is the apply's, for the permission reviews: Helm's PostRenderer
	// takes none.
	ctx           context.Context
	applicationID string
	deploymentID  string
	releaseID     string
	// namespace is the Target's: every object must be in it.
	namespace string
	// mapper tells cluster-scoped kinds apart and finds each kind's
	// resource; nil skips both checks.
	mapper meta.RESTMapper
	// rbac reviews the agent's permissions in namespace; nil skips the
	// check.
	rbac rbac.Reviewer
}

func (p *postRenderer) Run(rendered *bytes.Buffer) (*bytes.Buffer, error) {
	nodes, err := kio.ParseAll(rendered.String())
	if err != nil {
		return nil, fmt.Errorf("parse rendered manifests: %w", err)
	}
	var resources []schema.GroupResource
	for _, node := range nodes {
		resource, err := p.checkScope(node)
		if err != nil {
			return nil, err
		}
		if !resource.Empty() && !slices.Contains(resources, resource) {
			resources = append(resources, resource)
		}
		// An explicit namespace would let one Target's Deployment change
		// another namespace the agent may write to. Objects without one are
		// put in the release namespace, the Target's, by Helm.
		if ns := node.GetNamespace(); ns != "" && ns != p.namespace {
			return nil, deploy.Failf("the chart puts %s %s in namespace %s; this Deployment may only change %s",
				node.GetKind(), node.GetName(), ns, p.namespace)
		}
		// Each filter runs on its own: PipeE hands a filter's result to
		// the next.
		for _, filter := range []kyaml.Filter{
			kyaml.SetAnnotation(deploy.AnnotationDeployment, p.deploymentID),
			kyaml.SetAnnotation(deploy.AnnotationRelease, p.releaseID),
		} {
			if err := node.PipeE(filter); err != nil {
				return nil, err
			}
		}
		path, ok := podTemplatePaths[node.GetKind()]
		if !ok {
			continue
		}
		if err := node.PipeE(kyaml.SetLabel(deploy.LabelApplication, p.applicationID)); err != nil {
			return nil, err
		}
		template, err := node.Pipe(kyaml.LookupCreate(kyaml.MappingNode, path...))
		if err != nil {
			return nil, err
		}
		if err := template.PipeE(
			kyaml.LookupCreate(kyaml.MappingNode, "labels"),
			kyaml.SetField(deploy.LabelApplication, kyaml.NewStringRNode(p.applicationID)),
		); err != nil {
			return nil, err
		}
	}
	if err := p.checkAccess(resources); err != nil {
		return nil, err
	}
	out, err := kio.StringAll(nodes)
	if err != nil {
		return nil, err
	}
	return bytes.NewBufferString(out), nil
}

// checkScope refuses a cluster-scoped object and returns a namespaced one's
// resource. A kind the API server does not know is left for the apply to
// report, with an empty resource.
func (p *postRenderer) checkScope(node *kyaml.RNode) (schema.GroupResource, error) {
	if p.mapper == nil {
		return schema.GroupResource{}, nil
	}
	gv, err := schema.ParseGroupVersion(node.GetApiVersion())
	if err != nil {
		return schema.GroupResource{}, nil
	}
	mapping, err := p.mapper.RESTMapping(schema.GroupKind{Group: gv.Group, Kind: node.GetKind()}, gv.Version)
	if err != nil {
		return schema.GroupResource{}, nil
	}
	if mapping.Scope.Name() == meta.RESTScopeNameRoot {
		return schema.GroupResource{}, deploy.Failf("the chart creates %s %s, which is cluster-scoped; the agent applies only namespaced objects",
			node.GetKind(), node.GetName())
	}
	return mapping.Resource.GroupResource(), nil
}

// checkAccess refuses the apply, before Helm changes anything, when RBAC
// denies the agent any verb applying needs on any of resources in the
// Target's namespace, naming each such resource with the first verb denied.
func (p *postRenderer) checkAccess(resources []schema.GroupResource) error {
	if p.rbac == nil || len(resources) == 0 {
		return nil
	}
	rules, err := p.rbac.Review(p.ctx, p.namespace)
	if err != nil {
		return err
	}
	var denied []string
	for _, r := range resources {
		for _, verb := range rbac.ApplyVerbs {
			perm := rbac.Permission{Verb: verb, Group: r.Group, Resource: r.Resource}
			ok, err := rules.Allows(p.ctx, perm)
			if err != nil {
				return err
			}
			if !ok {
				denied = append(denied, perm.String())
				break
			}
		}
	}
	if len(denied) == 0 {
		return nil
	}
	return deploy.Failf("RBAC denies the agent %s in namespace %s, which the chart needs; "+
		"the ivaldi-k8s-agent chart grants custom resources with execute.customResources or execute.allResources, "+
		"and Roles and RoleBindings with execute.allowRBAC",
		strings.Join(denied, ", "), p.namespace)
}
