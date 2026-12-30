package models

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/config"
)

// Model discovery is optional. An operator may grant access to only one
// listing operation, or to inference alone.
func (m *Models) bedrockModels(ctx context.Context, c config.ModelCredential, key, region string) ([]string, error) {
	var names []string
	var failures []error
	for _, resource := range []string{"foundation-models", "inference-profiles"} {
		next := ""
		for {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://bedrock."+region+".amazonaws.com/"+resource, nil)
			if err != nil {
				return nil, err
			}
			if next != "" {
				req.URL.RawQuery = "nextToken=" + url.QueryEscape(next)
			}
			if c.Auth == config.AWSIAM {
				if err = m.aws.Sign(req, c, nil, nil); err != nil {
					return nil, err
				}
			} else {
				c.Authorize(req.Header, key)
			}
			resp, err := m.client.Do(req)
			if err != nil {
				failures = append(failures, err)
				break
			}
			var page struct {
				ModelSummaries []struct {
					ModelID                 string
					InferenceTypesSupported []string
				}
				InferenceProfileSummaries []struct {
					InferenceProfileID string
					Models             []struct{ ModelArn string }
				}
				NextToken string
			}
			if resp.StatusCode != http.StatusOK {
				err = fmt.Errorf("list Bedrock %s: HTTP %d", resource, resp.StatusCode)
			} else {
				err = json.NewDecoder(io.LimitReader(resp.Body, maxListBytes)).Decode(&page)
			}
			_ = resp.Body.Close()
			if err != nil {
				failures = append(failures, err)
				break
			}
			for _, item := range page.ModelSummaries {
				if strings.HasPrefix(item.ModelID, "anthropic.claude-") && slices.Contains(item.InferenceTypesSupported, "ON_DEMAND") {
					names = append(names, "bedrock/"+item.ModelID)
				}
			}
			for _, item := range page.InferenceProfileSummaries {
				for _, model := range item.Models {
					if strings.Contains(model.ModelArn, "/anthropic.claude-") {
						names = append(names, "bedrock/"+item.InferenceProfileID)
						break
					}
				}
			}
			if page.NextToken == "" || page.NextToken == next {
				break
			}
			next = page.NextToken
		}
	}
	if len(names) == 0 {
		return nil, errors.Join(failures...)
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}
