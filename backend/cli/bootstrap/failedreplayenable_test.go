// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFailedReplayIsSwitchedOnOnlyOnceNoOlderPodRuns(t *testing.T) {
	running := func(v string, err error) func(context.Context) (string, error) {
		return func(context.Context) (string, error) { return v, err }
	}
	ctx := context.Background()
	asked := false
	require.NoError(t, checkFailedReplayEnable(ctx, false, func(context.Context) (string, error) {
		asked = true
		return "v1.11.4", nil
	}))
	require.False(t, asked, "with the switch off nothing is asked")

	err := checkFailedReplayEnable(ctx, true, running("v1.11.4", nil))
	require.ErrorContains(t, err, "pods of v1.11.4 still run")
	require.ErrorContains(t, err, "then switch it on with another `dcctl upgrade`")
	require.ErrorContains(t, checkFailedReplayEnable(ctx, true, running("", errors.New("no pods"))), "could not be read")

	for _, v := range []string{"v1.12.0", "v1.12.0-rc.1", "v1.12.3", "v1.13.0", "v2.0.0", "dev"} {
		require.NoError(t, checkFailedReplayEnable(ctx, true, running(v, nil)), v)
	}
}

func TestFailedReplaySwitchIsReadLikeTheServicesReadIt(t *testing.T) {
	doc := func(key string, v interface{}) map[string]interface{} {
		return map[string]interface{}{"instance": map[string]interface{}{"config": map[string]interface{}{
			"Infrastructure": map[string]interface{}{"messaging": map[string]interface{}{key: v}},
		}}}
	}
	require.True(t, failedReplaySwitchOn(doc("failedEventReplay", true)))
	require.True(t, failedReplaySwitchOn(doc("FAILEDEVENTREPLAY", true)))
	require.False(t, failedReplaySwitchOn(doc("failedEventReplay", false)))
	require.False(t, failedReplaySwitchOn(doc("failedEventReplay", "true")))
	require.False(t, failedReplaySwitchOn(map[string]interface{}{}))
}
