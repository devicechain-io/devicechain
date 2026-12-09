// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

// Replay is locked off: the coverage listener is neither built nor started, whatever is mounted,
// and a half-provisioned listener is not an error until replay can be activated.
func TestReplayCoverageListenerIsIgnoredWithoutReplayActivation(t *testing.T) {
	previous := Microservice
	t.Cleanup(func() { Microservice = previous })
	Microservice = &core.Microservice{InstanceId: "test"}
	for _, env := range [][2]string{{"127.0.0.1:0", t.TempDir()}, {"127.0.0.1:0", ""}, {"", t.TempDir()}} {
		t.Setenv(envReplayCoverageListen, env[0])
		t.Setenv(envReplayCoverageAuthorityDir, env[1])
		require.NoError(t, configureReplayCoverage(nil, true))
		require.NoError(t, startReplayCoverage())
		require.Nil(t, replayCoverageServer)
	}
}

// An instance with failed-event replay turned off builds no coverage listener, even once replay
// can be activated and whatever is mounted: coverage is replay's. A half-provisioned listener,
// which is an error on an instance that replays, is ignored on one that does not.
func TestReplayCoverageListenerIsIgnoredWhileReplayIsTurnedOff(t *testing.T) {
	previous, previousLock := Microservice, requireReplayActivation
	t.Cleanup(func() { Microservice, requireReplayActivation = previous, previousLock })
	Microservice = &core.Microservice{InstanceId: "test"}
	requireReplayActivation = func() error { return nil }
	t.Setenv(envReplayCoverageListen, "127.0.0.1:0")
	t.Setenv(envReplayCoverageAuthorityDir, "")

	require.NoError(t, configureReplayCoverage(nil, false))
	require.NoError(t, startReplayCoverage())
	require.Nil(t, replayCoverageServer)

	// Control: the same settings on an instance that replays reach the settings check.
	require.Error(t, configureReplayCoverage(nil, true))
	require.Nil(t, replayCoverageServer)
}
