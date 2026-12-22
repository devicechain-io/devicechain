// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"bytes"
	"database/sql"
	"math"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

var fixtureHash = bytes.Repeat([]byte{1}, 32)

const insertRequestV20 = `INSERT INTO iam_control_activation_requests
	(tenant_id,incarnation,placement_group,placement_epoch,epoch,revision,request_id,target,
	expected_revision,expected_effective_revision,request_hash,actor,reason,phase,proof_round,
	lease_generation,created_at,updated_at)
	VALUES (?,?,0,0,?,2,?,'SHADOW',0,1,?,'operator','test','PREPARE',1,0,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`

func TestJournalStorageV20(t *testing.T) {
	s, req := activationFixture(t)
	require.NoError(t, rdb.RegisterTenantFence(s.db.Database))
	db := s.sys(t.Context())
	require.NoError(t, db.AutoMigrate(&rdb.PurgedTenant{}))
	// The constraint suite runs the migration literals. Here isolate the
	// storage predicates, including ownership after another worker takes over.
	require.NoError(t, db.Exec(`CREATE TABLE iam_control_activation_requests (
		tenant_id text, incarnation bigint, placement_group integer, placement_epoch bigint,
		epoch bigint, revision bigint, request_id text, target text, expected_revision bigint,
		expected_effective_revision bigint, request_hash blob, actor text, reason text, phase text,
		proof_round bigint, lease_generation bigint, lease_owner text, lease_until datetime,
		created_at datetime, updated_at datetime, finished_at datetime)`).Error)
	key := journalKey{"acme", req.Incarnation, "first"}
	require.NoError(t, db.Exec(insertRequestV20, key.tenant, key.incarnation, 1, key.id, fixtureHash).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		// A hash mismatch also returns errActivationFenced without the guard.
		// A fresh observation is populated only on an actual fence read.
		_, err := replayJournalRequest(tx, key, bytes.Repeat([]byte{2}, 32))
		require.ErrorIs(t, err, errActivationFenced)
		ctx, observed := rdb.ObserveFreshTenantIncarnation(tx.Statement.Context)
		require.NoError(t, rdb.ReadFenceIfEnforced(ctx, tx, key.tenant))
		require.True(t, observed.Known, "nested replay left a clear fence memo")
		return nil
	}))
	checkJournalReplay(t, db, key)
	_, err := replayJournalRequest(s.db.Database.WithContext(t.Context()), key, fixtureHash)
	require.ErrorIs(t, err, core.ErrNoTenant)
	require.NoError(t, db.AutoMigrate(&journalReceipt{}))
	checkLeaseTakeover(t, db, key)
	require.NoError(t, key.request(db).UpdateColumns(map[string]any{
		"finished_at": time.Now(), "phase": "COMPLETE", "lease_generation": 1, "lease_owner": nil, "lease_until": nil,
	}).Error)
	generation, err := claimJournalLease(db, key, "new", 0, time.Minute)
	require.ErrorIs(t, err, errActivationFenced)
	require.Zero(t, generation)
	checkPurgeReplay(t, db, key)
}

// A Connection callback gets a pinned handle. Each statement needs its own
// GORM error state while sharing the underlying SQL connection.
func pinnedJournalExec(conn *gorm.DB, query string, args ...any) error {
	return conn.Session(&gorm.Session{NewDB: true}).Exec(query, args...).Error
}

func TestJournalPinnedErrorIsolation(t *testing.T) {
	s, _ := activationFixture(t)
	require.NoError(t, s.sys(t.Context()).Connection(func(conn *gorm.DB) error {
		require.NoError(t, pinnedJournalExec(conn, "CREATE TEMP TABLE witness (n int UNIQUE CHECK (n > 0))"))
		require.ErrorContains(t, pinnedJournalExec(conn, "INSERT INTO witness VALUES (0)"), "CHECK")
		require.NoError(t, pinnedJournalExec(conn, "INSERT INTO witness VALUES (1)"))
		require.ErrorContains(t, pinnedJournalExec(conn, "INSERT INTO witness VALUES (1)"), "UNIQUE")
		return pinnedJournalExec(conn, "DROP TABLE witness")
	}))
}

func checkPurgeReplay(t *testing.T, db *gorm.DB, key journalKey) {
	t.Helper()
	require.NoError(t, db.Model(&Tenant{}).Where("token = ?", key.tenant).Updates(map[string]any{
		"purge_state": PurgePurging, "purge_epoch": rdb.WallNowExpr(db, time.Now),
	}).Error)
	epoch, err := replayJournalRequest(db, key, fixtureHash)
	require.ErrorIs(t, err, ErrTenantPurging)
	require.Zero(t, epoch)
}

func checkJournalReplay(t *testing.T, db *gorm.DB, key journalKey) {
	t.Helper()
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		epoch, err := replayJournalRequest(tx, key, fixtureHash)
		require.ErrorIs(t, err, errActivationFenced, "nested replay")
		require.Zero(t, epoch)
		return nil
	}))
	epoch, err := replayJournalRequest(db, key, fixtureHash)
	require.NoError(t, err)
	require.EqualValues(t, 1, epoch)
	epoch, err = replayJournalRequest(db, key, bytes.Repeat([]byte{2}, 32))
	require.ErrorIs(t, err, errActivationFenced)
	require.Zero(t, epoch)
	key.incarnation++
	_, err = replayJournalRequest(db, key, fixtureHash)
	require.ErrorIs(t, err, errActivationFenced)
}

func checkLeaseTakeover(t *testing.T, db *gorm.DB, key journalKey) {
	t.Helper()
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := claimJournalLease(tx, key, "old", 0, time.Minute)
		require.ErrorIs(t, err, errActivationFenced, "uncommitted lease")
		return nil
	}))
	lease := func(worker string, generation int64) (int64, error) {
		return claimJournalLease(db, key, worker, generation, time.Minute)
	}
	first, err := lease("old", 0)
	require.NoError(t, err)
	require.EqualValues(t, 1, first)
	now, err := rdb.WallNow(db, time.Now)
	require.NoError(t, err)
	proof := censusReceipt(key, now)
	_, err = lease("new", 0)
	require.ErrorIs(t, err, errActivationFenced)
	_, err = lease("new", first)
	require.ErrorIs(t, err, errActivationFenced, "foreign renewal")
	require.ErrorIs(t, appendJournalReceipt(db, "new", first, proof), errActivationFenced, "foreign writer")
	require.NoError(t, db.Exec("UPDATE iam_control_activation_requests SET lease_until=created_at WHERE tenant_id=?", key.tenant).Error)
	_, err = lease("old", first)
	require.ErrorIs(t, err, errActivationFenced, "expired renewal")
	require.ErrorIs(t, appendJournalReceipt(db, "old", first, proof), errActivationFenced, "expired writer")
	second, err := lease("new", 0)
	require.NoError(t, err)
	require.EqualValues(t, 2, second)
	_, err = lease("old", second)
	require.ErrorIs(t, err, errActivationFenced, "previous owner with live generation")
	require.ErrorIs(t, appendJournalReceipt(db, "old", second, proof), errActivationFenced)
	_, err = lease("new", first)
	require.ErrorIs(t, err, errActivationFenced, "stale generation after takeover")
	require.ErrorIs(t, appendJournalReceipt(db, "new", first, proof), errActivationFenced)
	generation, err := lease("new", second)
	require.NoError(t, err)
	require.Equal(t, second, generation)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		require.ErrorIs(t, appendJournalReceipt(tx, "new", second, proof), errActivationFenced, "inherited snapshot")
		return nil
	}))
	checkReceiptReplay(t, db, proof, generation)
	require.NoError(t, db.Exec("UPDATE iam_control_activation_requests SET lease_generation=?, lease_until=created_at WHERE tenant_id=?", int64(math.MaxInt64), key.tenant).Error)
	_, err = lease("new", 0)
	require.ErrorIs(t, err, errActivationFenced)
	checkJournalReplay(t, db, key)
}

func checkReceiptReplay(t *testing.T, db *gorm.DB, proof controljournal.ActivationReceipt, live int64) {
	t.Helper()
	add := func(p controljournal.ActivationReceipt) error { return appendJournalReceipt(db, "new", live, p) }
	require.NoError(t, add(proof))
	require.NoError(t, add(proof))
	for name, change := range map[string]func(*controljournal.ActivationReceipt){
		"zero observation": func(p *controljournal.ActivationReceipt) { p.ObservedAt = time.Time{} },
		"observation":      func(p *controljournal.ActivationReceipt) { p.ObservedAt = p.ObservedAt.Add(-time.Second) },
		"expiry":           func(p *controljournal.ActivationReceipt) { until := p.ObservedAt.Add(time.Hour); p.ValidUntil = &until },
		"evidence":         func(p *controljournal.ActivationReceipt) { p.Evidence = []byte("different") },
		"round":            func(p *controljournal.ActivationReceipt) { p.ProofRound++ },
	} {
		conflict := proof
		change(&conflict)
		require.ErrorIs(t, add(conflict), errActivationFenced, name)
	}
	var stored []journalReceipt
	require.NoError(t, db.Find(&stored).Error)
	require.Len(t, stored, 1)
	require.Equal(t, []byte("census"), stored[0].Evidence)

	// A valid UM envelope always has a nil erasure epoch. Only the SQLite
	// fixture permits a corrupt stored value to exercise the IS NULL predicate.
	if db.Dialector.Name() == "sqlite" {
		require.NoError(t, db.Model(&journalReceipt{}).Where("tenant_id = ?", proof.TenantId).UpdateColumn("erasure_epoch", 0).Error)
		require.ErrorIs(t, add(proof), errActivationFenced, "stored zero replayed as NULL")
		require.NoError(t, db.Model(&journalReceipt{}).Where("tenant_id = ?", proof.TenantId).UpdateColumn("erasure_epoch", nil).Error)
	}

	zero, one := int64(0), int64(1)
	stage := proof
	stage.Owner, stage.Kind, stage.ErasureEpoch = "device-management", "STAGED", &zero
	stage.Evidence = []byte("stage")
	bad := stage
	bad.ObservedAt = time.Time{}
	require.ErrorIs(t, add(bad), errActivationFenced, "zero first observation")
	bad = stage
	bad.PlacementEpoch++
	require.ErrorIs(t, add(bad), errActivationFenced, "wrong placement")
	bad = stage
	bad.ObservedAt = stage.ObservedAt.Add(-time.Minute)
	bad.ValidUntil = &stage.ObservedAt
	require.ErrorIs(t, add(bad), errActivationFenced, "expired proof")
	stage.CensusHash = bytes.Repeat([]byte{2}, 32)
	require.ErrorIs(t, add(stage), errActivationFenced, "mixed census in one round")
	require.NoError(t, add(proof))
	require.NoError(t, db.Exec("UPDATE iam_control_activation_requests SET proof_round=2 WHERE tenant_id=?", proof.TenantId).Error)
	stage.ProofRound++
	require.NoError(t, add(stage), "new round may change census")
	require.NoError(t, add(stage))
	bad = stage
	bad.ErasureEpoch = &one
	require.True(t, bad.ValidShape())
	require.ErrorIs(t, add(bad), errActivationFenced, "stored zero replayed as one")
	bad.ErasureEpoch = nil
	require.ErrorIs(t, add(bad), errActivationFenced, "missing owner erasure epoch")

	until := stage.ObservedAt.Add(time.Hour)
	stage.Owner, stage.ErasureEpoch, stage.ValidUntil = "command-delivery", &one, &until
	require.NoError(t, add(stage))
	require.NoError(t, add(stage))
	bad = stage
	bad.ErasureEpoch = &zero
	require.True(t, bad.ValidShape())
	require.ErrorIs(t, add(bad), errActivationFenced, "stored one replayed as zero")
	bad = stage
	bad.ValidUntil = nil
	require.True(t, bad.ValidShape())
	require.ErrorIs(t, add(bad), errActivationFenced, "stored expiry replayed as NULL")
	require.ErrorIs(t, add(proof), errActivationFenced, "old round replay")
	proof.ProofRound++
	require.ErrorIs(t, add(proof), errActivationFenced, "late census must match the first receipt")
	proof.CensusHash = stage.CensusHash
	require.NoError(t, add(proof))
}

func censusReceipt(key journalKey, now time.Time) controljournal.ActivationReceipt {
	return controljournal.ActivationReceipt{
		ActivationProof: controljournal.ActivationProof{
			ActivationBinding: controljournal.ActivationBinding{
				TenantId: key.tenant, Incarnation: key.incarnation, RequestID: key.id,
				Epoch: 1, Revision: 2, Target: "SHADOW",
			},
			ProofRound: 1, CensusHash: fixtureHash,
		},
		Owner: controljournal.UserManagement, Kind: controljournal.ReceiptCensus, Subject: controljournal.StoreSubject,
		Evidence: []byte("census"), ObservedAt: now.Truncate(time.Microsecond),
	}
}

// Record isolation before the missing request table stops each operation.
func TestJournalSnapshot(t *testing.T) {
	s, req := activationFixture(t)
	db := s.db.Database
	sqlDB, err := db.DB()
	require.NoError(t, err)
	pool := &activationPool{DB: sqlDB}
	db.Dialector = activationPostgres{db.Dialector}
	db.ConnPool, db.Statement.ConnPool = pool, pool
	key := journalKey{req.TenantId, req.Incarnation, "first"}
	_, err = replayJournalRequest(s.sys(t.Context()), key, fixtureHash)
	require.Error(t, err)
	require.Equal(t, sql.LevelReadCommitted, pool.isolation)
	pool.isolation = sql.LevelDefault
	_, err = claimJournalLease(s.sys(t.Context()), key, "new", 0, time.Minute)
	require.Error(t, err)
	require.Equal(t, sql.LevelReadCommitted, pool.isolation)
	pool.isolation = sql.LevelDefault
	proof := censusReceipt(key, time.Now())
	require.Error(t, appendJournalReceipt(s.sys(t.Context()), "new", 1, proof))
	require.Equal(t, sql.LevelReadCommitted, pool.isolation)
}
