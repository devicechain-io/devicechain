// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// The claim machinery's concurrency, privileges and deletion race against a real PostgreSQL
// server, AS THE AREA'S RUNTIME ROLE (see storage_integration_test.go for the fixture).
//
//	DC_IT_PGPORT=$PORT go test -tags integration -count=1 ./model/ -run 'TestTick' -v
package model

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type pgTick struct {
	f   *pgFixture
	st  storage
	api *Api
}

func newPGTick(t *testing.T) pgTick {
	f := newPGFixture(t)
	owner := f.asOwner()
	st := storage{raw: func(stmt string, args ...any) error { return owner.Exec(stmt, args...).Error }}
	api := NewApi(f.serve(), newStoreSeam())
	st.api = func(Seam) *Api { return api }
	return pgTick{f: f, st: st, api: api}
}

func countAs(t *testing.T, p pgTick, q string, args ...any) int64 {
	t.Helper()
	var n int64
	require.NoError(t, p.f.asOwner().Raw(q, args...).Scan(&n).Error)
	return n
}

func TestConfigurationCountCompletionRejectsLeaseExpiredDuringLockWait(t *testing.T) {
	checkCountCompletionWait(t, false)
}

func TestConfigurationCountCompletionRechecksTenantAfterCountRowWait(t *testing.T) {
	checkCountCompletionWait(t, true)
}

func checkCountCompletionWait(t *testing.T, countLock bool) {
	t.Helper()
	for _, tc := range []struct {
		name   string
		reject bool
	}{{"reject", true}, {"live", false}} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPGTick(t)
			ctx := tenantCtx(tenantA)
			in := mustPublish(t, p.api, tenantA, create(t, p.api, tenantA, "counts", spec{}))
			_, err := p.api.ReadConfigurationCounts(ctx, in.Token, nil)
			require.NoError(t, err)
			key := configurationCountRow{TenantId: tenantA, IntentId: int64(in.ID)}
			lease, err := p.api.claimConfigurationCounts(ctx, key)
			require.NoError(t, err)
			require.NotNil(t, lease)

			blocker := p.f.asOwner().Begin()
			require.NoError(t, blocker.Error)
			defer blocker.Rollback()
			lock := "SELECT id FROM intents WHERE tenant_id = ? AND id = ? FOR UPDATE"
			if countLock {
				lock = "SELECT intent_id FROM intent_configuration_counts WHERE tenant_id = ? AND intent_id = ? FOR UPDATE"
			}
			require.NoError(t, blocker.Exec(lock, tenantA, in.ID).Error)
			p.api.LockTimeout = 5 * time.Second
			if tc.reject && !countLock {
				require.NoError(t, p.st.raw(`UPDATE intent_configuration_counts SET lease_until = clock_timestamp() + interval '1 second'
					WHERE tenant_id = ? AND intent_id = ?`, tenantA, in.ID))
			}
			var inactive atomic.Bool
			done := make(chan error, 1)
			go func() {
				observation := &ConfigurationCountObservation{ObservedAt: time.Now().UTC(), Profiles: map[string]ConfigurationCohort{}}
				done <- p.api.completeConfigurationCounts(ctx, lease, observation, nil, func(context.Context, string) bool { return !inactive.Load() })
			}()
			// Prove the worker is queued behind this transaction while its lease is still live.
			require.Eventually(t, func() bool {
				var waiting bool
				err := blocker.Raw(`SELECT EXISTS (SELECT 1 FROM pg_locks
					WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))`).Scan(&waiting).Error
				return err == nil && waiting
			}, 2*time.Second, 10*time.Millisecond)
			var before configurationCountRow
			require.NoError(t, blocker.Where("tenant_id = ? AND intent_id = ?", tenantA, in.ID).Take(&before).Error)
			now, err := p.api.dbNow(blocker)
			require.NoError(t, err)
			require.True(t, before.LeaseUntil.Time.After(now))
			if tc.reject && countLock {
				inactive.Store(true)
			} else if tc.reject {
				require.Eventually(t, func() bool {
					now, err := p.api.dbNow(blocker)
					return err == nil && !now.Before(before.LeaseUntil.Time)
				}, 2*time.Second, 10*time.Millisecond)
			}
			require.NoError(t, blocker.Rollback().Error)
			require.NoError(t, <-done)
			require.NoError(t, p.api.RDB.DB(ctx).Take(&key).Error)
			if tc.reject {
				require.Equal(t, before, key, "rejected completion must leave the entire row untouched")
			} else {
				require.True(t, key.Snapshot.Valid)
				require.False(t, key.LeaseUntil.Valid)
			}
		})
	}
}

func TestTickIndexedDiscoveryAndLegacyLifecycleWrite(t *testing.T) {
	p := newPGTick(t)
	id := plant(t, p.st, p.api, tenantA, "indexed-due", intent.LifecycleShadow)
	c := mustAcquire(t, p.api, tenantA, id)
	_, err := p.api.CompleteEvaluation(tenantCtx(tenantA), c, recorded(1))
	require.NoError(t, err)
	require.NoError(t, p.st.raw("UPDATE intent_runtime SET next_due_at = now() + interval '1 day' WHERE intent_id = ?", id))
	require.Empty(t, candidateIDs(t, p.api, 20))

	// The legacy writer updates only the existing lifecycle columns, under the runtime login.
	old := p.f.asRole()
	require.NoError(t, old.Exec("UPDATE intents SET epoch = epoch + 1 WHERE id = ?", id).Error)
	require.Equal(t, []TickCandidate{{TenantID: tenantA, IntentID: id}}, candidateIDs(t, p.api, 20))
	require.Equal(t, c.Epoch+1, mustAcquire(t, p.api, tenantA, id).Epoch)

	// A freshly migrated table has no statistics, and the planner then prices a scan of the tenant's
	// whole intents index (with the epoch filter applied after) the same as the partial due index.
	// Statistics are what production has, and what this plan check is about.
	require.NoError(t, p.f.asOwner().Exec("ANALYZE intents").Error)
	require.NoError(t, p.f.asOwner().Exec("ANALYZE intent_runtime").Error)
	require.NoError(t, old.Transaction(func(tx *gorm.DB) error {
		require.NoError(t, tx.Exec("SET LOCAL enable_seqscan = off").Error)
		var plan []string
		now := time.Now()
		require.NoError(t, tx.Raw("EXPLAIN "+dueSampleSQL+" SELECT * FROM sample", now, reconciledLifecycles(), 80, now, reconciledLifecycles(), 80).Scan(&plan).Error)
		require.Contains(t, fmt.Sprint(plan), "idx_intent_epoch_due")
		require.Contains(t, fmt.Sprint(plan), "idx_intent_runtime_queue")
		return nil
	}))
}

func TestTickCannotParkAnIntentWhileLegacyResumeHoldsItsRow(t *testing.T) {
	p := newPGTick(t)
	id := plant(t, p.st, p.api, tenantA, "concurrent-resume", intent.LifecycleShadow)
	oldClaim := mustAcquire(t, p.api, tenantA, id)
	require.NoError(t, p.f.asRole().Exec("UPDATE intents SET lifecycle = 'SUSPENDED', epoch = epoch + 1 WHERE id = ?", id).Error)
	writer := p.f.asRole().Begin()
	require.NoError(t, writer.Error)
	defer writer.Rollback()
	require.NoError(t, writer.Exec("UPDATE intents SET lifecycle = 'SHADOW', epoch = epoch + 1 WHERE id = ?", id).Error)
	p.api.LockTimeout = 150 * time.Millisecond
	_, _, err := p.api.AcquireIntent(t.Context(), tenantA, id, "blocked-park")
	require.True(t, isLockTimeout(err), "the competing lifecycle write must hold the intent lock: %v", err)
	require.True(t, runtimeOf(t, p.api, tenantA, id).ClaimUntil.Valid)
	require.NoError(t, writer.Commit().Error)
	newClaim := mustAcquire(t, p.api, tenantA, id)
	require.Greater(t, newClaim.Gen, oldClaim.Gen)
	require.ErrorIs(t, p.api.RenewClaim(t.Context(), oldClaim), ErrClaimLost)
}

// Many pods ask for one due intent at once: exactly one holds it, the generation moved once.
func TestTickConcurrentAcquiresYieldOneClaim(t *testing.T) {
	p := newPGTick(t)
	id := plant(t, p.st, p.api, tenantA, "race", intent.LifecycleShadow)
	for round := 0; round < 3; round++ {
		due(t, p.st, id)
		var claimed, held atomic.Int32
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, out, err := p.api.AcquireIntent(tenantCtx(tenantA), tenantA, id, "pass-1")
				require.NoError(t, err)
				switch out {
				case AcquireClaimed:
					claimed.Add(1)
				case AcquireHeld:
					held.Add(1)
				}
			}()
		}
		close(start)
		wg.Wait()
		require.Equal(t, int32(1), claimed.Load(), "round %d", round)
		require.Equal(t, int32(7), held.Load())
		require.Equal(t, int64(round+1), runtimeOf(t, p.api, tenantA, id).ClaimGen)
	}
}

// Worker 1 is parked inside its completion (after the fence read) while its lease lapses and
// worker 2 takes over and completes. Worker 1 then resumes: its fencing write matches nothing and
// the whole transaction rolls back.
func TestTickAStalledCompletionLosesToItsSuccessor(t *testing.T) {
	p := newPGTick(t)
	id := plant(t, p.st, p.api, tenantA, "stall", intent.LifecycleShadow)
	w1 := mustAcquire(t, p.api, tenantA, id)

	parked, release := make(chan struct{}), make(chan struct{})
	p.api.tick.afterFence = func(c *Claim) error {
		if c.Gen == w1.Gen {
			close(parked)
			<-release
		}
		return nil
	}
	errc := make(chan error, 1)
	go func() {
		done := recorded(1)
		done.Events = []CompletionEvent{{Kind: "STATUS", Code: "STALE"}}
		_, err := p.api.CompleteEvaluation(tenantCtx(tenantA), w1, done)
		errc <- err
	}()
	<-parked
	due(t, p.st, id)
	w2 := mustAcquire(t, p.api, tenantA, id)
	_, err := p.api.CompleteEvaluation(tenantCtx(tenantA), w2, recorded(2))
	require.NoError(t, err)
	close(release)
	require.ErrorIs(t, <-errc, ErrClaimLost)

	plans := plansOf(t, p.api, tenantA, id)
	require.Len(t, plans, 1)
	require.Equal(t, digest(2), plans[0].InputsDigest)
	require.Equal(t, w2.Gen, plans[0].ClaimGen)
	require.Empty(t, eventsByID(t, p.api, tenantA, id), "the stalled worker's event rolled back with it")
	require.Equal(t, digest(2), runtimeOf(t, p.api, tenantA, id).LastInputsDigest)
}

// The deletion race (the erasure fence's window), three cases:
//
//   - the fence is planted BEFORE the completion's fence read: nothing is written;
//   - the fence is planted AFTER it: the plant is not blocked by the parked completion (the fence
//     read is a plain SELECT), the completion commits, and one sweep of the tenant's rows leaves a
//     clean residual scan;
//   - a completion left idle in its transaction is ended by the server and writes nothing.
func TestTickTheDeletionRace(t *testing.T) {
	plantFence := func(p pgTick) {
		require.NoError(t, p.st.raw(`INSERT INTO purged_tenants (token, epoch, planted_at) VALUES (?, now(), now())`, tenantA))
	}
	residual := func(p pgTick) int64 {
		return countAs(t, p, `SELECT (SELECT count(*) FROM intent_runtime WHERE tenant_id = ?)
			+ (SELECT count(*) FROM intent_plans WHERE tenant_id = ?)
			+ (SELECT count(*) FROM intent_evaluation_events WHERE tenant_id = ?)
			+ (SELECT count(*) FROM intent_prune_queue WHERE tenant_id = ?)`, tenantA, tenantA, tenantA, tenantA)
	}

	t.Run("planted before the fence read", func(t *testing.T) {
		p := newPGTick(t)
		id := plant(t, p.st, p.api, tenantA, "before", intent.LifecycleShadow)
		c := mustAcquire(t, p.api, tenantA, id)
		p.api.tick.beforeFence = func(*Claim) error { plantFence(p); return nil }
		done := recorded(1)
		done.Events = []CompletionEvent{{Kind: "STATUS", Code: "X"}}
		_, err := p.api.CompleteEvaluation(tenantCtx(tenantA), c, done)
		require.Error(t, err)
		require.Zero(t, countAs(t, p, `SELECT count(*) FROM intent_plans`))
		require.Zero(t, countAs(t, p, `SELECT count(*) FROM intent_evaluation_events`))
		require.Zero(t, countAs(t, p, `SELECT count(*) FROM intent_prune_queue`))
	})

	t.Run("planted after the fence read", func(t *testing.T) {
		p := newPGTick(t)
		id := plant(t, p.st, p.api, tenantA, "after", intent.LifecycleShadow)
		c := mustAcquire(t, p.api, tenantA, id)
		planted := make(chan struct{})
		p.api.tick.afterFence = func(*Claim) error {
			// The completion is parked in its transaction; the plant must return regardless.
			go func() { plantFence(p); close(planted) }()
			select {
			case <-planted:
				return nil
			case <-time.After(10 * time.Second):
				t.Error("the plant was blocked by the parked completion")
				return nil
			}
		}
		done := recorded(1)
		done.Events = []CompletionEvent{{Kind: "STATUS", Code: "X"}}
		_, err := p.api.CompleteEvaluation(tenantCtx(tenantA), c, done)
		require.NoError(t, err, "a completion that read no fence commits after the plant")
		require.Equal(t, int64(1), countAs(t, p, `SELECT count(*) FROM intent_plans WHERE tenant_id = ?`, tenantA))
		require.NotZero(t, residual(p))

		// One sweep removes every row the late completion wrote; the residual scan is clean.
		require.NoError(t, p.st.raw(`DELETE FROM intent_plans WHERE tenant_id = ?`, tenantA))
		require.NoError(t, p.st.raw(`DELETE FROM intent_evaluation_events WHERE tenant_id = ?`, tenantA))
		require.NoError(t, p.st.raw(`DELETE FROM intent_prune_queue WHERE tenant_id = ?`, tenantA))
		require.NoError(t, p.st.raw(`DELETE FROM intent_runtime WHERE tenant_id = ?`, tenantA))
		require.Zero(t, residual(p))
	})

	t.Run("a stalled completion is ended by the server", func(t *testing.T) {
		p := newPGTick(t)
		p.api.CompleteIdleTimeout = time.Second
		id := plant(t, p.st, p.api, tenantA, "idle", intent.LifecycleShadow)
		c := mustAcquire(t, p.api, tenantA, id)
		p.api.tick.afterFence = func(*Claim) error { time.Sleep(3 * time.Second); return nil }
		done := recorded(1)
		done.Events = []CompletionEvent{{Kind: "STATUS", Code: "X"}}
		_, err := p.api.CompleteEvaluation(tenantCtx(tenantA), c, done)
		require.Error(t, err)
		require.Zero(t, countAs(t, p, `SELECT count(*) FROM intent_plans`))
		require.Zero(t, countAs(t, p, `SELECT count(*) FROM intent_evaluation_events`))
		require.Zero(t, countAs(t, p, `SELECT count(*) FROM intent_prune_queue`))
	})
}

// The runtime role may delete plans (the prune pass) and runtime rows, and may not rewrite a plan.
// The control runs the same UPDATE as the owner, where it succeeds: the refusal is the grant's.
func TestTickTheRuntimeRoleCannotRewriteAPlan(t *testing.T) {
	p := newPGTick(t)
	id := plant(t, p.st, p.api, tenantA, "grants", intent.LifecycleShadow)
	c := mustAcquire(t, p.api, tenantA, id)
	_, err := p.api.CompleteEvaluation(tenantCtx(tenantA), c, recorded(1))
	require.NoError(t, err)

	role := p.f.asRole()
	err = role.Exec(`UPDATE intent_plans SET drift_count = 9`).Error
	require.Error(t, err)
	require.Equal(t, "42501", sqlState(err))
	require.Error(t, role.Exec(`TRUNCATE intent_plans`).Error)
	require.Error(t, role.Exec(`UPDATE intent_events SET kind = 'X'`).Error)
	require.Equal(t, "42501", sqlState(role.Exec(`UPDATE intent_evaluation_events SET kind = 'X'`).Error))

	require.NoError(t, p.st.raw(`UPDATE intent_plans SET drift_count = 9`), "control: the owner may")
	require.NoError(t, role.Exec(`DELETE FROM intent_plans WHERE intent_id = ?`, id).Error, "the prune pass may delete")
	require.NoError(t, role.Exec(`DELETE FROM intent_runtime WHERE intent_id = ?`, id).Error)
}

func TestOutcomeTakeoverAsRuntimeRole(t *testing.T) {
	st := pgStorage(t)
	api, f, _ := trial(t, st)
	other, ctx := st.api(f), tenantCtx(tenantA)
	other.OutcomePreview = true
	f.during = func() {
		f.during = nil
		require.NoError(t, other.tickOutcomes(ctx))
		require.Empty(t, decisions(t, other))
		require.NoError(t, st.raw("UPDATE outcome_runtime SET claim_until = clock_timestamp() WHERE tenant_id = ?", tenantA))
		require.NoError(t, other.tickOutcomes(ctx))
	}
	require.ErrorIs(t, api.tickOutcomes(ctx), ErrClaimLost)
	require.Len(t, decisions(t, api), 1)
}
