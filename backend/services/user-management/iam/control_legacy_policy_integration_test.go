// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package iam

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/partition"
	"github.com/devicechain-io/dc-microservice/rdb"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// v118TenantPolicy and v118InstancePolicy issue the statements that v1.18.0's setters issue.
// They lock only the tenant row, or nothing, and know nothing of an open activation.
func v118TenantPolicy(db *gorm.DB, tenant string) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`SELECT * FROM "iam_tenants" WHERE token = ? AND "iam_tenants"."deleted_at" IS NULL ORDER BY "iam_tenants"."id" LIMIT 1 FOR UPDATE`, tenant).Error; err != nil {
			return err
		}
		return v118Append(tx, tenant)
	})
}

func v118InstancePolicy(db *gorm.DB) error { return v118Append(db, "") }

func v118Append(db *gorm.DB, tenant string) error {
	return v118AppendMode(db, tenant, "SHADOW")
}

func v118AppendMode(db *gorm.DB, tenant, mode string) error {
	current, err := newestControlAdmissionPolicy(db, tenant)
	if err != nil {
		return err
	}
	return db.Exec(`INSERT INTO "iam_control_admission_policy_revisions" ("tenant_id","revision","requested","actor","reason","created_at")
		VALUES (?,?,?,?,?,?) ON CONFLICT DO NOTHING`, tenant, current.Revision+1, mode, "old-operator", "overlap", time.Now()).Error
}

type policyDriftKeys struct {
	cr.Keys
	signatures int
}

func (k *policyDriftKeys) Sign(ctx context.Context, purpose cj.ActivationPurpose, b []byte) ([]byte, error) {
	k.signatures++
	return k.Keys.Sign(ctx, purpose, b)
}

func policyEpochCoordinator(s *Store, db *gorm.DB) *Coordinator {
	c := testCoordinator(s)
	// The fixture dates answers with this host's clock. An owner uses its database's.
	owners := c.owners
	c.owners = func(ctx context.Context, census cr.Census, proof cj.ActivationProof, need cr.Requirement, release *cj.ActivationReceipt) (cj.ActivationReceipt, error) {
		r, err := owners(ctx, census, proof, need, release)
		if err != nil {
			return r, err
		}
		r.ObservedAt, err = rdb.WallNow(db, time.Now)
		r.ObservedAt = r.ObservedAt.UTC().Truncate(time.Microsecond)
		return r, err
	}
	return c
}

// Before the guard a v1.18 pod could write policy while an activation was open. Nothing commits
// over it: every step compares both revisions under the policy table lock. The operation then
// stays open, with the reason in its status. user-management may not close it alone: an owner
// that staged it refuses every other operation until it has released that stage.
func TestClaimsV20OldPolicyWriteStopsAnOpenActivation(t *testing.T) {
	for _, phase := range []string{prepareActivation, drainActivation, quiesceActivation, commitActivation, ackActivation, releaseActivation} {
		for _, scope := range []string{"tenant", "instance"} {
			t.Run(phase+"/"+scope, func(t *testing.T) {
				end := slices.IndexFunc(schema.Migrations, func(m *gormigrate.Migration) bool { return m.ID == "20270410000011" })
				require.Positive(t, end)
				s, db, key := claimsStoreThrough(t, end)
				// The stop the guard installs is the subject here, not the
				// placement fence; the binary under test still records intervals.
				require.NoError(t, schema.NewControlPlacementIntervals().Migrate(db))
				require.NoError(t, schema.NewControlDeliveryRecovery().Migrate(db))
				ctx := t.Context()
				_, err := s.EnsurePlacement(ctx, partition.DefaultP)
				require.NoError(t, err)
				c := policyEpochCoordinator(s, db)
				status, err := c.Request(ctx, requested(key.tenant))
				require.NoError(t, err)
				for status.Phase != phase {
					require.Empty(t, status.Blockers)
					require.NoError(t, c.Resume(ctx))
					status, err = c.Status(ctx, key.tenant)
					require.NoError(t, err)
				}
				if scope == "tenant" {
					require.NoError(t, v118TenantPolicy(db, key.tenant))
				} else {
					require.NoError(t, v118InstancePolicy(db))
				}
				// Installing the guard does not repair drift or hide it from a
				// compiled-off replica.
				require.NoError(t, schema.NewControlPolicyEpochGuard().Migrate(db))
				closed, err := s.Coordinator(nil, nil, nil, "").Status(ctx, key.tenant)
				require.NoError(t, err)
				require.Equal(t, recoveryRequired, closed.Phase)
				require.Contains(t, closed.Blockers, cj.ReadinessBlocker{Area: cj.UserManagement, Code: "POLICY_CHANGED"})
				before, err := s.ControlAdmissionPolicy(ctx, key.tenant)
				require.NoError(t, err)
				var row journalRequest
				require.NoError(t, db.Take(&row).Error)
				var receiptsBefore, receiptsAfter int64
				require.NoError(t, db.Model(&journalReceipt{}).Count(&receiptsBefore).Error)
				keys := &policyDriftKeys{Keys: c.keys}
				c.keys = keys
				calls := 0
				collect, registered := c.owners, c.registered
				c.owners = func(ctx context.Context, census cr.Census, proof cj.ActivationProof, need cr.Requirement, release *cj.ActivationReceipt) (cj.ActivationReceipt, error) {
					calls++
					return collect(ctx, census, proof, need, release)
				}
				c.registered = func(ctx context.Context, census cr.Census, proof cj.ActivationProof) ([]cj.ShadowBoot, error) {
					calls++
					return registered(ctx, census, proof)
				}
				for range 2 {
					require.ErrorIs(t, c.resume(ctx, row), ErrControlAdmissionPolicyRevision)
					// A failed pass keeps its lease until it expires.
					require.NoError(t, db.Exec("UPDATE iam_control_activation_requests SET lease_owner = NULL, lease_until = NULL").Error)
				}
				require.NoError(t, db.Model(&journalReceipt{}).Count(&receiptsAfter).Error)
				assert.Equal(t, receiptsBefore, receiptsAfter, "stored receipts after drift")
				assert.Zero(t, keys.signatures, "signed evidence after drift")
				assert.Zero(t, calls, "called owners after drift")
				after, err := s.ControlAdmissionPolicy(ctx, key.tenant)
				require.NoError(t, err)
				require.Equal(t, before, after, "a refused step wrote policy")
				stopped := []cj.ReadinessBlocker{{Area: cj.UserManagement, Code: "POLICY_CHANGED"}}
				status, err = c.Status(ctx, key.tenant)
				require.NoError(t, err)
				require.Equal(t, phase, status.Phase)
				require.Equal(t, stopped, status.Blockers)
				require.True(t, status.Fenced)
				require.False(t, status.Active)
				require.Equal(t, control.ModeShadow, status.Effective)
				// A return queues behind it, and says that it waits for the same reason.
				status, err = c.Request(ctx, ControlRequest{Tenant: key.tenant, Target: control.ModeShadow, RequestID: "back", Reason: "stop", Actor: "operator",
					ExpectedRevision: after.Revision, ExpectedEffectiveRevision: after.Revision + after.InstanceRevision})
				require.NoError(t, err)
				require.Equal(t, "QUEUED", status.Phase)
				require.Equal(t, stopped, status.Blockers)
			})
		}
	}
}

func TestClaimsV20LegacyPolicyIsolation(t *testing.T) {
	for _, level := range []string{"repeatable read", "serializable"} {
		t.Run(level, func(t *testing.T) {
			_, db, key := claimsStore(t, false)
			require.NoError(t, db.Connection(func(conn *gorm.DB) error {
				conn = conn.Session(&gorm.Session{NewDB: true})
				require.NoError(t, conn.Exec("SET default_transaction_isolation = '"+level+"'").Error)
				defer func() { require.NoError(t, conn.Exec("RESET default_transaction_isolation").Error) }()
				assert.NoError(t, v118TenantPolicy(conn, key.tenant))
				assert.NoError(t, v118AppendMode(conn, key.tenant, "INHERIT"))
				assert.NoError(t, v118InstancePolicy(conn))
				// A probe for an invisible first epoch must not leave an
				// unrelated policy writer waiting for this writer to commit.
				writer := conn.Begin()
				require.NoError(t, writer.Error)
				defer writer.Rollback()
				require.NoError(t, v118Append(writer, key.tenant))
				require.NoError(t, db.Transaction(func(peer *gorm.DB) error {
					if err := peer.Exec("SET TRANSACTION ISOLATION LEVEL " + level).Error; err != nil {
						return err
					}
					if err := peer.Exec("SET LOCAL lock_timeout = '1s'").Error; err != nil {
						return err
					}
					return v118Append(peer, "peer")
				}))
				require.NoError(t, writer.Rollback().Error)
				require.NoError(t, db.Exec(insertRequestV20, key.tenant, key.incarnation, 1, key.id, fixtureHash).Error)
				require.Equal(t, "23514", rdb.SQLState(v118TenantPolicy(conn, key.tenant)))
				require.Equal(t, "23514", rdb.SQLState(v118InstancePolicy(conn)))
				require.NoError(t, v118TenantPolicy(conn, "peer"))
				require.NoError(t, db.Exec("UPDATE iam_control_activation_requests SET phase='COMPLETE', finished_at=clock_timestamp()").Error)
				require.NoError(t, v118TenantPolicy(conn, key.tenant))
				require.NoError(t, v118InstancePolicy(conn))
				// This snapshot sees a version left by the first epoch. The
				// next PREPARE must invalidate it even with the same tenant.
				stale := conn.Begin()
				require.NoError(t, stale.Error)
				defer stale.Rollback()
				require.NoError(t, stale.Exec("SELECT * FROM iam_control_activation_requests").Error)
				require.NoError(t, db.Exec(insertRequestV20, key.tenant, key.incarnation, 2, "second", fixtureHash).Error)
				require.Equal(t, "40001", rdb.SQLState(v118Append(stale, key.tenant)))
				return nil
			}))
		})
	}
}

func TestClaimsV20PolicyEpochBusyMigration(t *testing.T) {
	end := slices.IndexFunc(schema.Migrations, func(m *gormigrate.Migration) bool { return m.ID == "20270410000011" })
	require.Positive(t, end)
	_, db, key := claimsStoreThrough(t, end)
	writer := db.Begin()
	require.NoError(t, writer.Error)
	defer writer.Rollback()
	require.NoError(t, v118InstancePolicy(writer))
	// A live v1.18 INSERT holds ROW EXCLUSIVE through the deadline.
	// Failure must leave the old schema usable and a later boot able to install.
	m := schema.Migrations[end]
	result := make(chan error, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	go func() { result <- m.Migrate(db.WithContext(ctx)) }()
	require.Eventually(t, func() bool { return policyLockWaiters(writer) > 0 }, 5*time.Second, 10*time.Millisecond)
	select {
	case err := <-result:
		require.ErrorIs(t, err, context.DeadlineExceeded)
	case <-time.After(10 * time.Second):
		t.Fatal("migration did not bound the policy lock wait")
	}
	require.NoError(t, writer.Commit().Error)
	stale := db.Begin()
	require.NoError(t, stale.Error)
	defer stale.Rollback()
	require.NoError(t, stale.Exec("SET TRANSACTION ISOLATION LEVEL REPEATABLE READ").Error)
	require.NoError(t, stale.Exec("SELECT * FROM iam_control_activation_requests").Error)
	require.NoError(t, db.Exec(insertRequestV20, key.tenant, key.incarnation, 1, key.id, fixtureHash).Error)
	require.NoError(t, v118InstancePolicy(db))
	require.NoError(t, m.Migrate(db))
	require.Equal(t, "40001", rdb.SQLState(v118Append(stale, key.tenant)))
	require.Equal(t, "23514", rdb.SQLState(v118InstancePolicy(db)))
	require.NoError(t, v118TenantPolicy(db, "peer"))
}

// A tenant purge deletes activation requests before policy revisions in one
// transaction. Migration 11 must take its locks in that order, so a purge that
// already holds requests finishes instead of waiting in a cycle with it.
func TestClaimsV20PolicyEpochMigrationPurgeOrder(t *testing.T) {
	end := slices.IndexFunc(schema.Migrations, func(m *gormigrate.Migration) bool { return m.ID == "20270410000011" })
	require.Positive(t, end)
	_, db, key := claimsStoreThrough(t, end)
	purge := db.Begin()
	require.NoError(t, purge.Error)
	defer purge.Rollback()
	require.NoError(t, purge.Exec("DELETE FROM iam_control_activation_requests WHERE tenant_id = ?", key.tenant).Error)
	m := schema.Migrations[end]
	result := make(chan error, 1)
	go func() { result <- m.Migrate(db) }()
	require.Eventually(t, func() bool {
		var waiting int64
		purge.Raw(`SELECT count(*) FROM pg_locks WHERE NOT granted AND locktype = 'relation'
			AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
			AND relation = 'iam_control_activation_requests'::regclass`).Scan(&waiting)
		return waiting > 0
	}, 5*time.Second, 5*time.Millisecond)
	// Shorter than the migration's own lock wait: the reverse order fails here.
	require.NoError(t, purge.Exec("SET LOCAL lock_timeout = '50ms'").Error)
	require.NoError(t, purge.Exec("DELETE FROM iam_control_admission_policy_revisions WHERE tenant_id = ?", key.tenant).Error)
	require.NoError(t, purge.Commit().Error)
	select {
	case err := <-result:
		if err != nil {
			// The purge may outlast one bounded attempt; a later boot installs.
			require.True(t, rdb.IsLockNotAvailable(err), "%v", err)
			require.NoError(t, m.Migrate(db))
		}
	case <-time.After(30 * time.Second):
		t.Fatal("migration did not finish after the purge committed")
	}
	require.NoError(t, v118TenantPolicy(db, "peer"))
}

func TestClaimsV20PolicyEpochGuard(t *testing.T) {
	s, db, key := claimsStore(t, false)
	ctx := t.Context()
	_, err := s.EnsurePlacement(ctx, partition.DefaultP)
	require.NoError(t, err)
	c := policyEpochCoordinator(s, db)
	in := requested(key.tenant)
	for _, target := range []control.Mode{control.ModeEnforce, control.ModeShadow} {
		in.Target = target
		in.RequestID = string(target)
		status, err := c.Request(ctx, in)
		require.NoError(t, err)
		for _, phase := range []string{prepareActivation, drainActivation, quiesceActivation, commitActivation, ackActivation, releaseActivation} {
			require.Equal(t, phase, status.Phase)
			require.Equal(t, "23514", rdb.SQLState(v118TenantPolicy(db, key.tenant)), phase)
			require.Equal(t, "23514", rdb.SQLState(v118InstancePolicy(db)), phase)
			require.NoError(t, v118TenantPolicy(db, "peer"))
			// An ordinary v1.18 write to the same tenant remains possible.
			require.NoError(t, db.Exec("UPDATE iam_tenants SET enabled=true WHERE token=?", key.tenant).Error)
			if phase == quiesceActivation {
				// Even an exact copy of the coordinator's policy needs the
				// corresponding COMMIT in this transaction.
				require.Equal(t, "23514", rdb.SQLState(db.Exec(`INSERT INTO iam_control_admission_policy_revisions
					VALUES (?,?,?,'operator','fixture',clock_timestamp())`, key.tenant, in.ExpectedRevision+1, target).Error))
			}
			require.NoError(t, c.Resume(ctx))
			status, err = c.Status(ctx, key.tenant)
			require.NoError(t, err)
			require.Empty(t, status.Blockers)
		}
		require.Equal(t, completeActivation, status.Phase)
		in.ExpectedRevision++
		in.ExpectedEffectiveRevision++
	}
	require.NoError(t, v118InstancePolicy(db))
	require.NoError(t, v118TenantPolicy(db, key.tenant))
	require.NoError(t, db.Connection(func(conn *gorm.DB) error {
		require.NoError(t, conn.Exec("SET default_transaction_isolation = 'repeatable read'").Error)
		defer func() { require.NoError(t, conn.Exec("RESET default_transaction_isolation").Error) }()
		writer := NewStore(&rdb.RdbManager{Database: conn})
		_, err := writer.SetControlAdmissionPolicy(ctx, "acme", control.ModeShadow, 4, "operator", "tenant")
		require.NoError(t, err)
		_, err = writer.SetInstanceControlAdmissionPolicy(ctx, control.ModeShadow, 1, "operator", "instance")
		return err
	}))
}

func TestClaimsV20LegacyInstanceInsertWaitsForPrepare(t *testing.T) {
	_, db, key := claimsStore(t, false)
	// A snapshot opened before PREPARE must not miss the new epoch.
	stale := db.Begin()
	require.NoError(t, stale.Error)
	defer stale.Rollback()
	require.NoError(t, stale.Exec("SET TRANSACTION ISOLATION LEVEL REPEATABLE READ").Error)
	require.NoError(t, stale.Exec("SELECT * FROM iam_control_activation_requests").Error)
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	_, err := lockControlTenant(tx, key.tenant)
	require.NoError(t, err)
	require.NoError(t, lockControlPolicies(tx))
	require.NoError(t, tx.Exec(insertRequestV20, key.tenant, key.incarnation, 1, key.id, fixtureHash).Error)
	result := make(chan error, 1)
	go func() { result <- v118InstancePolicy(db) }()
	require.Eventually(t, func() bool { return policyLockWaiters(tx) > 0 }, 10*time.Second, 10*time.Millisecond)
	require.NoError(t, tx.Commit().Error)
	require.Equal(t, "23514", rdb.SQLState(<-result))
	require.Equal(t, "40001", rdb.SQLState(v118InstancePolicy(stale)))

	// A stale event from another transaction cannot authorize an otherwise
	// identical SHADOW append.
	require.NoError(t, db.Exec(`UPDATE iam_control_activation_requests
		SET phase='QUIESCE', expected_revision=1`).Error)
	require.NoError(t, db.Exec(`INSERT INTO iam_control_activation_events
		VALUES (?,1,'COMMIT',?,2,'operator','test',clock_timestamp())`, key.tenant, key.incarnation).Error)
	require.Equal(t, "23514", rdb.SQLState(db.Exec(`INSERT INTO iam_control_admission_policy_revisions
		VALUES (?,2,'SHADOW','operator','test',clock_timestamp())`, key.tenant).Error))
}
