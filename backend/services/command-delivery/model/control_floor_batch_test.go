// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/ed25519"
	"fmt"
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

type signedFloorReader struct {
	ControlEvidenceReader
	facts   map[string]control.ClaimFloor
	proofs  map[string][]byte
	mirrors map[string]partition.Table
	live    controljournal.KeyLookup
}

func (r signedFloorReader) withProof(ctx context.Context, tenant string) context.Context {
	return controljournal.WithContinuity(ctx, "instance", func() partition.Table {
		return r.mirrors[tenant]
	}, r.live, r.proofs[tenant])
}

func (r signedFloorReader) ReadControlFloor(ctx context.Context) (control.ClaimFloor, error) {
	fact, _, err := r.ReadControlFloorWithContinuity(ctx)
	return fact, err
}

func (r signedFloorReader) ReadControlFloorWithContinuity(ctx context.Context) (control.ClaimFloor, context.Context, error) {
	tenant, _ := core.TenantFromContext(ctx)
	return r.facts[tenant], r.withProof(ctx, tenant), nil
}

func TestEnforcingFloorBatchTenantContinuity(t *testing.T) {
	checkSignedFloorBatch(t, []string{"acme", "peer"})
}

func TestEnforcingFloorBatchFullPage(t *testing.T) {
	tenants := []string{"acme", "peer"}
	for len(tenants) < dispatchFloorPage {
		tenants = append(tenants, fmt.Sprintf("tenant-%02d", len(tenants)))
	}
	checkSignedFloorBatch(t, tenants)
}

func checkSignedFloorBatch(t *testing.T, tenants []string) {
	t.Helper()
	api, ctx := commandActivationFixture(t)
	scaleJournal(t, api)
	db := api.RDB.DB(core.WithSystemContext(ctx))
	now := time.Now().UTC().Truncate(time.Microsecond)
	key := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	reader := signedFloorReader{
		ControlEvidenceReader: api.ControlEvidence,
		facts:                 make(map[string]control.ClaimFloor),
		proofs:                make(map[string][]byte),
		mirrors:               make(map[string]partition.Table),
		live:                  func(string) (ed25519.PublicKey, error) { return key.Public().(ed25519.PublicKey), nil },
	}
	api.ControlEvidence = reader
	sign := func(s controljournal.Continuity) []byte {
		t.Helper()
		raw, err := s.Encode()
		require.NoError(t, err)
		evidence, err := controljournal.SignActivationEvidence(controljournal.PurposeContinuity, key, raw)
		require.NoError(t, err)
		return evidence
	}
	var peer controljournal.Continuity
	for i, tenant := range tenants {
		if i != 0 {
			require.NoError(t, db.Exec("INSERT INTO control_admission_policies (tenant_id, effective, revision, activation_epoch) VALUES (?, 'ENFORCE', 3, 17)", tenant).Error)
		}
		completed := now.Add(-time.Duration(i+1) * time.Hour)
		require.NoError(t, db.Create(&rdb.PurgedTenant{Token: tenant, Epoch: completed, PlantedAt: completed, CompletedAt: &completed}).Error)
		pin := int64(i + 1)
		device := int64(100 + i)
		table := partition.NewTable(1)
		table.Generation = dispatchFloorPage + 1
		s := controljournal.Continuity{
			ActivationProof: controljournal.ActivationProof{
				ActivationBinding: controljournal.ActivationBinding{TenantId: tenant, Incarnation: 1, Epoch: 17,
					Revision: 3, RequestID: "17", Target: control.ModeEnforce, PlacementEpoch: pin},
				ProofRound: 1, CensusHash: make([]byte, 32),
			},
			Instance: "instance", FirstEpoch: 17, FromGeneration: pin, Generation: table.Generation,
			IssuedAt: now, Deadline: now.Add(20 * time.Second),
			Floors: &controljournal.ErasureFloors{Device: device, Command: completed.UnixMicro()},
		}
		if tenant == "peer" {
			peer = s
		}
		reader.proofs[tenant] = sign(s)
		reader.mirrors[tenant] = table
		reader.facts[tenant] = control.ClaimFloor{Tenant: tenant, Presence: control.FloorPresent, Generation: 9,
			Placement: table.Generation, Incarnation: device, ObservedAt: now}
	}
	var scan controlFloorScan
	pass := func() []commandControlFloor {
		t.Helper()
		require.NoError(t, db.Exec("DELETE FROM command_control_floors").Error)
		// An ambient statement for acme cannot stand in for the other reads.
		require.NoError(t, api.syncEnforcingFloors(reader.withProof(t.Context(), "acme"), 0, &scan))
		var rows []commandControlFloor
		require.NoError(t, db.Order("tenant_id").Find(&rows).Error)
		return rows
	}
	rows := pass()
	require.Len(t, rows, len(tenants), "both signed tenant observations must persist in one batch")
	for i, row := range rows {
		require.Equal(t, tenants[i], row.TenantId)
		require.EqualValues(t, i+1, row.PlacementEpoch)
		require.Equal(t, now.Add(-time.Duration(i+1)*time.Hour).UnixMicro(), row.Incarnation)
		require.EqualValues(t, 100+i, row.SourceEpoch)
	}
	require.Empty(t, scan.failed.at)

	peer.IssuedAt, peer.Deadline = now.Add(-20*time.Second), now.Add(-time.Second)
	reader.proofs["peer"] = sign(peer)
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
	peer.IssuedAt, peer.Deadline = now, now.Add(20*time.Second)
	for _, floors := range []controljournal.ErasureFloors{
		{Device: peer.Floors.Device + 1, Command: peer.Floors.Command},
		{Device: peer.Floors.Device, Command: peer.Floors.Command + 1},
	} {
		peer.Floors = &floors
		reader.proofs["peer"] = sign(peer)
		require.Len(t, pass(), len(tenants)-2)
		require.True(t, scan.failed.failedNow("peer"))
	}
}

func TestEnforcingFloorBatchClockAfterLocks(t *testing.T) {
	db, mock := commandUsageDB(t)
	api := NewApi(&rdb.RdbManager{Database: db})
	api.commandBoundary = func(*controljournal.Row, control.Activation, control.PolicyStamp) control.Action {
		return control.ActionDefer
	}
	ctx := core.WithSystemContext(t.Context())
	tenants := make([]string, dispatchFloorPage)
	facts := make([]floorObservation, len(tenants))
	now := time.Now().UTC()
	for i := range tenants {
		tenants[i] = fmt.Sprintf("tenant-%02d", i)
		facts[i].fact = control.ClaimFloor{Tenant: tenants[i], Presence: control.FloorAbsent, ObservedAt: now}
	}
	mock.ExpectBegin()
	mock.ExpectExec("LOCK TABLE purged_tenants").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("SELECT .*purged_tenants").WillReturnRows(sqlmock.NewRows([]string{"token"}))
	mock.ExpectExec("SET LOCAL lock_timeout").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("WITH available AS .*SKIP LOCKED").WillReturnRows(sqlmock.NewRows([]string{"tenant_id"}))
	mock.ExpectQuery("SELECT clock_timestamp").WillReturnRows(sqlmock.NewRows([]string{"now"}).AddRow(now))
	mock.ExpectExec("SAVEPOINT").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("INSERT INTO .*command_control_floors").WillReturnResult(sqlmock.NewResult(0, dispatchFloorPage))
	mock.ExpectCommit()
	require.NoError(t, db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		refused, err := api.writeFloorBatch(ctx, tx, 0, tenants, facts)
		require.Empty(t, refused)
		return err
	}))
	require.NoError(t, mock.ExpectationsWereMet())
}
