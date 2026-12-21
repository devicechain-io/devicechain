// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package model

import (
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestFleetPGSnapshotPlanMultiWaveLifecycle(t *testing.T) {
	api, ctx := newF6SPostgres(t)
	armed(t)
	configure := func(api *Api) {
		api.FleetCeiling = snapshotTier(t, "{}")
		api.PrincipalStanding = &fakeStanding{answer: map[string]bool{alice.Name: true}}
		activateSnapshotFixture(t, api)
	}
	configure(api)
	canary := seedConfiguredDevice(t, api, ctx, []ConfigurationKey{
		{Key: "mode", ValueType: "STRING"}, {Key: "interval", ValueType: "LONG"}, {Key: "logging", ValueType: "BOOLEAN"},
	})
	for _, token := range []string{"retry", "second", "last"} {
		_, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: token, DeviceTypeToken: "sensor"})
		require.NoError(t, err)
	}
	f6sGroup(t, api, ctx, "fleet", canary.Token, "retry", "second", "last")
	snapshot, err := api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{Token: "frozen", GroupToken: "fleet"}, "creator")
	require.NoError(t, err)
	req := &FleetOperationCreateRequest{Token: "patch", Name: "Wave patch", Kind: FleetKindConfigSet,
		Safety: FleetSafetyRequest{MaxPostsPerSecond: ptr32(10)}}
	keys := []FleetConfigSetIntent{
		{Key: "mode", ValueType: "STRING", Value: sptr("field")},
		{Key: "interval", ValueType: "LONG", Value: sptr("7")},
		{Key: "logging", ValueType: "BOOLEAN", Value: sptr("true")},
	}
	waves := []FleetSnapshotWave{
		{Name: "canaries", DeviceTokens: []string{canary.Token, "retry"}},
		{Name: "pilot", Percentage: 75},
		{Name: "fleet", Percentage: 100},
	}
	ready, err := api.CreateFleetSnapshotOperation(ctx, &snapshot.Snapshot.Token, req, keys, waves, "creator")
	require.NoError(t, err)
	require.Equal(t, FleetDispatchReady, ready.Dispatch)
	digest := ready.ContractDigest
	require.NotEmpty(t, digest)
	contract, err := api.FleetOperationContractBody(ctx, ready)
	require.NoError(t, err)
	var review fleetSnapshotReview
	require.NoError(t, json.Unmarshal([]byte(contract), &review))
	require.NotNil(t, review.Patch)
	require.Equal(t, keys, review.Patch.Keys)
	require.Equal(t, waves, review.Patch.Waves)
	require.Equal(t, []int32{2, 1, 1}, review.WaveSizes)

	db := api.RDB.DB(ctx)
	lines := func() map[string]FleetOperationLine {
		t.Helper()
		var rows []FleetOperationLine
		require.NoError(t, db.Where("operation_id = ?", ready.ID).Find(&rows).Error)
		byTarget := make(map[string]FleetOperationLine, len(rows))
		for _, row := range rows {
			byTarget[row.TargetKey] = row
		}
		return byTarget
	}
	checkSplit := func() {
		t.Helper()
		frozen := make(map[string]sql.NullInt32)
		for token, line := range lines() {
			frozen[token] = line.WaveNo
		}
		require.Equal(t, map[string]sql.NullInt32{
			canary.Token: {Valid: true}, "retry": {Valid: true},
			"second": {Int32: 1, Valid: true}, "last": {Int32: 2, Valid: true},
		}, frozen, "frozen device-to-wave split")
	}
	checkSplit()
	readOp := func() *FleetOperation {
		t.Helper()
		op, err := api.FleetOperationByToken(ctx, ready.Token)
		require.NoError(t, err)
		require.NotNil(t, op)
		return op
	}
	drive := func() *FleetDriveResult {
		t.Helper()
		result, err := api.DriveFleetOperation(ctx, ready.Token, DefaultFleetCaps)
		require.NoError(t, err)
		return result
	}
	confirm := func(token string) {
		t.Helper()
		posted := lines()[token]
		require.Equal(t, FleetPostingPosted, posted.Posting)
		require.True(t, posted.PostedRevision.Valid)
		config, err := api.DeviceConfigurationByToken(ctx, token)
		require.NoError(t, err)
		require.NotNil(t, config.Desired)
		require.Equal(t, posted.PostedRevision.Int64, config.Desired.Revision)
		require.JSONEq(t, `{"mode":"field","interval":7,"logging":true}`, string(config.Desired.Document), "posted configuration keys and values")
		require.NoError(t, api.ApplyDeviceConfigurationReport(ctx, token, config.Desired.Revision, config.Desired.Digest, ConfigurationApplied, nil))
		_, err = api.ReconcileFleetLines(ctx, true)
		require.NoError(t, err)
		settled := lines()[token]
		require.Equal(t, sql.NullString{String: "CONFIRMED", Valid: true}, settled.Settlement)
		require.Equal(t, sql.NullString{String: "REPORT_LOG", Valid: true}, settled.EvidenceBasis)
		require.Equal(t, posted.PostedRevision, settled.EvidenceRevision)
	}
	blocked := func(reason string) {
		t.Helper()
		require.Equal(t, sql.NullInt32{Valid: true}, readOp().ActiveWave, reason)
		require.Zero(t, drive().Posted, reason)
		current := lines()
		require.Equal(t, FleetPostingPlanned, current["second"].Posting, reason)
		require.Equal(t, FleetPostingPlanned, current["last"].Posting, reason)
		require.Equal(t, sql.NullInt32{Valid: true}, readOp().ActiveWave, reason)
	}

	cleanupFleetTestOperation(t, api, ctx, ready.Token)
	_, err = api.StartFleetOperation(ctx, ready.Token, digest, alice)
	require.NoError(t, err)
	retry := lines()["retry"]
	// Hold the device's real PostgreSQL attribute lock from another transaction.
	require.NoError(t, api.runDeviceAttributeTx(ctx, "fleet", func(tx *gorm.DB) error {
		require.True(t, retry.TargetId.Valid)
		require.NoError(t, lockDeviceAttributes(ctx, tx, uint(retry.TargetId.Int64)))
		pass := drive()
		require.Equal(t, 1, pass.Posted)
		require.Equal(t, 1, pass.Busy)
		return nil
	}))
	retry = lines()["retry"]
	require.Equal(t, FleetPostingPlanned, retry.Posting)
	require.EqualValues(t, 1, retry.Attempts)
	require.Equal(t, "DEVICE_BUSY", retry.LastErrorCode)
	require.True(t, retry.NextAttemptAt.Valid)
	setRetryDue := func(delta time.Duration) {
		t.Helper()
		now, err := fleetDBNow(db)
		require.NoError(t, err)
		// Move only the scheduled retry time so both phases are deterministic.
		result := db.Model(&retry).UpdateColumn("next_attempt_at", now.Add(delta))
		require.NoError(t, result.Error)
		require.EqualValues(t, 1, result.RowsAffected)
	}
	setRetryDue(time.Hour)
	confirm(canary.Token) // isolate the retry barrier by clearing the only outstanding evidence
	blocked("wave 1 is waiting on a retry")
	paused, err := api.PauseFleetOperation(ctx, ready.Token, alice.Name)
	require.NoError(t, err)
	require.Equal(t, FleetDispatchPaused, paused.Dispatch)

	api = NewApi(api.RDB) // model restart, with the same database and fresh activation and standing
	configure(api)
	db = api.RDB.DB(ctx)
	preview, err := api.PreviewFleetOperationResume(ctx, ready.Token, nil)
	require.NoError(t, err)
	require.True(t, preview.WithinContract)
	require.Equal(t, digest, preview.ContractDigest, "resume preview digest")
	require.Equal(t, contract, preview.Contract, "resume preview contract")
	_, err = api.ResumeFleetOperation(ctx, ready.Token, "stale-digest", nil, alice)
	requireFleetCode(t, err, FleetCodeContractDigestMismatch)
	resumed, err := api.ResumeFleetOperation(ctx, ready.Token, digest, nil, alice)
	require.NoError(t, err)
	require.Equal(t, FleetDispatchRunning, resumed.Dispatch)
	require.Equal(t, digest, resumed.ContractDigest, "resumed digest")
	require.JSONEq(t, ready.Intent, resumed.Intent, "resumed key and wave intent")
	after, err := api.FleetOperationContractBody(ctx, resumed)
	require.NoError(t, err)
	require.Equal(t, contract, after, "resumed contract body")
	checkSplit()
	blocked("the wave 1 retry survived restart")

	setRetryDue(-time.Hour)
	require.Equal(t, 1, drive().Posted)
	require.Equal(t, FleetPostingPosted, lines()["retry"].Posting)
	require.False(t, lines()["retry"].Settlement.Valid)
	blocked("wave 1 is waiting on evidence")
	confirm("retry")
	drive() // now wave 2 can open
	require.Equal(t, sql.NullInt32{Int32: 1, Valid: true}, readOp().ActiveWave)
	require.Equal(t, 1, drive().Posted)
	beforeAbort := lines()
	require.Equal(t, FleetPostingPosted, beforeAbort["second"].Posting)
	require.False(t, beforeAbort["second"].Settlement.Valid)
	require.Equal(t, FleetPostingPlanned, beforeAbort["last"].Posting)

	aborted, err := api.AbortFleetOperation(ctx, ready.Token, alice.Name)
	require.NoError(t, err)
	require.Equal(t, FleetDispatchAborted, aborted.Dispatch)
	require.Equal(t, FleetEvidenceOpen, aborted.Evidence, "abort keeps pending evidence open")
	require.Zero(t, drive().Posted)
	afterAbort := lines()
	for _, token := range []string{canary.Token, "retry", "second"} {
		require.Equal(t, beforeAbort[token], afterAbort[token], "abort changed posted line %s", token)
	}
	cancelled := beforeAbort["last"]
	cancelled.Posting = FleetPostingCancelled
	require.Equal(t, cancelled, afterAbort["last"], "abort must cancel unposted work")
	confirm("second") // a report arriving after abort still settles a posted line
	require.Equal(t, fleetEvidenceClosedText, readOp().Evidence)

	reversal := revReq(ready.Token, "reverse-patch")
	_, err = api.PreviewFleetReversal(ctx, reversal)
	requireFleetCode(t, err, FleetCodeReversalNotReversible)
	require.EqualError(t, err, "a snapshot bulk change cannot be reversed")
	_, err = api.ReverseFleetOperation(ctx, reversal, alice.Name)
	requireFleetCode(t, err, FleetCodeReversalNotReversible)
	require.EqualError(t, err, "a snapshot bulk change cannot be reversed")
}
