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
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestControlAdmissionPolicyCASAndPurgeOnPostgres(t *testing.T) {
	s := newPlacementPostgres(t)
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
		tenant, err := s.TenantByToken(ctx, token)
		require.NoError(t, err)
		req := activationRequest{PolicyStamp: control.PolicyStamp{Tenant: token, Revision: 1},
			Incarnation: tenant.ID, Step: prepareActivation, Actor: "operator", Reason: "fixture"}
		for range 2 {
			wg.Go(func() {
				_, err := s.advanceActivation(ctx, req)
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
	tenant, err := s.TenantByToken(ctx, "b")
	require.NoError(t, err)
	req := activationRequest{PolicyStamp: control.PolicyStamp{Tenant: "b", Revision: 1},
		Incarnation: tenant.ID, Step: prepareActivation, Actor: "operator", Reason: "fixture"}
	_, err = s.advanceActivation(ctx, req)
	require.NoError(t, err, "counterweight: the retry is accepted before the default moves")
	checkActivationWaitsForInstanceWriter(t, s, req)
}

func finalAckFixture(t *testing.T) (*Store, activationRequest) {
	t.Helper()
	s := newPlacementPostgres(t)
	ctx := t.Context()
	tier := seedTier(t, s, "it-tier")
	tenant := Tenant{Token: "acme", Enabled: true, TierID: tier.ID}
	require.NoError(t, s.CreateTenant(ctx, &tenant))
	_, err := s.SetControlAdmissionPolicy(ctx, tenant.Token, control.ModeShadow, 0, "operator", "fixture")
	require.NoError(t, err)
	req := activationRequest{PolicyStamp: control.PolicyStamp{Tenant: tenant.Token, Revision: 1},
		Incarnation: tenant.ID, Actor: "operator", Reason: "fixture", WritersIdle: true, GrantsClear: true}
	for _, step := range []string{prepareActivation, quiesceActivation, commitActivation, controljournal.DeviceManagement} {
		req.Step = step
		p, err := s.advanceActivation(ctx, req)
		require.NoError(t, err)
		require.True(t, p.fenced())
		req.Epoch = p.Epoch
	}
	req.Step = controljournal.CommandDelivery
	return s, req
}

func TestFinalAckRejectsOuterTransactionOnPostgres(t *testing.T) {
	s, req := finalAckFixture(t)
	ctx := t.Context()
	require.NoError(t, s.InTransaction(ctx, func(tx *Store) error {
		require.NoError(t, tx.sys(ctx).Exec("SET TRANSACTION ISOLATION LEVEL REPEATABLE READ").Error)
		// Freeze the outer snapshot, then let an old pod supersede the revision
		// on another connection before the coordinator takes its SHARE lock.
		_, err := tx.TenantByToken(ctx, req.Tenant)
		require.NoError(t, err)
		_, err = s.SetInstanceControlAdmissionPolicy(ctx, control.ModeShadow, 0, "operator", "first default")
		require.NoError(t, err)
		p, err := tx.advanceActivation(ctx, req)
		require.ErrorIs(t, err, errActivationFenced)
		require.Zero(t, p)
		return nil
	}))
	var receipts int64
	require.NoError(t, s.sys(ctx).Model(&activationEvent{}).
		Where("tenant_id = ? AND step = ?", req.Tenant, req.Step).Count(&receipts).Error)
	require.Zero(t, receipts)
}

func TestFinalAckWaitsForInstanceWriterOnPostgres(t *testing.T) {
	s, req := finalAckFixture(t)
	ctx := t.Context()
	checkActivationWaitsForInstanceWriter(t, s, req)
	var receipts int64
	require.NoError(t, s.sys(ctx).Model(&activationEvent{}).
		Where("tenant_id = ? AND step = ?", req.Tenant, req.Step).Count(&receipts).Error)
	require.Zero(t, receipts, "the superseded final receipt must not be durable")
}

func checkActivationWaitsForInstanceWriter(t *testing.T, s *Store, req activationRequest) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	db := s.sys(ctx)
	writer := db.Begin()
	require.NoError(t, writer.Error)
	defer writer.Rollback()
	require.NoError(t, writer.Create(&ControlAdmissionPolicyRevision{TenantId: "", Revision: 1,
		Requested: control.ModeShadow, Actor: "operator", Reason: "first default"}).Error)

	// Pin both the session default and the backend whose lock request we observe.
	require.NoError(t, db.Connection(func(conn *gorm.DB) error {
		require.NoError(t, conn.Exec("SET default_transaction_isolation = 'repeatable read'").Error)
		defer func() { require.NoError(t, conn.Exec("RESET default_transaction_isolation").Error) }()
		var pid int
		require.NoError(t, conn.Raw("SELECT pg_backend_pid()").Scan(&pid).Error)
		reader := NewStore(&rdb.RdbManager{Database: conn})
		var progress activationProgress
		done := make(chan error, 1)
		go func() {
			var err error
			progress, err = reader.advanceActivation(ctx, req)
			done <- err
		}()
		require.Eventually(t, func() bool {
			var blocked bool
			return writer.Raw(`SELECT EXISTS (SELECT FROM pg_locks
WHERE pid = ? AND relation = 'iam_control_admission_policy_revisions'::regclass
  AND mode = 'ShareLock' AND NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))`, pid).
				Scan(&blocked).Error == nil && blocked
		}, 10*time.Second, 10*time.Millisecond, "coordinator must block behind the instance insert")
		require.NoError(t, writer.Commit().Error)
		require.ErrorIs(t, <-done, ErrControlAdmissionPolicyRevision)
		require.True(t, progress.fenced())
		return nil
	}))
}
