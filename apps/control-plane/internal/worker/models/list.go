package models

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/config"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

const (
	listTimeout = 30 * time.Second
	// maxListBytes fits OpenRouter's list, which describes each model at
	// length and takes about 1 MiB.
	maxListBytes = 16 << 20

	anthropicVersion = "2023-06-01"
)

// Hosts whose lists differ from OpenAI's, or whose models have a prefix of
// their own.
const (
	anthropicHost  = "api.anthropic.com"
	openAIHost     = "api.openai.com"
	openRouterHost = "openrouter.ai"
)

// listedModel is one entry of a provider's list. OpenAI's API, which most
// providers copy, sends created, and Anthropic's created_at.
type listedModel struct {
	ID        string    `json:"id"`
	Created   float64   `json:"created"`
	CreatedAt time.Time `json:"created_at"`
	// SupportedParameters is nil when the provider does not say.
	SupportedParameters []string `json:"supported_parameters"`
}

func (m listedModel) createdAt() int64 {
	if !m.CreatedAt.IsZero() {
		return m.CreatedAt.Unix()
	}
	return int64(m.Created)
}

// list asks a credential's provider which models its key can use, and returns
// them as an Agent names them, newest first.
func (m *Models) list(ctx context.Context, name string, credential config.ModelCredential, key string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	if region := credential.BedrockRegion(); region != "" {
		return m.bedrockModels(ctx, credential, key, region)
	}
	req, err := listRequest(ctx, credential, key)
	if err != nil {
		return nil, err
	}
	host := req.URL.Hostname()
	resp, err := m.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %s", host, resp.Status)
	}
	var answer struct {
		Data []listedModel `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxListBytes)).Decode(&answer); err != nil {
		return nil, fmt.Errorf("read the list of %s: %w", host, err)
	}

	provider := providerOf(host, name)
	if provider == "" {
		return nil, errors.New("the credential's name can't be a model's provider, because it has a slash or a space")
	}
	listed := slices.DeleteFunc(answer.Data, func(model listedModel) bool { return !usable(host, model) })
	slices.SortStableFunc(listed, func(a, b listedModel) int { return cmp.Compare(b.createdAt(), a.createdAt()) })
	models := make([]string, 0, len(listed))
	seen := make(map[string]bool, len(listed))
	for _, model := range listed {
		full := provider + "/" + model.ID
		if len(full) <= w.MaxModelName && !seen[full] {
			seen[full] = true
			models = append(models, full)
		}
	}
	return models, nil
}

// listRequest authenticates as the egress proxy does for a Session's requests.
func listRequest(ctx context.Context, credential config.ModelCredential, key string) (*http.Request, error) {
	base, err := url.Parse(credential.BaseURL)
	if err != nil {
		return nil, fmt.Errorf("model base URL: %w", err)
	}
	if base.Path == "" {
		// JoinPath makes a relative path of an empty one.
		base.Path = "/"
	}
	path := "v1/models"
	if base.Hostname() == openRouterHost {
		// Only what the account's settings allow; v1/models has every model.
		path = "v1/models/user"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base.JoinPath(path).String(), nil)
	if err != nil {
		return nil, err
	}
	if base.Hostname() == anthropicHost {
		req.URL.RawQuery = "limit=1000"
		req.Header.Set("Anthropic-Version", anthropicVersion)
	}
	credential.Authorize(req.Header, key)
	return req, nil
}

// providerOf is the first part of a model's name, which tells the harness which
// API to use. Models of a server that is not known go by the credential's name;
// it is empty when that cannot be one.
func providerOf(host, credential string) string {
	switch host {
	case anthropicHost:
		return "anthropic"
	case openAIHost:
		return "openai"
	case openRouterHost:
		return "openrouter"
	}
	if strings.ContainsFunc(credential, func(r rune) bool { return r == '/' || unicode.IsSpace(r) }) {
		return ""
	}
	return credential
}

// notForText are words in the names of OpenAI's models that a harness cannot
// use. Its list does not say what a model is for.
var notForText = []string{
	"audio", "embedding", "image", "live", "moderation", "realtime", "search", "transcribe", "tts", "whisper",
}

// usable reports whether a harness could run on the model, as far as the list
// says.
func usable(host string, model listedModel) bool {
	if model.ID == "" || strings.ContainsFunc(model.ID, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return false
	}
	if model.SupportedParameters != nil && !slices.Contains(model.SupportedParameters, "tools") {
		return false
	}
	return host != openAIHost || !slices.ContainsFunc(strings.Split(model.ID, "-"), func(word string) bool {
		return slices.Contains(notForText, word)
	})
}
