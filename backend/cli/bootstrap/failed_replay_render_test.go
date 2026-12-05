// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const replayLockedMessage = "Failed-event replay is not available in this release; it is planned for a later release."

func TestDCCTLRefusesFailedReplayValues(t *testing.T) {
	for _, raw := range []string{
		`{"instance":{"config":{"infrastructure":{"messaging":{"failedEventReplay":true}}}}}`,
		`{"Instance":{"Config":{"InFrAsTrUcTuRe":{"MESSAGING":{"FailedEventReplay":true,"failedEventReplay":false}}}}}`,
		`{"failedEventReplayEnabled":true}`,
	} {
		var values map[string]interface{}
		require.NoError(t, json.Unmarshal([]byte(raw), &values))
		require.EqualError(t, ValidateValuesOverlay(values), replayLockedMessage)
	}
}

func TestDCCTLRefusesFailedReplayDocument(t *testing.T) {
	doc, err := composeInstanceConfig(t.Context(), chartForTest(t), authoringValues(composeStateForTest()))
	require.NoError(t, err)
	for _, patch := range []string{
		`{"infrastructure":{"messaging":{"failedEventReplay":true}}}`,
		`{"INFRASTRUCTURE":{"MESSAGING":{"FailedEventReplay":true,"failedEventReplay":false}}}`,
	} {
		var cfg, override map[string]interface{}
		require.NoError(t, json.Unmarshal(doc, &cfg))
		require.NoError(t, json.Unmarshal([]byte(patch), &override))
		mergeOverlay(cfg, override)
		raw, err := json.Marshal(cfg)
		require.NoError(t, err)
		_, err = loadInstanceConfigDocument(raw)
		require.EqualError(t, err, replayLockedMessage)
		_, err = instanceRuntimeDocument(raw)
		require.EqualError(t, err, replayLockedMessage)
		_, err = parseDeployedConfig(raw, "dctest", "dci-dctest-config")
		require.EqualError(t, err, replayLockedMessage)
		require.EqualError(t, validateInstanceRuntimeDocument(raw), replayLockedMessage)
	}
}

func TestDCCTLDoesNotWriteFailedReplayKey(t *testing.T) {
	st := composeStateForTest()
	values := authoringValues(st)
	overlay := map[string]interface{}{"instance": map[string]interface{}{
		"config": map[string]interface{}{"infrastructure": map[string]interface{}{
			"messaging": map[string]interface{}{"FaILEDeventReplay": false},
		}},
	}}
	require.NoError(t, ValidateValuesOverlay(overlay))
	mergeOverlay(values, overlay)
	doc, err := composeInstanceConfig(t.Context(), chartForTest(t), values)
	require.NoError(t, err)
	require.NotContains(t, strings.ToLower(string(doc)), `"failedeventreplay"`)
	// Also exercise the Secret writer with a document supplied by an older tool.
	var older map[string]interface{}
	require.NoError(t, json.Unmarshal(doc, &older))
	older["INFRASTRUCTURE"] = map[string]interface{}{
		"MESSAGING": map[string]interface{}{"FailedEventReplay": false},
	}
	raw, err := json.Marshal(older)
	require.NoError(t, err)
	secrets, err := prepareInstanceConfigSecrets(st, raw)
	require.NoError(t, err)
	for _, key := range []string{instanceConfigSecretKey, instanceRuntimeConfigKey} {
		written := secrets.Secrets[0].Data[key]
		require.NotEmpty(t, written)
		require.NotContains(t, strings.ToLower(written), `"failedeventreplay"`)
	}
}
