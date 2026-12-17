// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"bytes"
	"math"
	"testing"
	"time"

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
	db := s.sys(t.Context())
	// The constraint suite runs the migration literals. Here isolate the
	// storage predicates, including the same worker reacquiring its own lease.
	require.NoError(t, db.Exec(`CREATE TABLE iam_control_activation_requests (
		tenant_id text, incarnation bigint, placement_group integer, placement_epoch bigint,
		epoch bigint, revision bigint, request_id text, target text, expected_revision bigint,
		expected_effective_revision bigint, request_hash blob, actor text, reason text, phase text,
		proof_round bigint, lease_generation bigint, lease_owner text, lease_until datetime,
		created_at datetime, updated_at datetime, finished_at datetime)`).Error)
	key := journalKey{"acme", req.Incarnation, "first"}
	require.NoError(t, db.Exec(insertRequestV20, key.tenant, key.incarnation, 1, key.id, fixtureHash).Error)
	checkJournalReplay(t, db, key)
	_, err := replayJournalRequest(s.db.Database.WithContext(t.Context()), key, fixtureHash)
	require.ErrorIs(t, err, core.ErrNoTenant)
	require.NoError(t, db.AutoMigrate(&journalReceipt{}))
	checkLeaseTakeover(t, db, key)
}

func checkJournalReplay(t *testing.T, db *gorm.DB, key journalKey) {
	t.Helper()
	epoch, err := replayJournalRequest(db, key, fixtureHash)
	require.NoError(t, err)
	require.EqualValues(t, 1, epoch)
	epoch, err = replayJournalRequest(db, key, bytes.Repeat([]byte{2}, 32))
	require.ErrorIs(t, err, errActivationFenced)
	require.Zero(t, epoch)
	key.incarnation++
	_, err = replayJournalRequest(db, key, fixtureHash)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func checkLeaseTakeover(t *testing.T, db *gorm.DB, key journalKey) {
	t.Helper()
	lease := func(generation int64) (int64, error) {
		return claimJournalLease(db, key, "worker", generation, time.Minute)
	}
	first, err := lease(0)
	require.NoError(t, err)
	require.EqualValues(t, 1, first)
	_, err = lease(0)
	require.ErrorIs(t, err, errActivationFenced)
	require.NoError(t, db.Exec("UPDATE iam_control_activation_requests SET lease_until=created_at WHERE tenant_id=?", key.tenant).Error)
	_, err = lease(first)
	require.ErrorIs(t, err, errActivationFenced, "expired renewal")
	second, err := lease(0)
	require.NoError(t, err)
	require.EqualValues(t, 2, second)
	checkReceiptReplay(t, db, key, first, second)
	_, err = lease(first)
	require.ErrorIs(t, err, errActivationFenced, "stale generation after takeover")
	generation, err := lease(second)
	require.NoError(t, err)
	require.Equal(t, second, generation)
	require.NoError(t, db.Exec("UPDATE iam_control_activation_requests SET lease_generation=?, lease_until=created_at WHERE tenant_id=?", int64(math.MaxInt64), key.tenant).Error)
	_, err = lease(0)
	require.ErrorIs(t, err, errActivationFenced)
	checkJournalReplay(t, db, key)
}

func checkReceiptReplay(t *testing.T, db *gorm.DB, key journalKey, stale, live int64) {
	t.Helper()
	now, err := rdb.WallNow(db, time.Now)
	require.NoError(t, err)
	proof := journalReceipt{
		TenantId: key.tenant, Incarnation: key.incarnation, RequestID: key.id,
		Epoch: 1, Revision: 2, Target: "SHADOW", ProofRound: 1,
		Owner: "user-management", Kind: "CENSUS", Subject: "store",
		CensusHash: fixtureHash, Evidence: []byte("census"), ObservedAt: now,
	}
	require.ErrorIs(t, appendJournalReceipt(db, "worker", stale, proof), errActivationFenced)
	require.NoError(t, appendJournalReceipt(db, "worker", live, proof))
	require.NoError(t, appendJournalReceipt(db, "worker", live, proof))
	proof.ProofRound++
	require.ErrorIs(t, appendJournalReceipt(db, "worker", live, proof), errActivationFenced)
	proof.ProofRound--
	proof.Evidence = []byte("different")
	require.ErrorIs(t, appendJournalReceipt(db, "worker", live, proof), errActivationFenced)
	var stored []journalReceipt
	require.NoError(t, db.Find(&stored).Error)
	require.Len(t, stored, 1)
	require.Equal(t, []byte("census"), stored[0].Evidence)
}
