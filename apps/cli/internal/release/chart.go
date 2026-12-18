package release

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// maxChartYAML bounds how much of a Chart.yaml is read.
const maxChartYAML = 1 << 20

// packagedChart is what ivaldictl reads from a chart packaged with helm
// package: the archive's digest, which is how a Helm chart repository's
// index and the runtime agent identify it, and the chart's name and version.
type packagedChart struct {
	digest  string
	name    string
	version string
}

// isPackagedChart reports whether an --artifact value names a packaged
// chart rather than a digest.
func isPackagedChart(value string) bool {
	return strings.HasSuffix(value, ".tgz")
}

// readPackagedChart hashes the archive at path and reads its Chart.yaml.
func readPackagedChart(path string) (packagedChart, error) {
	digest, err := fileDigest(path)
	if err != nil {
		return packagedChart{}, err
	}
	name, version, err := chartMetadata(path)
	if err != nil {
		return packagedChart{}, err
	}
	return packagedChart{digest: digest, name: name, version: version}, nil
}

// fileDigest is the sha256 digest of the file's bytes.
func fileDigest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

// chartMetadata reads the name and version from the chart's own Chart.yaml,
// the one directly under the archive's top directory, as helm package
// writes it; a subchart's lies deeper and is skipped.
func chartMetadata(path string) (string, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return "", "", fmt.Errorf("%s is not a packaged chart: %w", path, err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return "", "", fmt.Errorf("%s is not a packaged chart: it has no Chart.yaml", path)
		}
		if err != nil {
			return "", "", fmt.Errorf("%s is not a packaged chart: %w", path, err)
		}
		dir, file, ok := strings.Cut(header.Name, "/")
		if !ok || dir == "" || file != "Chart.yaml" {
			continue
		}
		raw, err := io.ReadAll(io.LimitReader(tr, maxChartYAML))
		if err != nil {
			return "", "", fmt.Errorf("read %s's Chart.yaml: %w", path, err)
		}
		var chart struct {
			Name    string `yaml:"name"`
			Version string `yaml:"version"`
		}
		if err := yaml.Unmarshal(raw, &chart); err != nil {
			return "", "", fmt.Errorf("%s's Chart.yaml is not valid YAML: %w", path, err)
		}
		if chart.Name == "" || chart.Version == "" {
			return "", "", fmt.Errorf("%s's Chart.yaml has no name or no version", path)
		}
		return chart.Name, chart.Version, nil
	}
}
