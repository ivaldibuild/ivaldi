package models

import (
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/config"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/controlplane"
	"github.com/ivaldibuild/ivaldi/pkg/logging/loggingtest"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

// turn orders what a test does to the fakes before what Models then does with
// them: synctest.Wait orders only the other direction, and the race detector
// needs both. pass takes it before time moves on, and Models takes it through
// fakeKeys at the start of each round.
var turn sync.Mutex

func takeTurn() {
	turn.Lock()
	defer turn.Unlock()
}

// fakeKeys has the same key for every credential.
type fakeKeys struct {
	credentials map[string]config.ModelCredential
	key         string
}

func (k *fakeKeys) ModelNames() []string {
	takeTurn()
	return slices.Sorted(maps.Keys(k.credentials))
}

func (k *fakeKeys) Model(name string) (config.ModelCredential, string, error) {
	return k.credentials[name], k.key, nil
}

// fakeProviders answers each URL with a list, and any other with 401.
type fakeProviders struct {
	lists map[string]string
	asked []*http.Request
}

func (f *fakeProviders) RoundTrip(r *http.Request) (*http.Response, error) {
	f.asked = append(f.asked, r)
	body, ok := f.lists[r.URL.String()]
	status := http.StatusOK
	if !ok {
		status = http.StatusUnauthorized
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
}

// start runs Models in the test's bubble and returns the reports it sends.
// refuse, when it is not nil, answers a report.
func start(t *testing.T, keys Keys, providers *fakeProviders, refuse func() error) *[]w.ModelsReport {
	reports := &[]w.ModelsReport{}
	m := New(Options{
		Keys:      keys,
		Transport: providers,
		Logger:    loggingtest.NewRecorder(),
		Report: func(_ context.Context, report w.ModelsReport) error {
			if refuse != nil {
				if err := refuse(); err != nil {
					return err
				}
			}
			*reports = append(*reports, report)
			return nil
		},
	})
	go m.Run(t.Context())
	synctest.Wait()
	return reports
}

func pass(d time.Duration) {
	takeTurn()
	time.Sleep(d)
	synctest.Wait()
}

func TestListsEachProvider(t *testing.T) {
	const openAI = `{"data":[
		{"id":"gpt-5","created":10},{"id":"text-embedding-3-small","created":30},
		{"id":"gpt-6.1-sol","created":20},{"id":"gpt-image-2","created":40}]}`
	for _, tt := range []struct {
		name       string
		credential config.ModelCredential
		url, list  string
		header     string
		want       []string
	}{
		{
			name:       "work-key",
			credential: config.ModelCredential{BaseURL: "https://api.openai.com"},
			url:        "https://api.openai.com/v1/models",
			list:       openAI,
			header:     "Authorization",
			want:       []string{"openai/gpt-6.1-sol", "openai/gpt-5"},
		},
		{
			name:       "claude",
			credential: config.ModelCredential{BaseURL: "https://api.anthropic.com", Header: "x-api-key"},
			url:        "https://api.anthropic.com/v1/models?limit=1000",
			list: `{"data":[{"id":"claude-a","created_at":"2026-01-01T00:00:00Z"},
				{"id":"claude-b","created_at":"2026-05-01T00:00:00Z"}],"has_more":false}`,
			header: "X-Api-Key",
			want:   []string{"anthropic/claude-b", "anthropic/claude-a"},
		},
		{
			name:       "router",
			credential: config.ModelCredential{BaseURL: "https://openrouter.ai/api"},
			url:        "https://openrouter.ai/api/v1/models/user",
			list: `{"data":[{"id":"a/chat","supported_parameters":["tools"]},
				{"id":"a/no-tools","supported_parameters":[]},{"id":"a/chat","supported_parameters":["tools"]}]}`,
			header: "Authorization",
			want:   []string{"openrouter/a/chat"},
		},
		{
			name:       "ours",
			credential: config.ModelCredential{BaseURL: "https://llm.example.com/x/"},
			url:        "https://llm.example.com/x/v1/models",
			list:       `{"data":[{"id":"llama-image"},{"id":""},{"id":"has space"}]}`,
			header:     "Authorization",
			want:       []string{"ours/llama-image"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				providers := &fakeProviders{lists: map[string]string{tt.url: tt.list}}
				keys := &fakeKeys{credentials: map[string]config.ModelCredential{tt.name: tt.credential}, key: "secret"}
				reports := start(t, keys, providers, nil)

				assert.Equal(t, []w.ModelsReport{{Credentials: []w.CredentialModels{{Credential: tt.name, Models: tt.want}}}}, *reports)
				assert.Contains(t, providers.asked[0].Header.Get(tt.header), "secret")
			})
		})
	}
}

func TestReportsOnlyChanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const url = "https://llm.example.com/v1/models"
		providers := &fakeProviders{lists: map[string]string{url: `{"data":[{"id":"one"}]}`}}
		keys := &fakeKeys{credentials: map[string]config.ModelCredential{"ours": {BaseURL: "https://llm.example.com"}}, key: "first"}
		reports := start(t, keys, providers, nil)
		listed := func(models ...string) w.ModelsReport {
			return w.ModelsReport{Credentials: []w.CredentialModels{{Credential: "ours", Models: models}}}
		}

		pass(30 * time.Minute)
		assert.Len(t, providers.asked, 1)
		providers.lists[url] = `{"data":[{"id":"one"},{"id":"two"}]}`
		pass(31 * time.Minute)
		assert.Len(t, providers.asked, 2)
		assert.Equal(t, []w.ModelsReport{listed("ours/one"), listed("ours/one", "ours/two")}, *reports)

		delete(providers.lists, url)
		pass(time.Hour)
		assert.Len(t, *reports, 2, "a provider that fails keeps its last list")

		keys.key = "second"
		pass(checkInterval)
		assert.Equal(t, w.ModelsReport{Credentials: []w.CredentialModels{}}, (*reports)[2], "the list was another key's")
	})
}

func TestSendsAFailedReportAgain(t *testing.T) {
	for _, tt := range []struct {
		name  string
		err   error
		tries int // within half an hour
	}{
		{"an outage", errors.New("connection refused"), 31},
		{"an older control plane", &controlplane.StatusError{Status: http.StatusNotFound, FromControlPlane: true}, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				tries := 0
				refuse := func() error { tries++; return tt.err }
				reports := start(t, &fakeKeys{}, &fakeProviders{}, refuse)
				pass(30 * time.Minute)
				assert.Equal(t, tt.tries, tries)
				assert.Empty(t, *reports)
			})
		})
	}
}

func TestBedrockSuggestions(t *testing.T) {
	const base = "https://bedrock.us-west-2.amazonaws.com/"
	fake := &fakeProviders{lists: map[string]string{
		base + "foundation-models":  `{"modelSummaries":[{"modelId":"anthropic.claude-a","inferenceTypesSupported":["ON_DEMAND"]},{"modelId":"anthropic.claude-b","inferenceTypesSupported":["PROVISIONED"]},{"modelId":"anthropic.claude-c"},{"modelId":"other","inferenceTypesSupported":["ON_DEMAND"]}]}`,
		base + "inference-profiles": `{"inferenceProfileSummaries":[{"inferenceProfileId":"us.anthropic.claude-b","models":[{"modelArn":"arn:aws:bedrock:us-west-2::foundation-model/anthropic.claude-b"}]}]}`,
	}}
	models := New(Options{Transport: fake})
	got, err := models.list(t.Context(), "team", config.ModelCredential{BaseURL: "https://bedrock-runtime.us-west-2.amazonaws.com"}, "test-key")
	assert.NoError(t, err)
	assert.Equal(t, []string{"bedrock/anthropic.claude-a", "bedrock/us.anthropic.claude-b"}, got)
	for _, req := range fake.asked {
		assert.Equal(t, "Bearer test-key", req.Header.Get("Authorization"))
	}
}

func TestPersonalSubscriptionsSkipDiscovery(t *testing.T) {
	fake := &fakeProviders{}
	m := New(Options{Transport: fake, Keys: &fakeKeys{credentials: map[string]config.ModelCredential{
		"private": {Auth: config.ClaudeSubscription, BaseURL: config.AnthropicURL},
	}, key: "test-token"}})
	m.refresh(t.Context())
	assert.Empty(t, fake.asked)
	assert.Empty(t, m.report().Credentials)
}
