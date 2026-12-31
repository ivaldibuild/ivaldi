package bedrock

import (
	"net/http"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/config"
)

func TestSign(t *testing.T) {
	c := config.ModelCredential{BaseURL: "https://bedrock-runtime.us-west-2.amazonaws.com", Region: "us-west-2", Auth: config.AWSIAM}
	p := Providers{sources: map[config.ModelCredential]aws.CredentialsProvider{c: credentials.NewStaticCredentialsProvider("test-id", "secret-value", "session-token")}}
	req, err := http.NewRequestWithContext(t.Context(), "POST", c.BaseURL+"/model/anthropic.claude-test/invoke", strings.NewReader("{}"))
	require.NoError(t, err)
	var masked []string
	require.NoError(t, p.Sign(req, c, []byte("{}"), func(values ...string) { masked = append(masked, values...) }))
	require.Contains(t, masked, "session-token")
	require.Contains(t, masked, "secret-value")
	require.Contains(t, req.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=test-id/")
	require.Contains(t, req.Header.Get("Authorization"), "/us-west-2/bedrock/aws4_request")
	require.Equal(t, "session-token", req.Header.Get("X-Amz-Security-Token"))
	req.URL.Host = "other.example.org"
	require.Error(t, p.Sign(req, c, nil, nil))
}
