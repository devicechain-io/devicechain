// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/partition"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// signedFloorReader answers each tenant with its floor and its own continuity statement.
type signedFloorReader struct {
	ControlEvidenceReader
	key     ed25519.PrivateKey
	facts   map[string]control.ClaimFloor
	proofs  map[string][]byte
	mirrors map[string]partition.Table
	reads   *atomic.Int32
	// evidence replaces what a read returns with the floor, when not nil.
	evidence func(ctx context.Context, tenant string) context.Context
}

func (r *signedFloorReader) withProof(ctx context.Context, tenant string) context.Context {
	return controljournal.WithContinuity(ctx, "instance", func() partition.Table {
		return r.mirrors[tenant]
	}, func(string) (ed25519.PublicKey, error) { return r.key.Public().(ed25519.PublicKey), nil }, r.proofs[tenant])
}

func (r *signedFloorReader) ReadControlFloor(context.Context) (control.ClaimFloor, error) {
	return control.ClaimFloor{}, errors.New("the continuity-aware read was not used")
}

func (r *signedFloorReader) ReadControlFloorWithContinuity(ctx context.Context) (control.ClaimFloor, context.Context, error) {
	r.reads.Add(1)
	tenant, _ := core.TenantFromContext(ctx)
	if r.evidence != nil {
		return r.facts[tenant], r.evidence(ctx, tenant), nil
	}
	return r.facts[tenant], r.withProof(ctx, tenant), nil
}

func (r *signedFloorReader) sign(t *testing.T, s controljournal.Continuity) {
	t.Helper()
	raw, err := s.Encode()
	require.NoError(t, err)
	r.proofs[s.TenantId], err = controljournal.SignActivationEvidence(controljournal.PurposeContinuity, r.key, raw)
	require.NoError(t, err)
}

// signedFloors gives every tenant an ENFORCE policy, a completed purge, a stored identity at
// a placement of its own, and a floor and statement that match them. The live generation is
// ahead of every stored placement.
func signedFloors(t *testing.T, api *Api, tenants []string, now time.Time) (*signedFloorReader, map[string]controljournal.Continuity) {
	t.Helper()
	db := api.RDB.DB(core.WithSystemContext(t.Context()))
	reader := &signedFloorReader{
		ControlEvidenceReader: api.ControlEvidence,
		key:                   ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize)),
		facts:                 make(map[string]control.ClaimFloor),
		proofs:                make(map[string][]byte),
		mirrors:               make(map[string]partition.Table),
		reads:                 new(atomic.Int32),
	}
	api.ControlEvidence = reader
	require.NoError(t, db.Exec("DELETE FROM command_control_floors").Error)
	statements := make(map[string]controljournal.Continuity)
	for i, tenant := range tenants {
		require.NoError(t, db.Exec("DELETE FROM control_admission_policies WHERE tenant_id = ?", tenant).Error)
		require.NoError(t, db.Exec(`INSERT INTO control_admission_policies (tenant_id, requested, effective, revision, activation_epoch)
			VALUES (?, 'ENFORCE', 'ENFORCE', 3, 17)`, tenant).Error)
		completed := now.Add(-time.Duration(i+1) * time.Hour)
		erasure, pin := completed.UnixMicro(), int64(i+1)
		require.NoError(t, db.Create(&rdb.PurgedTenant{Token: tenant, Epoch: completed, PlantedAt: completed, CompletedAt: &completed}).Error)
		binding := controljournal.ActivationBinding{TenantId: tenant, Incarnation: 1, Epoch: 17, Revision: 3,
			RequestID: "17", Target: control.ModeEnforce, PlacementEpoch: pin}
		stored := binding
		stored.ErasureEpoch = &erasure
		require.NoError(t, db.Where("tenant_id = ?", tenant).Delete(&commandIdentity{}).Error)
		require.NoError(t, db.Create(&commandIdentity{ActivationBinding: stored, BindingHash: make([]byte, 32),
			State: controljournal.OwnerReleased, PreparedAt: now, CommittedAt: &now, ReleasedAt: &now}).Error)
		table := partition.NewTable(1)
		table.Generation = dispatchFloorPage + 2
		s := controljournal.Continuity{
			ActivationProof: controljournal.ActivationProof{ActivationBinding: binding, ProofRound: 1, CensusHash: make([]byte, 32)},
			Instance:        "instance", FirstEpoch: 17, FromGeneration: pin, Generation: table.Generation,
			IssuedAt: now, Deadline: now.Add(20 * time.Second),
			Floors: &controljournal.ErasureFloors{Device: int64(100 + i), Command: erasure},
		}
		statements[tenant] = s
		reader.sign(t, s)
		reader.mirrors[tenant] = table
		reader.facts[tenant] = control.ClaimFloor{Tenant: tenant, Presence: control.FloorPresent, Generation: 9,
			Placement: table.Generation, Incarnation: s.Floors.Device, ObservedAt: now}
	}
	return reader, statements
}

func signedFloorTenants(n int) []string {
	tenants := []string{"acme", "peer"}
	for len(tenants) < n {
		tenants = append(tenants, fmt.Sprintf("tenant-%02d", len(tenants)))
	}
	return tenants[:n]
}

func TestEnforcingFloorBatchTenantContinuity(t *testing.T) {
	checkSignedFloorBatch(t, signedFloorTenants(2))
}

func TestEnforcingFloorBatchFullPage(t *testing.T) {
	checkSignedFloorBatch(t, signedFloorTenants(dispatchFloorPage))
}

func TestEnforcingFloorBatchBeyondOnePage(t *testing.T) {
	checkSignedFloorBatch(t, signedFloorTenants(dispatchFloorPage+1))
}

func checkSignedFloorBatch(t *testing.T, tenants []string) {
	t.Helper()
	api, ctx := commandActivationFixture(t)
	scaleJournal(t, api)
	db := api.RDB.DB(core.WithSystemContext(ctx))
	now := time.Now().UTC().Truncate(time.Microsecond)
	api.dispatchNow = func() time.Time { return now }
	reader, statements := signedFloors(t, api, tenants, now)
	peer := statements["peer"]
	var scan controlFloorScan
	again := func() []commandControlFloor {
		t.Helper()
		// An ambient statement for acme cannot stand in for the other reads.
		require.NoError(t, api.syncEnforcingFloors(reader.withProof(t.Context(), "acme"), 0, &scan))
		var rows []commandControlFloor
		require.NoError(t, db.Order("tenant_id").Find(&rows).Error)
		return rows
	}
	pass := func() []commandControlFloor {
		t.Helper()
		require.NoError(t, db.Exec("DELETE FROM command_control_floors").Error)
		return again()
	}
	rows := pass()
	require.Len(t, rows, len(tenants), "every signed tenant observation must persist")
	for i, row := range rows {
		require.Equal(t, tenants[i], row.TenantId)
		require.EqualValues(t, i+1, row.PlacementEpoch)
		require.Equal(t, now.Add(-time.Duration(i+1)*time.Hour).UnixMicro(), row.Incarnation)
		require.EqualValues(t, 100+i, row.SourceEpoch)
	}
	require.Empty(t, scan.failed.at)

	// The stored identities find those rows: nobody is due again before they age.
	require.EqualValues(t, len(tenants), reader.reads.Load())
	again()
	require.EqualValues(t, len(tenants), reader.reads.Load(), "a floor that was just stored was read again")
	now = now.Add(dispatchFloorInterval)
	for tenant, fact := range reader.facts {
		fact.ObservedAt = now
		reader.facts[tenant] = fact
	}
	rows = again()
	require.EqualValues(t, 2*len(tenants), reader.reads.Load())
	require.Len(t, rows, len(tenants), "a refresh replaces the row")
	for _, row := range rows {
		require.True(t, row.ObservedAt.Equal(now))
	}

	peer.IssuedAt, peer.Deadline = now.Add(-20*time.Second), now.Add(-2*time.Second)
	reader.sign(t, peer)
	rows = pass()
	require.Equal(t, map[string]int{"peer": scan.failed.tick}, scan.failed.at)
	require.Len(t, rows, len(tenants)-1)
	require.Equal(t, "acme", rows[0].TenantId)
	for _, row := range rows {
		require.NotEqual(t, "peer", row.TenantId)
	}

	mirror := reader.mirrors["acme"]
	mirror.Generation++
	reader.mirrors["acme"] = mirror
	require.Len(t, pass(), len(tenants)-2)
	require.Equal(t, map[string]int{"peer": scan.failed.tick, "acme": scan.failed.tick}, scan.failed.at)

	// A fresh statement still cannot certify a different source or local purge.
	peer.IssuedAt, peer.Deadline = statements["peer"].IssuedAt, statements["peer"].Deadline
	for _, floors := range []controljournal.ErasureFloors{
		{Device: peer.Floors.Device + 1, Command: peer.Floors.Command},
		{Device: peer.Floors.Device, Command: peer.Floors.Command + 1},
	} {
		peer.Floors = &floors
		reader.sign(t, peer)
		require.Len(t, pass(), len(tenants)-2)
		require.True(t, scan.failed.failedNow("peer"))
	}
}

// A continuity-aware read that does not prove its own tenant's floor stores nothing.
func TestEnforcingFloorBatchNeedsTheTenantsOwnEvidence(t *testing.T) {
	for _, tc := range []struct {
		name     string
		evidence func(*signedFloorReader, controljournal.Continuity) func(context.Context, string) context.Context
		stored   int
	}{
		{"its own statement", func(r *signedFloorReader, _ controljournal.Continuity) func(context.Context, string) context.Context {
			return r.withProof
		}, 1},
		{"no evidence", func(*signedFloorReader, controljournal.Continuity) func(context.Context, string) context.Context {
			return func(context.Context, string) context.Context { return nil }
		}, 0},
		{"no continuity", func(*signedFloorReader, controljournal.Continuity) func(context.Context, string) context.Context {
			return func(ctx context.Context, _ string) context.Context { return ctx }
		}, 0},
		{"another tenant's statement", func(r *signedFloorReader, s controljournal.Continuity) func(context.Context, string) context.Context {
			s.TenantId = "peer" // Every coordinate still matches acme.
			r.sign(t, s)
			r.mirrors["peer"] = r.mirrors["acme"]
			return func(ctx context.Context, _ string) context.Context { return r.withProof(ctx, "peer") }
		}, 0},
		{"discovery only", func(r *signedFloorReader, s controljournal.Continuity) func(context.Context, string) context.Context {
			s.Floors = nil
			r.sign(t, s)
			return r.withProof
		}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api, ctx := commandActivationFixture(t)
			scaleJournal(t, api)
			reader, statements := signedFloors(t, api, signedFloorTenants(1), time.Now().UTC().Truncate(time.Microsecond))
			// Without continuity the physical placement is the route. Name that one, so
			// that nothing but the missing evidence can refuse the floor.
			fact := reader.facts["acme"]
			if tc.name == "no evidence" || tc.name == "no continuity" {
				fact.Placement = api.RDB.EvidencePlacementOf(core.WithTenant(ctx, "acme")).Generation
				reader.facts["acme"] = fact
			}
			reader.evidence = tc.evidence(reader, statements["acme"])
			var scan controlFloorScan
			require.NoError(t, api.syncEnforcingFloors(t.Context(), 0, &scan))
			var rows int64
			require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).Model(&commandControlFloor{}).Count(&rows).Error)
			require.EqualValues(t, tc.stored, rows)
			require.Equal(t, tc.stored == 0, scan.failed.failedNow("acme"))
		})
	}
}

// The production reader carries no evidence yet. A floor it reads for another placement is
// a refusal: the tenant is still overdue, and goes behind the others.
func TestEnforcingFloorLegacyReaderRanksARefusal(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	scaleJournal(t, api)
	db := api.RDB.DB(core.WithSystemContext(ctx))
	require.NoError(t, db.Exec("DELETE FROM command_control_floors").Error)
	var placement uint64 = 1
	api.ControlEvidence = floorScaleReader{api.ControlEvidence, func(context.Context) (control.ClaimFloor, error) {
		return control.ClaimFloor{Tenant: "acme", Presence: control.FloorPresent, Generation: 7, Placement: placement, ObservedAt: time.Now()}, nil
	}}
	var scan controlFloorScan
	var rows int64
	require.NoError(t, api.syncEnforcingFloors(t.Context(), 0, &scan), "a refused floor is no page error")
	require.NoError(t, db.Model(&commandControlFloor{}).Count(&rows).Error)
	require.Zero(t, rows)
	require.True(t, scan.failed.failedNow("acme"))
	placement = 0
	require.NoError(t, api.syncEnforcingFloors(t.Context(), 0, &scan))
	require.NoError(t, db.Model(&commandControlFloor{}).Count(&rows).Error)
	require.EqualValues(t, 1, rows)
	require.Empty(t, scan.failed.at)
}

// A stored floor that is ahead of the observation keeps its row, and the tenant its rank.
func TestEnforcingFloorSupersededIsNoSuccess(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	for name, ahead := range map[string]commandControlFloor{
		"generation": {Generation: 8, ObservedAt: now.Add(-time.Minute)},
		"coverage":   {Generation: 7, CoverageEpoch: 1, ObservedAt: now.Add(-time.Minute)},
		"source":     {Generation: 1, SourceEpoch: 1, ObservedAt: now.Add(-time.Minute)},
		"observed":   {Generation: 7, ObservedAt: now.Add(time.Second)},
	} {
		t.Run(name, func(t *testing.T) {
			api, ctx := commandActivationFixture(t)
			scaleJournal(t, api)
			db := api.RDB.DB(core.WithSystemContext(ctx))
			require.NoError(t, db.Exec("DELETE FROM command_control_floors").Error)
			require.NoError(t, db.Exec("INSERT INTO control_admission_policies (tenant_id, effective, revision, activation_epoch) VALUES ('peer', 'ENFORCE', 3, 17)").Error)
			ahead.TenantId, ahead.Presence = "acme", control.FloorPresent
			require.NoError(t, db.Create(&ahead).Error)
			api.ControlEvidence = heldClockReader{clock: &now}
			scan := controlFloorScan{failed: failedTurns{tick: 1, at: map[string]int{"acme": 1, "peer": 1}}}
			require.NoError(t, api.syncEnforcingFloors(t.Context(), 0, &scan))
			require.Equal(t, map[string]int{"acme": 2}, scan.failed.at)
			var stored commandControlFloor
			require.NoError(t, db.Where("tenant_id = 'acme'").Take(&stored).Error)
			require.True(t, stored.sameVersion(ahead))
			require.Nil(t, stored.SyncedAt)
		})
	}
}

// floorBatchMock expects everything that a batch asks before its first clock reading.
func floorBatchMock(t *testing.T) (*Api, *gorm.DB, sqlmock.Sqlmock) {
	t.Helper()
	db, mock := commandUsageDB(t)
	api := NewApi(&rdb.RdbManager{Database: db})
	api.commandBoundary = func(*controljournal.Row, control.Activation, control.PolicyStamp) control.Action {
		return control.ActionDefer
	}
	mock.ExpectBegin()
	mock.ExpectExec("LOCK TABLE purged_tenants").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("SELECT .*purged_tenants").WillReturnRows(sqlmock.NewRows([]string{"token"}))
	mock.ExpectExec("SET LOCAL lock_timeout").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("WITH available AS .*SKIP LOCKED").WillReturnRows(sqlmock.NewRows([]string{"tenant_id"}))
	return api, db.WithContext(core.WithSystemContext(t.Context())), mock
}

// The clock is read after the row locks and again after the upsert, once each for a page.
func TestEnforcingFloorBatchClockAfterLocks(t *testing.T) {
	api, db, mock := floorBatchMock(t)
	tenants := make([]string, dispatchFloorPage)
	facts := make([]floorObservation, len(tenants))
	outcomes := make([]floorOutcome, len(tenants))
	now := time.Now().UTC()
	for i := range tenants {
		tenants[i] = fmt.Sprintf("tenant-%02d", i)
		facts[i].fact = control.ClaimFloor{Tenant: tenants[i], Presence: control.FloorAbsent, ObservedAt: now}
		outcomes[i] = floorRead
	}
	clock := func() {
		mock.ExpectQuery("SELECT clock_timestamp").WillReturnRows(sqlmock.NewRows([]string{"now"}).AddRow(now))
	}
	clock()
	mock.ExpectExec("SAVEPOINT").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("SAVEPOINT").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("INSERT INTO .*command_control_floors").WillReturnResult(sqlmock.NewResult(0, dispatchFloorPage))
	clock()
	mock.ExpectCommit()
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return api.writeFloorBatch(tx.Statement.Context, tx, 0, tenants, facts, outcomes)
	}))
	require.NoError(t, mock.ExpectationsWereMet())
	for _, outcome := range outcomes {
		require.Equal(t, floorStored, outcome)
	}
}

// Without a clock nothing can be judged: the page fails, and no tenant is refused for it.
func TestEnforcingFloorBatchClockErrorFailsThePage(t *testing.T) {
	api, db, mock := floorBatchMock(t)
	lost := errors.New("connection lost")
	mock.ExpectQuery("SELECT clock_timestamp").WillReturnError(lost)
	mock.ExpectRollback()
	outcomes := []floorOutcome{floorRead}
	facts := []floorObservation{{fact: control.ClaimFloor{Tenant: "acme", Presence: control.FloorAbsent, ObservedAt: time.Now()}}}
	require.ErrorIs(t, db.Transaction(func(tx *gorm.DB) error {
		return api.writeFloorBatch(tx.Statement.Context, tx, 0, []string{"acme"}, facts, outcomes)
	}), lost)
	require.Equal(t, []floorOutcome{floorRead}, outcomes)
	require.NoError(t, mock.ExpectationsWereMet())
}

// A broker fact names the live generation. The signed route judges it, not the physical one.
func TestSettleControlFloorFollowsTheSignedRoute(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	scaleJournal(t, api)
	reader, statements := signedFloors(t, api, signedFloorTenants(1), time.Now().UTC().Truncate(time.Microsecond))
	tctx := core.WithTenant(ctx, "acme")
	fact := reader.facts["acme"]
	require.NotEqual(t, api.RDB.EvidencePlacementOf(tctx).Generation, fact.Placement)
	stored := func() (rows []commandControlFloor) {
		t.Helper()
		require.NoError(t, api.RDB.DB(tctx).Find(&rows).Error)
		return rows
	}

	require.True(t, api.SettleControlFloor(tctx, fact), "without a statement it is another placement's")
	require.Empty(t, stored())
	lapsed := statements["acme"]
	lapsed.IssuedAt, lapsed.Deadline = lapsed.IssuedAt.Add(-20*time.Second), lapsed.IssuedAt.Add(-time.Second)
	reader.sign(t, lapsed)
	require.False(t, api.SettleControlFloor(reader.withProof(tctx, "acme"), fact), "a lapsed statement judges nothing")
	require.Empty(t, stored())
	reader.sign(t, statements["acme"])
	require.True(t, api.SettleControlFloor(reader.withProof(tctx, "acme"), fact))
	rows := stored()
	require.Len(t, rows, 1)
	require.EqualValues(t, 1, rows[0].PlacementEpoch)
	require.EqualValues(t, 9, rows[0].Generation)

	// With enforcement off, only the physical placement counts.
	api.commandBoundary = nil
	fact.Generation = 10
	require.True(t, api.SettleControlFloor(reader.withProof(tctx, "acme"), fact))
	require.EqualValues(t, 9, stored()[0].Generation)
}
