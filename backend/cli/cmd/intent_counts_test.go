// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIntentCountsHelp(t *testing.T) {
	cmd := newIntentCommand()
	var output bytes.Buffer
	cmd.SetOut(&output)
	cmd.SetArgs([]string{"counts", "--help"})
	require.NoError(t, cmd.Execute())
	require.Contains(t, output.String(), "counts TOKEN")
	require.Contains(t, output.String(), "--profile")
	require.Contains(t, output.String(), "device:read")
}

func TestIntentCountsPrintsScopeAndLastGood(t *testing.T) {
	const response = `{"data":{"intentConfigurationCounts":{
		"intentToken":"lamps","intentVersion":1,"groupToken":"quay","groupVersion":2,
		"profileToken":"outdoors","availability":"UNKNOWN","reason":"EXPIRED","snapshot":null,
		"lastGoodSnapshot":{"observedAt":"2026-12-05T00:00:00Z","memberCount":1,"quiet":1,
		"desiredRecord":{"inSync":1,"drifted":0,"keyUndeclared":0,"declaredTypeMismatch":0},
		"reported":{"neverReported":0,"confirmed":1,"rejected":0,"pending":0,"unverified":0}}
	}}}`
	reply := func(query string, vars map[string]any) string {
		require.Contains(t, query, "intentConfigurationCounts")
		require.Equal(t, map[string]any{"token": "lamps", "profileToken": "outdoors"}, vars)
		return response
	}
	table, err := runIntentShadow(t, false, reply, "counts", "lamps", "--profile", "outdoors")
	require.NoError(t, err)
	for _, text := range []string{"Group quay, version 2", "Profile outdoors", "UNKNOWN", "EXPIRED",
		"Last-good snapshot", "Observed at 2026-12-05T00:00:00Z", "Desired record", "Reported configuration"} {
		require.Contains(t, table, text)
	}
	raw, err := runIntentShadow(t, false, reply, "counts", "lamps", "--profile", "outdoors", "-o", "json")
	require.NoError(t, err)
	require.Contains(t, raw, `"snapshot":null`)
	require.Contains(t, raw, `"lastGoodSnapshot":{`)
}

func TestIntentCountsNamesOldAutomationPod(t *testing.T) {
	_, err := runIntentShadow(t, false, func(string, map[string]any) string {
		return `{"errors":[{"message":"Cannot query field \"intentConfigurationCounts\" on type \"Query\"."}]}`
	}, "counts", "lamps")
	require.ErrorContains(t, err, "intent configuration counts are unavailable")
}
