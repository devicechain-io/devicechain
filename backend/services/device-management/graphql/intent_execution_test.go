// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"fmt"
	"testing"

	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/stretchr/testify/require"
)

const executionDocument = `query Execution($input: IntentExecutionInput!, $expected: String, $offset: Int) {
  previewIntentExecution(input:$input, expectedDigest:$expected, offset:$offset) {
    rejected code snapshot {
      digestVersion digest memberCount nextOffset maxDevicesPerWave maxWavesPerHour maxOpenWaves
      maxPostsPerSecond failureThreshold ambiguityThreshold claimGeneration claimsEnforced interlock
      members { deviceId token generation revision claim code }
      wave { deviceId token generation revision claim code }
    }
  }
}`

func executionVariables(reviewed []any) map[string]any {
	return map[string]any{"input": map[string]any{
		"intentId": "12", "version": 1, "epoch": "2", "compilerBuild": intent.CompilerBuild,
		"class": "OPTIMIZATION", "target": map[string]any{"groupToken": "quay", "version": 1},
		"key": "dim", "valueType": "LONG", "value": "41", "maxDevices": 10000,
		"minIntervalSeconds": 60, "maxLinesPerReconcile": 2, "maxActuationsPerDevicePerDay": 4,
		"manualDwellSeconds": 0, "reviewed": reviewed,
	}}
}

func TestExecutionDocumentWithinWorkCeilings(t *testing.T) {
	schema := fleetSchema()
	reviewed := make([]any, intent.MaxDevicesPerIntent)
	for i := range reviewed {
		reviewed[i] = map[string]any{"deviceId": fmt.Sprint(i + 1), "token": fmt.Sprintf("lamp-%d", i+1)}
	}
	vars := executionVariables(reviewed)
	require.Empty(t, schema.ValidateWithVariables(executionDocument, vars))
	require.NoError(t, schema.CheckWork(executionDocument, vars))
	for _, bad := range []string{"", "-1", "0", "017", "+17", "9223372036854775808"} {
		_, err := executionID(bad)
		require.Error(t, err)
	}
}
