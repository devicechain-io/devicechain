// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const settlementPatchImage = `{"alpha":{"present":false,"generation":4},"zone":{"present":true,"valueType":"LONG","value":"7","generation":2}}`

func settlementStampJSON(t *testing.T, tenant string, enforced bool) string {
	t.Helper()
	stamp := fleetSettlementStamp{Tenant: tenant, Mode: control.ModeShadow, Action: control.ActionContinue,
		Generations: map[string]int64{"alpha": 4, "zone": 2}}
	if enforced {
		stamp.Mode, stamp.Epoch, stamp.Revision = control.ModeEnforce, 13, 5
	}
	b, err := json.Marshal(stamp)
	require.NoError(t, err)
	return string(b)
}

func keyedSettlementFixture(t *testing.T, enforced bool) (snapshotPlannerFixture, *FleetOperationLine) {
	t.Helper()
	f := newSnapshotReviewFixture(t, 1)
	require.NoError(t, f.api.RDB.DB(core.WithSystemContext(f.ctx)).AutoMigrate(&DeviceConfigurationState{}, &DeviceConfigurationRevision{}))
	require.NoError(t, f.db.Model(&FleetTargetSnapshotMember{}).Where("snapshot_id = ?", f.snap.ID).
		Update("device_incarnation", deviceIncarnationOf(1000)).Error)
	f.req.ConfigSet = nil
	patch := snapshotPatchFixture()
	patch.Waves = nil
	op, err := f.api.planFleetSnapshot(f.ctx, f.snap.ID, f.req, "creator", patch, fleetSnapshotPlanHooks{})
	require.NoError(t, err)
	installWaveRecount(t, f)
	line := &f.lines(op)[0]
	now := time.Now().UTC()
	require.NoError(t, f.db.Model(&FleetOperationContract{}).Where("operation_id = ?", op.ID).
		Updates(map[string]any{"approved_at": now, "activated_at": now}).Error)
	require.NoError(t, f.db.Model(op).Updates(map[string]any{"claims_required": enforced, "dispatch": "ABORTED"}).Error)
	require.NoError(t, f.db.Model(line).Updates(map[string]any{
		"posting": "POSTED", "image_version": 2, "posted_value": settlementPatchImage, "posted_revision": 5,
		"claim_verdict": settlementStampJSON(t, op.TenantId, enforced), "settle_by": time.Now().UTC().Add(-time.Minute),
	}).Error)
	return f, line
}

func TestKeyedSettlementPasses(t *testing.T) {
	for _, tc := range []struct {
		pass, doc, status, want string
	}{
		{"fast", `{"zone":7,"alpha":null}`, "APPLIED", "SUPERSEDED"},
		{"sweep", `{"other":42,"zone":7}`, "REJECTED", "FAILED"},
		{"deadline", `{"zone":7}`, "APPLIED", "CONFIRMED"},
	} {
		t.Run(tc.pass, func(t *testing.T) {
			f, line := keyedSettlementFixture(t, tc.pass != "deadline")
			id := uint(line.TargetId.Int64)
			require.NoError(t, f.db.Create(&DeviceConfigurationRevision{DeviceId: id, Revision: 5, Document: tc.doc, Digest: "first"}).Error)
			require.NoError(t, f.db.Create(&DeviceConfigurationRevision{DeviceId: id, Revision: 6, Document: `{"zone":0}`, Digest: "later"}).Error)
			settlementReport(t, f.db, line, 6, "APPLIED", "REPORT")
			settlementReport(t, f.db, line, 5, tc.status, "REPORT")
			switch tc.pass {
			case "sweep":
				require.NoError(t, f.api.SweepFleetSettlement(context.Background()))
			case "fast":
				require.NoError(t, f.api.RunFleetSettlement(context.Background(), true, false))
			default:
				require.NoError(t, f.api.RunFleetSettlement(context.Background(), false, true))
			}
			require.NoError(t, f.db.First(line, line.ID).Error)
			require.Equal(t, tc.want, line.Settlement.String)
			require.EqualValues(t, 5, line.EvidenceRevision.Int64)
			require.Equal(t, "REPORT_LOG", line.EvidenceBasis.String)
			require.Equal(t, "CLOSED", f.op().Evidence)
			require.False(t, fleetUsesDeviceReports(f.op()))
			var wave FleetOperationWave
			require.NoError(t, f.db.Where("operation_id = ?", line.OperationId).First(&wave).Error)
			require.Zero(t, wave.AwaitingEvidence)
			require.EqualValues(t, 1, wave.Posted)
			require.Equal(t, tc.want == "FAILED", wave.Failures == 1)
		})
	}
}

func TestKeyedSettlementRejectsInvalidEvidenceBeforeDeadline(t *testing.T) {
	f, line := keyedSettlementFixture(t, true)
	require.NoError(t, f.db.Model(line).Update("posted_revision", nil).Error)
	require.NoError(t, f.db.First(line, line.ID).Error)
	stamp := line.ClaimVerdict.String
	for name, updates := range map[string]map[string]any{
		"version":     {"image_version": 3},
		"scalar":      {"image_version": 1},
		"missing":     {"claim_verdict": nil},
		"shadow":      {"claim_verdict": settlementStampJSON(t, line.TenantId, false)},
		"tenant":      {"claim_verdict": settlementStampJSON(t, "other", true)},
		"epoch":       {"claim_verdict": strings.Replace(stamp, `"epoch":13`, `"epoch":0`, 1)},
		"partial":     {"claim_verdict": strings.Replace(stamp, `"alpha":4,`, "", 1)},
		"generation":  {"claim_verdict": strings.Replace(stamp, `"alpha":4`, `"alpha":3`, 1)},
		"missing key": {"posted_value": strings.Replace(settlementPatchImage, `"alpha":{"present":false,"generation":4},`, "", 1)},
		"duplicate":   {"posted_value": `{"zone":{},` + settlementPatchImage[1:]},
		"incarnation": {"target_incarnation": 0},
		"seal value":  {"posted_value": strings.Replace(settlementPatchImage, `"value":"7"`, `"value":"8"`, 1)},
		"seal unset":  {"posted_value": strings.Replace(settlementPatchImage, `"alpha":{"present":false`, `"alpha":{"present":true`, 1)},
	} {
		t.Run(name, func(t *testing.T) {
			original := map[string]any{"image_version": 2, "claim_verdict": stamp, "posted_value": settlementPatchImage, "target_incarnation": line.TargetId.Int64}
			require.NoError(t, f.db.Model(line).Updates(original).Error)
			require.NoError(t, f.db.Model(line).Updates(updates).Error)
			n, err := f.api.DeadlineFleetLines(f.ctx)
			require.ErrorContains(t, err, "could not be decided")
			require.Zero(t, n)
			require.Equal(t, "OPEN", f.op().Evidence)
		})
	}
}

func TestKeyedSettlementLateEvidenceAndCAS(t *testing.T) {
	f, line := keyedSettlementFixture(t, true)
	n, err := f.api.DeadlineFleetLines(f.ctx)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.Equal(t, "OPEN", f.op().Evidence)
	require.NoError(t, f.db.Model(line).Update("settlement", "RESOLVED_FAILED").Error)
	settlementReport(t, f.db, line, 5, "APPLIED", "REPORT")
	_, err = f.api.ReconcileFleetLines(f.ctx, false)
	require.ErrorContains(t, err, "document missing")
	require.NoError(t, f.db.Create(&DeviceConfigurationRevision{DeviceId: uint(line.TargetId.Int64), Revision: 5, Document: `{"zone":7}`, Digest: "x"}).Error)
	rows, err := fleetSettlementRead(f.db, line.TenantId, 0, 1, false, false)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	row := &rows[0]
	v, err := row.verdict(make(map[fleetSettlementDocumentKey]map[string]ledger.Raw))
	require.NoError(t, err)
	require.True(t, v.Contradicts)
	require.NoError(t, f.db.Model(line).Update("claim_verdict", nil).Error)
	n, err = applyFleetSettlement(f.db, row, v, false)
	require.NoError(t, err)
	require.Zero(t, n)
	require.NoError(t, f.db.Model(line).Update("claim_verdict", row.ClaimVerdict).Error)
	for range 2 {
		require.NoError(t, f.api.SweepFleetSettlement(context.Background()))
	}
	require.NoError(t, f.db.First(line, line.ID).Error)
	require.Equal(t, "RESOLVED_FAILED", line.Settlement.String)
	require.Equal(t, "EVIDENCE_CONTRADICTS_VERDICT", line.EvidenceFlag)
	var events int64
	require.NoError(t, f.db.Model(&FleetOperationEvent{}).Where("kind = 'CONTRADICTING_EVIDENCE'").Count(&events).Error)
	require.EqualValues(t, 1, events)
}

func TestSettlementPageLocksAndByteBudget(t *testing.T) {
	api, ctx, line := settlementFixture(t)
	db := api.RDB.DB(ctx)
	const count = 140
	lines := make([]FleetOperationLine, count)
	docs := make([]DeviceConfigurationRevision, count)
	reports := make([]DeviceConfigurationReport, count)
	doc := `{"site":"v","extra":"` + strings.Repeat("a", 64000) + `"}`
	for i := range lines {
		id := 900001 + i
		lines[i] = *line
		lines[i].ID, lines[i].Ordinal, lines[i].TargetId.Int64 = 0, int32(i+2), int64(id)
		lines[i].PostedValue.String = settlementGoodValue
		docs[i] = DeviceConfigurationRevision{DeviceId: uint(id), Revision: 5, Document: doc, Digest: "x"}
		reports[i] = DeviceConfigurationReport{DeviceId: uint(id), Revision: 5, Status: "APPLIED", Source: "REPORT", Digest: "x"}
	}
	require.NoError(t, db.CreateInBatches(lines, 50).Error)
	require.NoError(t, db.CreateInBatches(docs, 50).Error)
	require.NoError(t, db.CreateInBatches(reports, 50).Error)
	rows, err := fleetSettlementRead(db, line.TenantId, line.ID, fleetSettlementBatch, false, false)
	require.NoError(t, err)
	require.NotEmpty(t, rows)
	require.Less(t, len(rows), count)

	var locked int64
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:settle-lock", func(tx *gorm.DB) {
		if lock, ok := tx.Statement.Clauses["FOR"].Expression.(clause.Locking); ok && lock.Strength == "UPDATE" {
			order := tx.Statement.Clauses["ORDER BY"].Expression.(clause.OrderBy)
			require.Equal(t, "id", order.Columns[0].Column.Name)
			require.False(t, order.Columns[0].Desc)
			locked += tx.RowsAffected
		}
	}))
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:settle-write", func(tx *gorm.DB) {
		if tx.Statement.Schema != nil && tx.Statement.Schema.Name == "FleetOperationLine" {
			require.Positive(t, locked, "must lock the page before a counter update")
			locked--
		}
	}))
	n, err := api.ReconcileFleetLines(ctx, false)
	require.NoError(t, err)
	require.EqualValues(t, count, n)
	require.Zero(t, locked)
}
