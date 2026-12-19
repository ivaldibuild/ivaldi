package delivery

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/ivaldibuild/ivaldi/pkg/release"
	"github.com/ivaldibuild/ivaldi/pkg/slug"
)

// ChannelSetupStrategy names the starting set of Channels an Application is
// created with.
type ChannelSetupStrategy string

const (
	// ChannelSetupDefault creates only the unrestricted default Channel.
	ChannelSetupDefault ChannelSetupStrategy = "default"
	// ChannelSetupStableAndPrerelease creates a default Channel that admits
	// only stable versions and a second Channel named for the pre-release
	// tag that admits only pre-releases starting with it. The two rules are
	// disjoint, so a Release resolves to exactly one Channel.
	ChannelSetupStableAndPrerelease ChannelSetupStrategy = "stable_and_prerelease"
)

// DefaultPrereleaseTag is the pre-release tag the stable-and-prerelease
// strategy uses when the caller names none.
const DefaultPrereleaseTag = "beta"

// applicationVersionsRange admits every SemVer version. Channel rules still
// decide by pre-release tag.
const applicationVersionsRange = "[0.0.0,)"

// ApplicationSetup describes the Channels and artifacts created with a new
// Application. It is an input to Application creation, not a stored record.
// It does not name a deployment runtime: the artifact kinds and Channel
// strategies apply to Kubernetes today and to virtual servers when their
// runtime agent arrives.
type ApplicationSetup struct {
	// ChannelStrategy defaults to ChannelSetupDefault.
	ChannelStrategy ChannelSetupStrategy
	// PrereleaseTag names the additional Channel for
	// ChannelSetupStableAndPrerelease. It defaults to DefaultPrereleaseTag
	// and must not be the default Channel's slug.
	PrereleaseTag string
	Artifacts     []SetupArtifact
}

// SetupArtifact declares one artifact as part of an Application's setup.
type SetupArtifact struct {
	Name         string
	ArtifactKind ArtifactKind
	ArtifactName string
	RegistryID   string
	Required     bool
}

// Normalize fills defaults and checks the setup can be applied.
func (s ApplicationSetup) Normalize() (ApplicationSetup, error) {
	if s.ChannelStrategy == "" {
		s.ChannelStrategy = ChannelSetupDefault
	}
	switch s.ChannelStrategy {
	case ChannelSetupDefault:
		if s.PrereleaseTag != "" {
			return s, NewErrInvalidInput("a prerelease tag is used only with the stable_and_prerelease channel strategy")
		}
	case ChannelSetupStableAndPrerelease:
		if s.PrereleaseTag == "" {
			s.PrereleaseTag = DefaultPrereleaseTag
		}
		if err := slug.Validate(s.PrereleaseTag); err != nil {
			return s, NewErrInvalidInput(fmt.Sprintf("prerelease tag %q must be lowercase letters, digits, and single hyphens", s.PrereleaseTag))
		}
		if s.PrereleaseTag == DefaultChannelSlug {
			return s, NewErrInvalidInput("the prerelease tag cannot be \"default\", which is the default Channel's slug")
		}
	default:
		return s, NewErrInvalidInput(fmt.Sprintf("channel strategy %q must be default or stable_and_prerelease", s.ChannelStrategy))
	}
	return s, nil
}

// DefaultChannelRules returns the rules of the Application's default
// Channel: none for ChannelSetupDefault, or stable-only versions for
// ChannelSetupStableAndPrerelease.
func (s ApplicationSetup) DefaultChannelRules() ([]NewChannelRuleProps, error) {
	if s.ChannelStrategy != ChannelSetupStableAndPrerelease {
		return nil, nil
	}
	rule, err := preReleaseRule("^$")
	if err != nil {
		return nil, err
	}
	return []NewChannelRuleProps{rule}, nil
}

// ExtraChannels returns the additional Channels the setup creates, after
// the default one. Only ChannelSetupStableAndPrerelease adds one, named for
// its prerelease tag and following the same Lifecycle.
func (s ApplicationSetup) ExtraChannels(organizationID, applicationID, lifecycleID string) ([]NewChannelProps, error) {
	if s.ChannelStrategy != ChannelSetupStableAndPrerelease {
		return nil, nil
	}
	rule, err := preReleaseRule("^" + regexp.QuoteMeta(s.PrereleaseTag))
	if err != nil {
		return nil, err
	}
	return []NewChannelProps{{
		OrganizationID: organizationID,
		ApplicationID:  applicationID,
		LifecycleID:    lifecycleID,
		Slug:           s.PrereleaseTag,
		DisplayName:    titleTag(s.PrereleaseTag),
		Rules:          []NewChannelRuleProps{rule},
	}}, nil
}

func preReleaseRule(pattern string) (NewChannelRuleProps, error) {
	config, err := json.Marshal(release.VersionRule{
		Range:      applicationVersionsRange,
		PreRelease: &pattern,
	})
	if err != nil {
		return NewChannelRuleProps{}, fmt.Errorf("encode version rule: %w", err)
	}
	return NewChannelRuleProps{
		Kind:   release.RuleVersion,
		Config: config,
	}, nil
}

func titleTag(tag string) string {
	if tag == "" {
		return tag
	}
	return strings.ToUpper(tag[:1]) + tag[1:]
}
