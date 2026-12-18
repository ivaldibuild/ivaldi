package helm

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sfake "k8s.io/client-go/kubernetes/fake"

	"github.com/ivaldibuild/ivaldi-k8s-agent/internal/deploy"
)

// chartArchive packages a minimal chart as helm package would.
func chartArchive(t *testing.T, name, version string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	chartYAML := fmt.Sprintf("apiVersion: v2\nname: %s\nversion: %s\n", name, version)
	require.NoError(t, tw.WriteHeader(&tar.Header{Name: name + "/Chart.yaml", Mode: 0o644, Size: int64(len(chartYAML))}))
	_, err := tw.Write([]byte(chartYAML))
	require.NoError(t, err)
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	return buf.Bytes()
}

func sha256Of(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// chartServer is a chart repository: it serves files by path and records
// each request's path and Authorization header.
type chartServer struct {
	*httptest.Server
	mu       sync.Mutex
	files    map[string][]byte
	requests []chartRequest
}

type chartRequest struct{ path, authorization string }

func newChartServer(t *testing.T) *chartServer {
	t.Helper()
	s := &chartServer{files: map[string][]byte{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.requests = append(s.requests, chartRequest{r.URL.Path, r.Header.Get("Authorization")})
		body, ok := s.files[r.URL.Path]
		s.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *chartServer) host() string {
	u, _ := url.Parse(s.URL)
	return u.Host
}

func (s *chartServer) fetched(path string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.requests {
		if r.path == path {
			return true
		}
	}
	return false
}

// indexYAML is an index listing one version of a chart.
func indexYAML(name, version, digest, archiveURL string) []byte {
	return fmt.Appendf(nil, `apiVersion: v1
entries:
  %[1]s:
    - apiVersion: v2
      name: %[1]s
      version: %[2]s
      digest: %[3]q
      urls: [%[4]q]
    - apiVersion: v2
      name: %[1]s
      version: 0.0.1
      urls: [old.tgz]
`, name, version, digest, archiveURL)
}

// httpDeployer fetches over plain HTTP from the given hosts, with
// credentials for credentialHost in its pull Secret.
func httpDeployer(credentialHost string, plainHTTP ...string) *deployer {
	auth := base64.StdEncoding.EncodeToString([]byte("ci:s3cret"))
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "pull", Namespace: "ivaldi"},
		Data:       map[string][]byte{corev1.DockerConfigJsonKey: fmt.Appendf(nil, `{"auths":{%q:{"auth":%q}}}`, credentialHost, auth)},
	}
	return &deployer{cfg: Config{
		Kube:                k8sfake.NewSimpleClientset(secret),
		AgentNamespace:      "ivaldi",
		PullSecret:          "pull",
		PlainHTTPRegistries: plainHTTP,
	}}
}

func httpArtifact(repository, digest string) deploy.Artifact {
	return deploy.Artifact{
		Repository: "charts.example.com/acme/api",
		Digest:     digest,
		HTTP:       &deploy.HTTPChart{Kind: deploy.ChartSourceHelmHTTP, URL: repository, Chart: "api", Version: "1.2.3"},
	}
}

func TestFetchHTTP_FetchesThePinnedChartWithTheRepositorysCredentials(t *testing.T) {
	repo := newChartServer(t)
	archive := chartArchive(t, "api", "1.2.3")
	repo.files["/acme/index.yaml"] = indexYAML("api", "1.2.3", sha256Of(archive), "charts/api-1.2.3.tgz")
	repo.files["/acme/charts/api-1.2.3.tgz"] = archive
	d := httpDeployer(repo.host(), repo.host())

	loaded, err := d.fetch(context.Background(), httpArtifact(repo.URL+"/acme/", "sha256:"+sha256Of(archive)))

	require.NoError(t, err)
	assert.Equal(t, "api", loaded.Metadata.Name)
	assert.Equal(t, "1.2.3", loaded.Metadata.Version)
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("ci:s3cret"))
	assert.Equal(t, []chartRequest{{"/acme/index.yaml", want}, {"/acme/charts/api-1.2.3.tgz", want}}, repo.requests)
}

func TestFetchHTTP_SendsCredentialsOnlyToTheRepositorysHost(t *testing.T) {
	repo, cdn := newChartServer(t), newChartServer(t)
	archive := chartArchive(t, "api", "1.2.3")
	repo.files["/index.yaml"] = indexYAML("api", "1.2.3", "", cdn.URL+"/api-1.2.3.tgz")
	cdn.files["/api-1.2.3.tgz"] = archive
	d := httpDeployer(repo.host(), repo.host(), cdn.host())

	_, err := d.fetch(context.Background(), httpArtifact(repo.URL, "sha256:"+sha256Of(archive)))

	require.NoError(t, err)
	assert.NotEmpty(t, repo.requests[0].authorization)
	assert.Equal(t, []chartRequest{{"/api-1.2.3.tgz", ""}}, cdn.requests)
}

func TestFetchHTTP_RefusesWhatItCannotProveIsThePinnedChart(t *testing.T) {
	archive := chartArchive(t, "api", "1.2.3")
	pinned := sha256Of(archive)
	republished := sha256Of(chartArchive(t, "api", "1.2.3-changed"))

	tests := []struct {
		name string
		// index is the repository's index; archive is served at /api-1.2.3.tgz.
		index   []byte
		archive []byte
		digest  string
		// plainHTTP allows the repository's host without TLS.
		plainHTTP   bool
		maxDownload int64
		wantReason  string
		// wantArchive says whether the archive should have been fetched.
		wantArchive bool
	}{
		{
			name:  "the version is not in the index",
			index: indexYAML("api", "1.2.4", pinned, "api-1.2.3.tgz"), archive: archive, digest: "sha256:" + pinned, plainHTTP: true,
			wantReason: "chart api 1.2.3 is not in",
		},
		{
			name:  "the index lists another digest",
			index: indexYAML("api", "1.2.3", republished, "api-1.2.3.tgz"), archive: archive, digest: "sha256:" + pinned, plainHTTP: true,
			wantReason: "the chart was republished after it was released",
		},
		{
			name:  "the archive has another digest",
			index: indexYAML("api", "1.2.3", "", "api-1.2.3.tgz"), archive: chartArchive(t, "api", "1.2.3-changed"), digest: "sha256:" + pinned, plainHTTP: true,
			wantReason: "the chart was changed after it was released", wantArchive: true,
		},
		{
			name:  "the archive is another chart",
			index: indexYAML("api", "1.2.3", "", "api-1.2.3.tgz"), archive: chartArchive(t, "worker", "1.2.3"),
			digest: "sha256:" + sha256Of(chartArchive(t, "worker", "1.2.3")), plainHTTP: true,
			wantReason: "is not that chart", wantArchive: true,
		},
		{
			name:  "the repository is plain HTTP and not allowed",
			index: indexYAML("api", "1.2.3", pinned, "api-1.2.3.tgz"), archive: archive, digest: "sha256:" + pinned,
			wantReason: "uses plain HTTP",
		},
		{
			name:  "the index is larger than the limit",
			index: indexYAML("api", "1.2.3", pinned, "api-1.2.3.tgz"), archive: archive, digest: "sha256:" + pinned, plainHTTP: true,
			maxDownload: 64, wantReason: "is larger than",
		},
		{
			name:  "the Release pins something other than a sha256",
			index: indexYAML("api", "1.2.3", pinned, "api-1.2.3.tgz"), archive: archive, digest: "sha512:" + strings.Repeat("a", 128), plainHTTP: true,
			wantReason: "pinned by the SHA-256 of its archive",
		},
		{
			name:  "the index is not an index",
			index: []byte("<html>sign in</html>"), archive: archive, digest: "sha256:" + pinned, plainHTTP: true,
			wantReason: "is not a Helm repository index",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newChartServer(t)
			repo.files["/index.yaml"] = tt.index
			repo.files["/api-1.2.3.tgz"] = tt.archive
			var plain []string
			if tt.plainHTTP {
				plain = []string{repo.host()}
			}
			d := httpDeployer(repo.host(), plain...)
			d.maxChartDownload = tt.maxDownload

			_, err := d.fetch(context.Background(), httpArtifact(repo.URL, tt.digest))

			failure, ok := err.(*deploy.Failure)
			require.True(t, ok, "want a *deploy.Failure, got %v", err)
			assert.Contains(t, failure.Reason, tt.wantReason)
			assert.Equal(t, tt.wantArchive, repo.fetched("/api-1.2.3.tgz"))
		})
	}
}

func TestFetchHTTP_RefusesARedirectToPlainHTTP(t *testing.T) {
	plain := newChartServer(t)
	plain.files["/index.yaml"] = indexYAML("api", "1.2.3", "", "api-1.2.3.tgz")
	redirecting := httptest.NewServer(http.RedirectHandler(plain.URL+"/index.yaml", http.StatusFound))
	t.Cleanup(redirecting.Close)
	redirectHost := strings.TrimPrefix(redirecting.URL, "http://")
	d := httpDeployer(redirectHost, redirectHost)

	_, err := d.fetch(context.Background(), httpArtifact(redirecting.URL, "sha256:"+strings.Repeat("a", 64)))

	failure, ok := err.(*deploy.Failure)
	require.True(t, ok, "want a *deploy.Failure, got %v", err)
	assert.Contains(t, failure.Reason, "uses plain HTTP")
	assert.Empty(t, plain.requests)
}

func TestFetch_RefusesARepositoryKindItDoesNotKnow(t *testing.T) {
	d := httpDeployer("charts.example.com")
	artifact := httpArtifact("https://charts.example.com", "sha256:"+strings.Repeat("a", 64))
	artifact.HTTP.Kind = "helm_s3"

	_, err := d.fetch(context.Background(), artifact)

	failure, ok := err.(*deploy.Failure)
	require.True(t, ok, "want a *deploy.Failure, got %v", err)
	assert.Contains(t, failure.Reason, `cannot fetch charts from a "helm_s3" repository`)
}

func TestChartSources_IncludeHelmChartRepositories(t *testing.T) {
	var d deploy.Deployer = &deployer{}
	fetcher, ok := d.(deploy.ChartFetcher)
	require.True(t, ok)
	assert.ElementsMatch(t, []string{deploy.ChartSourceOCI, deploy.ChartSourceHelmHTTP}, fetcher.ChartSources())
}
