package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// packageChart writes a .tgz as helm package does, with the given files in
// order, and returns its path and sha256 digest.
func packageChart(t *testing.T, files ...[2]string) (string, string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, f := range files {
		if err := tw.WriteHeader(&tar.Header{Name: f[0], Mode: 0o644, Size: int64(len(f[1]))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(f[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "api-1.2.3.tgz")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return path, "sha256:" + hex.EncodeToString(sum[:])
}

// apiChart is a chart api 1.2.3 with a subchart whose Chart.yaml comes first.
func apiChart(t *testing.T) (string, string) {
	return packageChart(t,
		[2]string{"api/charts/redis/Chart.yaml", "apiVersion: v2\nname: redis\nversion: 9.9.9\n"},
		[2]string{"api/Chart.yaml", "apiVersion: v2\nname: api\nversion: 1.2.3\n"},
		[2]string{"api/templates/deployment.yaml", "kind: Deployment\n"},
	)
}

// buildsByArtifact returns the request's builds by artifact name.
func buildsByArtifact(t *testing.T, body map[string]any) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	for _, b := range body["builds"].([]any) {
		build := b.(map[string]any)
		out[build["artifact"].(string)] = build
	}
	return out
}

func TestReleaseCreateFromAPackagedChart(t *testing.T) {
	cp := newControlPlane(t)
	path, digest := apiChart(t)
	if _, err := run(t, cp, githubTag(), memoryStore{}, "release", "create", "--app", "app_1",
		"--artifact", "chart="+path, "--artifact", "api=sha256:aa"); err != nil {
		t.Fatal(err)
	}
	builds := buildsByArtifact(t, cp.bodies[0])
	if got := builds["chart"]["digest"]; got != digest {
		t.Errorf("the chart's digest is its archive's sha256: got %v, want %s", got, digest)
	}
	if got := builds["chart"]["version"]; got != "1.2.3" {
		t.Errorf("the chart's version comes from its own Chart.yaml, not a subchart's: got %v", got)
	}
	if got := builds["api"]["version"]; got != "1.4.0" {
		t.Errorf("other Builds keep the Release's version: got %v", got)
	}
}

func TestReleaseCreateArtifactVersion(t *testing.T) {
	cp := newControlPlane(t)
	if _, err := run(t, cp, githubTag(), memoryStore{}, "release", "create", "--app", "app_1",
		"--artifact", "chart=sha256:bb", "--artifact-version", "chart=1.2.3", "--artifact", "api=sha256:aa",
		"--build-version", "1.4.0-build.7"); err != nil {
		t.Fatal(err)
	}
	builds := buildsByArtifact(t, cp.bodies[0])
	if got := builds["chart"]["version"]; got != "1.2.3" {
		t.Errorf("--artifact-version wins for its artifact: got %v", got)
	}
	if got := builds["api"]["version"]; got != "1.4.0-build.7" {
		t.Errorf("--build-version still applies to the rest: got %v", got)
	}
}

func TestReleaseCreateArtifactCommit(t *testing.T) {
	chartCommit, flagCommit := strings.Repeat("b", 40), strings.Repeat("c", 40)
	cases := map[string]struct {
		args          []string
		wantAPICommit string
	}{
		"beside the commit CI detects": {nil, strings.Repeat("a", 40)},
		"beside --commit":              {[]string{"--commit", flagCommit}, flagCommit},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cp := newControlPlane(t)
			args := append([]string{"release", "create", "--app", "app_1",
				"--artifact", "chart=sha256:bb", "--artifact-commit", "chart=" + chartCommit, "--artifact", "api=sha256:aa"}, tc.args...)
			if _, err := run(t, cp, githubTag(), memoryStore{}, args...); err != nil {
				t.Fatal(err)
			}
			builds := buildsByArtifact(t, cp.bodies[0])
			if got := builds["chart"]["commit_sha"]; got != chartCommit {
				t.Errorf("--artifact-commit wins for its artifact: got %v", got)
			}
			if got := builds["api"]["commit_sha"]; got != tc.wantAPICommit {
				t.Errorf("the other Builds keep the Release's commit: got %v, want %s", got, tc.wantAPICommit)
			}
		})
	}
}

func TestReleaseCreateArtifactTag(t *testing.T) {
	cp := newControlPlane(t)
	if _, err := run(t, cp, githubTag(), memoryStore{}, "release", "create", "--app", "app_1",
		"--artifact", "api=sha256:aa", "--artifact-tag", "api=sha-aaaaaaa", "--artifact-tag", "api=main",
		"--artifact", "chart=sha256:bb"); err != nil {
		t.Fatal(err)
	}
	builds := buildsByArtifact(t, cp.bodies[0])
	if got := builds["api"]["tags"]; fmt.Sprint(got) != "[sha-aaaaaaa main]" {
		t.Errorf("every tag for its artifact, in order: got %v", got)
	}
	if _, ok := builds["chart"]["tags"]; ok {
		t.Error("a Build without tags sends none")
	}
}

func TestReleaseCreateChartInputErrors(t *testing.T) {
	path, _ := apiChart(t)
	notGzip := filepath.Join(t.TempDir(), "broken.tgz")
	if err := os.WriteFile(notGzip, []byte("not a chart"), 0o600); err != nil {
		t.Fatal(err)
	}
	noChartYAML, _ := packageChart(t, [2]string{"api/values.yaml", "replicas: 1\n"})

	cases := map[string]struct {
		args []string
		want string
	}{
		"a version for no artifact":   {[]string{"--artifact", "api=sha256:aa", "--artifact-version", "chart=1.2.3"}, "names no --artifact"},
		"a version without a name":    {[]string{"--artifact", "api=sha256:aa", "--artifact-version", "1.2.3"}, "must be name=version"},
		"a version twice":             {[]string{"--artifact", "api=sha256:aa", "--artifact-version", "api=1", "--artifact-version", "api=2"}, "given twice"},
		"a version the chart is not":  {[]string{"--artifact", "chart=" + path, "--artifact-version", "chart=2.0.0"}, "is chart api version 1.2.3"},
		"a commit for no artifact":    {[]string{"--artifact", "api=sha256:aa", "--artifact-commit", "chart=9e4c1d7"}, "--artifact-commit chart names no --artifact"},
		"a commit without a name":     {[]string{"--artifact", "api=sha256:aa", "--artifact-commit", "9e4c1d7"}, "must be name=commit"},
		"a tag for no artifact":       {[]string{"--artifact", "api=sha256:aa", "--artifact-tag", "chart=main"}, "--artifact-tag chart names no --artifact"},
		"a tag without a name":        {[]string{"--artifact", "api=sha256:aa", "--artifact-tag", "main"}, "must be name=tag"},
		"a commit twice":              {[]string{"--artifact", "api=sha256:aa", "--artifact-commit", "api=9e4c1d7", "--artifact-commit", "api=4f2a9c1"}, "--artifact-commit api is given twice"},
		"a missing archive":           {[]string{"--artifact", "chart=" + filepath.Join(t.TempDir(), "gone.tgz")}, "no such file"},
		"an archive that is not gzip": {[]string{"--artifact", "chart=" + notGzip}, "is not a packaged chart"},
		"an archive with no chart":    {[]string{"--artifact", "chart=" + noChartYAML}, "has no Chart.yaml"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cp := newControlPlane(t)
			_, err := run(t, cp, githubTag(), memoryStore{}, append([]string{"release", "create", "--app", "app_1"}, tc.args...)...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want %q", err, tc.want)
			}
			if len(cp.requests) != 0 {
				t.Error("nothing was sent")
			}
		})
	}
}
