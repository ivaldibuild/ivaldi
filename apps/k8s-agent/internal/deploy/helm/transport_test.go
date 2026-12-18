package helm

import (
	"context"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChartTransport_TrustsTheRegistryCAFile(t *testing.T) {
	archive := chartArchive(t, "api", "1.2.3")
	files := map[string][]byte{
		"/index.yaml":    indexYAML("api", "1.2.3", sha256Of(archive), "api-1.2.3.tgz"),
		"/api-1.2.3.tgz": archive,
	}
	// httptest's certificate is signed by no CA the system trusts, as a
	// self-hosted ChartMuseum's private CA is not.
	repo := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(repo.Close)
	caFile := filepath.Join(t.TempDir(), "ca.crt")
	require.NoError(t, os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: repo.Certificate().Raw}), 0o600))
	artifact := httpArtifact(repo.URL, "sha256:"+sha256Of(archive))

	t.Run("without it, the repository is not trusted", func(t *testing.T) {
		transport, err := newChartTransport("")
		require.NoError(t, err)
		d := &deployer{chartTransport: transport}

		_, err = d.fetch(context.Background(), artifact)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "certificate")
	})

	t.Run("with it, the chart is fetched", func(t *testing.T) {
		transport, err := newChartTransport(caFile)
		require.NoError(t, err)
		d := &deployer{chartTransport: transport}

		loaded, err := d.fetch(context.Background(), artifact)

		require.NoError(t, err)
		assert.Equal(t, "api", loaded.Metadata.Name)
	})

}

func TestChartTransport_RefusesAFileWithNoCertificate(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.crt")
	empty := filepath.Join(t.TempDir(), "empty.crt")
	require.NoError(t, os.WriteFile(empty, []byte("not a certificate"), 0o600))

	_, err := newChartTransport(missing)
	assert.ErrorContains(t, err, "read registry CA file")

	_, err = newChartTransport(empty)
	assert.ErrorContains(t, err, "holds no PEM certificate")
}
