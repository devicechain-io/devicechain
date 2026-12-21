// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const shareStateDefinition = `{
  "schemaVersion": 3,
  "title": "Plant",
  "canvas": {"grid": {"columns": 4}, "depth": "glass", "fullPage": true},
  "slots": {"picked": {"type": "device"}},
  "widgets": [{
    "id": "overview", "type": "latest-card", "pushState": "detail",
    "layout": {"base": {"mode": "grid", "col": 0, "row": 0, "cols": 4, "rows": 1}},
    "datasource": {"kind": "device", "deviceToken": "pump-1", "measurements": ["temperature"]}
  }],
  "states": [{
    "id": "detail", "name": "Pump detail", "deviceSlot": "picked",
    "widgets": [{
      "id": "detail-card", "type": "latest-card",
      "layout": {"base": {"mode": "grid", "col": 0, "row": 0, "cols": 4, "rows": 1}},
      "datasource": {"kind": "slot", "slot": "picked", "measurements": ["temperature"]}
    }]
  }, {
    "id": "private", "name": "Private layout",
    "widgets": [{"id": "private-map", "type": "map"}]
  }]
}`

func TestShareStatesReuseThePinnedSeries(t *testing.T) {
	body, manifest, err := compileSharePayload([]byte(shareStateDefinition))
	require.NoError(t, err)
	require.Len(t, manifest, 1)
	require.Equal(t, "pump-1", manifest[0].DeviceToken)
	var payload sharePayload
	require.NoError(t, json.Unmarshal(body, &payload))
	require.True(t, payload.FullPage)
	require.Equal(t, "glass", payload.Depth)
	require.Len(t, payload.States, 1)
	require.Equal(t, payload.States[0].ID, payload.Widgets[0].PushState)
	require.Equal(t, payload.Widgets[0].Series, payload.States[0].Widgets[0].Series)
	require.NotContains(t, string(body), "pump-1")
	require.NotContains(t, string(body), "Private layout")
}

func TestShareStatesRefuseWidenedAccess(t *testing.T) {
	for _, tc := range []struct{ name, original, replacement, reason string }{
		{"new-device", `"kind": "slot", "slot": "picked"`, `"kind": "device", "deviceToken": "pump-2"`, "outside the overview"},
		{"new-measurement", `"slot": "picked", "measurements": ["temperature"]`, `"slot": "picked", "measurements": ["pressure"]`, "outside the overview"},
		{"unsupported-reachable-state", `"pushState": "detail"`, `"pushState": "private"`, "a public link cannot show"},
		{"unknown-state", `"pushState": "detail"`, `"pushState": "missing"`, "invalid detail view"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := strings.Replace(shareStateDefinition, tc.original, tc.replacement, 1)
			body, manifest, err := compileSharePayload([]byte(raw))
			require.ErrorContains(t, err, tc.reason)
			require.Nil(t, body)
			require.Nil(t, manifest)
		})
	}
}

func TestDashboardVersionPreservesStateDefinition(t *testing.T) {
	env := newShareEnv(t)
	env.publish(t, "tenant-a", "state-board", shareStateDefinition, "acme")
	_, version, err := env.api.PublishedDashboard(env.admin("tenant-a"), "state-board")
	require.NoError(t, err)
	require.JSONEq(t, shareStateDefinition, string(version.Definition))
}
