// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package processor

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// liveReading is a batch of one ordinary reading from its own source.
func liveReading(tenant string, n int) []pendingEvent {
	batch := trackedBatchFrom("inbound-events", tenant, 1)
	event := batch[0].event
	event.OccurredTime = batchT0.Add(time.Duration(n) * time.Millisecond)
	event.RecoverySource = fmt.Sprintf("inbound-events:1:%x:0", n)
	return batch
}

// Live batches of one tenant overlap all the time, so its replay lock is never free of them. A
// replay must still get its turn, and so must the requests and claims on the tenant's budget row.
func TestIntegrationReplayIsNotStarvedByOverlappingLiveBatches(t *testing.T) {
	mgr, _ := newFenceBenchManager(t, "itreplaystarve", true)
	api := model.NewApi(mgr)
	worker := &EventPersistenceWorker{Api: api, replayEnabled: true}
	tenant := fmt.Sprintf("busy%d", time.Now().UnixNano())
	ctx := core.WithTenant(context.Background(), tenant)
	require.NoError(t, api.DebitReplayAdmission(ctx), "the tenant has replayed before")

	const writers = 8
	var next, entered, committed atomic.Int64
	next.Store(1000)
	stop := make(chan struct{})
	errs := make(chan error, writers)
	var group sync.WaitGroup
	for range writers {
		group.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				batch := liveReading(tenant, int(next.Add(1)))
				err := api.PersistInTx(context.Background(), func(tx *gorm.DB) error {
					_, err := worker.writeGrouped(tx, batch)
					// Commit once a newer batch is inside too, so that the overlap has no gap. A newer
					// batch that has to queue lets this one go after a moment.
					mine, until := entered.Add(1), time.Now().Add(200*time.Millisecond)
					for err == nil && entered.Load() == mine && time.Now().Before(until) {
						time.Sleep(time.Millisecond)
					}
					return err
				})
				if err != nil {
					errs <- err
					return
				}
				committed.Add(1)
			}
		})
	}
	defer func() {
		close(stop)
		group.Wait()
		close(errs)
		for err := range errs {
			require.NoError(t, err)
		}
	}()
	require.Eventually(t, func() bool { return committed.Load() > 4*writers || len(errs) > 0 },
		20*time.Second, time.Millisecond, "the live batches do not run")

	timed := func(what string, fn func(context.Context) error) {
		limited, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		started, before := time.Now(), committed.Load()
		err := fn(limited)
		t.Logf("%s took %s beside %d live commits", what, time.Since(started).Round(time.Millisecond), committed.Load()-before)
		require.NoError(t, err, "%s was held off by the live batches", what)
	}
	for i := range 5 {
		timed("replay write", func(ctx context.Context) error {
			return api.PersistInTx(ctx, func(tx *gorm.DB) error {
				outcome, err := worker.replayWrite(ctx, tx, *liveReading(tenant, i+1)[0].event)
				if err == nil {
					require.Equal(t, model.ReplayReplayed, outcome)
				}
				return err
			})
		})
		timed("budget debit", api.DebitReplayAdmission)
	}
	after := committed.Load()
	require.Eventually(t, func() bool { return committed.Load() > after+writers }, 10*time.Second, time.Millisecond,
		"the live batches go on")
}

// A live batch that stays open holds a replay off only for the bounded wait: the replay gives the
// item back undecided, and the tenant's next live batch gets through before the first one ends.
func TestIntegrationReplayGivesUpItsWaitForAnOpenLiveBatch(t *testing.T) {
	mgr, _ := newFenceBenchManager(t, "itreplaywait", true)
	api := model.NewApi(mgr)
	worker := &EventPersistenceWorker{Api: api, replayEnabled: true}
	tenant := fmt.Sprintf("open%d", time.Now().UnixNano())
	ctx := core.WithTenant(context.Background(), tenant)
	replay := func() error {
		return api.PersistInTx(ctx, func(tx *gorm.DB) error {
			_, err := worker.replayWrite(ctx, tx, *liveReading(tenant, 1)[0].event)
			return err
		})
	}
	// The chunk the readings go to exists already: creating it would hold the next batch off.
	require.NoError(t, writeTracked(t, worker, liveReading(tenant, 4)))
	written, commit := make(chan error, 1), make(chan struct{})
	first := make(chan error, 1)
	go func() {
		first <- api.PersistInTx(ctx, func(tx *gorm.DB) error {
			_, err := worker.writeGrouped(tx, liveReading(tenant, 2))
			written <- err
			<-commit
			return err
		})
	}()
	require.NoError(t, <-written)
	waiting := make(chan error, 1)
	go func() { waiting <- replay() }()
	queued := func(n int64) func() bool {
		return func() bool {
			var found int64
			require.NoError(t, mgr.DB(core.WithSystemContext(ctx)).Raw("SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' "+
				"AND NOT granted AND database = (SELECT oid FROM pg_database WHERE datname = current_database())").Scan(&found).Error)
			return found == n
		}
	}
	require.Eventually(t, queued(1), 5*time.Second, 5*time.Millisecond, "the replay waits for the open batch")
	second := make(chan error, 1)
	go func() { second <- writeTracked(t, worker, liveReading(tenant, 3)) }()
	require.Eventually(t, queued(2), 5*time.Second, 5*time.Millisecond, "the next batch queues behind the replay")

	within := func(what string, done <-chan error) error {
		select {
		case err := <-done:
			return err
		case <-time.After(8 * time.Second):
			close(commit)
			t.Fatalf("%s waited for as long as the first batch stayed open", what)
			return nil
		}
	}
	err := within("the replay", waiting)
	require.ErrorIs(t, err, errReplayWait)
	require.True(t, rdb.IsLockNotAvailable(err))
	require.NoError(t, within("the next live batch", second))
	close(commit)
	require.NoError(t, <-first)
	require.NoError(t, replay(), "the same item is written once the batch has ended")
	require.EqualValues(t, 4, tenantEvents(t, mgr.Database, tenant))

	// Only the wait for the lock is bounded, not the statements after it.
	require.NoError(t, api.PersistInTx(ctx, func(tx *gorm.DB) error {
		var before, after string
		require.NoError(t, tx.Raw("SHOW lock_timeout").Scan(&before).Error)
		require.NoError(t, model.LockReplayWrites(ctx, tx))
		require.NoError(t, tx.Raw("SHOW lock_timeout").Scan(&after).Error)
		require.Equal(t, before, after)
		return nil
	}))
}
