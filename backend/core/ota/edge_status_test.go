// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package ota

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const edgeStatus = `{"v":1,"kind":"edge.status","agent":{"version":"2.1.0","os":"linux","arch":"arm64",` +
	`"startedAt":"2026-12-25T10:00:00Z","everySeconds":60,"backlogEvents":12,"backlogBytes":4096,` +
	`"droppedEvents":0,"commandsEnabled":true,"waitingCommands":2,"storeId":"5f0c2a52-9a53-4a0e-8d0c-3a4f4b1f2c11","connected":true}}`

func TestEdgeStatusDecodes(t *testing.T) {
	r, err := DecodeDeviceReport([]byte(edgeStatus))
	require.NoError(t, err)
	require.Equal(t, "2.1.0", r.EdgeStatus.Agent.Version)
	require.EqualValues(t, 2, r.EdgeStatus.Agent.WaitingCommands)

	for name, edit := range map[string][2]string{
		"no agent":         {`"agent":{`, `"config":{`},
		"unknown field":    {`"os":`, `"operatingSystem":`},
		"no version":       {`"2.1.0"`, `""`},
		"odd platform":     {`"arm64"`, `"arm 64"`},
		"no start":         {`"startedAt":"2026-12-25T10:00:00Z",`, ``},
		"reports too fast": {`"everySeconds":60`, `"everySeconds":1`},
		"no store":         {`"storeId":"5f0c2a52-9a53-4a0e-8d0c-3a4f4b1f2c11",`, ``},
		"off with a store": {`"commandsEnabled":true,"waitingCommands":2,"storeId":"5f0c2a52-9a53-4a0e-8d0c-3a4f4b1f2c11"`,
			`"commandsEnabled":false,"waitingCommands":2,"storeId":"x"`},
		"negative":    {`"backlogEvents":12`, `"backlogEvents":-1`},
		"update keys": {`"v":1,`, `"v":1,"component":"agent",`},
	} {
		t.Run(name, func(t *testing.T) {
			body := strings.Replace(edgeStatus, edit[0], edit[1], 1)
			require.NotEqual(t, edgeStatus, body)
			_, err := DecodeDeviceReport([]byte(body))
			require.Error(t, err)
		})
	}
}

func TestExplicitEdgeSemantics(t *testing.T) {
	const rules = `"edgeRules":{"gatewayId":7,"installation":"00000000-0000-0000-0000-000000000001",` +
		`"epoch":"00000000-0000-0000-0000-000000000002","semantics":1}`
	wire := strings.Replace(edgeStatus, `"connected":true`, rules, 1)
	rep, err := DecodeDeviceReport([]byte(wire))
	require.NoError(t, err)
	require.Equal(t, 1, rep.EdgeStatus.Agent.EdgeRules.Semantics)
	for _, edit := range []string{`"semantics":-1`, `"semantics":1,"semantics":2`, `"Semantics":1`, `"outcome":{"status":"APPLIED"}`} {
		_, err := DecodeDeviceReport([]byte(strings.Replace(wire, `"semantics":1`, edit, 1)))
		require.Error(t, err, edit)
	}
}
