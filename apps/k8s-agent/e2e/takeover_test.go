//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// adoptedRelease is the Helm release an operator installed before adopting
// Ivaldi, which Ivaldi takes over.
const adoptedRelease = "storefront"

// takeOverRelease adopts an Application that already runs on the Target: the
// demo chart installed with the helm CLI using client-side apply, as Helm 3
// installed every release. The runtime agent observes it through the
// Application's workload selector and names the release that installed it;
// the placement is then configured with that release, and a Deployment must
// upgrade it in place, with server-side apply, rather than install a second
// copy beside it.
func takeOverRelease(t *testing.T, cp *controlPlane, kube kubernetes.Interface, s settings, project, lifecycle, target string) {
	t.Helper()
	first, second := s.imageDigests[0], s.imageDigests[1]
	selector := "app.kubernetes.io/instance=" + adoptedRelease

	// What ran before Ivaldi: installed by hand, fields owned by client-side
	// apply (an Update, not an Apply, in the managed fields).
	helm(t, "install", adoptedRelease, s.chartArchive, "--namespace", appNamespace, "--server-side=false",
		"--set", "global.ivaldi.artifacts.app.image="+s.registry+"/demo@"+first)
	before := adoptedWorkload(t, kube, selector, s.registry+"/demo@"+first)
	var clientSide bool
	for _, f := range before.ManagedFields {
		clientSide = clientSide || (f.Operation == metav1.ManagedFieldsOperationUpdate && strings.HasPrefix(f.Manager, "helm"))
	}
	require.True(t, clientSide, "the release is installed with client-side apply: %v", before.ManagedFields)

	// The Application, recognized by the labels the existing release set,
	// and placed on the Target to be observed only.
	application := cp.call(http.MethodPost, "/v1/projects/"+project+"/applications", obj{
		"display_name": "Adopted", "slug": "adopted", "default_lifecycle_id": lifecycle,
		"workload_selector": obj{"app.kubernetes.io/instance": adoptedRelease},
	})
	if inner, ok := application["application"].(obj); ok {
		application = inner
	}
	app := id(application)
	cp.call(http.MethodPost, "/v1/applications/"+app+"/artifacts",
		obj{"name": "chart", "artifact_kind": "helm_chart", "artifact_name": s.registry + "/charts/demo", "required": true})
	cp.call(http.MethodPost, "/v1/applications/"+app+"/artifacts",
		obj{"name": "app", "artifact_kind": "container_image", "artifact_name": s.registry + "/demo", "required": true})
	cp.call(http.MethodPost, "/v1/applications/"+app+"/placements", obj{"target_id": target})

	// The runtime agent observes it and says which release installed it.
	eventually(t, 2*time.Minute, func() (bool, string) {
		for _, p := range cp.callList(http.MethodGet, "/v1/applications/"+app+"/placements", nil) {
			current, _ := p["current_deployment_id"].(string)
			if p["target_id"] != target || current == "" {
				continue
			}
			got := cp.call(http.MethodGet, "/v1/deployments/"+current, nil)
			if d, ok := got["deployment"].(obj); ok {
				got = d
			}
			ref, _ := got["external_ref"].(obj)
			assert.Equal(t, obj{"type": "helm", "name": adoptedRelease}, ref, "the observed Deployment names the release that installed it")
			return true, ""
		}
		return false, "the runtime agent has not observed the adopted workloads yet"
	})

	// The operator names that release, and Ivaldi deploys a Release to it.
	cp.call(http.MethodPut, "/v1/applications/"+app+"/placements/"+target,
		obj{"apply_config": obj{"definition_artifact": "chart", "release_name": adoptedRelease}})
	rel := id(cp.call(http.MethodPost, "/v1/applications/"+app+"/releases", obj{
		"version": "1.0.0", "publish": true,
		"builds": []obj{
			{"artifact": "chart", "digest": s.chartDigest, "version": "0.1.0"},
			{"artifact": "app", "digest": second, "version": "1.0.0"},
		},
	}))
	requested := cp.callList(http.MethodPost, "/v1/releases/"+rel+"/deployments", obj{"target_ids": []string{target}})
	require.Len(t, requested, 1)
	deployment := id(requested[0])
	eventually(t, 4*time.Minute, func() (bool, string) {
		got := cp.call(http.MethodGet, "/v1/deployments/"+deployment, nil)
		if d, ok := got["deployment"].(obj); ok {
			got = d
		}
		status, _ := got["status"].(string)
		require.NotContains(t, []string{"failed", "cancelled", "rejected"}, status, "deployment %s: %v", deployment, got)
		return status == "healthy", "deployment " + deployment + " is " + status
	})

	// One workload still, the same one, upgraded by Ivaldi.
	after := adoptedWorkload(t, kube, selector, s.registry+"/demo@"+second)
	assert.Equal(t, before.UID, after.UID, "the release's workload is upgraded in place")
	assert.Equal(t, app, after.Spec.Template.Labels["ivaldi.build/application"], "and labelled as Ivaldi applies it")
	var status struct {
		Version int `json:"version"`
	}
	require.NoError(t, json.Unmarshal(helmOutput(t, "status", adoptedRelease, "--namespace", appNamespace, "--output", "json"), &status))
	assert.Equal(t, 2, status.Version, "the Deployment is the release's second revision")
	var releases []struct {
		Name string `json:"name"`
	}
	require.NoError(t, json.Unmarshal(helmOutput(t, "list", "--namespace", appNamespace, "--output", "json"), &releases))
	for _, r := range releases {
		assert.NotEqual(t, "adopted", r.Name, "no release is installed under the Application's slug")
	}
}

// adoptedWorkload waits until exactly one workload matches selector and has
// rolled out running image, and returns it.
func adoptedWorkload(t *testing.T, kube kubernetes.Interface, selector, image string) appsv1.Deployment {
	t.Helper()
	var out appsv1.Deployment
	eventually(t, 2*time.Minute, func() (bool, string) {
		list, err := kube.AppsV1().Deployments(appNamespace).List(context.Background(), metav1.ListOptions{LabelSelector: selector})
		require.NoError(t, err)
		require.LessOrEqual(t, len(list.Items), 1, "one workload carries %s, not a copy beside it", selector)
		if len(list.Items) == 0 {
			return false, "no workload carries " + selector
		}
		out = list.Items[0]
		if got := out.Spec.Template.Spec.Containers[0].Image; got != image {
			return false, "the workload runs " + got
		}
		return rolledOut(&out), "the workload is still rolling out"
	})
	return out
}

func helmOutput(t *testing.T, args ...string) []byte {
	t.Helper()
	out, err := exec.Command("helm", args...).Output()
	require.NoError(t, err, "helm %s", strings.Join(args, " "))
	return out
}
