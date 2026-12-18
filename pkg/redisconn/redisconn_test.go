package redisconn

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseURL(t *testing.T) {
	got, err := ParseURL("rediss://user:pass@redis.example.com:6380/3")
	require.NoError(t, err)
	assert.Equal(t, "redis.example.com:6380", got.Address)
	assert.Equal(t, "user", got.Username)
	assert.Equal(t, "pass", got.Password)
	assert.Equal(t, 3, got.Database)
	assert.True(t, got.TLS)

	_, err = ParseURL("http://not-redis")
	assert.Error(t, err)

	_, err = ParseURL("redis://default:p%zzword@redis:6379")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "word")
}

func TestOptionsUsesInlineCA(t *testing.T) {
	ca := testCAPEM(t)
	opts, err := Options(Config{Address: "redis:6379", TLS: true, CAPEM: ca, DialTimeout: time.Second})
	require.NoError(t, err)
	require.NotNil(t, opts.TLSConfig)
	assert.NotNil(t, opts.TLSConfig.RootCAs)

	_, err = Options(Config{Address: "redis:6379", CAPEM: ca})
	assert.ErrorContains(t, err, "needs TLS")
}

func testCAPEM(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "redis"},
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}
