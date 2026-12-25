// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/bulkevidence"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestFleetEvidencePostgresOTAVisibility(t *testing.T) {
	p := postedSettlementPG(t)
	db := p.api.RDB.DB(p.ctx)
	var body bytes.Buffer
	_, err := p.api.WriteFleetEvidenceBody(p.ctx, p.op.Token, fleetEvidenceTestIssuer, &body)
	require.NoError(t, err)
	require.NotZero(t, body.Len())

	// The current exporter serves config.set. An OTA reader reaches format
	// eligibility while a reader without the grant is refused before staging.
	require.NoError(t, db.Model(p.op).Update("kind", FleetKindOTAAssign).Error)
	weak := auth.WithClaims(p.ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Authorities: []string{string(auth.DeviceRead), string(auth.FleetExportEvidence)}})
	state, err := p.api.FleetEvidenceStatus(weak, p.op.Token)
	require.ErrorIs(t, err, auth.ErrForbidden)
	require.Empty(t, state)
	body.Reset()
	_, err = p.api.WriteFleetEvidenceBody(weak, p.op.Token, fleetEvidenceTestIssuer, &body)
	require.ErrorIs(t, err, auth.ErrForbidden)
	require.Zero(t, body.Len())

	reader := auth.WithClaims(p.ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Authorities: []string{string(auth.ArtifactRead)}})
	state, err = p.api.FleetEvidenceStatus(reader, p.op.Token)
	require.ErrorIs(t, err, ErrFleetEvidenceUnavailable)
	require.Equal(t, FleetEvidenceOpen, state)
	_, err = p.api.WriteFleetEvidenceBody(reader, p.op.Token, fleetEvidenceTestIssuer, &body)
	require.ErrorIs(t, err, ErrFleetEvidenceUnavailable)
	require.Zero(t, body.Len())
}

func captureFleetEvidencePG(t *testing.T, p *postPG) (fleetEvidenceTestBody, []byte) {
	t.Helper()
	var raw bytes.Buffer
	summary, err := p.api.WriteFleetEvidenceBody(p.ctx, p.op.Token, fleetEvidenceTestIssuer, &raw)
	require.NoError(t, err)
	body := decodeFleetEvidenceTestBody(t, raw.Bytes())
	result := verifyFleetEvidenceTestBody(t, raw.Bytes(), summary, p.tenant)
	require.Equal(t, body.header.EvidenceState, result.EvidenceState)
	require.Equal(t, body.header.Unsettled, result.Unsettled)
	return body, raw.Bytes()
}

func TestFleetEvidencePostgresApprovalAndSettlement(t *testing.T) {
	p := newPostPG(t, "approved-value")
	db := p.api.RDB.DB(p.ctx)
	var major int
	require.NoError(t, db.Raw("SELECT current_setting('server_version_num')::int / 10000").Scan(&major).Error)
	t.Logf("PostgreSQL major %d", major)

	_, err := p.api.PauseFleetOperation(p.ctx, p.op.Token, alice.Name)
	require.NoError(t, err)
	bob := FleetApprover{Name: "bob@example.com", Authorities: alice.Authorities}
	p.op, err = p.api.ResumeFleetOperation(p.ctx, p.op.Token, p.op.ContractDigest, nil, bob)
	require.NoError(t, err)
	p.lease.Epoch, p.lease.Grantee = p.op.ExecutionEpoch, p.op.Grantee
	for _, line := range p.lines {
		got, err := p.api.PostFleetLine(p.ctx, p.op.ID, line.ID, p.lease)
		require.NoError(t, err)
		require.Equal(t, FleetPosted, got.Outcome)
	}
	require.NoError(t, db.Model(p.op).Update("dispatch", FleetDispatchDispatched).Error)
	open, raw := captureFleetEvidencePG(t, p)
	assertFleetEvidenceApproval(t, open, p.op.ContractDigest)
	var intent bulkevidence.Intent
	require.NoError(t, json.Unmarshal(open.header.Intent, &intent))
	require.Equal(t, sptr("approved-value"), intent.Value)
	require.NotContains(t, string(raw), alice.Session)
	require.True(t, open.header.Unsettled)
	require.Equal(t, "OPEN", open.header.EvidenceState)
	require.Nil(t, open.targets[0].Settlement)
	for i, line := range p.lines {
		require.NoError(t, db.First(&line, line.ID).Error)
		var revision DeviceConfigurationRevision
		require.NoError(t, db.Where("device_id = ? AND revision = ?", line.TargetId.Int64, line.PostedRevision.Int64).First(&revision).Error)
		require.NoError(t, p.api.ApplyDeviceConfigurationReport(p.ctx, p.devs[i].Token, revision.Revision, revision.Digest, ConfigurationApplied, nil))
	}
	_, err = p.api.ReconcileFleetLines(p.ctx, true)
	require.NoError(t, err)
	closed, _ := captureFleetEvidencePG(t, p)
	require.False(t, closed.header.Unsettled)
	require.Equal(t, "CLOSED", closed.header.EvidenceState)
	require.NotNil(t, closed.header.ClosedAt)
	require.Equal(t, sptr("CONFIRMED"), closed.targets[0].Settlement)
	require.Equal(t, sptr("REPORT_LOG"), closed.targets[0].EvidenceBasis)
	require.Equal(t, open.targets[0].PostedRevision, closed.targets[0].EvidenceRevision)
}

type fleetEvidenceWriterFunc func([]byte) (int, error)

func (f fleetEvidenceWriterFunc) Write(raw []byte) (int, error) { return f(raw) }

func TestFleetEvidencePostgresReadsAllPagesFromOneSnapshot(t *testing.T) {
	p := postedSettlementPG(t)
	db := p.api.RDB.DB(p.ctx)
	last := fleetEvidencePage + 1
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`INSERT INTO fleet_operation_lines (tenant_id, operation_id, ordinal, posting, code, refused_at_plan)
			SELECT ?, ?, n, 'REFUSED', 'TARGET_NOT_FOUND', true FROM generate_series(3, ?) AS n`,
			p.tenant, p.op.ID, last).Error; err != nil {
			return err
		}
		return tx.Model(p.op).Update("target_count", last).Error
	}))
	asserted := false
	require.NoError(t, db.Callback().Row().Before("gorm:row").Register("test:evidence_read_only", func(query *gorm.DB) {
		if !strings.Contains(query.Statement.SQL.String(), "SELECT transaction_timestamp()") {
			return
		}
		var readOnly string
		require.NoError(t, query.Statement.ConnPool.QueryRowContext(query.Statement.Context,
			"SELECT current_setting('transaction_read_only')").Scan(&readOnly))
		require.Equal(t, "on", readOnly)
		asserted = true
	}))
	t.Cleanup(func() { require.NoError(t, db.Callback().Row().Remove("test:evidence_read_only")) })

	wrote := false
	var raw bytes.Buffer
	writer := fleetEvidenceWriterFunc(func(record []byte) (int, error) {
		if !wrote && bytes.Contains(record, []byte(`"type":"target"`)) {
			wrote = true
			// The first page is in memory. Commit a new outcome in the next page,
			// a journal entry and a new header state while capture is active.
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				if err := tx.Model(&FleetOperationLine{}).Where("operation_id = ? AND ordinal = ?", p.op.ID, last).
					Update("code", "LATE_MARKER").Error; err != nil {
					return err
				}
				if err := tx.Model(&FleetOperationLine{}).Where("operation_id = ? AND posting = 'POSTED'", p.op.ID).
					Update("settlement", "CONFIRMED").Error; err != nil {
					return err
				}
				if err := tx.Create(&FleetOperationEvent{OperationId: int64(p.op.ID), At: time.Now(), Kind: "PAUSE", Reason: "LATE_MARKER"}).Error; err != nil {
					return err
				}
				return closeFleetEvidence(tx, map[int64]bool{int64(p.op.ID): true})
			}))
		}
		return raw.Write(record)
	})
	summary, err := p.api.WriteFleetEvidenceBody(p.ctx, p.op.Token, fleetEvidenceTestIssuer, writer)
	require.NoError(t, err)
	require.True(t, asserted)
	require.True(t, wrote)
	before := decodeFleetEvidenceTestBody(t, raw.Bytes())
	require.True(t, verifyFleetEvidenceTestBody(t, raw.Bytes(), summary, p.tenant).Unsettled)
	require.Len(t, before.targets, last)
	require.Nil(t, before.targets[0].Settlement)
	require.Equal(t, sptr("TARGET_NOT_FOUND"), before.targets[last-1].ReasonCode)
	require.NotContains(t, raw.String(), "LATE_MARKER")
	after, later := captureFleetEvidencePG(t, p)
	require.False(t, after.header.Unsettled)
	require.Equal(t, sptr("LATE_MARKER"), after.targets[last-1].ReasonCode)
	require.Contains(t, string(later), "LATE_MARKER")
	require.LessOrEqual(t, before.header.CapturedAt, after.header.CapturedAt)
}

func TestFleetEvidencePostgresRefusesPreMarkerPurge(t *testing.T) {
	p := postedSettlementPG(t)
	db := p.api.RDB.DB(p.ctx)
	require.NoError(t, db.Where("id = ?", p.lines[1].ID).Delete(&FleetOperationLine{}).Error)
	var op FleetOperation
	require.NoError(t, db.First(&op, p.op.ID).Error)
	require.False(t, op.LinesPurgedAt.Valid)
	require.Zero(t, op.PurgedLineCount)
	_, err := p.api.WriteFleetEvidenceBody(p.ctx, p.op.Token, fleetEvidenceTestIssuer, io.Discard)
	require.ErrorIs(t, err, ErrFleetEvidencePurged)
}

func TestFleetEvidencePostgresErasureBeforeAndAfterRepair(t *testing.T) {
	p := postedSettlementPG(t)
	db := p.api.RDB.DB(p.ctx)
	line := p.lines[0]
	resolution := FleetOperationEvent{OperationId: int64(p.op.ID), Kind: "RESOLUTION", At: time.Now(),
		Actor: sql.NullString{String: "resolver", Valid: true}, Note: sql.NullString{String: "secret shared note", Valid: true}}
	require.NoError(t, db.Create(&resolution).Error)
	for _, row := range p.lines {
		require.NoError(t, db.Model(&row).Updates(map[string]any{
			"settlement": "RESOLVED_CONFIRMED", "resolution_id": resolution.ID, "resolved_by": "resolver", "resolved_at": time.Now(),
			"prior": "private prior image", "posted_value": "private line value", "detail": "private device detail",
		}).Error)
		require.NoError(t, db.Create(&FleetOperationEvent{OperationId: int64(p.op.ID), Kind: "VERDICT", At: time.Now(),
			Actor:  sql.NullString{String: "resolver", Valid: true},
			LineId: sql.NullInt64{Int64: int64(row.ID), Valid: true}, RefEventId: sql.NullInt64{Int64: int64(resolution.ID), Valid: true},
		}).Error)
	}
	p.api.skipFleetErasureForOldPodTest = true
	deleted, err := p.api.DeleteDevice(p.ctx, p.devs[0].Token)
	require.NoError(t, err)
	require.True(t, deleted)
	require.False(t, reloadFleetLine(t, p, line.ID).RedactedAt.Valid)
	// A new device with the old token cannot make that token eligible again. The
	// token quarantine refuses reuse while it holds, so end it as its release would.
	require.NoError(t, db.Exec(`DELETE FROM device_token_tombstones WHERE tenant_id = ? AND token = ?`,
		p.tenant, p.devs[0].Token).Error)
	replacement := &Device{DeviceTypeId: p.devs[1].DeviceTypeId}
	replacement.Token = p.devs[0].Token
	require.NoError(t, db.Create(replacement).Error)
	require.NotEqual(t, p.devs[0].ID, replacement.ID)
	for _, repaired := range []bool{false, true} {
		if repaired {
			require.NoError(t, p.api.RepairFleetErasure(p.ctx))
			require.True(t, reloadFleetLine(t, p, line.ID).RedactedAt.Valid)
		}
		body, raw := captureFleetEvidencePG(t, p)
		require.Len(t, body.targets, 2)
		require.Equal(t, int64(1), body.targets[0].Ordinal)
		require.True(t, body.targets[0].Redacted)
		require.Nil(t, body.targets[0].TargetToken)
		require.Equal(t, sptr("RESOLVED_CONFIRMED"), body.targets[0].Settlement)
		require.Equal(t, sptr("resolver"), body.targets[0].ResolvedBy)
		require.Equal(t, &p.devs[1].Token, body.targets[1].TargetToken)
		res := testFleetEvidenceEvent(t, body, "RESOLUTION")
		require.Equal(t, &res.Ref, body.targets[0].ResolutionEvent)
		require.Equal(t, &res.Ref, body.targets[1].ResolutionEvent)
		verdict := testFleetEvidenceEvent(t, body, "VERDICT")
		require.Equal(t, &body.targets[0].Ordinal, verdict.Ordinal)
		require.Equal(t, &res.Ref, verdict.RefEvent)
		require.Nil(t, verdict.Actor)
		for _, secret := range []string{`"dev"`, "secret shared note", "private prior image", "private line value", "private device detail"} {
			require.NotContains(t, string(raw), secret)
		}
	}
}

func TestFleetEvidencePostgresTenantIsolation(t *testing.T) {
	a := postedSettlementPG(t)
	b := postedSettlementPG(t)
	db := a.api.RDB.DB(a.ctx)
	require.Equal(t, a.op.Token, b.op.Token)
	require.NoError(t, b.api.RDB.DB(b.ctx).Model(b.op).Update("name", "tenant-b-only").Error)
	plantForeignFleetEvidence(t, db, *a.op, core.WithTenant(context.Background(), b.tenant))
	body, raw := captureFleetEvidencePG(t, a)
	require.Equal(t, a.tenant, body.header.TenantID)
	require.Equal(t, a.op.Name, body.header.Name)
	require.NotContains(t, string(raw), "tenant-b-only")
	require.Len(t, body.contracts, 1)
	require.Len(t, body.targets, 2)
	require.NoError(t, b.api.RDB.DB(b.ctx).Model(b.op).Update("token", "only-b").Error)
	for _, token := range []string{"only-b", "no-such-change"} {
		var raw bytes.Buffer
		_, err := a.api.WriteFleetEvidenceBody(a.ctx, token, fleetEvidenceTestIssuer, &raw)
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		require.Empty(t, raw.Bytes())
	}
}

func TestFleetEvidencePostgresLimits(t *testing.T) {
	p := postedSettlementPG(t)
	db := p.api.RDB.DB(p.ctx)
	capture := func() error {
		_, err := p.api.WriteFleetEvidenceBody(p.ctx, p.op.Token, fleetEvidenceTestIssuer, io.Discard)
		return err
	}
	require.NoError(t, db.Model(p.op).Update("target_count", bulkevidence.MaxTargets+1).Error)
	require.ErrorIs(t, capture(), ErrFleetEvidenceTooLarge)
	require.NoError(t, db.Model(p.op).Update("target_count", len(p.lines)).Error)
	require.NoError(t, db.Exec(`INSERT INTO fleet_operation_events (tenant_id, operation_id, at, kind)
		SELECT ?, ?, now(), 'PAUSE' FROM generate_series(1, ?)`, p.tenant, p.op.ID, bulkevidence.MaxEvents+1).Error)
	require.ErrorIs(t, capture(), ErrFleetEvidenceTooLarge)
	require.NoError(t, db.Where("operation_id = ? AND kind = 'PAUSE'", p.op.ID).Delete(&FleetOperationEvent{}).Error)
	require.NoError(t, db.Model(&FleetOperationContract{}).Where("operation_id = ?", p.op.ID).
		Update("body", strings.Repeat("x", bulkevidence.MaxRecordSize+1)).Error)
	require.ErrorIs(t, capture(), ErrFleetEvidenceTooLarge)
}
