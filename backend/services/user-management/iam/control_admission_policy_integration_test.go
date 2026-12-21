// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package iam

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/partition"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestControlAdmissionPolicyCASAndPurgeOnPostgres(t *testing.T) {
	s := newPlacementPostgres(t)
	_, initErr := s.EnsurePlacement(t.Context(), partition.DefaultP)
	require.NoError(t, initErr)
	ctx := context.Background()
	db := s.sys(ctx)
	tier := seedTier(t, s, "it-tier")
	for _, tenant := range []string{"a", "b"} {
		require.NoError(t, s.CreateTenant(ctx, &Tenant{Token: tenant, Enabled: true, TierID: tier.ID}))
	}
	require.NoError(t, schema.NewControlAdmissionPolicySchema().Migrate(db))
	require.NoError(t, schema.NewControlAdmissionPolicySchema().Migrate(db))
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for _, requested := range []control.Mode{control.ModeInherit, control.ModeShadow} {
		wg.Go(func() {
			_, err := s.SetControlAdmissionPolicy(ctx, "a", requested, 0, "operator", "same revision")
			results <- err
		})
	}
	wg.Wait()
	close(results)
	var writes int
	for err := range results {
		if err == nil {
			writes++
		} else {
			require.ErrorIs(t, err, ErrControlAdmissionPolicyRevision)
		}
	}
	require.Equal(t, 1, writes)
	_, err := s.SetControlAdmissionPolicy(ctx, "b", control.ModeShadow, 0, "operator", "other tenant")
	require.NoError(t, err)
	// Concurrent retries must agree on one epoch even on the first prepare.
	require.NoError(t, schema.NewControlActivationSchema().Migrate(db))
	results = make(chan error, 2)
	for _, token := range []string{"a", "b"} {
		req := requested(token)
		for range 2 {
			wg.Go(func() {
				_, err := testCoordinator(s).Request(ctx, req)
				results <- err
			})
		}
		wg.Wait()
		require.NoError(t, <-results)
		require.NoError(t, <-results)
	}
	require.NoError(t, schema.NewControlActivationSchema().Migrate(db))
	var count int64
	require.NoError(t, db.Model(&activationEvent{}).Count(&count).Error)
	require.EqualValues(t, 2, count)
	plan, err := tenantpurge.Classify(ctx, db)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(ctx, db, plan, "a", time.Now().UTC(), nil)
	require.NoError(t, err)
	var remaining []ControlAdmissionPolicyRevision
	require.NoError(t, db.Find(&remaining).Error)
	require.Len(t, remaining, 1)
	require.Equal(t, "b", remaining[0].TenantId)
	var events []activationEvent
	require.NoError(t, db.Find(&events).Error)
	require.Len(t, events, 1)
	require.Equal(t, "b", events[0].TenantId)
	require.EqualValues(t, 1, events[0].Epoch)

	// An instance default is appended without locking any tenant row. A prepare that overlaps an
	// uncommitted first default must wait for it and then see the effective revision it moved,
	// not prepare the revision that default is about to supersede.
	var row journalRequest
	require.NoError(t, db.Where("tenant_id = ?", "b").Take(&row).Error)
	checkActivationWaitsForInstanceWriter(t, s, row)
}

func finalAckFixture(t *testing.T) (*Store, journalRequest) {
	s := newPlacementPostgres(t)
	ctx := t.Context()
	_, err := s.EnsurePlacement(ctx, partition.DefaultP)
	require.NoError(t, err)
	tier := seedTier(t, s, "it-tier")
	require.NoError(t, s.CreateTenant(ctx, &Tenant{Token: "acme", Enabled: true, TierID: tier.ID}))
	_, err = s.SetControlAdmissionPolicy(ctx, "acme", control.ModeShadow, 0, "operator", "fixture")
	require.NoError(t, err)
	c := testCoordinator(s)
	// The coordinator refuses a receipt observed after the database's present. A server in a
	// container can run a few milliseconds behind this host, so stamp with the server's clock.
	c.owners = func(ctx context.Context, v cr.Census, p cj.ActivationProof, w cr.Requirement, d *cj.ActivationReceipt) (cj.ActivationReceipt, error) {
		receipt, err := ownerFixture(ctx, v, p, w, d)
		if err != nil {
			return receipt, err
		}
		now, err := rdb.WallNow(s.sys(ctx), time.Now)
		receipt.ObservedAt = now.UTC().Truncate(time.Microsecond)
		return receipt, err
	}
	_, err = c.Request(ctx, requested("acme"))
	require.NoError(t, err)
	for range 3 {
		require.NoError(t, c.Resume(ctx))
	}
	var row journalRequest
	require.NoError(t, s.sys(ctx).Take(&row).Error)
	require.Equal(t, commitActivation, row.Phase)
	return s, row
}

func TestFinalAckRejectsOuterTransactionOnPostgres(t *testing.T) {
	s, row := finalAckFixture(t)
	ctx := t.Context()
	require.NoError(t, s.InTransaction(ctx, func(tx *Store) error {
		require.NoError(t, tx.sys(ctx).Exec("SET TRANSACTION ISOLATION LEVEL REPEATABLE READ").Error)
		require.ErrorIs(t, tx.advanceActivation(ctx, row.key(), nil), errActivationFenced)
		return nil
	}))
}

func TestFinalAckWaitsForInstanceWriterOnPostgres(t *testing.T) {
	s, row := finalAckFixture(t)
	checkActivationWaitsForInstanceWriter(t, s, row)
	var receipts int64
	require.NoError(t, s.sys(t.Context()).Model(&activationEvent{}).Where("tenant_id = ? AND step = ?", row.TenantId, "command-delivery").Count(&receipts).Error)
	require.Zero(t, receipts, "the superseded final receipt must not be durable")
}

func checkActivationWaitsForInstanceWriter(t *testing.T, s *Store, req journalRequest) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	db := s.sys(ctx)
	writer := db.Begin()
	require.NoError(t, writer.Error)
	defer writer.Rollback()
	// Inject a pre-upgrade append. The normal legacy INSERT is fenced now.
	// Restore the guard in the same transaction so no other writer bypasses it.
	require.NoError(t, writer.Exec("ALTER TABLE iam_control_admission_policy_revisions DISABLE TRIGGER guard_control_policy_epoch").Error)
	require.NoError(t, writer.Create(&ControlAdmissionPolicyRevision{TenantId: "", Revision: 1,
		Requested: control.ModeShadow, Actor: "operator", Reason: "first default"}).Error)

	require.NoError(t, writer.Exec("ALTER TABLE iam_control_admission_policy_revisions ENABLE ALWAYS TRIGGER guard_control_policy_epoch").Error)

	// Pin both the session default and the backend whose lock request we observe.
	require.NoError(t, db.Connection(func(conn *gorm.DB) error {
		require.NoError(t, conn.Exec("SET default_transaction_isolation = 'repeatable read'").Error)
		defer func() { require.NoError(t, conn.Exec("RESET default_transaction_isolation").Error) }()
		var pid int
		require.NoError(t, conn.Raw("SELECT pg_backend_pid()").Scan(&pid).Error)
		reader := NewStore(&rdb.RdbManager{Database: conn})

		done := make(chan error, 1)
		go func() {
			done <- reader.advanceActivation(ctx, req.key(), func(_ *gorm.DB, p ControlAdmissionPolicyRevision, _ rdb.EvidencePlacement) error {
				if p.InstanceRevision != req.ExpectedEffectiveRevision-req.ExpectedRevision {
					return ErrControlAdmissionPolicyRevision
				}
				return nil
			})
		}()
		require.Eventually(t, func() bool {
			var blocked bool
			return writer.Raw(`SELECT EXISTS (SELECT FROM pg_locks
WHERE pid = ? AND relation = 'iam_control_admission_policy_revisions'::regclass
  AND mode = 'ShareRowExclusiveLock' AND NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))`, pid).
				Scan(&blocked).Error == nil && blocked
		}, 10*time.Second, 10*time.Millisecond, "coordinator must block behind the instance insert")
		require.NoError(t, writer.Commit().Error)
		require.ErrorIs(t, <-done, ErrControlAdmissionPolicyRevision)

		return nil
	}))
}
