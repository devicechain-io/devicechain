// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// The two deletions that can remove a long-text sibling a writer is about to name again —
// the parentless device deletion and the unreferenced-sibling reconciliation — against a
// long-text writer, on a REAL PostgreSQL, in both lock orders. Each interleaving is forced,
// not hoped for: the first party holds its locks in an open transaction (or is paused by a
// callback right after its locking read) until the second is seen waiting on a lock.
//
// The writer is the real one, which stores long text off-row with no inline copy, so a
// deletion that removed a sibling the committed reading names would show as a reading served
// with no text: the check that the garbage collection never deletes a referenced row under a
// concurrent write.
// Run as projection_integration_test.go describes.
package model

import (
	"context"
	"database/sql"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAnOldPodsDeviceDeletionLeavesNoSiblingAfterReconciliationOnPostgres(t *testing.T) {
	latestTextOldPodDeletion(t, newPostgresProjectionApi(t, "oldpoddelete"))
}

func TestReconciliationReleasesTheSiblingAnOldWritersReplacementLeftOnPostgres(t *testing.T) {
	latestTextOldWriterReconciliation(t, newPostgresProjectionApi(t, "oldwriters"))
}

func TestParentlessDeletionReleasesTheSiblingAnOldWritersReplacementLeftOnPostgres(t *testing.T) {
	latestTextOldWriterParentlessDeletion(t, newPostgresProjectionApi(t, "oldwritersparentless"))
}

// seedUnreferencedSibling leaves token's "mode" reading numeric, written after cutoff, and
// its sibling holding text with timestamps before cutoff: a sibling nothing names, which
// both deletions may remove — until a writer names its digest again.
func seedUnreferencedSibling(t *testing.T, api *Api, ctx context.Context, token, text string, base time.Time) {
	t.Helper()
	clock := api.RDB.Database.Config.NowFunc
	defer func() { api.RDB.Database.Config.NowFunc = clock }()
	api.RDB.Database.Config.NowFunc = func() time.Time { return base }
	require.NoError(t, api.MergeLatestMeasurements(ctx, token, []LatestMeasurementInput{{Name: "mode", TextValue: &text, OccurredTime: base}}))
	at := base.Add(2 * time.Hour)
	api.RDB.Database.Config.NowFunc = func() time.Time { return at }
	require.NoError(t, api.MergeLatestMeasurements(ctx, token, []LatestMeasurementInput{{Name: "mode",
		Value: sql.NullFloat64{Float64: 3, Valid: true}, OccurredTime: at}}))
	requireSiblings(t, api, ctx, token, 1)
}

// awaitLockWaiter returns once some session of this database is waiting for a lock.
func awaitLockWaiter(t *testing.T, api *Api, done <-chan error) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		var n int64
		require.NoError(t, api.RDB.Database.Raw(`SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&n).Error)
		if n > 0 {
			return
		}
		select {
		case err := <-done:
			t.Fatalf("the second party finished without waiting for a lock: %v", err)
		case <-time.After(20 * time.Millisecond):
		}
	}
	t.Fatal("no session waited for a lock")
}

// pauseAfterSiblingLock stops api's next locking read of the sibling table right after it
// returns, inside its transaction, until release is closed. reached is closed when it stops.
func pauseAfterSiblingLock(t *testing.T, api *Api) (reached, release chan struct{}) {
	t.Helper()
	reached, release = make(chan struct{}), make(chan struct{})
	var once sync.Once
	const name = "test:pause_after_sibling_lock"
	require.NoError(t, api.RDB.Database.Callback().Query().After("gorm:query").Register(name, func(tx *gorm.DB) {
		if tx.Statement.Schema == nil || tx.Statement.Schema.Name != "LatestMeasurementText" {
			return
		}
		if _, locking := tx.Statement.Clauses["FOR"]; !locking {
			return
		}
		once.Do(func() { close(reached); <-release })
	}))
	t.Cleanup(func() { _ = api.RDB.Database.Callback().Query().Remove(name) })
	return reached, release
}

func TestSiblingDeletionsAndALongTextWriterInBothLockOrdersOnPostgres(t *testing.T) {
	deleters := map[string]func(api *Api, ctx context.Context, token string, cutoff time.Time) error{
		"parentless-deletion": func(api *Api, ctx context.Context, token string, cutoff time.Time) error {
			_, err := api.ApplyDeviceDeleted(ctx, token, 0, cutoff)
			return err
		},
		"reconciliation": func(api *Api, ctx context.Context, _ string, _ time.Time) error {
			_, err := api.ReconcileUnreferencedTexts(ctx)
			return err
		},
	}
	for name, deleter := range deleters {
		t.Run(name, func(t *testing.T) {
			t.Run("writer-locks-first", func(t *testing.T) { writerLocksFirst(t, name == "parentless-deletion", deleter) })
			t.Run("deleter-locks-first", func(t *testing.T) { deleterLocksFirst(t, deleter) })
		})
	}
}

// writerLocksFirst: the writer has named the sibling's digest again and holds the sibling,
// uncommitted, when the deletion arrives. The deletion must not judge the sibling by a
// snapshot taken before the writer committed (parentless deletion: it waits, then
// re-checks; reconciliation: it skips the held row).
func writerLocksFirst(t *testing.T, mustWait bool, deleter func(*Api, context.Context, string, time.Time) error) {
	api := newPostgresProjectionApi(t, "textracew")
	writer := newPostgresReplica(t, api)
	ctx, cancel := context.WithTimeout(core.WithTenant(context.Background(), "acme"), 30*time.Second)
	defer cancel()
	base := time.Now().UTC().Add(-10 * time.Hour)
	text := strings.Repeat("race", 300)
	seedUnreferencedSibling(t, api, ctx, "race", text, base)

	held, release := make(chan struct{}), make(chan struct{})
	written := make(chan error, 1)
	go func() {
		written <- writer.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
			rows := coalesceMeasurements("race", []LatestMeasurementInput{{Name: "mode", TextValue: &text, OccurredTime: time.Now().UTC()}})
			if err := upsertLatestMeasurements(tx, rows); err != nil {
				close(held)
				return err
			}
			close(held)
			<-release
			return nil
		})
	}()
	<-held
	deleted := make(chan error, 1)
	go func() { deleted <- deleter(api, ctx, "race", base.Add(time.Hour)) }()
	// Each deletion has ONE required behavior while the writer holds the sibling, and the
	// test fails when it is not observed (never "either"): reconciliation must finish
	// without waiting (SKIP LOCKED) while the writer is still uncommitted; the parentless
	// deletion must be seen waiting on the writer's lock and must NOT finish before release.
	var deleteErr error
	if mustWait {
		awaitLockWaiter(t, api, deleted)
		select {
		case err := <-deleted:
			t.Fatalf("the parentless deletion finished while the writer still held the sibling: %v", err)
		default:
		}
		close(release)
		require.NoError(t, <-written)
		select {
		case deleteErr = <-deleted:
		case <-ctx.Done():
			t.Fatal("the deletion did not complete after the writer committed: possible deadlock")
		}
	} else {
		select {
		case deleteErr = <-deleted:
		case <-time.After(10 * time.Second):
			close(release)
			t.Fatal("reconciliation did not finish while the writer held the sibling: it waited instead of skipping the held row")
		}
		close(release)
		require.NoError(t, <-written)
	}
	require.NoError(t, deleteErr)
	requireStoredOffRow(t, api, ctx, "race", "mode", text)
	got := mustServedReading(t, api, ctx, "race", "mode")
	require.NotNil(t, got.TextValue, "the sibling the committed reading names was deleted")
	require.Equal(t, text, *got.TextValue)
}

// deleterLocksFirst: the deletion has locked the unreferenced sibling and is about to
// delete it when the writer names its digest again. The writer waits; the deletion removes
// the sibling (the writer's main row is not yet committed); the writer then inserts it
// afresh. Both complete and the reading is served whole.
func deleterLocksFirst(t *testing.T, deleter func(*Api, context.Context, string, time.Time) error) {
	api := newPostgresProjectionApi(t, "textraced")
	writer := newPostgresReplica(t, api)
	ctx, cancel := context.WithTimeout(core.WithTenant(context.Background(), "acme"), 30*time.Second)
	defer cancel()
	base := time.Now().UTC().Add(-10 * time.Hour)
	text := strings.Repeat("race", 300)
	seedUnreferencedSibling(t, api, ctx, "race", text, base)

	reached, release := pauseAfterSiblingLock(t, api)
	deleted := make(chan error, 1)
	go func() { deleted <- deleter(api, ctx, "race", base.Add(time.Hour)) }()
	select {
	case <-reached:
	case err := <-deleted:
		t.Fatalf("the deletion finished without locking the sibling: %v", err)
	case <-ctx.Done():
		t.Fatal("the deletion never locked the sibling")
	}
	written := make(chan error, 1)
	go func() {
		written <- writer.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
			if err := upsertLatestMeasurements(tx, coalesceMeasurements("race", []LatestMeasurementInput{{Name: "mode", TextValue: &text, OccurredTime: time.Now().UTC()}})); err != nil {
				return err
			}
			return nil
		})
	}()
	awaitLockWaiter(t, api, written)
	close(release)
	for _, ch := range []chan error{deleted, written} {
		select {
		case err := <-ch:
			require.NoError(t, err)
		case <-ctx.Done():
			t.Fatal("the deletion and the writer did not both complete: possible deadlock")
		}
	}
	requireStoredOffRow(t, api, ctx, "race", "mode", text)
	got := mustServedReading(t, api, ctx, "race", "mode")
	require.NotNil(t, got.TextValue)
	require.Equal(t, text, *got.TextValue)
}
