// Package rbac asks the Kubernetes authorization API what the runtime agent
// may do: the Target refresh, for its capabilities in each namespace, and
// the Helm deployer, for the resources a chart creates.
package rbac

import (
	"context"
	"fmt"
	"slices"

	authorizationv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// ApplyVerbs are what applying a chart's objects needs on each of their
// resources, as the built-in edit ClusterRole grants and the runtime agent
// chart's execute.customResources and execute.allResources grant too.
var ApplyVerbs = []string{"get", "list", "create", "update", "patch", "delete"}

// Permission is one verb on one resource.
type Permission struct {
	Verb     string
	Group    string
	Resource string
}

func (p Permission) String() string {
	return p.Verb + " on " + Resource(p.Group, p.Resource)
}

// Resource names a resource as Kubernetes does: resource.group, or the bare
// resource in the core group.
func Resource(group, resource string) string {
	if group == "" {
		return resource
	}
	return resource + "." + group
}

// Reviewer reviews the runtime agent's permissions.
type Reviewer interface {
	// Review returns the runtime agent's permissions in namespace, or in
	// every namespace when namespace is empty.
	Review(ctx context.Context, namespace string) (Rules, error)
}

// Rules answers whether the runtime agent holds a permission.
type Rules interface {
	Allows(ctx context.Context, p Permission) (bool, error)
}

// NewReviewer returns a Reviewer that reads a namespace's rules with one
// SelfSubjectRulesReview and asks a SelfSubjectAccessReview about any denial
// the rules review cannot be sure of. Every namespace is asked about with
// SelfSubjectAccessReviews alone, since rules reviews take one namespace.
func NewReviewer(kube kubernetes.Interface) Reviewer {
	return &reviewer{kube: kube}
}

type reviewer struct {
	kube kubernetes.Interface
}

func (r *reviewer) Review(ctx context.Context, namespace string) (Rules, error) {
	if namespace == "" {
		return &rules{reviewer: r, incomplete: true}, nil
	}
	review, err := r.kube.AuthorizationV1().SelfSubjectRulesReviews().Create(ctx, &authorizationv1.SelfSubjectRulesReview{
		Spec: authorizationv1.SelfSubjectRulesReviewSpec{Namespace: namespace},
	}, metav1.CreateOptions{})
	if err != nil {
		return nil, fmt.Errorf("review the runtime agent's permissions in %s: %w", namespace, err)
	}
	return &rules{
		reviewer: r, namespace: namespace,
		resourceRules: review.Status.ResourceRules, incomplete: review.Status.Incomplete,
	}, nil
}

type rules struct {
	reviewer      *reviewer
	namespace     string
	resourceRules []authorizationv1.ResourceRule
	// incomplete means another authorizer may allow what the rules do not
	// show.
	incomplete bool
}

func (r *rules) Allows(ctx context.Context, p Permission) (bool, error) {
	if grants(r.resourceRules, p) {
		return true, nil
	}
	if !r.incomplete {
		return false, nil
	}
	review, err := r.reviewer.kube.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, &authorizationv1.SelfSubjectAccessReview{
		Spec: authorizationv1.SelfSubjectAccessReviewSpec{ResourceAttributes: &authorizationv1.ResourceAttributes{
			Namespace: r.namespace, Verb: p.Verb, Group: p.Group, Resource: p.Resource,
		}},
	}, metav1.CreateOptions{})
	if err != nil {
		return false, fmt.Errorf("check %s in %q: %w", p, r.namespace, err)
	}
	return review.Status.Allowed, nil
}

// grants reports whether rules grant p on every object of its resource. A
// rule limited to named objects does not.
func grants(rules []authorizationv1.ResourceRule, p Permission) bool {
	return slices.ContainsFunc(rules, func(r authorizationv1.ResourceRule) bool {
		return len(r.ResourceNames) == 0 &&
			matches(r.Verbs, p.Verb) && matches(r.APIGroups, p.Group) && matches(r.Resources, p.Resource)
	})
}

func matches(values []string, want string) bool {
	return slices.Contains(values, "*") || slices.Contains(values, want)
}
