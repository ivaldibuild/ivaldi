//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// The pull Secret holding ChartMuseum's credentials, and the ConfigMap and
// key holding the CA its certificate comes from, both in the runtime agent's
// namespace. The key is not the default ca.crt, so the chart's
// registry.caBundle.key is used.
const (
	chartRepositoryPullSecret = "chart-repository-credentials"
	chartRepositoryCA         = "chart-repository-ca"
	chartRepositoryCAKey      = "ca.pem"
)

// chartMuseum is the Helm chart repository run.sh starts: HTTPS with a CA
// only this run trusts, and basic auth on reads as well as uploads.
type chartMuseum struct {
	// url is where the test publishes; clusterURL is where the runtime agent
	// fetches, and so the Registry's address.
	url, clusterURL    string
	username, password string
	caFile             string
	// archive is the demo chart, packaged; republished is the same chart and
	// version with other bytes.
	archive, republished string
}

// loadChartMuseum reads IVALDI_E2E_CHARTMUSEUM_*, IVALDI_E2E_CHART_ARCHIVE,
// and IVALDI_E2E_REPUBLISHED_CHART_ARCHIVE, and returns nil when the
// repository's URL is unset.
func loadChartMuseum(t *testing.T) *chartMuseum {
	t.Helper()
	m := &chartMuseum{
		url: os.Getenv("IVALDI_E2E_CHARTMUSEUM_URL"), clusterURL: os.Getenv("IVALDI_E2E_CHARTMUSEUM_CLUSTER_URL"),
		username: os.Getenv("IVALDI_E2E_CHARTMUSEUM_USERNAME"), password: os.Getenv("IVALDI_E2E_CHARTMUSEUM_PASSWORD"),
		caFile:  os.Getenv("IVALDI_E2E_CHARTMUSEUM_CA_FILE"),
		archive: os.Getenv("IVALDI_E2E_CHART_ARCHIVE"), republished: os.Getenv("IVALDI_E2E_REPUBLISHED_CHART_ARCHIVE"),
	}
	if m.url == "" {
		return nil
	}
	require.True(t, m.clusterURL != "" && m.username != "" && m.password != "" && m.caFile != "" && m.archive != "" && m.republished != "",
		"IVALDI_E2E_CHARTMUSEUM_URL needs the repository's cluster URL, credentials, CA file, and both chart archives")
	return m
}

// host is the repository's host as the cluster reaches it, which prefixes
// the names its charts are published as.
func (m *chartMuseum) host(t *testing.T) string {
	t.Helper()
	u, err := url.Parse(m.clusterURL)
	require.NoError(t, err)
	return u.Host
}

// agentValues creates the pull Secret and the CA ConfigMap the runtime agent
// fetches from the repository with, and returns the chart values naming them.
func (m *chartMuseum) agentValues(t *testing.T, ctx context.Context, kube kubernetes.Interface) []string {
	t.Helper()
	config, err := json.Marshal(obj{"auths": obj{m.host(t): obj{"username": m.username, "password": m.password}}})
	require.NoError(t, err)
	_, err = kube.CoreV1().Secrets(agentNamespace).Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: chartRepositoryPullSecret},
		Type:       corev1.SecretTypeDockerConfigJson,
		Data:       map[string][]byte{corev1.DockerConfigJsonKey: config},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	ca, err := os.ReadFile(m.caFile)
	require.NoError(t, err)
	_, err = kube.CoreV1().ConfigMaps(agentNamespace).Create(ctx, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: chartRepositoryCA},
		Data:       map[string]string{chartRepositoryCAKey: string(ca)},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	return []string{
		"--set", "registry.pullSecret=" + chartRepositoryPullSecret,
		"--set", "registry.caBundle.configMap=" + chartRepositoryCA,
		"--set", "registry.caBundle.key=" + chartRepositoryCAKey,
	}
}

// publish uploads a packaged chart, as CI does, replacing the version if it
// is there, and returns the digest a Build of it records.
func (m *chartMuseum) publish(t *testing.T, archive string) string {
	t.Helper()
	data, err := os.ReadFile(archive)
	require.NoError(t, err)
	ca, err := os.ReadFile(m.caFile)
	require.NoError(t, err)
	pool := x509.NewCertPool()
	require.True(t, pool.AppendCertsFromPEM(ca), "%s holds no certificate", m.caFile)
	client := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
	req, err := http.NewRequest(http.MethodPost, m.url+"/api/charts", bytes.NewReader(data))
	require.NoError(t, err)
	req.SetBasicAuth(m.username, m.password)
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	require.Equal(t, http.StatusCreated, resp.StatusCode, "publish %s: %s", archive, body)
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// deployFromChartRepository deploys a second Application, whose chart is in
// ChartMuseum, to the Target: the runtime agent fetches it over TLS it
// verifies with registry.caBundle, with the pull Secret's credentials, by
// exact version. After the version is republished with other bytes, a
// Release that pinned the first fails with the reason, and the cluster
// keeps running what it ran.
func deployFromChartRepository(t *testing.T, cp *controlPlane, kube kubernetes.Interface, s settings, workspace, project, lifecycle, target string) {
	t.Helper()
	m := s.chartMuseum
	pinned := m.publish(t, m.archive)

	registry := cp.call(http.MethodPost, "/v1/workspaces/"+workspace+"/registries",
		obj{"display_name": "ChartMuseum", "kind": "helm_http", "url": m.clusterURL})
	application := cp.call(http.MethodPost, "/v1/projects/"+project+"/applications",
		obj{"display_name": "Demo from ChartMuseum", "slug": "demo-chartmuseum", "default_lifecycle_id": lifecycle})
	if inner, ok := application["application"].(obj); ok {
		application = inner
	}
	app := id(application)
	cp.call(http.MethodPost, "/v1/applications/"+app+"/artifacts", obj{
		"name": "chart", "artifact_kind": "helm_chart", "artifact_name": m.host(t) + "/demo",
		"registry_id": id(registry), "required": true,
	})
	cp.call(http.MethodPost, "/v1/applications/"+app+"/artifacts",
		obj{"name": "app", "artifact_kind": "container_image", "artifact_name": s.registry + "/demo", "required": true})
	cp.call(http.MethodPost, "/v1/applications/"+app+"/placements", obj{
		"target_id":    target,
		"apply_config": obj{"definition_artifact": "chart", "values": []string{overlay}},
	})
	release := func(version, imageDigest string) string {
		return id(cp.call(http.MethodPost, "/v1/applications/"+app+"/releases", obj{
			"version": version, "publish": true,
			"builds": []obj{
				{"artifact": "chart", "digest": pinned, "version": "0.1.0"},
				{"artifact": "app", "digest": imageDigest, "version": version},
			},
		}))
	}

	first, second := s.imageDigests[0], s.imageDigests[1]
	awaitDeployment(t, cp, requestDeployment(t, cp, release("1.0.0", first), target), "healthy")
	seen := runningImage(t, kube, app)
	assert.Equal(t, s.registry+"/demo@"+first, seen.image, "the workload runs the Release's image, from the chart in ChartMuseum")
	assert.Equal(t, "demo-chartmuseum", seen.name, "a placement that names no Helm release is applied as the Application's slug")

	republished := m.publish(t, m.republished)
	require.NotEqual(t, pinned, republished, "the republished chart has other bytes")
	events := awaitDeployment(t, cp, requestDeployment(t, cp, release("1.0.1", second), target), "failed")
	assert.Contains(t, fmt.Sprint(events), "the chart was republished after it was released", "the failure says why")
	assert.Equal(t, s.registry+"/demo@"+first, runningImage(t, kube, app).image, "the cluster keeps running what it ran")
}

// requestDeployment deploys a Release to one Target and returns the
// Deployment's ID.
func requestDeployment(t *testing.T, cp *controlPlane, releaseID, target string) string {
	t.Helper()
	requested := cp.callList(http.MethodPost, "/v1/releases/"+releaseID+"/deployments", obj{"target_ids": []string{target}})
	require.Len(t, requested, 1)
	return id(requested[0])
}

// awaitDeployment waits for a Deployment to settle, requires it settled as
// want, and returns its timeline.
func awaitDeployment(t *testing.T, cp *controlPlane, deployment, want string) []any {
	t.Helper()
	var status string
	var got obj
	eventually(t, 4*time.Minute, func() (bool, string) {
		got = cp.call(http.MethodGet, "/v1/deployments/"+deployment, nil)
		d, _ := got["deployment"].(obj)
		status, _ = d["status"].(string)
		switch status {
		case "healthy", "failed", "cancelled", "rejected":
			return true, ""
		}
		return false, "deployment " + deployment + " is " + status
	})
	events, _ := got["events"].([]any)
	require.Equal(t, want, status, "deployment %s: %v", deployment, got)
	return events
}
