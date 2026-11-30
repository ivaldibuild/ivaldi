package federation

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestControllerSaysWhereTheIssuerIs(t *testing.T) {
	got, err := NewController("https://ivaldi.example.com/federation").GetFederation(context.Background(), nil)
	require.NoError(t, err)
	require.NotNil(t, got.Body.Data.Issuer)
	assert.Equal(t, "https://ivaldi.example.com/federation", *got.Body.Data.Issuer)

	none, err := NewController("").GetFederation(context.Background(), nil)
	require.NoError(t, err)
	assert.Nil(t, none.Body.Data.Issuer, "an installation without federation keys has no issuer")
}
