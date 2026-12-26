package mcp

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
	"github.com/ivaldibuild/ivaldi/pkg/sessionapi"
)

const issuer = "https://ivaldi.example.com"

// fakeControlPlane trades every Session token for "traded", and answers each
// operation with a set status and body.
type fakeControlPlane struct {
	*httptest.Server
	mu        sync.Mutex
	exchanges int
	refuse    bool
	status    int
	answer    string
	last      string // method, path and body of the last operation
}

func newFakeControlPlane(t *testing.T) *fakeControlPlane {
	f := &fakeControlPlane{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.URL.Path == "/oauth/token" {
			f.exchanges++
			assert.Equal(t, identity.CredentialHeaderWorkloadKey, r.Header.Get(identity.CredentialHeader))
			assert.NotEmpty(t, r.PostFormValue("subject_token"))
			if f.refuse {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
				return
			}
			_, _ = w.Write([]byte(`{"access_token":"traded","token_type":"Bearer","expires_in":300}`))
			return
		}
		assert.Equal(t, "Bearer traded", r.Header.Get("Authorization"), "the Session's own token is never forwarded")
		if r.Method+" "+r.URL.Path == "GET /v1/sessions/ses_1" {
			_, _ = w.Write([]byte(`{"data":{"tools":["get_work_item","propose_criterion_met"]}}`))
			return
		}
		body, _ := io.ReadAll(r.Body)
		f.last = r.Method + " " + r.URL.Path + " " + string(body)
		w.WriteHeader(f.status)
		_, _ = w.Write([]byte(f.answer))
	}))
	t.Cleanup(f.Close)
	return f
}

type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

func TestSessionsCallTheToolsTheirAgentAllows(t *testing.T) {
	control := newFakeControlPlane(t)
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	signer, err := identity.NewWorkloadKeySigner(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	require.NoError(t, err)

	mux := http.NewServeMux()
	gateway := httptest.NewServer(mux)
	defer gateway.Close()
	resource := gateway.URL + "/mcp"
	verifier, err := identity.NewVerifier(identity.VerifierConfig{
		Issuer:   issuer,
		Audience: resource,
		Keys:     identity.NewStaticKeySource(identity.PublicKey{KeyID: "k", Algorithm: identity.AlgorithmEdDSA, Key: key.Public()}),
	})
	require.NoError(t, err)
	require.NoError(t, Mount(mux, "/mcp", Config{
		Resource:        resource,
		Issuer:          issuer,
		ControlPlaneURL: control.URL,
		Verifier:        verifier,
		Signer:          signer,
		Logger:          logging.Nop(),
	}))

	claims := identity.Claims{
		Issuer: issuer, Subject: "prn_session", Audience: []string{issuer, resource}, OrganizationID: "org_1",
		Kind: identity.ActorAgentSession, SessionID: "ses_1", ExpiresAt: time.Now().Add(time.Minute),
	}
	sign := func(change func(*identity.Claims)) string {
		c := claims
		change(&c)
		s, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.EdDSA, Key: jose.JSONWebKey{Key: key, KeyID: "k"}},
			(&jose.SignerOptions{}).WithType(identity.AccessTokenType))
		require.NoError(t, err)
		payload, err := json.Marshal(c)
		require.NoError(t, err)
		signed, err := s.Sign(payload)
		require.NoError(t, err)
		token, err := signed.CompactSerialize()
		require.NoError(t, err)
		return token
	}

	for name, token := range map[string]string{
		"no token":                    "",
		"a person's token":            sign(func(c *identity.Claims) { c.Kind, c.SessionID = identity.ActorUser, "" }),
		"a token for the API only":    sign(func(c *identity.Claims) { c.Audience = []string{issuer} }),
		"a token that is out of date": sign(func(c *identity.Claims) { c.ExpiresAt = time.Now().Add(-time.Hour) }),
	} {
		res, err := (&http.Client{Transport: bearer(token)}).Post(resource, "application/json", nil)
		require.NoError(t, err)
		_ = res.Body.Close()
		assert.Equal(t, http.StatusUnauthorized, res.StatusCode, name)
		assert.Contains(t, res.Header.Get("WWW-Authenticate"), gateway.URL+"/.well-known/oauth-protected-resource/mcp", name)
	}
	metadata, err := http.Get(gateway.URL + "/.well-known/oauth-protected-resource/mcp")
	require.NoError(t, err)
	defer metadata.Body.Close()
	described, err := io.ReadAll(metadata.Body)
	require.NoError(t, err)
	assert.JSONEq(t, `{"resource":"`+resource+`","authorization_servers":["`+issuer+`"],"bearer_methods_supported":["header"]}`, string(described))

	client, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), &sdk.StreamableClientTransport{
		Endpoint:   resource,
		HTTPClient: &http.Client{Transport: bearer(sign(func(*identity.Claims) {}))},
	}, nil)
	require.NoError(t, err)
	defer client.Close()
	listed, err := client.ListTools(t.Context(), nil)
	require.NoError(t, err)
	var names []string
	for _, tool := range listed.Tools {
		names = append(names, tool.Name)
	}
	assert.ElementsMatch(t, []string{sessionapi.ToolGetWorkItem, sessionapi.ToolProposeCriterionMet}, names)

	call := func(name string, arguments map[string]any) (string, bool) {
		t.Helper()
		result, err := client.CallTool(t.Context(), &sdk.CallToolParams{Name: name, Arguments: arguments})
		require.NoError(t, err)
		require.Len(t, result.Content, 1)
		return result.Content[0].(*sdk.TextContent).Text, result.IsError
	}
	answer := func(status int, body string) { control.status, control.answer = status, body }
	proposal := map[string]any{"criterion_id": "acr_1", "kind": "check", "reference": "make: ok"}

	answer(http.StatusOK, `{"status":"success","data":{"id":"wki_1"}}`)
	text, failed := call(sessionapi.ToolGetWorkItem, nil)
	assert.False(t, failed)
	assert.JSONEq(t, `{"id":"wki_1"}`, text)
	assert.Equal(t, "GET /v1/sessions/ses_1/work-item ", control.last)
	call(sessionapi.ToolProposeCriterionMet, proposal)
	assert.Equal(t, `POST /v1/sessions/ses_1/criteria/acr_1/proposals {"kind":"check","reference":"make: ok"}`, control.last)
	call(sessionapi.ToolUpdatePlan, map[string]any{"plan": "- [ ] Fix"})
	assert.Equal(t, `PUT /v1/sessions/ses_1/plan {"plan":"- [ ] Fix"}`, control.last)
	call(sessionapi.ToolOpenPullRequest, map[string]any{"title": "Fix"})
	assert.Equal(t, `POST /v1/sessions/ses_1/pull-requests {"title":"Fix"}`, control.last)
	assert.Equal(t, 1, control.exchanges, "the traded token is reused")

	// The model reads why it was refused, but not the details of an outage.
	answer(http.StatusUnprocessableEntity, `{"title":"Unprocessable Entity","detail":"the branch is not pushed"}`)
	text, failed = call(sessionapi.ToolOpenPullRequest, map[string]any{"title": "Fix"})
	assert.True(t, failed)
	assert.Equal(t, "the branch is not pushed", text)
	for _, status := range []int{http.StatusInternalServerError, http.StatusNotFound} {
		answer(status, `<html>secret-host</html>`)
		text, failed = call(sessionapi.ToolGetWorkItem, nil)
		assert.True(t, failed)
		assert.Equal(t, errUnavailable.Error(), text)
	}
	answer(http.StatusUnauthorized, `{}`)
	text, _ = call(sessionapi.ToolGetWorkItem, nil)
	assert.Equal(t, errSessionRefused.Error(), text)
}

func TestTradedTokensAreReplacedBeforeTheyExpire(t *testing.T) {
	control := newFakeControlPlane(t)
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	signer, err := identity.NewWorkloadKeySigner(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	require.NoError(t, err)
	api := newControlPlane(control.URL, signer)
	now := time.Now()
	api.now = func() time.Time { return now }
	trade := func(token string) error {
		_, err := api.exchange(t.Context(), token)
		return err
	}
	require.NoError(t, trade("one"))
	require.NoError(t, trade("two"))
	require.NoError(t, trade("one"))
	require.Equal(t, 2, control.exchanges, "each Session's token has its own")
	now = now.Add(5*time.Minute - tokenExpiryMargin)
	require.NoError(t, trade("one"))
	require.Equal(t, 3, control.exchanges)
	require.Len(t, api.traded, 1, "expired tokens are dropped")
	control.refuse = true
	require.ErrorIs(t, trade("three"), errSessionRefused)
}
