package release

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ivaldibuild/ivaldi-cli/internal/apiclient"
	"github.com/ivaldibuild/ivaldi-cli/internal/app"
	"github.com/ivaldibuild/ivaldi-cli/internal/ciinfo"
	"github.com/ivaldibuild/ivaldi-cli/internal/client"

	"github.com/ivaldibuild/ivaldi/pkg/optional"
)

type createCmdFlags struct {
	app              string
	version          string
	channel          string
	buildVersion     string
	commit           string
	ref              string
	ciProvider       string
	ciRun            string
	artifacts        []string
	artifactVersions []string
	artifactCommits  []string
	artifactTags     []string
	triggeredBy      string
	triggeredByEmail string
	publish          bool
}

func createCommand(a *app.App) *cobra.Command {
	var flags createCmdFlags

	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a Release from the Builds CI produced",
		Long: `Creates a Release of an Application from its Builds, each named by digest,
or, for a chart packaged with helm package, by the path to its .tgz: ivaldictl
hashes the archive and reads the chart's version from it, which is what a chart
kept in a Helm chart repository such as ChartMuseum needs. Each Build records
--artifact-version for its artifact, the packaged chart's version,
--build-version, or the Release's version, in that order, and the commit
--artifact-commit gives for its artifact, or else --commit. A digest is only
ever reported from one commit, so a Build that outlives the commits around it,
such as a chart several image Builds share, gives its own commit.
--artifact-tag names tags pushed with an artifact's digest; reporting a
recorded digest again adds the tags it lacks.

In GitHub Actions and GitLab CI, the commit, the Git ref (a branch, a tag, or a
pull or merge request), and the CI run are read from the environment; flags
override them. On a version tag such as v1.4.0, the version defaults to 1.4.0.

Without --channel, the Release joins the one Channel whose rules it meets.
--channel takes the Channel's ID or its slug, such as hotfix.
With --publish it is published at once, as a tag pipeline would.`,
		Example: `  # From a tag pipeline: create and publish
  ivaldictl release create --app app_01H... --artifact api=sha256:4f2a... --publish

  # From a pull request: a draft, with an explicit version
  ivaldictl release create --app app_01H... --version 1.5.0-pr.42 --artifact api=sha256:9c1d...

  # Into a named Channel, by its slug
  ivaldictl release create --app api --channel hotfix --artifact api=sha256:7b3e...

  # A chart published to a Helm chart repository, with the image it runs
  helm package ./charts/api -d dist
  ivaldictl release create --app api --artifact chart=dist/api-1.2.3.tgz --artifact api=sha256:4f2a...

  # A chart built from an earlier commit than the image it ships with
  ivaldictl release create --app api --artifact chart=sha256:bb21... --artifact-version chart=1.2.3 \
    --artifact-commit chart=9e4c1d7 --artifact api=sha256:4f2a...`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			body, err := flags.body(ciinfo.Detect(a.Getenv))
			if err != nil {
				return err
			}
			c, err := a.Client(cmd)
			if err != nil {
				return err
			}
			channel, err := channelID(cmd.Context(), c, flags.app, flags.channel, false)
			if err != nil {
				return err
			}
			body.ChannelId = optional.Of(channel)
			resp, err := c.CreateReleaseWithResponse(cmd.Context(), flags.app, body)
			if err != nil {
				return err
			}
			if err := client.Check(resp, resp.JSON201 != nil); err != nil {
				return err
			}
			return printRelease(a, cmd, resp.JSON201.Data)
		},
	}

	fl := cmd.Flags()
	fl.StringVar(&flags.app, "app", "", "The Application's ID or slug (required)")
	fl.StringVar(&flags.version, "version", "", "The Release's version; defaults to the version a v-prefixed tag names")
	fl.StringArrayVar(&flags.artifacts, "artifact", nil, "An artifact's Build as name=digest, such as api=sha256:4f2a..., or name=path to a packaged chart, such as chart=dist/api-1.2.3.tgz; repeat for each artifact")
	fl.StringArrayVar(&flags.artifactVersions, "artifact-version", nil, "The version to record on one artifact's Build, as name=version, such as chart=1.2.3; repeat for each artifact. A chart in a Helm chart repository is fetched by this version")
	fl.StringVar(&flags.channel, "channel", "", "The Channel's ID or slug; by default the one whose rules the Release meets")
	fl.BoolVar(&flags.publish, "publish", false, "Publish the Release as soon as it is created")
	fl.StringVar(&flags.buildVersion, "build-version", "", "The version to record on each Build; defaults to the Release's version")
	fl.StringVar(&flags.commit, "commit", "", "The commit the Builds were built from; detected in CI")
	fl.StringArrayVar(&flags.artifactCommits, "artifact-commit", nil, "The commit one artifact's Build was built from, as name=commit, such as chart=9e4c1d7; repeat for each artifact. It overrides --commit for that artifact")
	fl.StringArrayVar(&flags.artifactTags, "artifact-tag", nil, "A tag pushed with one artifact's digest, as name=tag, such as api=sha-9e4c1d7; repeat for each tag. Tags are hints, and a digest reported again gains the tags it lacks")
	fl.StringVar(&flags.ref, "ref", "", "The full Git ref the Builds were built from, such as refs/tags/v1.4.0; detected in CI")
	fl.StringVar(&flags.ciProvider, "ci-provider", "", "The CI system, such as github_actions; detected in CI")
	fl.StringVar(&flags.ciRun, "ci-run", "", "The CI run's URL; detected in CI")
	fl.StringVar(&flags.triggeredBy, "triggered-by", "", "Who triggered the Release, such as the CI user who ran the pipeline; detected in CI")
	fl.StringVar(&flags.triggeredByEmail, "triggered-by-email", "", "The email address of whoever triggered the Release; detected in GitLab CI. Giving either flag ignores what CI says about both")

	_ = cmd.MarkFlagRequired("app")
	_ = cmd.MarkFlagRequired("artifact")

	return cmd
}

// body builds the request from the flags, filling in what CI says.
func (flags createCmdFlags) body(ci ciinfo.Info) (apiclient.CreateReleaseJSONRequestBody, error) {
	var body apiclient.CreateReleaseJSONRequestBody

	ref := or(flags.ref, ci.Ref)
	if ref != "" && !strings.HasPrefix(ref, "refs/") {
		return body, fmt.Errorf("--ref %q must be a full Git ref, such as refs/heads/%s", ref, ref)
	}

	version := or(flags.version, ciinfo.VersionFromRef(ref))
	if version == "" {
		return body, errors.New("give --version: it can be read only from a version tag such as refs/tags/v1.4.0")
	}

	body.Version = version

	if flags.publish {
		body.Publish = &flags.publish
	}

	// The name and email describe one person, so they come from the flags or
	// from CI, never one from each.
	triggeredBy, triggeredByEmail := ci.TriggeredBy, ci.TriggeredByEmail
	if flags.triggeredBy != "" || flags.triggeredByEmail != "" {
		triggeredBy, triggeredByEmail = flags.triggeredBy, flags.triggeredByEmail
	}
	body.TriggeredBy = optional.Of(triggeredBy)
	body.TriggeredByEmail = optional.Of(triggeredByEmail)

	versions, err := perArtifact("--artifact-version", "version", "chart=1.2.3", flags.artifactVersions)
	if err != nil {
		return body, err
	}
	commits, err := perArtifact("--artifact-commit", "commit", "chart=9e4c1d7", flags.artifactCommits)
	if err != nil {
		return body, err
	}
	tags, err := tagsByArtifact(flags.artifactTags)
	if err != nil {
		return body, err
	}

	builds := []apiclient.BuildBody{}
	seen := map[string]bool{}

	for _, spec := range flags.artifacts {
		name, value, ok := strings.Cut(spec, "=")
		if !ok || name == "" || value == "" {
			return body, fmt.Errorf("--artifact %q must be name=digest, such as api=sha256:4f2a..., or name=path to a packaged chart", spec)
		}

		if seen[name] {
			return body, fmt.Errorf("--artifact %s is given twice", name)
		}
		seen[name] = true

		digest, buildVersion := value, versions[name]
		switch {
		case isPackagedChart(value):
			chart, err := readPackagedChart(value)
			if err != nil {
				return body, fmt.Errorf("--artifact %s: %w", name, err)
			}
			if buildVersion != "" && buildVersion != chart.version {
				return body, fmt.Errorf("--artifact-version %s=%s, but %s is chart %s version %s", name, buildVersion, value, chart.name, chart.version)
			}
			digest, buildVersion = chart.digest, chart.version
		case !strings.Contains(value, ":"):
			return body, fmt.Errorf("--artifact %s: %q is not a digest; tags cannot be resolved yet, so give the digest, such as sha256:4f2a..., or the path to a packaged chart (.tgz)", name, value)
		}

		builds = append(builds, apiclient.BuildBody{
			Artifact:   name,
			Digest:     optional.Of(digest),
			Version:    optional.Of(or(buildVersion, or(flags.buildVersion, version))),
			CommitSha:  optional.Of(or(commits[name], or(flags.commit, ci.CommitSHA))),
			SourceRef:  optional.Of(ref),
			CiProvider: optional.Of(or(flags.ciProvider, ci.Provider)),
			CiRunRef:   optional.Of(or(flags.ciRun, ci.RunURL)),
			Tags:       optionalSlice(tags[name]),
		})
	}

	for _, perFlag := range []struct {
		flag   string
		byName map[string]string
	}{{"--artifact-version", versions}, {"--artifact-commit", commits}, {"--artifact-tag", firstTags(tags)}} {
		for name := range perFlag.byName {
			if !seen[name] {
				return body, fmt.Errorf("%s %s names no --artifact", perFlag.flag, name)
			}
		}
	}

	body.Builds = builds

	return body, nil
}

// perArtifact reads a repeatable name=value flag, such as --artifact-version,
// into values by artifact name.
func perArtifact(flag, what, example string, specs []string) (map[string]string, error) {
	values := map[string]string{}
	for _, spec := range specs {
		name, value, ok := strings.Cut(spec, "=")
		if !ok || name == "" || value == "" {
			return nil, fmt.Errorf("%s %q must be name=%s, such as %s", flag, spec, what, example)
		}
		if _, given := values[name]; given {
			return nil, fmt.Errorf("%s %s is given twice", flag, name)
		}
		values[name] = value
	}
	return values, nil
}

// tagsByArtifact reads --artifact-tag, which may name several tags for one
// artifact, into tags by artifact name.
func tagsByArtifact(specs []string) (map[string][]string, error) {
	tags := map[string][]string{}
	for _, spec := range specs {
		name, tag, ok := strings.Cut(spec, "=")
		if !ok || name == "" || tag == "" {
			return nil, fmt.Errorf("--artifact-tag %q must be name=tag, such as api=sha-9e4c1d7", spec)
		}
		tags[name] = append(tags[name], tag)
	}
	return tags, nil
}

// firstTags gives each artifact with tags one of them, to check the names.
func firstTags(tags map[string][]string) map[string]string {
	out := make(map[string]string, len(tags))
	for name, t := range tags {
		out[name] = t[0]
	}
	return out
}

// optionalSlice leaves an empty list out of the request.
func optionalSlice(s []string) *[]string {
	if len(s) == 0 {
		return nil
	}
	return &s
}
