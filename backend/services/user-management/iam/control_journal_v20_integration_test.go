// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package iam

import (
	"bytes"
	"context"
	"database/sql"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func claimsStore(t *testing.T, predecessor bool) (*Store, *gorm.DB, journalKey) {
	t.Helper()
	end := len(schema.Migrations)
	if predecessor {
		end = slices.IndexFunc(schema.Migrations, func(m *gormigrate.Migration) bool { return m.ID == "20270405000101" })
		require.Positive(t, end)
	}
	return claimsStoreThrough(t, end)
}

func claimsStoreThrough(t *testing.T, end int) (*Store, *gorm.DB, journalKey) {
	t.Helper()
	s := newPlacementPostgresThrough(t, end)
	db := s.sys(t.Context())
	var major int
	require.NoError(t, db.Raw("SELECT current_setting('server_version_num')::int / 10000").Scan(&major).Error)
	require.Contains(t, []int{16, 17}, major)
	if want := os.Getenv("DC_IT_PGMAJOR"); want != "" {
		require.Equal(t, want, strconv.Itoa(major))
	}
	tier := seedTier(t, s, "claims-tier")
	key := journalKey{tenant: "acme", id: "first"}
	for _, token := range []string{key.tenant, "peer"} {
		tenant := Tenant{Token: token, Enabled: true, TierID: tier.ID}
		require.NoError(t, s.CreateTenant(t.Context(), &tenant))
		if token == key.tenant {
			key.incarnation = tenant.ID
		}
		_, err := appendControlAdmissionPolicy(db, ControlAdmissionPolicyRevision{TenantId: token}, control.ModeShadow, 0, "operator", "default")
		require.NoError(t, err)
	}
	require.Positive(t, key.incarnation)
	return s, db, key
}

func TestClaimsV20PostCommitDeliveryRecovery(t *testing.T) {
	s, db, key := claimsStore(t, false)
	_, err := s.EnsurePlacement(t.Context(), 4)
	require.NoError(t, err)
	checkPostCommitRecovery(t, policyEpochCoordinator(s, db), requested(key.tenant))
}

func TestClaimsV20RequestReplayAndConflict(t *testing.T) {
	_, db, key := claimsStore(t, false)
	require.NoError(t, db.Exec(insertRequestV20, key.tenant, key.incarnation, 1, key.id, fixtureHash).Error)
	checkJournalReplay(t, db, key)
	require.NoError(t, db.Exec(`UPDATE iam_control_activation_requests SET phase='COMPLETE', finished_at=clock_timestamp()`).Error)
	require.True(t, rdb.IsUniqueViolation(db.Exec(insertRequestV20, key.tenant, key.incarnation, 2, key.id, fixtureHash).Error))
	require.True(t, rdb.IsUniqueViolation(db.Exec(insertRequestV20, key.tenant, key.incarnation, 1, "other", fixtureHash).Error))
	require.NoError(t, db.Exec(insertRequestV20, key.tenant, key.incarnation, 2, "other", fixtureHash).Error)
	checkJournalReplay(t, db, key)
	require.Equal(t, "23514", rdb.SQLState(db.Exec(`UPDATE iam_control_activation_requests
		SET expected_effective_revision=?`, int64(math.MaxInt64)).Error))
	require.Equal(t, "22003", rdb.SQLState(db.Exec(`UPDATE iam_control_activation_requests
		SET revision=?::bigint + 1`, int64(math.MaxInt64)).Error))
	// A hash mismatch returns the same error even if replay wrongly ran in
	// a savepoint. Plant the fence on another connection after the rollback.
	// The outer transaction must read it instead of reusing a clear memo.
	ctx := db.Statement.Context
	plan, err := tenantpurge.Classify(ctx, db)
	require.NoError(t, err)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		epoch, err := replayJournalRequest(tx, key, bytes.Repeat([]byte{2}, 32))
		require.ErrorIs(t, err, errActivationFenced)
		require.Zero(t, epoch)
		now := time.Now().UTC()
		_, err = tenantpurge.PlantFence(ctx, db, plan, key.tenant, now, now, nil)
		require.NoError(t, err)
		require.ErrorIs(t, rdb.ReadFenceIfEnforced(ctx, tx, key.tenant), rdb.ErrTenantPurged)
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted}))
	checkPurgeReplay(t, db, key)
}

func TestClaimsV20OneOpenOperationAndLeaseTakeover(t *testing.T) {
	_, db, key := claimsStore(t, false)
	// Hold the first insert uncommitted while the second session starts.
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, tx.Exec(insertRequestV20, key.tenant, key.incarnation, 1, key.id, fixtureHash).Error)
	require.NoError(t, db.Connection(func(other *gorm.DB) error {
		defer tx.Rollback() // Unblock the competing connection before Close on failure.
		var pid int
		require.NoError(t, other.Raw("SELECT pg_backend_pid()").Scan(&pid).Error)
		result := make(chan error, 1)
		go func() {
			result <- other.Exec(insertRequestV20, key.tenant, key.incarnation, 2, "second", fixtureHash).Error
		}()
		require.Eventually(t, func() bool {
			var waiting bool
			return tx.Raw("SELECT pg_backend_pid() = ANY(pg_blocking_pids(?))", pid).Scan(&waiting).Error == nil && waiting
		}, 10*time.Second, 10*time.Millisecond)
		require.NoError(t, tx.Commit().Error)
		require.True(t, rdb.IsUniqueViolation(<-result))
		return nil
	}))
	checkLeaseTakeover(t, db, key)
}

const insertReceiptV20 = `INSERT INTO iam_control_activation_receipts
	(tenant_id,incarnation,placement_group,placement_epoch,epoch,revision,request_id,target,
	proof_round,owner,subject,kind,erasure_epoch,census_hash,evidence_hash,evidence,observed_at,created_at)
	VALUES (?,?,0,0,?,2,?,'SHADOW',?,?,?,?,?,?,?,?,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`

func checkFirstReceiptRace(t *testing.T) {
	_, db, key := claimsStore(t, false)
	require.NoError(t, db.Exec(insertRequestV20, key.tenant, key.incarnation, 1, key.id, fixtureHash).Error)
	generation, err := claimJournalLease(db, key, "worker", 0, time.Minute)
	require.NoError(t, err)
	now, err := rdb.WallNow(db, time.Now)
	require.NoError(t, err)
	census := censusReceipt(key, now)
	stage := census
	stage.Owner, stage.Kind, stage.ErasureEpoch = controljournal.DeviceManagement, controljournal.ReceiptStaged, new(int64)
	stage.CensusHash = bytes.Repeat([]byte{2}, 32)
	stage.Evidence = []byte("stage")

	// Queue both writers behind the tenant lock before letting either
	// proceed. Distinct receipt keys rule out a primary-key collision.
	holder := db.Begin()
	require.NoError(t, holder.Error)
	defer holder.Rollback()
	_, err = lockControlTenant(holder, key.tenant)
	require.NoError(t, err)
	proofs := []controljournal.ActivationReceipt{census, stage}
	results := make([]chan error, len(proofs))
	for i, proof := range proofs {
		results[i] = make(chan error, 1)
		go func() {
			results[i] <- appendJournalReceipt(db, "worker", generation, proof)
		}()
	}
	require.Eventually(t, func() bool {
		var waiting int
		err := holder.Raw(`SELECT count(DISTINCT pid) FROM pg_locks
			WHERE database = (SELECT oid FROM pg_database WHERE datname = current_database())
			AND relation = 'iam_tenants'::regclass AND mode = 'RowShareLock' AND granted
			AND cardinality(pg_blocking_pids(pid)) > 0`).Scan(&waiting).Error
		return err == nil && waiting == len(proofs)
	}, 10*time.Second, 10*time.Millisecond)
	require.NoError(t, holder.Commit().Error)
	errs := []error{<-results[0], <-results[1]}
	winner := 0
	if errs[0] != nil {
		winner = 1
	}
	require.NoError(t, errs[winner])
	require.ErrorIs(t, errs[1-winner], errActivationFenced)
	var stored []journalReceipt
	require.NoError(t, db.Find(&stored).Error)
	require.Len(t, stored, 1)
	require.Equal(t, proofs[winner].CensusHash, stored[0].CensusHash)
	other := proofs[1-winner]
	other.CensusHash = proofs[winner].CensusHash
	require.NoError(t, appendJournalReceipt(db, "worker", generation, other))
}

func TestClaimsV20ReceiptBindingAndDecisionUniqueness(t *testing.T) {
	t.Run("conflicting first receipts", checkFirstReceiptRace)
	_, db, key := claimsStore(t, false)
	require.NoError(t, db.Exec(insertRequestV20, key.tenant, key.incarnation, 1, key.id, fixtureHash).Error)
	add := func(epoch int, id string, round int, owner, subject, kind string, erased any) error {
		return db.Exec(insertReceiptV20, key.tenant, key.incarnation, epoch, id, round, owner, subject, kind, erased,
			fixtureHash, fixtureHash, []byte("proof")).Error
	}
	require.Equal(t, "23503", rdb.SQLState(add(2, key.id, 1, "user-management", "store", "CENSUS", nil)))
	require.Equal(t, "23503", rdb.SQLState(add(1, "other", 1, "user-management", "store", "CENSUS", nil)))
	require.Equal(t, "23514", rdb.SQLState(add(1, key.id, 1, "device-management", "store", "RELEASE", 0)))
	require.Equal(t, "23514", rdb.SQLState(add(1, key.id, 1, "command-delivery", "pod", "ACK", 0)))
	require.Equal(t, "23514", rdb.SQLState(add(1, key.id, 1, "update-management", "pod", "ISSUER_IDLE", nil)))
	require.NoError(t, add(1, key.id, 1, "update-management", "pod", "ISSUER_IDLE", 0))
	require.NoError(t, db.Exec("UPDATE iam_control_activation_requests SET proof_round=2").Error)
	var count int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM iam_control_activation_receipts
		JOIN iam_control_activation_requests USING (tenant_id,incarnation,epoch,proof_round)`).Scan(&count).Error)
	require.Zero(t, count)
	require.NoError(t, add(1, key.id, 2, "update-management", "pod", "ISSUER_IDLE", 0))
	require.NoError(t, add(1, key.id, 2, "user-management", "store", "RELEASE", nil))
	require.True(t, rdb.IsUniqueViolation(add(1, key.id, 3, "user-management", "store", "ABORT", nil)))
	require.True(t, rdb.IsUniqueViolation(add(1, key.id, 3, "user-management", "store", "RELEASE", nil)))
}

func TestClaimsV20PolicyRevisionConstraintsAndOldWriter(t *testing.T) {
	s, db, key := claimsStore(t, true)
	ctx := t.Context()
	require.NoError(t, db.Connection(func(old *gorm.DB) error {
		for _, table := range []string{"iam_control_activation_events", "iam_control_admission_policy_revisions"} {
			require.NoError(t, pinnedJournalExec(old, "PREPARE read_"+table+" AS SELECT * FROM "+table))
			require.NoError(t, pinnedJournalExec(old, "EXECUTE read_"+table))
		}
		require.NoError(t, pinnedJournalExec(old, `PREPARE write_policy AS INSERT INTO iam_control_admission_policy_revisions
			VALUES ($1,$2,$3,'operator','legacy',clock_timestamp())`))
		require.NoError(t, pinnedJournalExec(old, "EXECUTE write_policy('',1,'SHADOW')"))
		require.NoError(t, gormigrate.New(db, rdb.MigrationOptions("user-management"), schema.Migrations).Migrate())
		require.NoError(t, pinnedJournalExec(old, "EXECUTE write_policy('',2,'SHADOW')"))
		require.NoError(t, pinnedJournalExec(old, "EXECUTE write_policy('acme',2,'INHERIT')"))
		require.NoError(t, pinnedJournalExec(old, "EXECUTE write_policy('peer',2,'SHADOW')"))
		for _, step := range []string{"PREPARE", "QUIESCE", "COMMIT", "command-delivery", "device-management", "DRAIN"} {
			err := pinnedJournalExec(old, `INSERT INTO iam_control_activation_events VALUES ('acme',1,?,?,4,'a','r',clock_timestamp())`, step, key.incarnation)
			if step == "DRAIN" {
				require.Equal(t, "23514", rdb.SQLState(err))
			} else {
				require.NoError(t, err)
			}
		}
		require.NoError(t, pinnedJournalExec(old, "EXECUTE read_iam_control_activation_events"))
		require.NoError(t, pinnedJournalExec(old, "EXECUTE read_iam_control_admission_policy_revisions"))
		for _, mode := range []string{"ENFORCE", "INHERIT"} {
			require.Equal(t, "23514", rdb.SQLState(pinnedJournalExec(old, "EXECUTE write_policy('',3,'"+mode+"')")))
		}
		_, err := s.SetControlAdmissionPolicy(ctx, key.tenant, control.ModeEnforce, 2, "a", "r")
		require.ErrorIs(t, err, control.ErrInvalidPolicyMode)
		require.NoError(t, pinnedJournalExec(old, "EXECUTE write_policy('acme',3,'ENFORCE')"))
		return nil
	}))
	acme, err := s.ControlAdmissionPolicy(ctx, key.tenant)
	require.NoError(t, err)
	require.Equal(t, control.ModeEnforce, acme.Requested)
	_, err = control.ResolveV112Mode(acme.Requested, acme.InstanceRequested)
	require.ErrorIs(t, err, control.ErrInvalidPolicyMode)
	peer, err := s.ControlAdmissionPolicy(ctx, "peer")
	require.NoError(t, err)
	require.Equal(t, control.ModeShadow, peer.Requested)
}

func TestClaimsV20UMCrashReplayAndTenantErasure(t *testing.T) {
	s, db, key := claimsStore(t, true)
	ctx := t.Context()
	for _, tc := range []struct{ id, prefix, drift string }{
		{"20270405000101", "CREATE TABLE iam_control_activation_requests", "DROP INDEX ux_control_request_open"},
		{"20270405000102", "CREATE TABLE iam_control_activation_receipts", "DROP INDEX ux_control_epoch_decision"},
		{"20270405000103", "ALTER TABLE iam_control_admission_policy_revisions", "ALTER TABLE iam_control_admission_policy_revisions DROP CONSTRAINT iam_control_admission_policy_revisions_revision_check"},
		{"20270405000109", "CREATE TABLE iam_control_activation_returns", "ALTER TABLE iam_control_activation_returns ALTER COLUMN reason DROP NOT NULL"},
		{"20270408000001", "CREATE TABLE iam_control_shadow_receipts", "ALTER TABLE iam_control_shadow_receipts ALTER COLUMN request_hash DROP NOT NULL"},
		{"20270410000011", "CREATE TRIGGER guard_control_policy_epoch", "ALTER TABLE iam_control_admission_policy_revisions DISABLE TRIGGER guard_control_policy_epoch"},
		{"20270410000021", "ALTER TABLE iam_control_activation_receipts", "DROP INDEX ux_control_epoch_decision"},
		{"20270414000103", "CREATE TABLE iam_control_delivery_recovery", "ALTER TABLE iam_control_delivery_recovery ALTER COLUMN reason DROP NOT NULL"},
		{"20270420000103", "CREATE TABLE iam_control_return_confirmations", "ALTER TABLE iam_control_return_confirmations ALTER COLUMN incident DROP NOT NULL"},
	} {
		id, prefix := tc.id, tc.prefix
		i := slices.IndexFunc(schema.Migrations, func(m *gormigrate.Migration) bool { return m.ID == id })
		require.Positive(t, i)
		m := schema.Migrations[i]
		killed := false
		require.NoError(t, db.Callback().Raw().After("gorm:raw").Register("test:crash", func(tx *gorm.DB) {
			if !killed && tx.Error == nil && strings.HasPrefix(tx.Statement.SQL.String(), prefix) {
				killed = true
				tx.AddError(tx.Session(&gorm.Session{NewDB: true}).Exec("SELECT pg_terminate_backend(pg_backend_pid())").Error)
			}
		}))
		err := m.Migrate(db)
		require.NoError(t, db.Callback().Raw().Remove("test:crash"))
		require.True(t, killed)
		require.Error(t, err)
		if strings.HasPrefix(prefix, "CREATE TABLE ") {
			require.False(t, db.Migrator().HasTable(strings.TrimPrefix(prefix, "CREATE TABLE ")))
		} else if id == "20270410000011" {
			var absent bool
			require.NoError(t, db.Raw("SELECT to_regprocedure('guard_control_policy_epoch()') IS NULL").Scan(&absent).Error)
			require.True(t, absent)
		} else if id == "20270410000021" {
			var producer string
			require.NoError(t, db.Raw(`SELECT pg_get_constraintdef(oid) FROM pg_constraint
 WHERE conrelid='iam_control_activation_receipts'::regclass AND conname='control_receipt_producer'`).Scan(&producer).Error)
			require.Contains(t, producer, "RELEASED")
			require.NotContains(t, producer, "ABORTED")
		} else {
			require.Equal(t, "23514", rdb.SQLState(db.Exec(`INSERT INTO iam_control_admission_policy_revisions
				VALUES ('acme',2,'ENFORCE','a','r',clock_timestamp())`).Error))
		}
		require.Error(t, db.Connection(func(conn *gorm.DB) error {
			require.NoError(t, m.Migrate(conn))
			return conn.Exec("SELECT pg_terminate_backend(pg_backend_pid())").Error
		}))
		replay := func() {
			require.NoError(t, gormigrate.New(db, rdb.MigrationOptions("user-management"), schema.Migrations[:i+1]).Migrate())
		}
		replay()
		deleted := db.Exec("DELETE FROM user_management_migrations WHERE id=?", id)
		require.NoError(t, deleted.Error)
		require.EqualValues(t, 1, deleted.RowsAffected)
		replay()
		require.Error(t, m.Rollback(db))
		// A lost marker never authorizes repair of drift. Roll back the
		// planted defect itself after checking the migration refused it.
		bad := db.Begin()
		require.NoError(t, bad.Exec(tc.drift).Error)
		require.ErrorContains(t, m.Migrate(bad), "unexpected")
		require.NoError(t, bad.Rollback().Error)
		if id == "20270410000011" {
			bad := db.Begin()
			require.NoError(t, bad.Exec("ALTER TABLE iam_control_activation_requests DISABLE TRIGGER mark_control_policy_epoch").Error)
			require.ErrorContains(t, m.Migrate(bad), "unexpected")
			require.NoError(t, bad.Rollback().Error)
		}
	}
	for _, token := range []string{key.tenant, "peer"} {
		row, err := s.TenantByToken(ctx, token)
		require.NoError(t, err)
		require.NoError(t, db.Create(&deliveryRecovery{TenantId: token, Incarnation: row.ID, Epoch: 1, RequestID: key.id,
			Target: control.ModeEnforce, Revision: 2, ProofRound: 1, CensusHash: fixtureHash, Reason: "EXCLUSION_LOST"}).Error)
		require.NoError(t, db.Create(&shadowReceipt{TenantId: token, Incarnation: row.ID, RequestID: "noop", RequestHash: fixtureHash, Revision: 1}).Error)
		require.NoError(t, db.Create(&pendingReturn{TenantId: token, Incarnation: row.ID, AfterEpoch: 1, RequestID: "return", RequestHash: fixtureHash, Actor: "operator", Reason: "purge"}).Error)
		confirmation := returnConfirmation{TenantId: token, Incarnation: row.ID, Epoch: 2, RequestID: "return", ClaimGeneration: 0,
			Actor: "operator", Reason: "purge", Incident: "INC-1", CreatedAt: time.Now().UTC()}
		require.NoError(t, db.Create(&confirmation).Error)
		confirmation.Reason = "again"
		require.Equal(t, "23505", rdb.SQLState(db.Create(&confirmation).Error), "one row for a repeated confirmation")
		confirmation.ClaimGeneration, confirmation.Incident = 1, " "
		require.Equal(t, "23514", rdb.SQLState(db.Create(&confirmation).Error))
		require.NoError(t, db.Exec(insertRequestV20, token, row.ID, 1, key.id, fixtureHash).Error)
		require.NoError(t, db.Exec(insertReceiptV20, token, row.ID, 1, key.id, 1, "user-management", "store", "RELEASE", nil, fixtureHash, fixtureHash, []byte("decision")).Error)
	}
	plan, err := tenantpurge.Classify(ctx, db)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(ctx, db, plan, key.tenant, time.Now().UTC(), nil)
	require.NoError(t, err)
	var versions int64
	require.NoError(t, db.Table("iam_control_policy_epoch_version").Where("tenant_id IS NULL").Count(&versions).Error)
	require.EqualValues(t, 1, versions)
	for _, table := range []string{"iam_control_activation_requests", "iam_control_activation_receipts", "iam_control_activation_returns", "iam_control_shadow_receipts", "iam_control_delivery_recovery", "iam_control_return_confirmations"} {
		var survivors []string
		require.NoError(t, db.Table(table).Pluck("tenant_id", &survivors).Error)
		require.Equal(t, []string{"peer"}, survivors)
	}
	tenant, err := s.TenantByToken(ctx, key.tenant)
	require.NoError(t, err)
	// Model an incarnation change that predates permanent token retirement.
	require.NoError(t, db.Exec("DROP TRIGGER IF EXISTS guard_tenant_token ON iam_tenants").Error)
	require.NoError(t, db.Exec("DELETE FROM iam_tenants WHERE id=?", key.incarnation).Error)
	fresh := Tenant{Token: key.tenant, Enabled: true, TierID: tenant.TierID}
	require.NoError(t, s.CreateTenant(ctx, &fresh))
	require.NotEqual(t, key.incarnation, fresh.ID)
	require.NoError(t, db.Exec(insertRequestV20, key.tenant, fresh.ID, 1, key.id, fixtureHash).Error)
	_, err = replayJournalRequest(db, key, fixtureHash)
	require.ErrorIs(t, err, errActivationFenced)
	require.Equal(t, "23503", rdb.SQLState(db.Exec(insertReceiptV20, key.tenant, key.incarnation, 1, key.id, 1, "user-management", "store", "RELEASE", nil, fixtureHash, fixtureHash, []byte("stale")).Error))
}

func TestClaimsV20DeliveryHoldRecovery(t *testing.T) {
	s, db, key := claimsStore(t, false)
	_, err := s.EnsurePlacement(t.Context(), 4)
	require.NoError(t, err)
	checkDeliveryHoldRecovery(t, policyEpochCoordinator(s, db), requested(key.tenant))
}

func TestClaimsV20RestartWithCommandDeliveryDown(t *testing.T) {
	for _, scenario := range []struct {
		phase string
		steps int
	}{{commitActivation, 3}, {completeActivation, 6}} {
		t.Run(scenario.phase, func(t *testing.T) {
			ctx := t.Context()
			s, db, key := claimsStore(t, false)
			_, err := s.EnsurePlacement(ctx, 4)
			require.NoError(t, err)
			require.NoError(t, db.AutoMigrate(&controljournal.DeliveryHold{}))
			c := policyEpochCoordinator(s, db)
			f := installAbortOwners(c, db)
			_, err = c.Request(ctx, requested(key.tenant))
			require.NoError(t, err)
			for range scenario.steps {
				require.NoError(t, c.Resume(ctx))
			}
			var before journalRequest
			require.NoError(t, db.Take(&before).Error)
			require.Equal(t, scenario.phase, before.Phase)

			next := NewStore(s.db).Coordinator(f.census, &cr.Owners{Abort: f}, c.keys, "replacement")
			next.canEnforce, next.capable = true, scannedCapabilities(next)
			f.coordinator = next
			f.boot++
			noRenew := func(context.Context, map[string][]cr.Writer, int) ReleasePass {
				t.Error("renewed a release with incomplete participation evidence")
				return &cr.ReleasePass{}
			}
			if scenario.phase == completeActivation {
				// A busy readiness read must withhold a renewal without
				// producing a durable loss decision if capabilities still answer.
				next.scan = func(context.Context, string, string) cr.Census { return cr.Census{} }
				next.capable = scannedCapabilities(c)
				require.ErrorIs(t, next.ReviewReleased(ctx), errActivationFenced)
				require.ErrorIs(t, db.Take(&deliveryRecovery{}).Error, gorm.ErrRecordNotFound)
				// Nor does silence from both owners, whether they are down or
				// this pod is cut off. The release expires without renewal.
				next.capable = func(context.Context, string, ...string) cr.Census { return cr.Census{} }
				require.ErrorIs(t, next.ReviewReleased(ctx), errActivationFenced)
				require.ErrorIs(t, db.Take(&deliveryRecovery{}).Error, gorm.ErrRecordNotFound)
				// Nor does silence from both owners, whether they are down or
				// this pod is cut off. The release expires without renewal.
				next.capable = func(context.Context, string, ...string) cr.Census { return cr.Census{} }
				require.ErrorIs(t, next.RenewReleased(ctx, noRenew), errActivationFenced)
				require.ErrorIs(t, db.Take(&deliveryRecovery{}).Error, gorm.ErrRecordNotFound)
				next.scan, next.capable = f.census, scannedCapabilities(next)
			}
			f.missing = controljournal.CommandDelivery
			now := time.Now()
			next.losses.clock = func() time.Time { return now }
			capable := next.capable
			next.capable = func(ctx context.Context, tenant string, areas ...string) cr.Census {
				if len(areas) == 1 {
					deadline, ok := ctx.Deadline()
					require.True(t, ok)
					require.LessOrEqual(t, time.Until(deadline), 8*time.Second)
				}
				return capable(ctx, tenant, areas...)
			}
			f.hold = func(op controljournal.DeliveryOperation) error {
				require.Equal(t, controljournal.DeviceManagement, op.Boot.Area)
				require.Equal(t, before.Epoch, op.Held.Epoch)
				return db.Transaction(func(tx *gorm.DB) error {
					return controljournal.ApplyDelivery(tx, op)
				})
			}
			review := next.Resume
			if scenario.phase == completeActivation {
				review = next.ReviewReleased
			}
			// One silent look may be a pod that is starting.
			require.ErrorContains(t, review(ctx), errActivationFenced.Error())
			if scenario.phase == completeActivation {
				// A pass that cannot renew leaves the loss to the full read.
				require.ErrorIs(t, next.RenewReleased(ctx, noRenew), errActivationFenced)
			}
			require.ErrorIs(t, db.Take(&deliveryRecovery{}).Error, gorm.ErrRecordNotFound)
			now = now.Add(silenceLasts)
			ExpireLeaseForTest(t, next.store)
			require.ErrorContains(t, review(ctx), errActivationFenced.Error())
			require.NoError(t, db.Take(&deliveryRecovery{}).Error)
			require.ErrorContains(t, next.Resume(ctx), "command-delivery delivery hold")
			var recovery deliveryRecovery
			require.NoError(t, db.Take(&recovery).Error)
			require.NotEmpty(t, recovery.DeviceHoldAck)
			require.Empty(t, recovery.CommandHoldAck)
			require.ErrorIs(t, controljournal.RequireDeliveryOpen(db, key.tenant), controljournal.ErrOwnerProof)
			var after journalRequest
			require.NoError(t, db.Take(&after).Error)
			require.Equal(t, before.Epoch, after.Epoch)
			require.Equal(t, before.Phase, after.Phase)
			policy, err := next.store.ControlAdmissionPolicy(ctx, key.tenant)
			require.NoError(t, err)
			require.Equal(t, control.ModeEnforce, policy.Requested)
			if scenario.phase == completeActivation {
				status, err := next.Status(ctx, key.tenant)
				require.NoError(t, err)
				require.True(t, status.Fenced)
				require.False(t, status.Active)
				require.Equal(t, control.ModeEnforce, status.Effective)
			}
		})
	}
}

// Put the database five minutes ahead of this process: to user-management that
// is a pod with a slow clock. The owners share the database's time.
func slowPodStore(t *testing.T) (*Store, *gorm.DB, journalKey) {
	t.Helper()
	s, db, key := claimsStore(t, false)
	_, err := s.EnsurePlacement(t.Context(), 4)
	require.NoError(t, err)
	const slow = 5 * time.Minute
	// The connection string pins search_path, so set it on the one session.
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	require.NoError(t, db.Exec(`CREATE SCHEMA skew;
		CREATE FUNCTION skew.clock_timestamp() RETURNS timestamptz LANGUAGE sql VOLATILE AS
		$fn$SELECT pg_catalog.clock_timestamp() + interval '5 minutes'$fn$;
		SET search_path = skew, "user-management", public, pg_catalog`).Error)
	now, err := rdb.WallNow(db, time.Now)
	require.NoError(t, err)
	require.WithinDuration(t, time.Now().Add(slow), now, slow/2, "the database is not ahead, so this proves nothing")
	return s, db, key
}

func TestClaimsV20DeliveryDeadlineOnASlowPod(t *testing.T) {
	t.Run("hold", func(t *testing.T) {
		s, db, key := slowPodStore(t)
		checkDeliveryHoldRecovery(t, policyEpochCoordinator(s, db), requested(key.tenant))
	})
	t.Run("lift", func(t *testing.T) {
		ctx := t.Context()
		s, db, key := slowPodStore(t)
		c := testCoordinator(s)
		f := installAbortOwners(c, db)
		in := requested(key.tenant)
		_, err := c.Request(ctx, in)
		require.NoError(t, err)
		for range 6 {
			require.NoError(t, c.Resume(ctx))
		}
		in.Target, in.RequestID = control.ModeShadow, "back"
		in.ExpectedRevision, in.ExpectedEffectiveRevision = 2, 2
		_, err = c.Request(ctx, in)
		require.NoError(t, err)
		for range 5 {
			require.NoError(t, c.Resume(ctx))
		}
		require.Empty(t, f.lifts)
		require.NoError(t, c.Resume(ctx), "both lifts must be in time")
		require.Len(t, f.lifts, 2)
		status, err := c.Status(ctx, in.Tenant)
		require.NoError(t, err)
		require.Equal(t, completeActivation, status.Phase)
	})
	t.Run("abort", func(t *testing.T) {
		ctx := t.Context()
		s, db, key := slowPodStore(t)
		c := testCoordinator(s)
		installAbortOwners(c, db)
		opened, err := c.Request(ctx, requested(key.tenant))
		require.NoError(t, err)
		for range 2 {
			require.NoError(t, c.Resume(ctx))
		}
		_, err = c.Abort(ctx, ControlAbort{Tenant: key.tenant, RequestID: opened.RequestID, ExpectedEpoch: opened.Epoch,
			ExpectedIncarnation: opened.Incarnation, Actor: "second operator", Reason: "cancel change"})
		require.NoError(t, err)
		require.NoError(t, c.Resume(ctx), "both readbacks must be in time")
		var row journalRequest
		require.NoError(t, db.Take(&row).Error)
		require.Equal(t, abortedActivation, row.Phase)
	})
}

func TestClaimsV20RestrictedRecovery(t *testing.T) {
	for _, steps := range []int{5, 6} {
		t.Run(strconv.Itoa(steps), func(t *testing.T) {
			s, db, key := claimsStore(t, false)
			_, err := s.EnsurePlacement(t.Context(), 4)
			require.NoError(t, err)
			checkRestrictedRecovery(t, policyEpochCoordinator(s, db), requested(key.tenant), steps, steps == 5)
		})
	}
}
