// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// The bucket fence against a real PostgreSQL, through device-state's real migration chain, with
// two connection pools standing in for two device-state pods.
//
// Run with the integration tag against a server on DC_IT_PGHOST/DC_IT_PGPORT (user and password
// postgres unless DC_IT_PGUSER/DC_IT_PGPASSWORD say otherwise), as hack/integration-tests.sh does.
package affinity_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-state/affinity"
	"github.com/devicechain-io/dc-device-state/model"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func itEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// newPods migrates a fresh instance database and returns two pools over it: two pods.
func newPods(t *testing.T, name string) (instance string, a, b *gorm.DB) {
	t.Helper()
	port, err := strconv.Atoi(itEnv("DC_IT_PGPORT", "5432"))
	require.NoError(t, err, "DC_IT_PGPORT must be numeric")
	host, user, pass := itEnv("DC_IT_PGHOST", "localhost"), itEnv("DC_IT_PGUSER", "postgres"), itEnv("DC_IT_PGPASSWORD", "postgres")
	instance = strings.ToLower(fmt.Sprintf("dsaff%d%s", time.Now().UnixNano()%1_000_000_000, name))
	require.NoError(t, rdbtest.EnsureDatabase(context.Background(), host, port, user, pass, instance, ""))
	open := func() *gorm.DB {
		mgr := &rdb.RdbManager{
			Microservice: &core.Microservice{InstanceId: instance, FunctionalArea: "device-state"},
			Migrations:   model.Migrations,
			InstanceConfig: config.DatastoreConfiguration{
				Type:          "timescaledb",
				Configuration: map[string]interface{}{"hostname": host, "port": port, "username": user, "password": pass},
			},
		}
		require.NoError(t, mgr.ExecuteInitialize(context.Background()))
		t.Cleanup(func() {
			if sqldb, err := mgr.Database.DB(); err == nil {
				_ = sqldb.Close()
			}
		})
		return mgr.Database.WithContext(core.WithSystemContext(context.Background()))
	}
	a, b = open(), open()
	require.NoError(t, a.Exec(`CREATE TABLE IF NOT EXISTS "device-state".affinity_probe (bucket integer, writer text, at timestamptz DEFAULT clock_timestamp())`).Error)
	return instance, a, b
}

var affinityTables = []string{
	"projection_affinity_bootstrap", "projection_affinity_worker_leases", "projection_affinity_bucket_leases",
	"projection_affinity_relay_leases", "projection_affinity_relay_progress", "projection_affinity_bucket_checkpoints",
	"projection_affinity_source_dedup", "projection_affinity_source_dispositions",
}

// The migration builds all eight tables empty, survives being run again on top of itself (as
// it is after a partial failure), and gives the two tenant ledgers the tenant_id column and
// index the purge deletes by.
func TestAffinityMigrationBuildsEmptyTablesAndReplays(t *testing.T) {
	_, db, _ := newPods(t, "mig")
	var migrate func(*gorm.DB) error
	for _, m := range model.Migrations {
		if m.ID == model.ProjectionAffinityMigrationID {
			migrate = m.Migrate
		}
	}
	require.NotNil(t, migrate, "the affinity migration is in the chain")
	require.NoError(t, migrate(db), "replaying the migration over itself")
	require.NoError(t, migrate(db), "and again")
	for _, table := range affinityTables {
		var n int64
		require.NoError(t, db.Raw(`SELECT count(*) FROM "device-state".`+table).Scan(&n).Error, table)
		require.Zero(t, n, "%s is created empty", table)
	}
	for _, table := range []string{"projection_affinity_source_dedup", "projection_affinity_source_dispositions"} {
		var n int64
		require.NoError(t, db.Raw(`SELECT count(*) FROM pg_indexes WHERE schemaname = 'device-state' AND tablename = ? `+
			`AND indexdef LIKE '%(tenant_id)%'`, table).Scan(&n).Error)
		require.EqualValues(t, 1, n, "%s has its tenant index", table)
	}
	// A lease holds owner and expiry together or neither.
	err := db.Exec(`INSERT INTO "device-state".projection_affinity_bucket_leases (routing_version, bucket, owner_id, generation) ` +
		`VALUES (1, 0, 'x', 1)`).Error
	require.Error(t, err, "an owner without an expiry is refused")
}

// overlapDetector counts mutation bodies that ran at the same time for the same bucket.
type overlapDetector struct {
	mu       sync.Mutex
	active   map[int]int
	overlaps int
}

func (d *overlapDetector) enter(bucket int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.active == nil {
		d.active = map[int]int{}
	}
	if d.active[bucket] > 0 {
		d.overlaps++
	}
	d.active[bucket]++
}

func (d *overlapDetector) exit(bucket int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.active[bucket]--
}

type mutateFunc func(ctx context.Context, fence *affinity.Fence, db *gorm.DB, l affinity.Lease, fn func(*gorm.DB) error) error

type raceResult struct {
	claimWaited     bool  // B's takeover was still waiting, on the advisory lock, while A's stalled transaction was open
	staleRejected   bool  // A's next transaction after the takeover was refused
	staleBodyCalled bool  // its mutation body ran its write to completion
	staleErr        error // what A's stale transaction returned
	staleCommitted  int64 // the rows A's stale transaction left behind, read back after it returned
	overlaps        int
	bGeneration     int64
}

// leaseRace is the slice's central schedule: owner A passes the fence and stalls inside its
// transaction past its lease expiry; B tries to take the bucket over; A finishes; B writes; A
// comes back with its old lease.
func leaseRace(t *testing.T, mutate mutateFunc) raceResult {
	t.Helper()
	instance, podA, podB := newPods(t, "race")
	fence, err := affinity.NewFence(instance)
	require.NoError(t, err)
	ctx := context.Background()
	const bucket = 5
	var det overlapDetector
	var res raceResult

	leaseA, err := fence.Claim(ctx, podA, "pod-a", affinity.RoutingVersion, bucket, time.Second)
	require.NoError(t, err)
	require.EqualValues(t, 1, leaseA.Generation)

	started, resume, aDone := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	// Every wait is bounded: a schedule that goes wrong fails here, naming the step, instead of
	// leaving the package to time out.
	const stepTimeout = 30 * time.Second
	waitA := func(what string) error {
		t.Helper()
		select {
		case err := <-aDone:
			return err
		case <-time.After(stepTimeout):
			t.Fatalf("A's transaction did not end: %s", what)
			return nil
		}
	}
	// A failed assertion must not leave A parked in its transaction: the pool's Close in
	// cleanup would wait for it forever, and a hang reads as neither a pass nor a failure.
	var resumeOnce sync.Once
	release := func() { resumeOnce.Do(func() { close(resume) }) }
	t.Cleanup(release)
	go func() {
		aDone <- mutate(ctx, fence, podA, leaseA, func(tx *gorm.DB) error {
			det.enter(bucket)
			defer det.exit(bucket)
			close(started)
			<-resume
			return tx.Exec(`INSERT INTO "device-state".affinity_probe (bucket, writer) VALUES (?, 'a')`, bucket).Error
		})
	}()
	select {
	case <-started:
	case err := <-aDone:
		t.Fatalf("A's mutation returned before its body ran: %v", err)
	case <-time.After(stepTimeout):
		t.Fatal("A's mutation body never started")
	}
	time.Sleep(1300 * time.Millisecond) // A stalls past its 1s lease

	type claimed struct {
		lease affinity.Lease
		err   error
	}
	claimCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	bClaim := make(chan claimed, 1)
	go func() {
		l, err := fence.Claim(claimCtx, podB, "pod-b", affinity.RoutingVersion, bucket, 10*time.Second)
		bClaim <- claimed{l, err}
	}()

	var b claimed
	bReturned := false
	select {
	case b = <-bClaim:
		// The takeover did not wait for A's open transaction (or failed).
		bReturned = true
	case <-time.After(1500 * time.Millisecond):
		var waiting int64
		require.NoError(t, podA.Raw(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() `+
			`AND wait_event_type = 'Lock' AND wait_event = 'advisory'`).Scan(&waiting).Error)
		res.claimWaited = waiting == 1
	}
	if bReturned && b.err == nil && b.lease.Owner != "" {
		// B already owns the bucket while A is mid-transaction: let it write now.
		res.bGeneration = b.lease.Generation
		require.NoError(t, mutate(ctx, fence, podB, b.lease, func(tx *gorm.DB) error {
			det.enter(bucket)
			defer det.exit(bucket)
			return tx.Exec(`INSERT INTO "device-state".affinity_probe (bucket, writer) VALUES (?, 'b')`, bucket).Error
		}))
		release()
		require.NoError(t, waitA("after B wrote"))
	} else {
		release()
		require.NoError(t, waitA("after its release"), "A passed the fence while live, so its transaction commits")
		if !bReturned {
			select {
			case b = <-bClaim:
			case <-time.After(stepTimeout):
				t.Fatal("B's takeover never returned")
			}
		}
		require.NoError(t, b.err)
		res.bGeneration = b.lease.Generation
		require.NoError(t, mutate(ctx, fence, podB, b.lease, func(tx *gorm.DB) error {
			det.enter(bucket)
			defer det.exit(bucket)
			return tx.Exec(`INSERT INTO "device-state".affinity_probe (bucket, writer) VALUES (?, 'b')`, bucket).Error
		}))
	}

	var bodyCalled atomic.Bool
	err = mutate(ctx, fence, podA, leaseA, func(tx *gorm.DB) error {
		det.enter(bucket)
		defer det.exit(bucket)
		if err := tx.Exec(`INSERT INTO "device-state".affinity_probe (bucket, writer) VALUES (?, 'a-stale')`, bucket).Error; err != nil {
			return err
		}
		bodyCalled.Store(true)
		return nil
	})
	res.staleErr = err
	res.staleRejected = errors.Is(err, affinity.ErrStaleLease)
	res.staleBodyCalled = bodyCalled.Load()
	require.NoError(t, podB.Raw(`SELECT count(*) FROM "device-state".affinity_probe WHERE writer = 'a-stale'`).
		Scan(&res.staleCommitted).Error)
	res.overlaps = det.overlaps
	return res
}

func TestATakeoverWaitsForTheStalledOwnerAndFencesItOut(t *testing.T) {
	res := leaseRace(t, func(ctx context.Context, fence *affinity.Fence, db *gorm.DB, l affinity.Lease, fn func(*gorm.DB) error) error {
		return fence.Mutate(ctx, db, l, fn)
	})
	require.True(t, res.claimWaited, "B's takeover waits on the fence lock while A's transaction is open")
	require.EqualValues(t, 2, res.bGeneration, "the takeover bumps the generation")
	require.True(t, res.staleRejected, "A's next transaction is refused as stale")
	require.False(t, res.staleBodyCalled, "and refused before its first device-row operation")
	require.Zero(t, res.staleCommitted, "nothing of A's stale transaction committed")
	require.Zero(t, res.overlaps)
}

// NEGATIVE CONTROL: the same schedule with the transaction fence bypassed (the lease is claimed
// and taken over exactly as before, but the mutation never calls Check). The overlap detector
// must fire, and the stale owner must get through. If this control ever passes cleanly the
// detector is blind, and the fenced test above proves nothing.
func TestTheLeaseRaceWithoutTheFenceOverlaps(t *testing.T) {
	res := leaseRace(t, func(ctx context.Context, _ *affinity.Fence, db *gorm.DB, _ affinity.Lease, fn func(*gorm.DB) error) error {
		return db.WithContext(ctx).Transaction(fn)
	})
	require.False(t, res.claimWaited, "nothing holds the fence lock, so the takeover does not wait")
	require.Positive(t, res.overlaps, "the overlap detector must see A and B mutate the bucket together")
	require.False(t, res.staleRejected)
	require.NoError(t, res.staleErr, "the stale owner's transaction commits")
	require.True(t, res.staleBodyCalled, "the stale owner writes")
	require.EqualValues(t, 1, res.staleCommitted, "and its row is there to read back")
}

// Every way a lease goes stale is refused by the fence, by renewal and by release, and a stale
// release cannot free a successor's bucket.
func TestTheFenceRefusesEveryStaleLease(t *testing.T) {
	instance, podA, podB := newPods(t, "stale")
	fence, err := affinity.NewFence(instance)
	require.NoError(t, err)
	ctx := context.Background()
	const bucket = 9
	rv := affinity.RoutingVersion
	write := func(*gorm.DB) error { return nil }
	var calls atomic.Int64
	counted := func(*gorm.DB) error { calls.Add(1); return nil }

	g1, err := fence.Claim(ctx, podA, "pod-a", rv, bucket, 10*time.Second)
	require.NoError(t, err)
	require.NoError(t, fence.Mutate(ctx, podA, g1, write))

	// Another owner cannot claim a live lease.
	_, err = fence.Claim(ctx, podB, "pod-b", rv, bucket, 10*time.Second)
	require.ErrorIs(t, err, affinity.ErrBucketHeld)

	// Released: same owner, same generation, but no longer owned.
	require.NoError(t, fence.Release(ctx, podA, g1))
	require.ErrorIs(t, fence.Mutate(ctx, podA, g1, counted), affinity.ErrStaleLease)
	_, err = fence.Renew(ctx, podA, g1, 10*time.Second)
	require.ErrorIs(t, err, affinity.ErrStaleLease, "a released lease is not revived by renewal")

	// Reclaimed by the same owner: the old generation stays stale.
	g2, err := fence.Claim(ctx, podA, "pod-a", rv, bucket, 10*time.Second)
	require.NoError(t, err)
	require.EqualValues(t, 2, g2.Generation, "generations survive a release")
	require.ErrorIs(t, fence.Mutate(ctx, podA, g1, counted), affinity.ErrStaleLease)
	require.NoError(t, fence.Mutate(ctx, podA, g2, write))

	// Renewal keeps the generation and moves the expiry forward.
	r2, err := fence.Renew(ctx, podA, g2, 20*time.Second)
	require.NoError(t, err)
	require.Equal(t, g2.Generation, r2.Generation)
	require.True(t, r2.ExpiresAt.After(g2.ExpiresAt))

	// Busy: while one transaction holds the fence, another is refused at once, not queued.
	tx := podA.Begin()
	require.NoError(t, tx.Error)
	t.Cleanup(func() { tx.Rollback() }) // runs before the pools close, so a failure cannot hang them
	require.NoError(t, fence.Check(tx, r2))
	require.ErrorIs(t, fence.Mutate(ctx, podB, r2, counted), affinity.ErrFenceBusy)
	require.NoError(t, tx.Rollback().Error)
	require.NoError(t, fence.Mutate(ctx, podB, r2, write), "the fence frees when the transaction ends")

	// Expired by the database clock, with no successor: the owner may no longer write or renew.
	short, err := fence.Claim(ctx, podA, "pod-a", rv, bucket, 200*time.Millisecond)
	require.NoError(t, err)
	time.Sleep(500 * time.Millisecond)
	require.ErrorIs(t, fence.Mutate(ctx, podA, short, counted), affinity.ErrStaleLease)
	_, err = fence.Renew(ctx, podA, short, 10*time.Second)
	require.ErrorIs(t, err, affinity.ErrStaleLease, "an expired lease is not revived by renewal")

	// Taken over after expiry; the stale owner's release must not free the successor's bucket.
	gb, err := fence.Claim(ctx, podB, "pod-b", rv, bucket, 10*time.Second)
	require.NoError(t, err)
	require.Greater(t, gb.Generation, short.Generation)
	require.ErrorIs(t, fence.Release(ctx, podA, short), affinity.ErrStaleLease)
	require.NoError(t, fence.Mutate(ctx, podB, gb, write), "the successor still owns the bucket")
	require.ErrorIs(t, fence.Mutate(ctx, podA, short, counted), affinity.ErrStaleLease)
	// The successor's generation under another owner's name is not the successor's lease.
	forged := gb
	forged.Owner = "pod-a"
	require.ErrorIs(t, fence.Mutate(ctx, podA, forged, counted), affinity.ErrStaleLease)

	// A lease for a bucket that was never claimed is stale, not a pass.
	never := affinity.Lease{RoutingVersion: rv, Bucket: 2, Owner: "pod-a", Generation: 1}
	require.ErrorIs(t, fence.Mutate(ctx, podA, never, counted), affinity.ErrStaleLease)

	require.Zero(t, calls.Load(), "no refused mutation ran its body")
}

// A fenced mutation's writes commit or roll back with the fence: when the body fails, nothing it
// wrote survives, and the fence lock is free again afterwards.
func TestAFailedMutationLeavesNothingAndFreesTheFence(t *testing.T) {
	instance, podA, podB := newPods(t, "fail")
	poolA, err := podA.DB()
	require.NoError(t, err)
	poolA.SetMaxOpenConns(1)
	poolA.SetMaxIdleConns(1) // Keep A's backend alive after rollback so a leaked lock stays held.
	fence, err := affinity.NewFence(instance)
	require.NoError(t, err)
	ctx := context.Background()
	l, err := fence.Claim(ctx, podA, "pod-a", affinity.RoutingVersion, 1, time.Minute)
	require.NoError(t, err)
	boom := errors.New("boom")
	err = fence.Mutate(ctx, podA, l, func(tx *gorm.DB) error {
		if err := tx.Exec(`INSERT INTO "device-state".affinity_probe (bucket, writer) VALUES (1, 'a')`).Error; err != nil {
			return err
		}
		return boom
	})
	require.ErrorIs(t, err, boom)
	var n int64
	require.NoError(t, podA.Raw(`SELECT count(*) FROM "device-state".affinity_probe`).Scan(&n).Error)
	require.Zero(t, n)
	require.NoError(t, fence.Mutate(ctx, podB, l, func(*gorm.DB) error { return nil }),
		"a different PostgreSQL session can acquire the fence after rollback")
}
