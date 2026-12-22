// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/stretchr/testify/require"
)

// A reviewed lamp drifts. A second write of the very same value still moves
// its generation. Reissuing its token must never admit the replacement.
func TestExecutionPreviewRejectsReusedTokenAndChangedHead(t *testing.T) {
	typ := "LONG"
	value := "40"
	digest, err := intent.ValueDigest(typ, "12")
	require.NoError(t, err)
	row := intent.Row{DeviceID: 17, Token: "lamp", DeclaredValueType: &typ, Present: true,
		ValueType: typ, ValueDigest: digest}
	preview := func(current intent.Row, generation, revision int64, expected string) (string, string, int) {
		t.Helper()
		r := executionRequest(&value)
		head := intentseam.ExecutionRow{Row: current, Generation: generation, Revision: revision,
			OriginGeneration: sql.NullInt64{Int64: generation, Valid: true},
			OriginClass:      sql.NullString{String: "MANUAL", Valid: true},
			OriginWriter:     sql.NullString{String: "principal:owner", Valid: true}, UpdatedAt: time.Unix(100, 0)}
		require.NoError(t, r.validate())
		plan, err := executionPreview("acme", r, []intentseam.ExecutionRow{head},
			attributeControlVersion{at: time.Unix(200, 0)}, map[uint]*ControlDeviceCoverage{uint(current.DeviceID): {}}, expected)
		require.NoError(t, err)
		return plan.Digest, plan.Code, len(plan.Wave)
	}
	first, code, lines := preview(row, 7, 3, "")
	require.NotEmpty(t, first)
	require.Empty(t, code)
	require.Equal(t, 1, lines)
	again, code, lines := preview(row, 7, 3, first)
	require.Equal(t, first, again)
	require.Empty(t, code)
	require.Equal(t, 1, lines)

	for _, change := range []struct{ generation, revision int64 }{{8, 3}, {7, 4}} {
		fresh, _, _ := preview(row, change.generation, change.revision, "")
		if first == fresh {
			t.Errorf("same-value write at generation %d revision %d left the execution digest unchanged", change.generation, change.revision)
		}
		if _, code, lines := preview(row, change.generation, change.revision, first); code != "STALE_PREVIEW" || lines != 0 {
			t.Errorf("stale preview returned %q and %d lines, want STALE_PREVIEW and no lines", code, lines)
		}
	}
	row.DeviceID = 99
	if _, code, lines := preview(row, 7, 3, ""); code != "UNREVIEWED_MEMBER" || lines != 0 {
		t.Errorf("reused token admitted replacement device 99: got %q and %d lines, want UNREVIEWED_MEMBER and no lines", code, lines)
	}
}

// The reviewed list is an identity ledger. A cohort may shrink, but a changed
// token behind a reviewed id, or a new member between reviewed ids, is refused.
func TestExecutionPreviewRefusesAnyChangeToReviewedIdentities(t *testing.T) {
	typ, value := "LONG", "40"
	digest, err := intent.ValueDigest(typ, "12")
	require.NoError(t, err)
	member := func(id int64, token string) intentseam.ExecutionRow {
		return intentseam.ExecutionRow{Row: intent.Row{DeviceID: id, Token: token, DeclaredValueType: &typ, Present: true,
			ValueType: typ, ValueDigest: digest}, Generation: 7, Revision: 3,
			OriginGeneration: sql.NullInt64{Int64: 7, Valid: true},
			OriginClass:      sql.NullString{String: "MANUAL", Valid: true},
			OriginWriter:     sql.NullString{String: "principal:owner", Valid: true}, UpdatedAt: time.Unix(100, 0)}
	}
	r := executionRequest(&value)
	r.Reviewed = []ExecutionIdentity{{17, "lamp"}, {20, "pump"}}
	for name, tc := range map[string]struct {
		rows []intentseam.ExecutionRow
		want string
	}{
		"unchanged":               {[]intentseam.ExecutionRow{member(17, "lamp"), member(20, "pump")}, ""},
		"selector shrank":         {[]intentseam.ExecutionRow{member(20, "pump")}, ""},
		"token changed":           {[]intentseam.ExecutionRow{member(17, "lamp-2"), member(20, "pump")}, "UNREVIEWED_MEMBER"},
		"member between reviewed": {[]intentseam.ExecutionRow{member(17, "lamp"), member(18, "new"), member(20, "pump")}, "UNREVIEWED_MEMBER"},
		"member before reviewed":  {[]intentseam.ExecutionRow{member(3, "new"), member(17, "lamp")}, "UNREVIEWED_MEMBER"},
		"member after reviewed":   {[]intentseam.ExecutionRow{member(17, "lamp"), member(20, "pump"), member(21, "new")}, "UNREVIEWED_MEMBER"},
	} {
		coverage := map[uint]*ControlDeviceCoverage{}
		for _, row := range tc.rows {
			coverage[uint(row.DeviceID)] = &ControlDeviceCoverage{}
		}
		plan, err := executionPreview("acme", r, tc.rows, attributeControlVersion{at: time.Unix(200, 0)}, coverage, "")
		require.NoError(t, err, name)
		if plan.Code != tc.want || (tc.want != "" && len(plan.Wave) != 0) {
			t.Errorf("%s: got %q with %d lines, want %q", name, plan.Code, len(plan.Wave), tc.want)
		}
	}
}

func executionRequest(value *string) IntentExecutionRequest {
	return IntentExecutionRequest{IntentID: 1, Version: 2, Epoch: 3, CompilerBuild: intent.CompilerBuild,
		Reviewed: []ExecutionIdentity{{17, "lamp"}},
		Spec: intent.Spec{Target: intent.Target{GroupToken: "quay", GroupVersion: 1},
			Point: intent.Point{ConfigKey: "dim"}, Value: intent.Value{ValueType: "LONG", Value: value},
			Class: intent.ClassOptimization, Ceiling: intent.Ceiling{MaxDevices: 100},
			Reconcile: intent.Reconcile{MinIntervalSeconds: 60, MaxLinesPerReconcile: 80, MaxActuationsPerDevicePerDay: 4}}}
}

func TestExecutionWaveBindsEveryMember(t *testing.T) {
	value, typ := "40", "LONG"
	r := executionRequest(&value)
	r.Reviewed = nil
	var rows []intentseam.ExecutionRow
	coverage := map[uint]*ControlDeviceCoverage{}
	for id := 1; id <= 60; id++ {
		token := fmt.Sprintf("lamp-%d", id)
		r.Reviewed = append(r.Reviewed, ExecutionIdentity{int64(id), token})
		rows = append(rows, intentseam.ExecutionRow{Row: intent.Row{DeviceID: int64(id), Token: token, DeclaredValueType: &typ}})
		coverage[uint(id)] = &ControlDeviceCoverage{}
	}
	at := time.Unix(200, 0)
	rows[0].DeclaredValueType = nil
	rows[1].DeclaredValueType = sptr("STRING")
	hold := ControlClaim{Class: "MANUAL", Purpose: "HOLD", Points: []byte(`[{"kind":"ALL"}]`), LeaseUntil: at.Add(time.Hour)}
	coverage[3].Claims = []ControlClaim{hold}
	coverage[4].Unresolved = []ControlClaim{hold}
	view := attributeControlVersion{at: at}
	run := func(expected string) *IntentExecutionPreview {
		t.Helper()
		require.NoError(t, r.validate())
		p, err := executionPreview("acme", r, rows, view, coverage, expected)
		require.NoError(t, err)
		return p
	}
	first := run("")
	require.False(t, first.ClaimsEnforced)
	require.Equal(t, "UNAVAILABLE", first.Interlock)
	require.Equal(t, int32(1), first.DigestVersion)
	require.Len(t, first.Members, 60)
	require.Len(t, first.Wave, 50)
	require.Equal(t, "lamp-5", first.Wave[0].Token)
	require.Equal(t, "lamp-54", first.Wave[49].Token)
	for i, want := range []string{"KEY_UNDECLARED", "DECLARED_TYPE_MISMATCH", "CONTROL_HOLD", "CLAIM_UNKNOWN", "ELIGIBLE"} {
		require.Equal(t, want, first.Members[i].Code)
	}
	require.Equal(t, "WAVE_LIMIT", first.Members[59].Code)
	view.at = at.Add(time.Second)
	require.Equal(t, first.Digest, run(first.Digest).Digest)
	rows[59].Revision++
	require.Equal(t, "STALE_PREVIEW", run(first.Digest).Code)
	rows[59].Revision--
	view.generation++
	require.Equal(t, "STALE_PREVIEW", run(first.Digest).Code)
	view.generation--
	r.Epoch++
	require.Equal(t, "STALE_PREVIEW", run(first.Digest).Code)
	r.Spec.Reconcile.MaxLinesPerReconcile = 2
	require.Len(t, run("").Wave, 2)
	r.Reviewed = r.Reviewed[:59]
	require.Equal(t, "UNREVIEWED_MEMBER", run("").Code)
	r.Spec.Ceiling.MaxDevices = 59
	require.Equal(t, "TARGET_TOO_LARGE", run("").Code)
	rows = rows[:1]
	require.Equal(t, int32(1), run("").MaxDevicesPerWave)
}

func TestExecutionPreviewManualDwellAndLegacyHead(t *testing.T) {
	typ := "LONG"
	now := time.Unix(6000, 0)
	r := executionRequest(sptr("40"))
	r.Spec.Reconcile.ManualDwellSeconds = 3600
	head := intentseam.ExecutionRow{Row: intent.Row{DeviceID: 17, Token: "lamp", DeclaredValueType: &typ},
		Generation: 3, UpdatedAt: now, OriginClass: sql.NullString{String: "MANUAL", Valid: true},
		OriginGeneration: sql.NullInt64{Int64: 3, Valid: true}, OriginWriter: sql.NullString{String: "principal:a", Valid: true}}
	run := func(at time.Time) *IntentExecutionPreview {
		p, err := executionPreview("acme", r, []intentseam.ExecutionRow{head}, attributeControlVersion{at: at}, map[uint]*ControlDeviceCoverage{17: {}}, "")
		require.NoError(t, err)
		return p
	}
	require.Equal(t, "MANUAL_DWELL", run(now).Members[0].Code)
	later := now.Add(time.Hour)
	first := run(later)
	require.Len(t, first.Wave, 1)
	head.OriginWriter.String = "principal:b"
	require.NotEqual(t, first.Digest, run(later).Digest)
	head.Generation++
	require.Equal(t, "HEAD_UNVERIFIED", run(later).Members[0].Code)
}

func TestExecutionTermsFailClosed(t *testing.T) {
	for name, edit := range map[string]func(*IntentExecutionRequest){
		"schedule":                func(r *IntentExecutionRequest) { r.Spec.Class = intent.ClassSchedule },
		"unset":                   func(r *IntentExecutionRequest) { r.Spec.Value = intent.Value{Unset: true} },
		"noncanonical":            func(r *IntentExecutionRequest) { r.Spec.Value.Value = sptr("040") },
		"compiler":                func(r *IntentExecutionRequest) { r.CompilerBuild = "old" },
		"empty":                   func(r *IntentExecutionRequest) { r.Reviewed = nil },
		"duplicate":               func(r *IntentExecutionRequest) { r.Reviewed = append(r.Reviewed, ExecutionIdentity{18, "lamp"}) },
		"compatible ceiling only": func(r *IntentExecutionRequest) { r.Spec.Ceiling.MaxDevices = intent.MaxCompatibleDevicesPerIntent },
	} {
		r := executionRequest(sptr("40"))
		edit(&r)
		require.Error(t, r.validate(), name)
	}
}
