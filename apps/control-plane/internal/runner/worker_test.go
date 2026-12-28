package runner

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

func TestSummarize(t *testing.T) {
	pool, err := NewWorkerPool(CreateWorkerPoolInput{OrganizationID: "org_01ARZ3NDEKTSV4RRFFQ69G5FAV", DisplayName: "Pool", SandboxProvider: "boxd"})
	require.NoError(t, err)
	worker := func(outbound Outbound, slots int32, credentials ...string) Worker {
		return Worker{Online: true, RunsSessions: true, Outbound: outbound, FreeSlots: &slots, ModelCredentials: &credentials}
	}

	offline := worker(OutboundOpen, 5, "openai")
	offline.Online = false
	noProvider := worker(OutboundOpen, 5, "openai")
	noProvider.RunsSessions = false
	idle := Summarize(pool, []Worker{offline, noProvider})
	require.Zero(t, idle.OnlineWorkers)
	require.Nil(t, idle.FreeSlots)
	require.Nil(t, idle.ModelCredentials)
	require.Equal(t, OutboundUnknown, idle.Outbound)

	blocked := Summarize(pool, []Worker{offline, worker(OutboundBlocked, 1, "openai", "anthropic"), worker(OutboundBlocked, 2, "anthropic")})
	require.Equal(t, 2, blocked.OnlineWorkers)
	require.Equal(t, int32(3), *blocked.FreeSlots)
	require.Equal(t, OutboundBlocked, blocked.Outbound)
	require.Equal(t, []string{"anthropic"}, *blocked.ModelCredentials)

	keyless := worker(OutboundBlocked, 0)
	keyless.PoolKeys = &workerapi.PoolKeysReport{Keys: []workerapi.PoolKeyStatus{{Purpose: workerapi.PoolKeySandboxProvider}}}
	require.True(t, Summarize(pool, []Worker{keyless}).NoSandboxKey)
	require.False(t, Summarize(pool, []Worker{keyless, worker(OutboundBlocked, 0)}).NoSandboxKey)

	silent := worker(OutboundUnknown, 1)
	silent.FreeSlots, silent.ModelCredentials = nil, nil
	partly := Summarize(pool, []Worker{worker(OutboundBlocked, 1, "openai"), silent})
	require.Equal(t, OutboundUnknown, partly.Outbound)
	require.Nil(t, partly.FreeSlots)
	require.Nil(t, partly.ModelCredentials)

	require.Equal(t, OutboundOpen, Summarize(pool, []Worker{silent, worker(OutboundOpen, 1)}).Outbound)
}

func TestMergeModels(t *testing.T) {
	merged := MergeModels([][]CredentialModels{
		{{Credential: "openrouter", Models: []string{"b", "a"}}},
		{{Credential: "openai", Models: []string{"a"}}, {Credential: "openrouter", Models: []string{"a", "c"}}},
	})
	require.Equal(t, []CredentialModels{
		{Credential: "openai", Models: []string{"a"}},
		{Credential: "openrouter", Models: []string{"b", "a", "c"}},
	}, merged)
}
