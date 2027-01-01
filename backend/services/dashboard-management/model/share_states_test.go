// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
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

// Rolling upgrade: a v1.18 pod compiles only the overview, so the link it issues carries no
// states, no pushState and no fullPage; the payload is stored at issuance and served as it is.
// What follows judges both directions of the overlap.

// v118Payload is the public payload as a v1.18 reader or viewer knows it.
type v118Payload struct {
	SchemaVersion int                        `json:"schemaVersion"`
	Title         string                     `json:"title"`
	Columns       int                        `json:"columns"`
	Breakpoints   map[string]shareBreakpoint `json:"breakpoints"`
	Widgets       []struct {
		ID     string   `json:"id"`
		Type   string   `json:"type"`
		Series []string `json:"series"`
	} `json:"widgets"`
}

func TestShareLinkNewIssuerOldReader(t *testing.T) {
	env := newShareEnv(t)
	_, cred := env.issueStates(t)
	board := env.board(t, cred)

	var current sharePayload
	require.NoError(t, json.Unmarshal(board.Payload, &current))
	require.Len(t, current.States, 1)
	// The old reader serves the stored payload untouched; the old viewer reads only what it knows
	// from it, and the overview is exactly the same.
	var old v118Payload
	require.NoError(t, json.Unmarshal(board.Payload, &old))
	require.Equal(t, "Plant", old.Title)
	require.Len(t, old.Widgets, 1)
	require.Equal(t, current.Widgets[0].Series, old.Widgets[0].Series)
	require.Len(t, board.Series, 1)
	require.True(t, board.Series[0].Available)
}

func TestShareLinkOldIssuerNewReader(t *testing.T) {
	env := newShareEnv(t)
	link, cred := env.issueStates(t)

	// What a v1.18 pod stores for the same board: the overview alone.
	var current map[string]any
	require.NoError(t, json.Unmarshal(link.Payload, &current))
	delete(current, "states")
	delete(current, "fullPage")
	for _, w := range current["widgets"].([]any) {
		delete(w.(map[string]any), "pushState")
	}
	oldPayload, err := json.Marshal(current)
	require.NoError(t, err)
	ctx := core.WithSystemContext(context.Background())
	require.NoError(t, env.db.WithContext(ctx).Model(&DashboardShareLink{}).Where("id = ?", link.ID).
		Update("payload", oldPayload).Error)

	board := env.board(t, cred)
	var served sharePayload
	require.NoError(t, json.Unmarshal(board.Payload, &served))
	require.Empty(t, served.States, "a link issued by an old pod stays overview-only")
	require.False(t, served.FullPage)
	require.Empty(t, served.Widgets[0].PushState)
	require.Len(t, served.Widgets[0].Series, 1)
	require.True(t, board.Series[0].Available)
}

func TestShareStatesRefuseViewsNestedPastTheViewerLimit(t *testing.T) {
	build := func(depth int) string {
		box := `"layout": {"base": {"mode": "grid", "col": 0, "row": 0, "cols": 4, "rows": 1}}`
		states := make([]string, 0, depth)
		for i := 1; i <= depth; i++ {
			push := ""
			if i < depth {
				push = fmt.Sprintf(`, "pushState": "s%d"`, i+1)
			}
			states = append(states, fmt.Sprintf(`{"id": "s%d", "name": "View %d", "deviceSlot": "picked", "widgets": [{"id": "w%d", "type": "latest-card"%s, %s, "datasource": {"kind": "slot", "slot": "picked", "measurements": ["temperature"]}}]}`, i, i, i, push, box))
		}
		return `{"schemaVersion": 3, "title": "Deep", "canvas": {"grid": {"columns": 4}}, "slots": {"picked": {"type": "device"}},
		  "widgets": [{"id": "overview", "type": "latest-card", "pushState": "s1", ` + box + `, "datasource": {"kind": "device", "deviceToken": "pump-1", "measurements": ["temperature"]}}],
		  "states": [` + strings.Join(states, ",") + `]}`
	}
	_, _, err := compileSharePayload([]byte(build(maxShareStateDepth)))
	require.NoError(t, err)
	body, manifest, err := compileSharePayload([]byte(build(maxShareStateDepth + 1)))
	require.ErrorContains(t, err, "nested more than")
	require.Nil(t, body)
	require.Nil(t, manifest)
}

func (e *shareEnv) issueStates(t *testing.T) (*DashboardShareLink, string) {
	t.Helper()
	e.publish(t, "tenant-a", "state-board", shareStateDefinition, "acme")
	link, cred, err := e.api.CreateDashboardShareLink(e.admin("tenant-a"), "state-board", "acme", 1, nil)
	require.NoError(t, err)
	return link, cred
}

// A building is read for the viewer, and a public link has no viewer. A board that holds one, at the root
// or in a detail view that can be opened, gives no link at all: not one with the building in it, and not
// one with the building quietly left out. A detail view nothing opens is not part of the link.
func TestShareLinkRefusesABoardWithABuilding(t *testing.T) {
	const reason = `widget "house" is a building, which shows the rooms a signed-in viewer may see and so cannot be shown on a public link`
	const house = `{"id": "house", "type": "building", "layout": {"base": {"mode": "grid", "col": 0, "row": 1, "cols": 4, "rows": 2}}, "options": {"title": "Building", "buildingToken": "juniper-house"}}`
	env := newShareEnv(t)
	for name, tc := range map[string]struct {
		before string
		allow  bool
	}{
		"at-the-root": {before: `{
    "id": "overview"`},
		"in-a-detail-view": {before: `{
      "id": "detail-card"`},
		"in-a-view-nobody-opens": {before: `{"id": "private-map"`, allow: true},
	} {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, 1, strings.Count(shareStateDefinition, tc.before))
			env.publish(t, "tenant-a", name, strings.Replace(shareStateDefinition, tc.before, house+", "+tc.before, 1), "acme")
			link, credential, err := env.api.CreateDashboardShareLink(env.admin("tenant-a"), name, "acme", 1, nil)
			if tc.allow {
				require.NoError(t, err)
				require.NotContains(t, string(link.Payload), "house")
				return
			}
			require.EqualError(t, err, "this version cannot be published as a public link: "+reason)
			require.Nil(t, link)
			require.Empty(t, credential)
			var stored int64
			ctx := core.WithTenant(context.Background(), "tenant-a")
			require.NoError(t, env.db.WithContext(ctx).Model(&DashboardShareLink{}).Where("dashboard_token = ?", name).Count(&stored).Error)
			require.Zero(t, stored)
		})
	}
}
