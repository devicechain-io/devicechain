// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"

	"github.com/devicechain-io/dc-ai-inference/config"
	"github.com/devicechain-io/dc-ai-inference/inference"
	"github.com/stretchr/testify/require"
)

// The assistant exists only on an instance that opted in, and never on the drafting connection.
func TestAssistantResolverFollowsTheInstanceSwitch(t *testing.T) {
	saved := Configuration
	t.Cleanup(func() { Configuration = saved })
	Configuration = config.NewAiInferenceConfiguration()
	drafts := inference.NewResolver(nil, nil, nil, inference.Bounds{}, nil)
	for value, want := range map[string]bool{"": false, "false": false, "true": true} {
		t.Setenv(config.EnvAssistantPreview, value)
		got, err := buildAssistantResolver(drafts)
		require.NoError(t, err)
		require.Equal(t, want, got != nil, "%q", value)
		require.NotSame(t, drafts, got)
	}
	t.Setenv(config.EnvAssistantPreview, "maybe")
	_, err := buildAssistantResolver(drafts)
	require.Error(t, err)
}

// The served resolver has the assistant's reads: without them every plan would fail after its
// question was sent.
func TestMainWiresTheAssistantsReads(t *testing.T) {
	require.True(t, callsIn(t, "afterMicroserviceInitialized")["consoleread.New"])
}

// Without the prune, who asked would be kept for ever.
func TestMainRunsTheAssistantRecordPrune(t *testing.T) {
	require.True(t, callsIn(t, "afterMicroserviceInitialized")["AssistantPrune.Initialize"])
	require.True(t, callsIn(t, "afterMicroserviceStarted")["AssistantPrune.Start"])
	require.True(t, callsIn(t, "beforeMicroserviceStopped")["AssistantPrune.Stop"])
}
