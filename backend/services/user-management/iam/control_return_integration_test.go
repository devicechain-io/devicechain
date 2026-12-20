// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package iam

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/partition"
	"github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// These tests run the returns this build performs: INHERIT to an explicit SHADOW, with
// enforcement off and no owner involved.

func localReturnFixture(t *testing.T, tenants ...string) *Store {
	t.Helper()
	s := newPlacementPostgres(t)
	_, err := s.EnsurePlacement(t.Context(), partition.DefaultP)
	require.NoError(t, err)
	tier := seedTier(t, s, "it-tier")
	for _, tenant := range tenants {
		require.NoError(t, s.CreateTenant(t.Context(), &Tenant{Token: tenant, Enabled: true, TierID: tier.ID}))
	}
	return s
}

func localReturn(ctx context.Context, s *Store, tenant string) (*ControlStatus, error) {
	return s.Coordinator(nil, nil, nil, "").Request(ctx, ControlRequest{Tenant: tenant, Target: control.ModeShadow,
		RequestID: "return", Reason: "operator return", Actor: "operator"})
}

// policyLockWaiters counts the backends of this test's database queued on the policy table.
func policyLockWaiters(db *gorm.DB) int64 {
	var waiting int64
	db.Raw(`SELECT count(*) FROM pg_locks WHERE NOT granted AND locktype = 'relation'
 AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
 AND relation = 'iam_control_admission_policy_revisions'::regclass`).Scan(&waiting)
	return waiting
}

// Two tenants return at the same moment. The first to hold the policy table goes no further
// until the second holds it too or is queued for it, so the overlap happens on every run. A
// lock both can hold together deadlocks as soon as each inserts its revision.
func TestLocalReturnsOverlapOnPostgres(t *testing.T) {
	s := localReturnFixture(t, "a", "b")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	probe := s.sys(ctx)
	var holders atomic.Int32
	var queued atomic.Bool
	require.NoError(t, s.db.Database.Callback().Raw().After("gorm:raw").Register("test:policy_lock_held", func(tx *gorm.DB) {
		if tx.Error != nil || !strings.HasPrefix(tx.Statement.SQL.String(), "LOCK TABLE iam_control_admission_policy_revisions") {
			return
		}
		if holders.Add(1) > 1 {
			return
		}
		for ctx.Err() == nil && holders.Load() < 2 {
			if policyLockWaiters(probe) > 0 {
				queued.Store(true)
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}))
	results := make(chan error, 2)
	for _, tenant := range []string{"a", "b"} {
		go func() {
			_, err := localReturn(ctx, s, tenant)
			results <- err
		}()
	}
	for range 2 {
		require.NoError(t, <-results)
	}
	require.True(t, queued.Load(), "the second return must queue behind the first")
	for _, tenant := range []string{"a", "b"} {
		policy, err := s.ControlAdmissionPolicy(ctx, tenant)
		require.NoError(t, err)
		require.EqualValues(t, 1, policy.Revision)
		require.Equal(t, control.ModeShadow, policy.Requested)
	}
}

// Two replicas handle the same request at once. Both pass the replay check that runs before
// the census, and neither goes on until the other has, so only the check repeated under the
// tenant lock lets the second one answer with the receipt the first one wrote.
func TestShadowNoOpOnTwoReplicasOnPostgres(t *testing.T) {
	s := localReturnFixture(t, "same", "reworded")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	for tenant, reasons := range map[string][2]string{
		"same":     {"operator return", "operator return"},
		"reworded": {"operator return", "another reason"},
	} {
		_, err := localReturn(ctx, s, tenant)
		require.NoError(t, err)
		var arrived atomic.Int32
		both := make(chan struct{})
		scan := func(ctx context.Context, _, _ string) claimreadiness.Census {
			if arrived.Add(1) == 2 {
				close(both)
			}
			select {
			case <-both:
			case <-ctx.Done():
			}
			return claimreadiness.Census{Writers: map[string][]claimreadiness.Writer{
				controljournal.UserManagement: {{Name: "um", UID: "um", ExpectedArea: true, Trusted: true}}}}
		}
		type answer struct {
			status *ControlStatus
			err    error
		}
		answers := make(chan answer, 2)
		for _, reason := range reasons {
			go func() {
				status, err := NewStore(s.db).Coordinator(scan, nil, nil, "").Request(ctx, ControlRequest{Tenant: tenant,
					Target: control.ModeShadow, RequestID: "again", Reason: reason, Actor: "operator",
					ExpectedRevision: 1, ExpectedEffectiveRevision: 1})
				answers <- answer{status, err}
			}()
		}
		first, second := <-answers, <-answers
		require.EqualValues(t, 2, arrived.Load(), "both replicas must pass the first check")
		if first.err != nil {
			first, second = second, first
		}
		require.NoError(t, first.err)
		require.Equal(t, completeActivation, first.status.Phase)
		if reasons[0] == reasons[1] {
			require.NoError(t, second.err)
			require.Equal(t, first.status, second.status)
		} else {
			require.ErrorIs(t, second.err, errActivationFenced)
		}
		var kept int64
		require.NoError(t, s.sys(ctx).Model(&shadowReceipt{}).Where("tenant_id = ?", tenant).Count(&kept).Error)
		require.EqualValues(t, 1, kept)
	}
}

// legacyPolicyInsert is the statement a v1.18 pod runs for its append. That release takes no
// lock on the policy table, so the insert's own lock is the only sign of it until it commits.
func legacyPolicyInsert(tx *gorm.DB, tenant string) error {
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&ControlAdmissionPolicyRevision{
		TenantId: tenant, Revision: 1, Requested: control.ModeShadow, Actor: "v1.18", Reason: "legacy append"}).Error
}

// A v1.18 pod has inserted the instance's very first revision and not committed it. There is
// no row to lock, so only the table lock makes a return see the revision that is coming.
func TestLocalReturnWaitsForLegacyInstanceInsertOnPostgres(t *testing.T) {
	for _, commit := range []bool{true, false} {
		name := map[bool]string{true: "committed", false: "rolled back"}[commit]
		t.Run(name, func(t *testing.T) {
			s := localReturnFixture(t, "acme")
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			legacy := s.sys(ctx).Begin()
			require.NoError(t, legacy.Error)
			defer legacy.Rollback()
			require.NoError(t, legacyPolicyInsert(legacy, ""))

			done := make(chan error, 1)
			go func() {
				_, err := localReturn(ctx, s, "acme")
				done <- err
			}()
			awaitPolicyLockWaiter(t, ctx, s, done)
			if !commit {
				require.NoError(t, legacy.Rollback().Error)
				require.NoError(t, <-done)
				return
			}
			require.NoError(t, legacy.Commit().Error)
			require.ErrorIs(t, <-done, ErrControlAdmissionPolicyRevision)
			for _, model := range []any{&journalRequest{}, &activationEvent{}} {
				var rows int64
				require.NoError(t, s.sys(ctx).Model(model).Count(&rows).Error)
				require.Zero(t, rows, "a refused return must leave no journal row")
			}
			policy, err := s.ControlAdmissionPolicy(ctx, "acme")
			require.NoError(t, err)
			require.Zero(t, policy.Revision)
			require.EqualValues(t, 1, policy.InstanceRevision)
		})
	}
}

// A v1.18 tenant setter locks its tenant row and then inserts. A return for another tenant
// waits for it on the table while holding its own tenant row, and neither needs the other's.
func TestLocalReturnWaitsForLegacyTenantWriterOnPostgres(t *testing.T) {
	s := localReturnFixture(t, "a", "b")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	require.NoError(t, func() error {
		done := make(chan error, 1)
		err := s.sys(ctx).Transaction(func(tx *gorm.DB) error {
			if _, err := lockControlTenant(tx, "b"); err != nil {
				return err
			}
			if err := legacyPolicyInsert(tx, "b"); err != nil {
				return err
			}
			go func() {
				_, err := localReturn(ctx, s, "a")
				done <- err
			}()
			awaitPolicyLockWaiter(t, ctx, s, done)
			return nil
		})
		if err != nil {
			return err
		}
		return <-done
	}())
}

// The rest of the lock order. A placement change holds the config row that a return reads
// after the policy table, and a pin for the same tenant waits on the tenant row it takes first.
func TestLocalReturnOverlapsPlacementChangesOnPostgres(t *testing.T) {
	s := localReturnFixture(t, "acme")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	returned, pinned := make(chan error, 1), make(chan error, 1)
	require.NoError(t, s.changePlacement(ctx, func(tx *gorm.DB, _ PartitionConfig) error {
		go func() {
			_, err := localReturn(ctx, s, "acme")
			returned <- err
		}()
		// The return now holds its tenant row and the policy table, and waits here.
		awaitLock(t, ctx, s, "iam_partition_config", returned)
		go func() { pinned <- s.SetTenantOverride(ctx, "acme", 0) }()
		awaitLock(t, ctx, s, "iam_tenants", pinned)
		return nil
	}))
	require.NoError(t, <-returned)
	require.NoError(t, <-pinned)
}

func awaitPolicyLockWaiter(t *testing.T, ctx context.Context, s *Store, done <-chan error) {
	t.Helper()
	awaitWaiter(t, ctx, done, func() bool { return policyLockWaiters(s.sys(ctx)) > 0 })
}

// awaitLock waits for a backend queued on a row: its statement names the table and it waits on
// the transaction holding the row.
func awaitLock(t *testing.T, ctx context.Context, s *Store, table string, done <-chan error) {
	t.Helper()
	awaitWaiter(t, ctx, done, func() bool {
		var waiting int64
		s.sys(ctx).Raw(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()
 AND pid <> pg_backend_pid() AND wait_event_type = 'Lock' AND query LIKE ?`, "%"+table+"%").Scan(&waiting)
		return waiting > 0
	})
}

func awaitWaiter(t *testing.T, ctx context.Context, done <-chan error, waiting func() bool) {
	t.Helper()
	for !waiting() {
		select {
		case err := <-done:
			require.FailNow(t, "the writer finished without waiting", "result: %v", err)
		case <-ctx.Done():
			require.FailNow(t, "the writer never queued for the lock")
		case <-time.After(5 * time.Millisecond):
		}
	}
}
