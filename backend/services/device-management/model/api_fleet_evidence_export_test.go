// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/bulkevidence"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/callbacks"
)

func TestFleetEvidenceRequiresTenant(t *testing.T) {
	var api Api
	_, err := api.WriteFleetEvidenceBody(context.Background(), "change", "issuer", io.Discard)
	require.ErrorIs(t, err, ErrFleetEvidenceUnavailable)
}

func TestFleetEvidenceExportRefusesImportKind(t *testing.T) {
	s := newFleetEvidenceTestSnapshot(t)
	api, ctx, _ := fleetEvidenceTestApi(t, s)
	var raw bytes.Buffer
	_, err := api.WriteFleetEvidenceBody(ctx, s.operation.Token, fleetEvidenceTestIssuer, &raw)
	require.NoError(t, err)
	require.NotEmpty(t, raw.Bytes())
	raw.Reset()

	// Keep an otherwise exportable tuple to exercise the kind gate independently of protocol and target.
	require.NoError(t, s.tx.Model(&FleetOperation{}).Where("id = ?", s.operation.ID).Update("kind", "devices.import").Error)
	_, err = api.WriteFleetEvidenceBody(ctx, s.operation.Token, fleetEvidenceTestIssuer, &raw)
	require.Equal(t, ErrFleetEvidenceUnavailable, err)
	require.Empty(t, raw.Bytes())
}

// The status is what an operator checks before downloading, so it must not call a command change
// exportable when the signed body has no form for it.
func TestFleetEvidenceStatusRefusesCommandsKind(t *testing.T) {
	op := newFleetEvidenceTestSnapshot(t).operation
	require.NoError(t, fleetEvidenceEligibility(op, time.Now()))
	op.Kind = FleetKindCommandsSend
	require.ErrorIs(t, fleetEvidenceEligibility(op, time.Now()), ErrFleetEvidenceUnavailable)
}

type fleetEvidenceTestPostgres struct{ gorm.Dialector }

func (fleetEvidenceTestPostgres) Name() string { return "postgres" }

type fleetEvidenceTestPool struct {
	*sql.DB
	options []sql.TxOptions
}

func (p *fleetEvidenceTestPool) BeginTx(ctx context.Context, options *sql.TxOptions) (*sql.Tx, error) {
	p.options = append(p.options, *options)
	return p.DB.BeginTx(ctx, nil)
}

func TestFleetEvidenceScopesLookupAndRequestsReadOnlySnapshot(t *testing.T) {
	s := newFleetEvidenceTestSnapshot(t)
	foreign := s.operation
	foreign.ID, foreign.TenantId, foreign.Token = 0, "", "only-b"
	other := core.WithTenant(context.Background(), "globex")
	require.NoError(t, s.tx.WithContext(other).Create(&foreign).Error)

	// Observe database/sql's options and the lookup SQL. The tagged test
	// exercises PostgreSQL's isolation across a concurrent settlement.
	api, ctx, observed := fleetEvidenceTestApi(t, s)
	var raw bytes.Buffer
	_, err := api.WriteFleetEvidenceBody(ctx, foreign.Token, fleetEvidenceTestIssuer, &raw)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.Empty(t, raw.Bytes())
	_, err = api.WriteFleetEvidenceBody(ctx, s.operation.Token, fleetEvidenceTestIssuer, &raw)
	require.NoError(t, err)
	require.Equal(t, s.tenant, decodeFleetEvidenceTestBody(t, raw.Bytes()).header.TenantID)
	opt := sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
	require.Equal(t, []sql.TxOptions{opt, opt}, observed.options)
}

// fleetEvidenceTestApi runs the real WriteFleetEvidenceBody over the SQLite fixture: the
// dialector answers "postgres", the transaction options are recorded rather than applied,
// and SQLite gets a stand-in for the transaction clock.
func fleetEvidenceTestApi(t *testing.T, s fleetEvidenceSnapshot) (*Api, context.Context, *fleetEvidenceTestPool) {
	t.Helper()
	ctx := s.tx.Statement.Context
	db := s.tx.WithContext(ctx)
	pool, err := db.DB()
	require.NoError(t, err)
	observed := &fleetEvidenceTestPool{DB: pool}
	db.Dialector = fleetEvidenceTestPostgres{db.Dialector}
	db.ConnPool, db.Statement.ConnPool = observed, observed
	require.NoError(t, db.Callback().Row().Before("gorm:row").Register("test:evidence_sqlite_clock", func(tx *gorm.DB) {
		query := tx.Statement.SQL.String()
		if strings.Contains(query, "transaction_timestamp()") {
			tx.Statement.SQL.Reset()
			// SQLite has no transaction clock; any stored timestamp stands in for it.
			tx.Statement.SQL.WriteString(strings.ReplaceAll(query, "transaction_timestamp()",
				"created_at FROM fleet_operations LIMIT 1"))
		}
	}))
	return NewApi(&rdb.RdbManager{Database: db}), ctx, observed
}

const fleetEvidenceTestIssuer = "test-issuer"

type fleetEvidenceTestBody struct {
	header    bulkevidence.Header
	contracts []bulkevidence.Contract
	targets   []bulkevidence.Target
	events    []bulkevidence.Event
}

func decodeFleetEvidenceTestBody(t *testing.T, raw []byte) fleetEvidenceTestBody {
	t.Helper()
	require.True(t, bytes.HasPrefix(raw, []byte(bulkevidence.Magic)))
	require.True(t, bytes.HasSuffix(raw, []byte{'\n'}))
	records := bytes.Split(raw[len(bulkevidence.Magic):len(raw)-1], []byte{'\n'})
	var body fleetEvidenceTestBody
	require.NoError(t, json.Unmarshal(records[0], &body.header))
	for _, raw := range records[1:] {
		var kind struct{ Type string }
		require.NoError(t, json.Unmarshal(raw, &kind))
		switch kind.Type {
		case "contract":
			var contract bulkevidence.Contract
			require.NoError(t, json.Unmarshal(raw, &contract))
			body.contracts = append(body.contracts, contract)
		case "target":
			var target bulkevidence.Target
			require.NoError(t, json.Unmarshal(raw, &target))
			body.targets = append(body.targets, target)
		case "event":
			var event bulkevidence.Event
			require.NoError(t, json.Unmarshal(raw, &event))
			body.events = append(body.events, event)
		default:
			t.Fatalf("unexpected evidence record %q", kind.Type)
		}
	}
	return body
}

func verifyFleetEvidenceTestBody(t *testing.T, raw []byte, summary bulkevidence.BodySummary, tenant string) bulkevidence.Result {
	t.Helper()
	// A fixture key lets the unchanged offline verifier judge the actual staged bytes.
	key := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	public := key.Public().(ed25519.PublicKey)
	kid := bulkevidence.KeyID(public)
	trustDoc, err := ledger.Canonical(map[string]any{
		"issuerId": fleetEvidenceTestIssuer, "version": 1,
		"keys": []map[string]any{{
			"keyId": kid, "publicKey": base64.RawURLEncoding.EncodeToString(public),
			"activatedAt": "2020-01-01T00:00:00.000000000Z", "retiredAt": nil,
			"revokedAt": nil, "compromised": false,
		}},
	})
	require.NoError(t, err)
	trust, err := bulkevidence.ParseTrust(bytes.NewReader(trustDoc))
	require.NoError(t, err)
	m := bulkevidence.Manifest{
		Version: bulkevidence.Version, Algorithm: bulkevidence.Algorithm, KeyID: kid,
		IssuerID: summary.IssuerID, TenantID: summary.TenantID, ChangeToken: summary.ChangeToken,
		CapturedAt: summary.CapturedAt, SignedAt: summary.CapturedAt, Counts: summary.Counts,
		BodyBytes: summary.BodyBytes, BodySHA256: summary.BodySHA256,
	}
	input, err := bulkevidence.SigningInput(m)
	require.NoError(t, err)
	trailer, err := ledger.Canonical(bulkevidence.Trailer{
		Type: "trailer", Manifest: m,
		Signature: base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, input)),
	})
	require.NoError(t, err)
	file := io.MultiReader(bytes.NewReader(raw), bytes.NewReader(trailer), strings.NewReader("\n"))
	result, err := bulkevidence.Verify(file, trust, bulkevidence.Expected{IssuerID: fleetEvidenceTestIssuer, TenantID: tenant})
	require.NoError(t, err)
	return result
}

func newFleetEvidenceTestSnapshot(t *testing.T) fleetEvidenceSnapshot {
	t.Helper()
	armed(t)
	api, ctx := fleetFixture(t, 2)
	op := readyOp(t, api, ctx, "capture", FleetSafetyRequest{}, "d1", "no-such-device", "d2")
	_, err := api.StartFleetOperation(ctx, op.Token, op.ContractDigest, alice)
	require.NoError(t, err)
	_, err = api.PauseFleetOperation(ctx, op.Token, alice.Name)
	require.NoError(t, err)
	bob := FleetApprover{Name: "bob@example.com", Authorities: alice.Authorities}
	_, err = api.ResumeFleetOperation(ctx, op.Token, op.ContractDigest, nil, bob)
	require.NoError(t, err)
	db := api.RDB.DB(ctx)
	fleetEvidenceSQLiteOctets(t, db)
	require.NoError(t, db.Model(op).Update("dispatch", FleetDispatchDispatched).Error)
	require.NoError(t, db.First(op, op.ID).Error)
	return fleetEvidenceSnapshot{tx: db, tenant: "acme", operation: *op}
}

func fleetEvidenceSQLiteOctets(t *testing.T, db *gorm.DB) {
	t.Helper()
	// Scan builds SQL inside gorm:row. Build it after scoping so older SQLite
	// engines receive their own byte-length expression with the same predicates.
	require.NoError(t, db.Callback().Row().After("dc:scope_row").Before("gorm:row").Register("test:evidence_sqlite_octets", func(tx *gorm.DB) {
		if tx.Error != nil || tx.Statement.Table != "fleet_operation_contracts" {
			return
		}
		callbacks.BuildQuerySQL(tx)
		query := tx.Statement.SQL.String()
		if strings.Contains(query, "octet_length(body)") {
			tx.Statement.SQL.Reset()
			tx.Statement.SQL.WriteString(strings.ReplaceAll(query, "octet_length(body)", "length(CAST(body AS BLOB))"))
		}
	}))
}

func TestClaimsEvidenceRoundTrip(t *testing.T) {
	e := claimsPost(t)
	db := e.api.RDB.DB(e.ctx)
	require.Equal(t, FleetPosted, e.post(t).Outcome)
	line := e.reload(t)
	_, err := e.api.DriveFleetOperation(e.ctx, e.op.Token, DefaultFleetCaps)
	require.NoError(t, err)
	settlementReport(t, db, &line, line.PostedRevision.Int64, "APPLIED", "REPORT")
	_, err = e.api.ReconcileFleetLines(e.ctx, false)
	require.NoError(t, err)
	require.NoError(t, db.First(e.op, e.op.ID).Error)
	require.Equal(t, "CLOSED", e.op.Evidence)
	fleetEvidenceSQLiteOctets(t, db)
	s := fleetEvidenceSnapshot{tx: db, tenant: "acme", operation: *e.op}
	var raw bytes.Buffer
	summary, err := s.write(&raw, fleetEvidenceTestIssuer, time.Now())
	require.NoError(t, err)
	body := decodeFleetEvidenceTestBody(t, raw.Bytes())
	require.EqualValues(t, 2, body.header.DriverProtocol)
	require.Equal(t, sptr("CONFIRMED"), body.targets[0].Settlement)
	require.False(t, verifyFleetEvidenceTestBody(t, raw.Bytes(), summary, s.tenant).Unsettled)
}

func TestFleetEvidenceSQLiteRewritesContractOctetLength(t *testing.T) {
	s := newFleetEvidenceTestSnapshot(t)
	var query string
	require.NoError(t, s.tx.Callback().Row().After("gorm:row").Register("test:observe_evidence_octets", func(tx *gorm.DB) {
		query = tx.Statement.SQL.String()
	}))
	err := s.contracts(func(any) error { return nil })
	require.Equal(t, 2, strings.Count(query, "length(CAST(body AS BLOB))"), "contract scan must rewrite both byte-length expressions in SQL: %s", query)
	require.NoError(t, err)
}

func testFleetEvidenceEvent(t *testing.T, body fleetEvidenceTestBody, kind string) bulkevidence.Event {
	t.Helper()
	for _, event := range body.events {
		if event.Kind == kind {
			return event
		}
	}
	t.Fatalf("missing %s event", kind)
	return bulkevidence.Event{}
}

func assertFleetEvidenceApproval(t *testing.T, body fleetEvidenceTestBody, digest string) {
	t.Helper()
	require.Len(t, body.contracts, 1)
	contract := body.contracts[0]
	require.Equal(t, digest, contract.Digest)
	require.Equal(t, digest, body.header.ContractDigest)
	require.Equal(t, body.header.PlanDigest, contract.Body.PlanDigest)
	require.Equal(t, "creator", contract.ProposedBy)
	require.Equal(t, &alice.Name, contract.ApprovedBy)
	require.Equal(t, []string{"device:write", "fleet:operate"}, contract.Authorities)
	require.NotNil(t, contract.ApprovedAt)
	require.Equal(t, contract.ApprovedAt, contract.ActivatedAt)
	start := testFleetEvidenceEvent(t, body, "START")
	handover := testFleetEvidenceEvent(t, body, "HANDOVER")
	require.Equal(t, &contract.Version, start.ContractVersion)
	require.Equal(t, &contract.Version, handover.ContractVersion)
	require.Equal(t, &alice.Name, start.Actor)
	require.Equal(t, &alice.Name, handover.FromGrantee)
	require.Equal(t, sptr("bob@example.com"), handover.ToGrantee)
	require.Equal(t, handover.ToGrantee, body.header.Grantee)
}

func TestFleetEvidenceApprovalAndEvidenceState(t *testing.T) {
	s := newFleetEvidenceTestSnapshot(t)
	db := s.tx
	revision := int64(9007199254740993)
	require.NoError(t, db.Model(&FleetOperationLine{}).Where("operation_id = ? AND ordinal = 1", s.operation.ID).
		Updates(map[string]any{"posting": "POSTED", "posted_revision": revision}).Error)
	var raw bytes.Buffer
	summary, err := s.write(&raw, fleetEvidenceTestIssuer, time.Now())
	require.NoError(t, err)
	open := decodeFleetEvidenceTestBody(t, raw.Bytes())
	assertFleetEvidenceApproval(t, open, s.operation.ContractDigest)
	require.NotContains(t, raw.String(), alice.Session)
	require.Equal(t, "OPEN", open.header.EvidenceState)
	require.True(t, open.header.Unsettled)
	require.Len(t, open.targets, 3)
	require.Equal(t, &revision, open.targets[0].PostedRevision)
	require.Nil(t, open.targets[0].Settlement)
	require.True(t, open.targets[1].RefusedAtPlan)
	require.Equal(t, sptr("TARGET_NOT_FOUND"), open.targets[1].ReasonCode)
	require.Nil(t, open.targets[1].TargetToken)
	require.False(t, open.targets[1].Redacted)
	require.True(t, verifyFleetEvidenceTestBody(t, raw.Bytes(), summary, s.tenant).Unsettled)

	require.NoError(t, db.Model(&FleetOperationLine{}).Where("operation_id = ? AND ordinal = 1", s.operation.ID).
		Updates(map[string]any{"settlement": "CONFIRMED", "evidence_basis": "LATEST_STATE", "evidence_revision": revision}).Error)
	s.operation.Evidence = "CLOSED"
	s.operation.ClosedAt = sql.NullTime{Time: time.Now(), Valid: true}
	raw.Reset()
	summary, err = s.write(&raw, fleetEvidenceTestIssuer, time.Now())
	require.NoError(t, err)
	closed := decodeFleetEvidenceTestBody(t, raw.Bytes())
	require.Equal(t, "CLOSED", closed.header.EvidenceState)
	require.False(t, closed.header.Unsettled)
	require.Equal(t, sptr("CONFIRMED"), closed.targets[0].Settlement)
	require.Equal(t, &revision, closed.targets[0].EvidenceRevision)
	require.Equal(t, sptr("LATEST_STATE"), closed.targets[0].EvidenceBasis)
	require.False(t, verifyFleetEvidenceTestBody(t, raw.Bytes(), summary, s.tenant).Unsettled)
}

func TestFleetEvidenceRejectsAContractReferenceOutsideTheSnapshot(t *testing.T) {
	s := newFleetEvidenceTestSnapshot(t)
	require.NoError(t, s.tx.Model(&FleetOperationEvent{}).
		Where("operation_id = ? AND kind = 'START'", s.operation.ID).Update("contract_version", 2).Error)
	_, err := s.write(io.Discard, fleetEvidenceTestIssuer, time.Now())
	require.ErrorIs(t, err, bulkevidence.ErrSchema)
}

func TestFleetEvidencePreMarkerPartialPurge(t *testing.T) {
	for _, ordinal := range []int{2, 3} {
		s := newFleetEvidenceTestSnapshot(t)
		require.NoError(t, s.tx.Where("operation_id = ? AND ordinal = ?", s.operation.ID, ordinal).Delete(&FleetOperationLine{}).Error)
		_, err := s.write(io.Discard, fleetEvidenceTestIssuer, time.Now())
		require.ErrorIs(t, err, ErrFleetEvidencePurged)
	}
}

func TestFleetEvidenceRedactsAMissingHistoricalDevice(t *testing.T) {
	s := newFleetEvidenceTestSnapshot(t)
	var line FleetOperationLine
	require.NoError(t, s.tx.Where("operation_id = ? AND ordinal = 1", s.operation.ID).First(&line).Error)
	require.NoError(t, s.tx.Exec("UPDATE devices SET deleted_at = ? WHERE tenant_id = ? AND id = ?",
		time.Now(), s.tenant, line.TargetId.Int64).Error)
	resolution := FleetOperationEvent{OperationId: int64(s.operation.ID), Kind: "RESOLUTION", At: time.Now(),
		Actor: sql.NullString{String: "human", Valid: true}, Note: sql.NullString{String: "private-shared-note", Valid: true}}
	require.NoError(t, s.tx.Create(&resolution).Error)
	verdict := FleetOperationEvent{OperationId: int64(s.operation.ID), Kind: "VERDICT", At: time.Now(),
		Actor:  sql.NullString{String: "linked-actor", Valid: true},
		LineId: sql.NullInt64{Int64: int64(line.ID), Valid: true}, RefEventId: sql.NullInt64{Int64: int64(resolution.ID), Valid: true}}
	require.NoError(t, s.tx.Create(&verdict).Error)
	require.NoError(t, s.tx.Model(&line).Updates(map[string]any{"resolution_id": resolution.ID, "detail": "private-detail"}).Error)
	var raw bytes.Buffer
	_, err := s.write(&raw, fleetEvidenceTestIssuer, time.Now())
	require.NoError(t, err)
	body := decodeFleetEvidenceTestBody(t, raw.Bytes())
	require.True(t, body.targets[0].Redacted)
	require.Nil(t, body.targets[0].TargetToken)
	require.Equal(t, int64(1), body.targets[0].Ordinal)
	require.Equal(t, sptr("d2"), body.targets[2].TargetToken)
	e := testFleetEvidenceEvent(t, body, "VERDICT")
	require.Nil(t, e.Actor)
	require.Equal(t, &body.targets[0].Ordinal, e.Ordinal)
	require.Equal(t, e.RefEvent, body.targets[0].ResolutionEvent)
	require.Equal(t, sptr("human"), testFleetEvidenceEvent(t, body, "RESOLUTION").Actor)
	for _, secret := range []string{`"d1"`, "private-shared-note", "private-detail", "linked-actor"} {
		require.NotContains(t, raw.String(), secret)
	}

	// The durable redaction marker alone must still govern if the device
	// row is subsequently present again.
	require.NoError(t, s.tx.Exec("UPDATE devices SET deleted_at = NULL WHERE tenant_id = ? AND id = ?",
		s.tenant, line.TargetId.Int64).Error)
	require.NoError(t, s.tx.Model(&line).Update("redacted_at", time.Now()).Error)
	raw.Reset()
	_, err = s.write(&raw, fleetEvidenceTestIssuer, time.Now())
	require.NoError(t, err)
	body = decodeFleetEvidenceTestBody(t, raw.Bytes())
	require.True(t, body.targets[0].Redacted)
	require.Nil(t, body.targets[0].TargetToken)
}

func TestFleetEvidenceTenantScopesChildRows(t *testing.T) {
	s := newFleetEvidenceTestSnapshot(t)
	plantForeignFleetEvidence(t, s.tx, s.operation, core.WithTenant(context.Background(), "globex"))
	var raw bytes.Buffer
	_, err := s.write(&raw, fleetEvidenceTestIssuer, time.Now())
	require.NoError(t, err)
	require.NotContains(t, raw.String(), "tenant-b-only")
	body := decodeFleetEvidenceTestBody(t, raw.Bytes())
	require.Len(t, body.contracts, 1)
	require.Len(t, body.targets, 3)
	require.Len(t, body.events, 4)
}

func plantForeignFleetEvidence(t *testing.T, db *gorm.DB, op FleetOperation, other context.Context) {
	t.Helper()
	var original FleetOperationContract
	require.NoError(t, db.Where("operation_id = ?", op.ID).First(&original).Error)
	original.ID, original.TenantId, original.Version, original.ProposedBy = 0, "", 2, "tenant-b-only"
	require.NoError(t, db.WithContext(other).Create(&original).Error)
	require.NoError(t, db.WithContext(other).Create(&FleetOperationLine{
		OperationId: int64(op.ID), Ordinal: op.TargetCount + 1, Posting: "REFUSED", Code: "tenant-b-only",
	}).Error)
	require.NoError(t, db.WithContext(other).Create(&FleetOperationEvent{
		OperationId: int64(op.ID), Kind: "ABORT", At: time.Now(), Reason: "tenant-b-only",
	}).Error)
}

func TestFleetEvidenceSourceLimits(t *testing.T) {
	s := newFleetEvidenceTestSnapshot(t)
	over := s
	over.operation.TargetCount = bulkevidence.MaxTargets + 1
	var raw bytes.Buffer
	_, err := over.write(&raw, fleetEvidenceTestIssuer, time.Now())
	require.ErrorIs(t, err, bulkevidence.ErrLimit)
	require.Empty(t, raw.Bytes(), "reject an oversized target inventory before staging")

	require.NoError(t, s.tx.Model(&FleetOperationContract{}).Where("operation_id = ?", s.operation.ID).
		Update("body", strings.Repeat("x", bulkevidence.MaxRecordSize+1)).Error)
	_, err = s.write(io.Discard, fleetEvidenceTestIssuer, time.Now())
	require.ErrorIs(t, err, bulkevidence.ErrLimit)
}

func TestFleetEvidenceJournalLimit(t *testing.T) {
	s := newFleetEvidenceTestSnapshot(t)
	events, err := s.journalRefs()
	require.NoError(t, err)
	require.NoError(t, s.tx.Exec(`WITH RECURSIVE seq(n) AS (
		SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n < ?
	) INSERT INTO fleet_operation_events (tenant_id, operation_id, at, kind)
	SELECT ?, ?, ?, 'PAUSE' FROM seq`, 50000-len(events), s.tenant, s.operation.ID, s.operation.CreatedAt).Error)
	events, err = s.journalRefs()
	require.NoError(t, err)
	require.Len(t, events, 50000)
	require.NoError(t, s.tx.Create(&FleetOperationEvent{OperationId: int64(s.operation.ID), At: time.Now(), Kind: "PAUSE"}).Error)
	_, err = s.journalRefs()
	require.ErrorIs(t, err, bulkevidence.ErrLimit)
}

func TestFleetEvidenceRetentionAndDispatchEligibility(t *testing.T) {
	s := newFleetEvidenceTestSnapshot(t)
	now := time.Now()
	ready := s
	ready.operation.Dispatch = FleetDispatchReady
	_, err := ready.write(io.Discard, fleetEvidenceTestIssuer, now)
	require.ErrorIs(t, err, ErrFleetEvidenceNotReady)

	openExpired := s
	openExpired.operation.CreatedAt = now.Add(-fleetOpenRetention)
	closedExpired := s
	closedExpired.operation.Evidence = "CLOSED"
	closedExpired.operation.ClosedAt = sql.NullTime{Time: now.Add(-fleetClosedRetention), Valid: true}
	purging := s
	purging.operation.PauseReason = fleetRetentionExpired
	aborted := s
	aborted.operation.Dispatch = FleetDispatchAborted
	for _, expired := range []fleetEvidenceSnapshot{openExpired, closedExpired, purging, aborted} {
		_, err := expired.write(io.Discard, fleetEvidenceTestIssuer, now)
		require.ErrorIs(t, err, ErrFleetEvidencePurged)
	}
	require.NoError(t, s.tx.Model(&FleetOperationLine{}).Where("operation_id = ? AND ordinal = 1", s.operation.ID).
		Update("posting", "POSTED").Error)
	_, err = aborted.write(io.Discard, fleetEvidenceTestIssuer, now)
	require.NoError(t, err)
}

// The advisory lookup the metadata query and the download's first check share. It reads the
// caller's tenant only, answers "not found" as ("", nil) for a token that exists only in
// another tenant, and applies the same eligibility rules the capture applies.
func TestFleetEvidenceStatusIsTenantScopedAndSharesEligibility(t *testing.T) {
	s := newFleetEvidenceTestSnapshot(t)
	ctx := s.tx.Statement.Context
	api := NewApi(&rdb.RdbManager{Database: s.tx})
	foreign := s.operation
	foreign.ID, foreign.TenantId, foreign.Token = 0, "", "only-b"
	require.NoError(t, s.tx.WithContext(core.WithTenant(context.Background(), "globex")).Create(&foreign).Error)

	state, err := api.FleetEvidenceStatus(ctx, s.operation.Token)
	require.NoError(t, err)
	require.Equal(t, FleetEvidenceOpen, state)

	for _, token := range []string{"only-b", "no-such-change"} {
		state, err = api.FleetEvidenceStatus(ctx, token)
		require.NoError(t, err)
		require.Empty(t, state, token)
	}
	// The foreign row is visible from its own tenant, so the absence above is the scope.
	state, err = api.FleetEvidenceStatus(core.WithTenant(context.Background(), "globex"), "only-b")
	require.NoError(t, err)
	require.Equal(t, FleetEvidenceOpen, state)

	require.NoError(t, s.tx.Model(&FleetOperation{}).Where("id = ?", s.operation.ID).
		Update("dispatch", FleetDispatchReady).Error)
	state, err = api.FleetEvidenceStatus(ctx, s.operation.Token)
	require.ErrorIs(t, err, ErrFleetEvidenceNotReady)
	require.Equal(t, FleetEvidenceOpen, state)
}
