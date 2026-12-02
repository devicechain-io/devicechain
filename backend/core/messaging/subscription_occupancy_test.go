// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/kv"
	"github.com/devicechain-io/dc-microservice/occupancy"
	nats "github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// awaitOccupancyStore waits for the store's background open to finish.
func awaitOccupancyStore(t *testing.T, s occupancy.Store) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		_, _, err := s.Get(context.Background(), "r.probe")
		if errors.Is(err, occupancy.ErrNotFound) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the subscription occupancy bucket never opened: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// The store answers a real broker's refusals in the ledger's vocabulary. The in-memory
// store the ledger's own tests run on is a claim about how the bucket behaves; this is
// the bucket.
func TestSubscriptionOccupancyStoreAgainstTheBroker(t *testing.T) {
	nmgr, cleanup := newTestManager(t)
	defer cleanup()
	s := nmgr.SubscriptionOccupancyStore()

	// Not open yet: the first call answers at once rather than waiting on the broker.
	if _, _, err := s.Get(context.Background(), "t.x"); err != nil && !errors.Is(err, occupancy.ErrNotFound) &&
		!errors.Is(err, errOccupancyNotOpen) {
		t.Fatalf("a call before the bucket opened answered %v", err)
	}
	awaitOccupancyStore(t, s)
	ctx := context.Background()

	info, err := nmgr.js.StreamInfo(kvStreamPrefix + SubscriptionOccupancyBucketName("test"))
	if err != nil {
		t.Fatalf("the bucket was not created under its declared name: %v", err)
	}
	if info.Config.MaxAge != kv.SubscriptionOccupancyTTL {
		t.Errorf("bucket lifetime = %s, want the lease %s", info.Config.MaxAge, kv.SubscriptionOccupancyTTL)
	}
	if b, _ := kv.Lookup(kv.BucketSubscriptionOccupancy); info.Config.MaxBytes != b.MaxBytes {
		t.Errorf("bucket ceiling = %d, want its own declared %d", info.Config.MaxBytes, b.MaxBytes)
	}

	rev, err := s.Create(ctx, "t.x", []byte("one"))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := s.Create(ctx, "t.x", []byte("again")); !errors.Is(err, occupancy.ErrConflict) {
		t.Fatalf("a create over a live key answered %v, want ErrConflict", err)
	}
	value, got, err := s.Get(ctx, "t.x")
	if err != nil || string(value) != "one" || got != rev {
		t.Fatalf("get = %q rev %d err %v, want one rev %d", value, got, err, rev)
	}
	rev2, err := s.Update(ctx, "t.x", []byte("two"), rev)
	if err != nil {
		t.Fatalf("update at the current revision: %v", err)
	}
	// 🔴 The stale update is the case that matters: the broker answers it with a
	// wrong-last-sequence API error, and reading that as a failure would send the
	// ledger to per-replica counting exactly when two replicas admit together.
	if _, err := s.Update(ctx, "t.x", []byte("stale"), rev); !errors.Is(err, occupancy.ErrConflict) {
		t.Fatalf("an update at a stale revision answered %v, want ErrConflict", err)
	}
	if value, got, _ := s.Get(ctx, "t.x"); string(value) != "two" || got != rev2 {
		t.Fatalf("after a refused update the key holds %q rev %d, want two rev %d", value, got, rev2)
	}

	if err := s.Put(ctx, "r.a", []byte("1")); err != nil {
		t.Fatalf("put: %v", err)
	}
	if _, _, err := s.Get(ctx, "r.a"); err != nil {
		t.Fatalf("get after put: %v", err)
	}
	if err := s.Delete(ctx, "r.a"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, _, err := s.Get(ctx, "r.a"); !errors.Is(err, occupancy.ErrNotFound) {
		t.Fatalf("a deleted key answered %v, want ErrNotFound", err)
	}
	if err := s.Delete(ctx, "r.never"); err != nil {
		t.Fatalf("deleting an absent key: %v", err)
	}
	// A deleted key can be created again, which is how a tenant's document comes back.
	if _, err := s.Create(ctx, "r.a", []byte("1")); err != nil {
		t.Fatalf("create over a deleted key: %v", err)
	}
}

// Two ledgers over the real bucket admit exactly a tenant's allowance between them when
// their admissions race: the compare-and-set is the broker's, not a fake's.
func TestLedgersShareAnAllowanceThroughTheBroker(t *testing.T) {
	nmgr, cleanup := newTestManager(t)
	defer cleanup()
	s := nmgr.SubscriptionOccupancyStore()
	awaitOccupancyStore(t, s)

	const allowance = 12
	var unshared atomic.Int64
	newLedger := func() *occupancy.Ledger {
		return occupancy.New(occupancy.Config{
			What:     "subscriptions per tenant",
			Limit:    func(string) int { return allowance },
			Store:    s,
			LeaseTTL: kv.SubscriptionOccupancyTTL,
			OnAdmission: func(o occupancy.Outcome) {
				if o == occupancy.Unshared {
					unshared.Add(1)
				}
			},
		})
	}
	ledgers := []*occupancy.Ledger{newLedger(), newLedger(), newLedger()}
	var admitted atomic.Int64
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 90; i++ {
		wg.Add(1)
		go func(l *occupancy.Ledger) {
			defer wg.Done()
			<-start
			if _, err := l.Admit(context.Background(), "acme"); err == nil {
				admitted.Add(1)
			}
		}(ledgers[i%len(ledgers)])
	}
	close(start)
	wg.Wait()
	if n := unshared.Load(); n != 0 {
		t.Fatalf("%d admissions fell back to a replica's own count against a healthy broker: "+
			"a lost compare-and-set is being read as a store failure", n)
	}
	if got := admitted.Load(); got != allowance {
		t.Fatalf("three ledgers admitted %d between them, want exactly the allowance of %d", got, allowance)
	}
	// And a second tenant is untouched.
	if _, err := ledgers[0].Admit(context.Background(), "globex"); err != nil {
		t.Fatalf("another tenant was refused: %v", err)
	}
}

// Process loss, on the broker's own clock: a ledger that stops running holds its places
// until the bucket expires its liveness key, and no longer than the recovery bound. The
// bucket here is the real one in everything but its lifetime, which is two seconds so
// the test can wait it out.
func TestADeadLedgersPlacesExpireOnTheBroker(t *testing.T) {
	nmgr, cleanup := newTestManager(t)
	defer cleanup()
	const lease = 2 * time.Second
	const bucket = "short_lived_occupancy"
	if _, err := nmgr.js.CreateKeyValue(&nats.KeyValueConfig{Bucket: bucket, TTL: lease}); err != nil {
		t.Fatal(err)
	}
	s := &occupancyStore{open: func() (jetstream.KeyValue, error) {
		js, err := jetstream.New(nmgr.nc)
		if err != nil {
			return nil, err
		}
		return js.KeyValue(context.Background(), bucket)
	}}
	awaitOccupancyStore(t, s)
	newLedger := func() *occupancy.Ledger {
		return occupancy.New(occupancy.Config{
			What: "subscriptions per tenant", Limit: func(string) int { return 2 }, Store: s, LeaseTTL: lease,
		})
	}
	dead, live := newLedger(), newLedger()
	died := time.Now()
	for i := 0; i < 2; i++ {
		if _, err := dead.Admit(context.Background(), "acme"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := live.Admit(context.Background(), "acme"); err == nil {
		t.Fatal("the allowance did not hold across ledgers")
	}
	// The dead ledger is never touched again. Ask until the live one is admitted.
	for {
		if _, err := live.Admit(context.Background(), "acme"); err == nil {
			break
		}
		if time.Since(died) > live.RecoveryBound()+5*time.Second {
			t.Fatalf("a dead ledger's places were still counted %s after it stopped (bound %s)",
				time.Since(died), live.RecoveryBound())
		}
		time.Sleep(50 * time.Millisecond)
	}
	if early := time.Since(died); early < lease-200*time.Millisecond {
		t.Fatalf("the places were given away after %s, before the %s lease had run: a live "+
			"replica would lose them the same way", early, lease)
	}
}
