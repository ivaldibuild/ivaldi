package helm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/chart/v2/loader"
	repo "helm.sh/helm/v4/pkg/repo/v1"
	"sigs.k8s.io/yaml"

	"github.com/ivaldibuild/ivaldi-k8s-agent/internal/deploy"
)

// defaultMaxChartDownload bounds the index and the archive fetched from a
// chart repository. Public indexes grow without bound; archives are much
// smaller, and Helm bounds them again when it unpacks them.
const defaultMaxChartDownload = 32 << 20

// maxChartRedirects bounds the redirects followed for one file.
const maxChartRedirects = 10

// fetchHTTP gets a chart from a classic Helm chart repository: it finds the
// chart's archive through the repository's index.yaml by name and exact
// version, downloads it, and refuses it unless its SHA-256 is the
// artifact's digest. The index only locates the archive; the digest is what
// makes the fetch safe, so a version republished with other contents fails
// the Deployment rather than being applied. Nothing is written to disk and
// Helm's repository cache is never used.
func (d *deployer) fetchHTTP(ctx context.Context, artifact deploy.Artifact) (*chart.Chart, error) {
	src := artifact.HTTP
	want, err := sha256Hex(artifact.Digest)
	if err != nil {
		return nil, err
	}
	base, err := url.Parse(src.URL)
	if err != nil || base.Host == "" {
		return nil, deploy.Failf("chart repository %q is not a URL", src.URL)
	}
	if err := d.checkChartURL(base); err != nil {
		return nil, err
	}
	username, password, err := d.registryCredentials(ctx, base.Host)
	if err != nil {
		return nil, err
	}
	get := func(u *url.URL) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, deploy.Failf("%s is not a URL to fetch", u.Redacted())
		}
		// Only the repository's own host gets its credentials: an index may
		// send the download to a CDN or another site. The client drops the
		// header on a redirect to another domain, too.
		if username != "" && u.Host == base.Host {
			req.SetBasicAuth(username, password)
		}
		return d.download(req)
	}

	indexURL := base.JoinPath("index.yaml")
	raw, err := get(indexURL)
	if err != nil {
		return nil, err
	}
	var index repo.IndexFile
	if err := yaml.Unmarshal(raw, &index); err != nil {
		return nil, &deploy.Failure{Reason: fmt.Sprintf("%s is not a Helm repository index", indexURL.Redacted()), Err: err}
	}
	entry := findChartVersion(index, src.Chart, src.Version)
	if entry == nil {
		return nil, deploy.Failf("chart %s %s is not in %s", src.Chart, src.Version, base.Redacted())
	}
	// The index's digest is optional, so a mismatch here only saves a
	// download; the archive's own digest is checked below either way.
	if listed := strings.ToLower(strings.TrimPrefix(entry.Digest, "sha256:")); listed != "" && listed != want {
		return nil, deploy.Failf("%s lists chart %s %s with digest sha256:%s, but the Release pins %s: the chart was republished after it was released",
			base.Redacted(), src.Chart, src.Version, listed, artifact.Digest)
	}
	if len(entry.URLs) == 0 {
		return nil, deploy.Failf("%s lists chart %s %s with no URL to download it from", base.Redacted(), src.Chart, src.Version)
	}
	resolved, err := repo.ResolveReferenceURL(base.String(), entry.URLs[0])
	if err != nil {
		return nil, &deploy.Failure{Reason: fmt.Sprintf("%s lists chart %s %s with a URL that is not valid", base.Redacted(), src.Chart, src.Version), Err: err}
	}
	archiveURL, err := url.Parse(resolved)
	if err != nil {
		return nil, &deploy.Failure{Reason: fmt.Sprintf("%s lists chart %s %s with a URL that is not valid", base.Redacted(), src.Chart, src.Version), Err: err}
	}
	if err := d.checkChartURL(archiveURL); err != nil {
		return nil, err
	}
	archive, err := get(archiveURL)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(archive)
	if got := hex.EncodeToString(sum[:]); got != want {
		return nil, deploy.Failf("chart %s %s from %s has digest sha256:%s, but the Release pins %s: the chart was changed after it was released",
			src.Chart, src.Version, archiveURL.Redacted(), got, artifact.Digest)
	}
	loaded, err := loader.LoadArchive(bytes.NewReader(archive))
	if err != nil {
		return nil, &deploy.Failure{Reason: fmt.Sprintf("chart %s %s from %s is not a valid chart", src.Chart, src.Version, archiveURL.Redacted()), Err: err}
	}
	// The digest already pins the archive; this only makes a mislabelled
	// index entry fail with a clear reason.
	if loaded.Metadata == nil || loaded.Metadata.Name != src.Chart || loaded.Metadata.Version != src.Version {
		return nil, deploy.Failf("the archive %s lists as chart %s %s is not that chart", archiveURL.Redacted(), src.Chart, src.Version)
	}
	return loaded, nil
}

// download fetches req's URL through a client bound to req's context, and
// returns its body, at most the deployer's download limit.
func (d *deployer) download(req *http.Request) ([]byte, error) {
	transport := d.chartTransport
	if transport == nil {
		transport = http.DefaultTransport
	}
	client := &http.Client{
		Transport: bind(req.Context(), transport),
		CheckRedirect: func(next *http.Request, via []*http.Request) error {
			if len(via) >= maxChartRedirects {
				return errors.New("too many redirects")
			}
			// A redirect may not downgrade to a host not allowed plain HTTP.
			return d.checkChartURL(next.URL)
		},
	}
	where := req.URL.Redacted()
	resp, err := client.Do(req)
	if err != nil {
		if f, ok := errors.AsType[*deploy.Failure](err); ok {
			return nil, f
		}
		return nil, &deploy.Failure{Reason: fmt.Sprintf("could not fetch %s", where), Err: err}
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, deploy.Failf("%s answered %s: check the credentials for %s in the registry pull Secret", where, resp.Status, req.URL.Host)
	case resp.StatusCode != http.StatusOK:
		return nil, deploy.Failf("%s answered %s", where, resp.Status)
	}
	limit := d.maxChartDownload
	if limit <= 0 {
		limit = defaultMaxChartDownload
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, &deploy.Failure{Reason: fmt.Sprintf("could not read %s", where), Err: err}
	}
	if int64(len(body)) > limit {
		return nil, deploy.Failf("%s is larger than the %d MiB the runtime agent fetches", where, limit>>20)
	}
	return body, nil
}

// checkChartURL allows https, and plain http only to the hosts the operator
// listed for it, so neither a repository nor its index can quietly downgrade
// a cluster's transport.
func (d *deployer) checkChartURL(u *url.URL) error {
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if slices.Contains(d.cfg.PlainHTTPRegistries, u.Host) {
			return nil
		}
		return deploy.Failf("%s uses plain HTTP; add %s to registry.plainHTTPHosts to fetch charts from it", u.Redacted(), u.Host)
	default:
		return deploy.Failf("%s is not an http or https URL", u.Redacted())
	}
}

// findChartVersion returns the index's entry for exactly this chart and
// version. Helm's IndexFile.Get is not used because it falls back to the
// closest version when the exact one is missing.
func findChartVersion(index repo.IndexFile, name, version string) *repo.ChartVersion {
	for _, v := range index.Entries[name] {
		if v != nil && v.Metadata != nil && v.Version == version && !v.Removed {
			return v
		}
	}
	return nil
}

// sha256Hex returns the hex of a sha256 digest. Helm repositories identify
// archives by their SHA-256, so a chart in one is pinned by nothing else.
func sha256Hex(digest string) (string, error) {
	algorithm, hash, _ := strings.Cut(digest, ":")
	if algorithm != "sha256" || len(hash) != sha256.Size*2 {
		return "", deploy.Failf("a chart in a Helm chart repository is pinned by the SHA-256 of its archive, not %q", digest)
	}
	if _, err := hex.DecodeString(hash); err != nil {
		return "", deploy.Failf("a chart in a Helm chart repository is pinned by the SHA-256 of its archive, not %q", digest)
	}
	return strings.ToLower(hash), nil
}
