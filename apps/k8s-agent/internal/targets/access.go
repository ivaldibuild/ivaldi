// Package targets tracks what the agent serves: its Cluster's Targets, what
// RBAC lets it do in each Target's namespace, and the informers that watch
// the namespaces it can read.
package targets

import (
	"context"

	"k8s.io/client-go/kubernetes"

	"github.com/ivaldibuild/ivaldi-k8s-agent/internal/rbac"
)

// Capabilities is what the agent can do in one namespace. Reason names the
// first permission missing when either capability is false.
type Capabilities struct {
	Observe bool
	Execute bool
	Reason  string
}

// Access finds what RBAC lets the agent do.
type Access interface {
	// Namespace returns the agent's capabilities in namespace.
	Namespace(ctx context.Context, namespace string) (Capabilities, error)
	// ClusterWide reports whether the agent may read the observed
	// resources in every namespace.
	ClusterWide(ctx context.Context) (bool, error)
}

// observed are the resources observation reads.
var observed = []struct{ group, resource string }{
	{"", "pods"},
	{"apps", "replicasets"},
	{"apps", "deployments"},
	{"apps", "statefulsets"},
	{"apps", "daemonsets"},
	{"apps", "controllerrevisions"},
}

// observePermissions is what observing a namespace needs.
var observePermissions = func() []rbac.Permission {
	var out []rbac.Permission
	for _, r := range observed {
		for _, verb := range []string{"get", "list", "watch"} {
			out = append(out, rbac.Permission{Verb: verb, Group: r.group, Resource: r.resource})
		}
	}
	return out
}()

// executePermissions is a sample of what applying a chart needs: the common
// workload objects, and Secrets, where Helm keeps its release history. The
// built-in edit and admin ClusterRoles grant all of it. The custom resources
// a chart creates are checked before each apply, once the chart is rendered.
var executePermissions = func() []rbac.Permission {
	var out []rbac.Permission
	for _, r := range []struct{ group, resource string }{{"apps", "deployments"}, {"", "services"}, {"", "configmaps"}, {"", "secrets"}} {
		for _, verb := range rbac.ApplyVerbs {
			out = append(out, rbac.Permission{Verb: verb, Group: r.group, Resource: r.resource})
		}
	}
	return out
}()

// NewAccess returns Access checked with the Kubernetes authorization API
// through rbac.Reviewer.
func NewAccess(kube kubernetes.Interface) Access {
	return &access{reviewer: rbac.NewReviewer(kube)}
}

type access struct {
	reviewer rbac.Reviewer
}

func (a *access) Namespace(ctx context.Context, namespace string) (Capabilities, error) {
	rules, err := a.reviewer.Review(ctx, namespace)
	if err != nil {
		return Capabilities{}, err
	}
	out := Capabilities{Observe: true, Execute: true}
	for _, set := range []struct {
		permissions []rbac.Permission
		capability  *bool
	}{{observePermissions, &out.Observe}, {executePermissions, &out.Execute}} {
		for _, p := range set.permissions {
			ok, err := rules.Allows(ctx, p)
			if err != nil {
				return Capabilities{}, err
			}
			if !ok {
				*set.capability = false
				if out.Reason == "" {
					out.Reason = "RBAC denies " + p.String()
				}
				break
			}
		}
	}
	return out, nil
}

func (a *access) ClusterWide(ctx context.Context) (bool, error) {
	rules, err := a.reviewer.Review(ctx, "")
	if err != nil {
		return false, err
	}
	for _, r := range observed {
		for _, verb := range []string{"list", "watch"} {
			ok, err := rules.Allows(ctx, rbac.Permission{Verb: verb, Group: r.group, Resource: r.resource})
			if err != nil || !ok {
				return false, err
			}
		}
	}
	return true, nil
}
