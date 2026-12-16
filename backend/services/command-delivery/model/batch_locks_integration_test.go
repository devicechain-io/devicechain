// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// A separate manager is a separate pool, as on another service replica. Reuse
// the migrated database without the fixture helper's table truncation.
func batchLockReplica(t *testing.T, base *Api) *Api {
	t.Helper()
	mgr := &rdb.RdbManager{
		Microservice: base.RDB.Microservice, Migrations: Migrations,
		InstanceConfig: base.RDB.InstanceConfig, MicroserviceConfig: base.RDB.MicroserviceConfig,
	}
	require.NoError(t, mgr.ExecuteInitialize(context.Background()))
	pool, err := mgr.Database.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	return NewApi(mgr)
}

func TestPostgresConcurrentRetriesCoverFailedDeviceOnce(t *testing.T) {
	a := newPostgresApi(t)
	b := batchLockReplica(t, a)
	ctx, cancel := context.WithTimeout(core.WithTenant(t.Context(), "retry-race"), 15*time.Second)
	defer cancel()
	original := seedBatchWithCommands(t, a, ctx, "original", map[string]string{"pump": CommandQueued.String()})
	cmd := commandRow(t, a, ctx, "cmd-pump")
	failed, err := a.MarkUndeliverable(ctx, cmd.ID, "no path")
	require.NoError(t, err)
	require.True(t, failed)

	ready := make(chan struct{}, 2)
	release := make(chan struct{})
	barrier := retryBarrier(func(ctx context.Context) error {
		ready <- struct{}{}
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	type result struct {
		batch *CommandBatch
		err   error
	}
	results := make(chan result, 2)
	for i, api := range []*Api{a, b} {
		api.BatchValidator = barrier
		go func() {
			batch, err := api.RetryCommandBatch(ctx, &CommandBatchRetryRequest{
				Token: fmt.Sprintf("retry-%d", i), Of: original.Token, DeviceTokens: []string{"pump"},
			})
			results <- result{batch, err}
		}()
	}
	for range 2 {
		select {
		case <-ready:
		case r := <-results:
			t.Fatalf("retry returned before validation barrier: %v", r.err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	close(release)
	wins := 0
	for range 2 {
		r := <-results
		if r.err != nil {
			wantCode(t, r.err, RejectRetryNotEligible)
			require.Nil(t, r.batch)
			continue
		}
		require.Equal(t, 1, r.batch.Accepted)
		wins++
	}
	require.Equal(t, 1, wins)
	var batches []CommandBatch
	require.NoError(t, a.RDB.DB(ctx).Where("retry_of = ?", original.Token).Find(&batches).Error)
	require.Len(t, batches, 1)
	var added []Command
	require.NoError(t, a.RDB.DB(ctx).Where("id <> ?", cmd.ID).Find(&added).Error)
	require.Len(t, added, 1)
	require.EqualValues(t, batches[0].ID, added[0].BatchId.Int64)
	require.Equal(t, "pump", added[0].DeviceToken)
}

func TestRetirementWaitsForUncommittedCancellation(t *testing.T) {
	a := newPostgresApiOn(t, "dcretirecancel")
	b := batchLockReplica(t, a)
	for _, target := range []CommandStatus{CommandParked, CommandQueued} {
		for _, commit := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/commit=%t", target, commit), func(t *testing.T) {
				ctx, cancel := context.WithTimeout(core.WithTenant(t.Context(), fmt.Sprintf("tenant-%s-%t", target, commit)), 10*time.Second)
				defer cancel()
				batch := seedBatchWithCommands(t, a, ctx, "fleet", map[string]string{"pump": CommandQueued.String()})
				cmd := commandRow(t, a, ctx, "cmd-pump")
				nonce, won, err := a.MarkSent(ctx, cmd.ID)
				require.NoError(t, err)
				require.True(t, won)
				tx := a.RDB.DB(ctx).Begin()
				require.NoError(t, tx.Error)
				defer tx.Rollback()
				stamp := tx.Model(&CommandBatch{}).Where("id = ?", batch.ID).Update("cancelled_at", time.Now())
				require.NoError(t, stamp.Error)
				require.EqualValues(t, 1, stamp.RowsAffected)

				type result struct {
					status CommandStatus
					moved  bool
					err    error
				}
				done := make(chan result, 1)
				go func() {
					var r result
					if target == CommandParked {
						r.status, r.moved, r.err = b.ParkClaim(ctx, cmd.Token, nonce)
					} else {
						r.status, r.moved, r.err = b.ReleaseClaim(ctx, cmd.ID, nonce)
					}
					done <- r
				}()
				// Only the batch stamp is held. Observe its actual waiter before resolving it.
				require.Eventually(t, func() bool {
					var waiting bool
					err := tx.Raw(`SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_locks
WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))`).Scan(&waiting).Error
					return err == nil && waiting
				}, 3*time.Second, 10*time.Millisecond, "retirement did not wait for the batch stamp")
				want, failures := target, 0
				if commit {
					require.NoError(t, tx.Commit().Error)
					want = CommandCancelled
				} else {
					require.NoError(t, tx.Rollback().Error)
					if target == CommandQueued {
						failures = 1
					}
				}
				got := <-done
				require.NoError(t, got.err)
				require.True(t, got.moved)
				require.Equal(t, want, got.status)
				row := commandRow(t, a, ctx, cmd.Token)
				require.Equal(t, want.String(), row.Status)
				require.EqualValues(t, failures, row.DispatchFailures)
				_, won, err = a.MarkSentByToken(ctx, cmd.Token)
				require.NoError(t, err)
				require.Equal(t, !commit, won)
			})
		}
	}
}

// A v1.16 dispatcher checks the stamp, misses it while uncommitted, and then
// parks or requeues in a separate write after the cancel's last pass. The
// cancel holds that row until it commits, so no upgraded claim can take the
// row back with a snapshot that still sees the batch live, and the sweep
// repairs what the late write leaves. The negative control is the wait itself:
// without the cancel's row lock the legacy write lands before the commit.
func TestPostgresCancelHoldsInPlayRowsAgainstLegacyWrites(t *testing.T) {
	a := newPostgresApiOn(t, "dccancelhold")
	b := batchLockReplica(t, a)
	for _, target := range []CommandStatus{CommandParked, CommandQueued} {
		t.Run(target.String(), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(core.WithTenant(t.Context(), "hold-"+strings.ToLower(target.String())), 15*time.Second)
			defer cancel()
			sys := core.WithSystemContext(ctx)
			batch := seedBatchWithCommands(t, a, ctx, "fleet", map[string]string{"pump": CommandQueued.String()})
			cmd := commandRow(t, a, ctx, "cmd-pump")
			nonce, won, err := a.MarkSent(ctx, cmd.ID)
			require.NoError(t, err)
			require.True(t, won)

			legacy := make(chan error, 1)
			a.beforeBatchCancelCommit = func() {
				go func() {
					res := b.RDB.DB(ctx).Model(&Command{}).
						Where("token = ? AND dispatch_nonce = ? AND status = ?", cmd.Token, nonce, CommandSent.String()).
						Updates(map[string]any{"status": target.String(), "sent_time": nil})
					if res.Error == nil && res.RowsAffected != 1 {
						res.Error = fmt.Errorf("legacy write moved %d rows", res.RowsAffected)
					}
					legacy <- res.Error
				}()
				require.Eventually(t, func() bool {
					select {
					case err := <-legacy:
						legacy <- err
						return false
					default:
					}
					var waiting bool
					err := b.RDB.DB(sys).Raw(`SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_stat_activity
WHERE wait_event_type = 'Lock' AND datname = current_database() AND query LIKE 'UPDATE%commands%')`).Scan(&waiting).Error
					return err == nil && waiting
				}, 5*time.Second, 10*time.Millisecond, "the legacy write did not wait for the cancellation")
				// An upgraded claim now sees SENT, and must not take the row.
				_, won, err := b.MarkSentByToken(ctx, cmd.Token)
				require.NoError(t, err)
				require.False(t, won)
			}
			result, err := a.CancelCommandBatch(ctx, batch)
			a.beforeBatchCancelCommit = nil
			require.NoError(t, err)
			require.Equal(t, 1, result.AlreadySent)
			require.NoError(t, <-legacy)
			require.Equal(t, target.String(), commandRow(t, a, ctx, cmd.Token).Status)

			_, won, err = b.MarkSentByToken(ctx, cmd.Token)
			require.NoError(t, err)
			require.False(t, won, "an upgraded claim refuses a cancelled batch's command")
			_, _, err = b.ExpireStale(sys, time.Now())
			require.NoError(t, err)
			row := commandRow(t, a, ctx, cmd.Token)
			require.Equal(t, CommandCancelled.String(), row.Status)
			require.Equal(t, OutcomeNotDelivered.String(), row.Outcome.String)
		})
	}
}

func TestPostgresCancelCommitBetweenParkCheckAndUpdate(t *testing.T) {
	testCancelDuringRetirement(t, func(t *testing.T) (*Api, *Api) {
		a := newPostgresApi(t)
		return a, batchLockReplica(t, a)
	})
}

func TestConcurrentBatchesNeverOvershootTheTenantLimitOnPostgres(t *testing.T) {
	for _, bypass := range []bool{false, true} {
		t.Run(map[bool]string{false: "guarded", true: "without-admission-lock-overshoots"}[bypass], func(t *testing.T) {
			const k, m, ceiling = 4, 4, 10
			base := newPostgresApi(t)
			ctx, cancel := context.WithTimeout(machineryCtx(core.WithTenant(context.Background(), "batch-race")), 15*time.Second)
			defer cancel()
			pgCommand(t, base, ctx, "existing-held", "existing-device", CommandHeld, time.Time{}, time.Time{}, "")
			replicas := []*Api{base}
			for i := 1; i < k; i++ {
				replicas = append(replicas, batchLockReplica(t, base))
			}
			release := make(chan struct{})
			var once sync.Once
			unblock := func() { once.Do(func() { close(release) }) }
			defer unblock()
			var counted atomic.Int32
			for _, api := range replicas {
				api.DefaultHeldCommandCeiling = ceiling
				db := api.RDB.Database
				if bypass {
					original := db.Callback().Raw().Get("gorm:raw")
					require.NoError(t, db.Callback().Raw().Replace("gorm:raw", func(tx *gorm.DB) {
						if strings.Contains(tx.Statement.SQL.String(), "pg_advisory_xact_lock") {
							return
						}
						original(tx)
					}))
				}
				require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:park-headroom", func(tx *gorm.DB) {
					if _, ok := tx.Statement.Dest.(*int64); ok && tx.Statement.Table == "commands" && tx.Error == nil {
						counted.Add(1)
						select {
						case <-release:
						case <-ctx.Done():
							tx.AddError(ctx.Err())
						}
					}
				}))
			}
			results := make(chan error, k)
			start := make(chan struct{})
			for i, api := range replicas {
				go func(i int, api *Api) {
					<-start
					_, err := api.CreateCommandBatch(ctx, batchRequest(fmt.Sprintf("race-%d", i), deviceTokens(m)))
					results <- err
				}(i, api)
			}
			close(start)
			hash := fnv.New64a()
			_, _ = hash.Write([]byte("command-batch:batch-race"))
			key := hash.Sum64()
			// Observe actual backend lock waiters, rather than inferring concurrency
			// from elapsed time. With the lock removed, all K snapshots reach the barrier.
			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
			ready := false
			for !ready {
				var waiters int64
				require.NoError(t, base.RDB.Database.WithContext(core.WithSystemContext(ctx)).Raw(
					"SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted AND classid = ? AND objid = ? AND objsubid = 1",
					int64(key>>32), int64(key&0xffffffff)).Scan(&waiters).Error)
				ready = counted.Load() == k || (counted.Load() == 1 && waiters == k-1)
				if !ready {
					select {
					case <-ticker.C:
					case <-ctx.Done():
						t.Fatal("batches neither overlapped their counts nor waited on the admission lock")
					}
				}
			}
			if bypass {
				require.EqualValues(t, k, counted.Load(), "negative control needs all pre-insert snapshots")
			} else {
				require.EqualValues(t, 1, counted.Load(), "only the holder may count before release")
			}
			unblock()
			successes, refusals := 0, 0
			for i := 0; i < k; i++ {
				select {
				case err := <-results:
					if err == nil {
						successes++
						continue
					}
					var rejection *BatchRejected
					require.True(t, errors.As(err, &rejection), "unexpected admission error: %v", err)
					require.Equal(t, RejectHeldCeilingExceeded, rejection.Code)
					refusals++
				case <-ctx.Done():
					t.Fatal("batch admission did not finish")
				}
			}
			var undelivered int64
			require.NoError(t, base.RDB.DB(ctx).Model(&Command{}).Where("status IN ?", undeliveredStatusStrings()).Count(&undelivered).Error)
			if bypass {
				require.Equal(t, k, successes)
				require.EqualValues(t, 1+k*m, undelivered)
				require.Greater(t, undelivered, int64(ceiling), "negative control did not expose overshoot")
			} else {
				require.Equal(t, 2, successes)
				require.Equal(t, k-2, refusals)
				require.EqualValues(t, 9, undelivered)
				require.LessOrEqual(t, undelivered, int64(ceiling))
			}
		})
	}
}

func TestPostgresPassLocksExcludePeersAndRelease(t *testing.T) {
	a := newPostgresApi(t)
	b := batchLockReplica(t, a)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for i, holder := range passLockers(a) {
		entered, release := make(chan struct{}), make(chan struct{})
		done := make(chan error, 1)
		var once sync.Once
		unblock := func() { once.Do(func() { close(release) }) }
		// Cleanup also unblocks the holder on an assertion failure.
		t.Cleanup(unblock)
		go func() {
			ran, err := holder(ctx, func() error {
				close(entered)
				select {
				case <-release:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			})
			if err == nil && !ran {
				err = fmt.Errorf("holder pass %d did not acquire", i)
			}
			done <- err
		}()
		select {
		case <-entered:
		case err := <-done:
			t.Fatalf("holder failed: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		for j, peer := range passLockers(b) {
			called := false
			ran, err := peer(ctx, func() error { called = true; return nil })
			require.NoError(t, err)
			require.Equal(t, i != j, ran, "holder %d, contender %d", i, j)
			require.Equal(t, ran, called)
		}
		unblock()
		require.NoError(t, <-done)
		called := false
		ran, err := passLockers(b)[i](ctx, func() error { called = true; return nil })
		require.NoError(t, err)
		require.True(t, ran)
		require.True(t, called)
	}
}
