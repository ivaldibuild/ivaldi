package channel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/pflag"

	"github.com/ivaldibuild/ivaldi-cli/internal/apiclient"
	"github.com/ivaldibuild/ivaldi-cli/internal/client"

	"github.com/ivaldibuild/ivaldi/pkg/release"
)

// stableOnly is the pre-release pattern that admits only versions without a
// pre-release tag.
const stableOnly = "^$"

// ruleFlags are the flags that write Channel rules: a version rule from
// --version or --version-pattern, a git_ref rule from --git-ref, or both.
type ruleFlags struct {
	versionRange   string
	versionPattern string
	preRelease     string
	stable         bool
	gitRefs        []string
	artifact       string
}

func (f *ruleFlags) register(fl *pflag.FlagSet) {
	fl.StringVar(&f.versionRange, "version", "", "A version rule's range, such as 2.0 (2.0 or higher), [2.0,3.0), or [2.0]")
	fl.StringVar(&f.versionPattern, "version-pattern", "", "A version rule's regular expression, for versions that aren't numbers, such as ^build-\\d+$")
	fl.StringVar(&f.preRelease, "pre-release", "", "A regular expression the pre-release tag of a version in --version must match, such as ^rc")
	fl.BoolVar(&f.stable, "stable", false, "Admit only versions in --version without a pre-release tag")
	fl.StringArrayVar(&f.gitRefs, "git-ref", nil, "A git_ref rule's ref glob, such as refs/heads/main or refs/heads/hotfix/**; repeat for several")
	fl.StringVar(&f.artifact, "artifact", "", "Check this artifact's Build, by name or ID, instead of the Release's version or every Build")
}

func (f *ruleFlags) given() bool {
	return f.versionRange != "" || f.versionPattern != "" || f.preRelease != "" || f.stable ||
		len(f.gitRefs) > 0 || f.artifact != ""
}

// rules returns the rules the flags write, each checked as the control plane
// checks it, without the artifact: the caller resolves it with scope.
func (f *ruleFlags) rules() ([]apiclient.RuleBody, error) {
	var out []apiclient.RuleBody
	switch {
	case f.versionRange != "" && f.versionPattern != "":
		return nil, errors.New("give --version or --version-pattern, not both")
	case (f.preRelease != "" || f.stable) && f.versionRange == "":
		return nil, errors.New("--pre-release and --stable apply to a --version range")
	case f.preRelease != "" && f.stable:
		return nil, errors.New("give --pre-release or --stable, not both")
	}
	if f.versionRange != "" || f.versionPattern != "" {
		cfg := release.VersionRule{Range: strings.TrimSpace(f.versionRange), Pattern: f.versionPattern}
		if f.stable {
			cfg.PreRelease = new(stableOnly)
		} else if f.preRelease != "" {
			cfg.PreRelease = new(f.preRelease)
		}
		rule, err := ruleBody(apiclient.RuleBodyKindVersion, cfg)
		if err != nil {
			return nil, err
		}
		out = append(out, rule)
	}
	if len(f.gitRefs) > 0 {
		rule, err := ruleBody(apiclient.RuleBodyKindGitRef, release.GitRefRule{Patterns: f.gitRefs})
		if err != nil {
			return nil, err
		}
		out = append(out, rule)
	}
	if len(out) == 0 && f.artifact != "" {
		return nil, errors.New("--artifact scopes a rule: give --version, --version-pattern, or --git-ref too")
	}
	return out, nil
}

// one returns the single rule the flags write, for a command that adds or
// replaces one.
func (f *ruleFlags) one() (apiclient.RuleBody, error) {
	rules, err := f.rules()
	if err != nil {
		return apiclient.RuleBody{}, err
	}
	if len(rules) != 1 {
		return apiclient.RuleBody{}, errors.New("give one rule: --version, --version-pattern, or --git-ref")
	}
	return rules[0], nil
}

func ruleBody(kind apiclient.RuleBodyKind, cfg any) (apiclient.RuleBody, error) {
	raw, err := json.Marshal(cfg)
	if err != nil {
		return apiclient.RuleBody{}, err
	}
	normalized, err := release.NormalizeRuleConfig(release.RuleKind(kind), raw)
	if err != nil {
		return apiclient.RuleBody{}, err
	}
	return apiclient.RuleBody{Kind: kind, Config: json.RawMessage(normalized)}, nil
}

// scope sets the artifact --artifact names on every rule, looking it up by
// name or ID among the Application's active artifacts.
func (f *ruleFlags) scope(ctx context.Context, c *apiclient.ClientWithResponses, application string, rules []apiclient.RuleBody) error {
	if f.artifact == "" || len(rules) == 0 {
		return nil
	}
	resp, err := c.ListArtifactsWithResponse(ctx, application, nil)
	if err != nil {
		return err
	}
	if err := client.Check(resp, resp.JSON200 != nil); err != nil {
		return err
	}
	for _, a := range resp.JSON200.Data {
		if a.Name == f.artifact || a.Id == f.artifact {
			for i := range rules {
				rules[i].ArtifactId = new(a.Id)
			}
			return nil
		}
	}
	return fmt.Errorf("application %s has no active artifact %q", application, f.artifact)
}

// artifactNames names the Application's artifacts by ID, archived ones too,
// for describing rules. Without an answer, rules name artifacts by ID.
func artifactNames(ctx context.Context, c *apiclient.ClientWithResponses, application string) map[string]string {
	names := map[string]string{}
	resp, err := c.ListArtifactsWithResponse(ctx, application, &apiclient.ListArtifactsParams{IncludeArchived: new(true)})
	if err != nil || resp.JSON200 == nil {
		return names
	}
	for _, a := range resp.JSON200.Data {
		names[a.Id] = a.Name
	}
	return names
}

// describe says what a rule asks of a Release, such as
// "the version is in [2.0,3.0), stable versions only".
func describe(rule apiclient.ChannelRuleSnapshot, names map[string]string) string {
	raw, _ := json.Marshal(rule.Config)
	artifact := ""
	if rule.ArtifactId != nil {
		artifact = *rule.ArtifactId
		if name, ok := names[artifact]; ok {
			artifact = name
		}
	}
	if rule.Kind == apiclient.ChannelRuleSnapshotKindGitRef {
		var cfg release.GitRefRule
		_ = json.Unmarshal(raw, &cfg)
		subject := "every Build is"
		if artifact != "" {
			subject = "the " + artifact + " Build is"
		}
		return fmt.Sprintf("%s built from %s", subject, strings.Join(cfg.Patterns, " or "))
	}
	var cfg release.VersionRule
	_ = json.Unmarshal(raw, &cfg)
	subject := "the version"
	if artifact != "" {
		subject = "the " + artifact + " Build's version"
	}
	if cfg.Pattern != "" {
		return fmt.Sprintf("%s matches %s", subject, cfg.Pattern)
	}
	text := fmt.Sprintf("%s is in %s", subject, cfg.Range)
	switch {
	case cfg.PreRelease == nil:
	case *cfg.PreRelease == stableOnly:
		text += ", stable versions only"
	default:
		text += ", with a pre-release tag matching " + *cfg.PreRelease
	}
	return text
}
