package delivery

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestApplicationSetupNormalize(t *testing.T) {
	tests := []struct {
		name    string
		setup   ApplicationSetup
		want    ApplicationSetup
		wantErr bool
	}{
		{
			name:  "zero value is the default strategy",
			setup: ApplicationSetup{},
			want:  ApplicationSetup{ChannelStrategy: ChannelSetupDefault},
		},
		{
			name:  "stable and prerelease defaults the tag",
			setup: ApplicationSetup{ChannelStrategy: ChannelSetupStableAndPrerelease},
			want:  ApplicationSetup{ChannelStrategy: ChannelSetupStableAndPrerelease, PrereleaseTag: DefaultPrereleaseTag},
		},
		{
			name:  "stable and prerelease keeps a valid tag",
			setup: ApplicationSetup{ChannelStrategy: ChannelSetupStableAndPrerelease, PrereleaseTag: "rc"},
			want:  ApplicationSetup{ChannelStrategy: ChannelSetupStableAndPrerelease, PrereleaseTag: "rc"},
		},
		{
			name:    "prerelease tag requires the stable and prerelease strategy",
			setup:   ApplicationSetup{PrereleaseTag: "beta"},
			wantErr: true,
		},
		{
			name:    "prerelease tag must be a slug",
			setup:   ApplicationSetup{ChannelStrategy: ChannelSetupStableAndPrerelease, PrereleaseTag: "Beta 1"},
			wantErr: true,
		},
		{
			name:    "prerelease tag cannot take the default channel slug",
			setup:   ApplicationSetup{ChannelStrategy: ChannelSetupStableAndPrerelease, PrereleaseTag: DefaultChannelSlug},
			wantErr: true,
		},
		{
			name:    "unknown strategy",
			setup:   ApplicationSetup{ChannelStrategy: "canary"},
			wantErr: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.setup.Normalize()
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}
