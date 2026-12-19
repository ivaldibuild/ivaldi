package application

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"github.com/ivaldibuild/ivaldi-cli/internal/apiclient"
	"github.com/ivaldibuild/ivaldi-cli/internal/client"

	"github.com/ivaldibuild/ivaldi/pkg/optional"
)

// setupFlags are the flags that describe an Application's starting Channels
// and artifacts.
type setupFlags struct {
	channels      string
	prereleaseTag string
	artifacts     []string
}

// body builds the setup request, or nil when no setup flag was given.
func (f setupFlags) body() (*apiclient.ApplicationSetupRequest, error) {
	if f.channels == "" && f.prereleaseTag == "" && len(f.artifacts) == 0 {
		return nil, nil
	}
	setup := &apiclient.ApplicationSetupRequest{}
	if f.channels != "" {
		strategy, err := parseChannelStrategy(f.channels)
		if err != nil {
			return nil, err
		}
		setup.ReleaseChannels = &strategy
	}
	if f.prereleaseTag != "" {
		if setup.ReleaseChannels == nil || *setup.ReleaseChannels != apiclient.ApplicationSetupRequestReleaseChannelsStableAndPrerelease {
			return nil, fmt.Errorf("--prerelease-tag needs --release-channels stable-and-prerelease")
		}
		setup.PrereleaseTag = optional.Of(f.prereleaseTag)
	}
	seen := map[string]bool{}
	var artifacts []apiclient.ApplicationSetupArtifactRequest
	for _, spec := range f.artifacts {
		a, err := parseArtifactSpec(spec)
		if err != nil {
			return nil, err
		}
		if seen[a.Name] {
			return nil, fmt.Errorf("--artifact %s is given twice", a.Name)
		}
		seen[a.Name] = true
		artifacts = append(artifacts, a)
	}
	if len(artifacts) > 0 {
		setup.Artifacts = &artifacts
	}
	return setup, nil
}

func parseChannelStrategy(value string) (apiclient.ApplicationSetupRequestReleaseChannels, error) {
	normalized := strings.ReplaceAll(value, "-", "_")
	strategy := apiclient.ApplicationSetupRequestReleaseChannels(normalized)
	switch strategy {
	case apiclient.ApplicationSetupRequestReleaseChannelsDefault,
		apiclient.ApplicationSetupRequestReleaseChannelsStableAndPrerelease:
		return strategy, nil
	default:
		return "", fmt.Errorf("--release-channels %q must be default or stable-and-prerelease", value)
	}
}

// parseArtifactSpec reads name=api,kind=container_image,published=ghcr.io/acme/api,registry=reg_...,required=true.
func parseArtifactSpec(spec string) (apiclient.ApplicationSetupArtifactRequest, error) {
	var out apiclient.ApplicationSetupArtifactRequest
	required := true
	seen := map[string]bool{}
	for _, part := range strings.Split(spec, ",") {
		key, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok || key == "" || value == "" {
			return out, fmt.Errorf("--artifact %q must be a comma-separated list of key=value pairs, such as name=api,kind=container_image,published=ghcr.io/acme/api", spec)
		}
		switch key {
		case "name":
			if seen[key] {
				return out, fmt.Errorf("--artifact %q gives name twice", spec)
			}
			out.Name = value
		case "kind":
			if seen[key] {
				return out, fmt.Errorf("--artifact %q gives kind twice", spec)
			}
			kind := apiclient.ApplicationSetupArtifactRequestArtifactKind(value)
			if !kind.Valid() {
				return out, fmt.Errorf("--artifact %q: kind %q must be container_image, helm_chart, archive, or binary", spec, value)
			}
			out.ArtifactKind = kind
		case "published", "artifact_name":
			if seen["published"] {
				return out, fmt.Errorf("--artifact %q gives its published name twice", spec)
			}
			seen["published"] = true
			out.ArtifactName = value
		case "registry", "registry_id":
			if seen["registry"] {
				return out, fmt.Errorf("--artifact %q gives registry twice", spec)
			}
			seen["registry"] = true
			out.RegistryId = optional.Of(value)
		case "required":
			if seen[key] {
				return out, fmt.Errorf("--artifact %q gives required twice", spec)
			}
			parsed, err := strconv.ParseBool(value)
			if err != nil {
				return out, fmt.Errorf("--artifact %q: required must be true or false", spec)
			}
			required = parsed
		default:
			return out, fmt.Errorf("--artifact %q: unknown field %q; use name, kind, published, registry, or required", spec, key)
		}
		seen[key] = true
	}
	switch {
	case out.Name == "":
		return out, fmt.Errorf("--artifact %q needs name=...", spec)
	case out.ArtifactKind == "":
		return out, fmt.Errorf("--artifact %q needs kind=...", spec)
	case out.ArtifactName == "":
		return out, fmt.Errorf("--artifact %q needs published=...", spec)
	}
	out.Required = optional.Of(required)
	return out, nil
}

// ensureSetup brings an existing Application's Channels and artifacts to the
// setup asked for: missing records are created, matching ones are left alone,
// and a conflicting one is refused.
func ensureSetup(ctx context.Context, c *apiclient.ClientWithResponses, existing apiclient.CreatedApplication, setup apiclient.ApplicationSetupRequest) error {
	channels, err := listChannels(ctx, c, existing.Application.Id)
	if err != nil {
		return err
	}
	if setup.ReleaseChannels != nil && *setup.ReleaseChannels == apiclient.ApplicationSetupRequestReleaseChannelsStableAndPrerelease {
		tag := "beta"
		if setup.PrereleaseTag != nil && *setup.PrereleaseTag != "" {
			tag = *setup.PrereleaseTag
		}
		if err := ensureStableChannel(ctx, c, existing, channels, tag); err != nil {
			return err
		}
		if err := ensureExtraChannel(ctx, c, existing, channels, tag); err != nil {
			return err
		}
	}
	if setup.Artifacts == nil {
		return nil
	}
	arts, err := listArtifacts(ctx, c, existing.Application.Id)
	if err != nil {
		return err
	}
	byName := map[string]apiclient.ArtifactSnapshot{}
	for _, a := range arts {
		byName[a.Name] = a
	}
	for _, want := range *setup.Artifacts {
		if got, ok := byName[want.Name]; ok {
			if diff := artifactDifferences(got, want); diff != "" {
				return fmt.Errorf("its artifact %s %s", want.Name, diff)
			}
			continue
		}
		body := apiclient.CreateArtifactJSONRequestBody{
			Name:         want.Name,
			ArtifactKind: apiclient.CreateArtifactRequestBodyArtifactKind(want.ArtifactKind),
			ArtifactName: want.ArtifactName,
			RegistryId:   want.RegistryId,
			Required:     want.Required,
		}
		resp, err := c.CreateArtifactWithResponse(ctx, existing.Application.Id, body)
		if err != nil {
			return err
		}
		if err := client.Check(resp, resp.JSON201 != nil); err != nil {
			return fmt.Errorf("create artifact %s: %w", want.Name, err)
		}
	}
	return nil
}

func listChannels(ctx context.Context, c *apiclient.ClientWithResponses, applicationID string) ([]apiclient.ChannelSnapshot, error) {
	resp, err := c.ListChannelsWithResponse(ctx, applicationID, nil)
	if err != nil {
		return nil, err
	}
	if err := client.Check(resp, resp.JSON200 != nil); err != nil {
		return nil, err
	}
	return resp.JSON200.Data, nil
}

func listArtifacts(ctx context.Context, c *apiclient.ClientWithResponses, applicationID string) ([]apiclient.ArtifactSnapshot, error) {
	resp, err := c.ListArtifactsWithResponse(ctx, applicationID, nil)
	if err != nil {
		return nil, err
	}
	if err := client.Check(resp, resp.JSON200 != nil); err != nil {
		return nil, err
	}
	return resp.JSON200.Data, nil
}

func ensureStableChannel(ctx context.Context, c *apiclient.ClientWithResponses, existing apiclient.CreatedApplication, channels []apiclient.ChannelSnapshot, _ string) error {
	var defaultCh *apiclient.ChannelSnapshot
	for i := range channels {
		if channels[i].IsDefault {
			defaultCh = &channels[i]
			break
		}
	}
	if defaultCh == nil {
		return fmt.Errorf("the Application has no default Channel")
	}
	rule := versionRule("^$")
	if hasRule(defaultCh.Rules, rule) {
		return nil
	}
	if len(defaultCh.Rules) > 0 {
		return fmt.Errorf("its default Channel %s has rules that do not keep stable releases separate from pre-releases", defaultCh.Slug)
	}
	resp, err := c.AddChannelRuleWithResponse(ctx, defaultCh.Id, rule)
	if err != nil {
		return err
	}
	if err := client.Check(resp, resp.JSON200 != nil); err != nil {
		return fmt.Errorf("add the stable rule to default Channel %s: %w", defaultCh.Slug, err)
	}
	return nil
}

func ensureExtraChannel(ctx context.Context, c *apiclient.ClientWithResponses, existing apiclient.CreatedApplication, channels []apiclient.ChannelSnapshot, tag string) error {
	var found *apiclient.ChannelSnapshot
	for i := range channels {
		if channels[i].Slug == tag {
			found = &channels[i]
			break
		}
	}
	rule := versionRule("^" + regexp.QuoteMeta(tag))
	if found == nil {
		body := apiclient.CreateChannelJSONRequestBody{
			DisplayName: titleTag(tag),
			Slug:        optional.Of(tag),
			LifecycleId: existing.DefaultChannel.LifecycleId,
			Rules:       &[]apiclient.RuleBody{rule},
		}
		resp, err := c.CreateChannelWithResponse(ctx, existing.Application.Id, body)
		if err != nil {
			return err
		}
		if err := client.Check(resp, resp.JSON201 != nil); err != nil {
			return fmt.Errorf("create Channel %s: %w", tag, err)
		}
		return nil
	}
	if found.LifecycleId != existing.DefaultChannel.LifecycleId {
		return fmt.Errorf("its Channel %s follows Lifecycle %s, not %s", tag, found.LifecycleId, existing.DefaultChannel.LifecycleId)
	}
	if hasRule(found.Rules, rule) {
		return nil
	}
	if len(found.Rules) > 0 {
		return fmt.Errorf("its Channel %s has rules that do not admit pre-releases tagged %s", tag, tag)
	}
	resp, err := c.AddChannelRuleWithResponse(ctx, found.Id, rule)
	if err != nil {
		return err
	}
	if err := client.Check(resp, resp.JSON200 != nil); err != nil {
		return fmt.Errorf("add the pre-release rule to Channel %s: %w", tag, err)
	}
	return nil
}

func versionRule(preRelease string) apiclient.RuleBody {
	return apiclient.RuleBody{
		Kind:   apiclient.RuleBodyKindVersion,
		Config: map[string]any{"range": "[0.0.0,)", "pre_release": preRelease},
	}
}

func hasRule(rules []apiclient.ChannelRuleSnapshot, want apiclient.RuleBody) bool {
	wantKind := string(want.Kind)
	wantConfig, _ := json.Marshal(want.Config)
	for _, r := range rules {
		if string(r.Kind) != wantKind || r.ArtifactId != nil {
			continue
		}
		gotConfig, err := json.Marshal(r.Config)
		if err != nil {
			continue
		}
		if reflect.DeepEqual(wantConfig, gotConfig) {
			return true
		}
	}
	return false
}

func artifactDifferences(got apiclient.ArtifactSnapshot, want apiclient.ApplicationSetupArtifactRequest) string {
	var out []string
	if string(got.ArtifactKind) != string(want.ArtifactKind) {
		out = append(out, fmt.Sprintf("has kind %s, not %s", got.ArtifactKind, want.ArtifactKind))
	}
	if got.ArtifactName != want.ArtifactName {
		out = append(out, fmt.Sprintf("is published as %s, not %s", got.ArtifactName, want.ArtifactName))
	}
	gotReg := ""
	if got.RegistryId != nil {
		gotReg = *got.RegistryId
	}
	wantReg := ""
	if want.RegistryId != nil {
		wantReg = *want.RegistryId
	}
	if gotReg != wantReg {
		if wantReg == "" {
			out = append(out, fmt.Sprintf("is in Registry %s, not in none", gotReg))
		} else {
			out = append(out, fmt.Sprintf("is in Registry %q, not %s", gotReg, wantReg))
		}
	}
	wantRequired := want.Required != nil && *want.Required
	if got.Required != wantRequired {
		out = append(out, fmt.Sprintf("is required=%t, not required=%t", got.Required, wantRequired))
	}
	return strings.Join(out, "; ")
}

func titleTag(tag string) string {
	if tag == "" {
		return tag
	}
	return strings.ToUpper(tag[:1]) + tag[1:]
}
