// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"errors"
	"testing"
	"time"

	nats "github.com/nats-io/nats.go"
)

// handoverContender is a second replica's DistributedLease over the same bucket, with
// a hook parked between its history read and its write.
func handoverContender(dl *DistributedLease, hook func()) *DistributedLease {
	return &DistributedLease{kv: dl.kv, ttl: dl.ttl, afterHistory: hook}
}

// releasedPartition leaves the partition's last state as an explicit release.
func releasedPartition(t *testing.T, dl *DistributedLease, partition string) {
	t.Helper()
	prior, err := dl.Acquire(partition)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	if err := prior.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
}

// TestAHandoverIsCleanOnlyOverTheReleaseItRead pins that an acquisition's clean
// verdict is bound to the exact release it replaced, not to a read made before it.
//
// The dangerous interleaving: the contender reads a clean release; before its write
// lands, another replica takes the partition and its entry EXPIRES under it (a replica
// partitioned from the broker but still processing). The contender's write then lands
// on an empty key — and a verdict read before that would call the handover clean, so
// the successor would skip the wait that protects against that replica's remaining
// writes.
func TestAHandoverIsCleanOnlyOverTheReleaseItRead(t *testing.T) {
	nmgr, cleanup := newTestManager(t)
	defer cleanup()
	dl, err := nmgr.NewDistributedLease(2 * time.Second)
	if err != nil {
		t.Fatalf("NewDistributedLease: %v", err)
	}

	// Positive control: with nothing in between, a release IS a clean handover. Without
	// it, a verdict that is always unclean would pass every arm below.
	t.Run("released", func(t *testing.T) {
		const p = "detect:released"
		releasedPartition(t, dl, p)
		lease, err := dl.Acquire(p)
		if err != nil {
			t.Fatalf("Acquire after a release: %v", err)
		}
		if !lease.HandoverClean() {
			t.Fatal("an acquisition over an explicit release was not clean; every rollout would pay the handover wait")
		}
	})

	t.Run("never held", func(t *testing.T) {
		lease, err := dl.Acquire("detect:never-held")
		if err != nil {
			t.Fatalf("Acquire: %v", err)
		}
		if lease.HandoverClean() {
			t.Fatal("a never-held partition reported a clean predecessor; there was none")
		}
	})

	// THE DEFECT: an owner in between that expired without releasing.
	t.Run("an intervening owner expired", func(t *testing.T) {
		const p = "detect:intervened-expired"
		releasedPartition(t, dl, p)
		var sawRelease, expired bool
		contender := handoverContender(dl, func() {
			// The contender's read is the stale one this test is about: it must still
			// show the release, or the arm offers nothing stale to lean on.
			sawRelease = dl.PriorOwnerReleasedCleanly(p)
			if _, err := dl.Acquire(p); err != nil {
				t.Fatalf("the intervening owner could not acquire: %v", err)
			}
			// Never renewed, never released: its entry expires under it.
			waitFor(t, "the intervening owner's entry to expire", func() bool {
				_, err := dl.kv.Get(kvKey(p))
				return errors.Is(err, nats.ErrKeyNotFound)
			})
			expired = true
		})
		lease, err := contender.Acquire(p)
		if err != nil {
			t.Fatalf("Acquire after the intervening owner expired: %v", err)
		}
		if !sawRelease || !expired {
			t.Fatalf("the interleaving did not happen (saw release %v, intervening owner expired %v)", sawRelease, expired)
		}
		if lease.HandoverClean() {
			t.Fatal("an acquisition was called clean although the release it read was replaced by an owner that " +
				"EXPIRED; the successor would skip its handover wait and read state that owner may still be writing")
		}
	})

	// An owner in between that still holds the partition: the write is refused and the
	// contender is a standby, as with any held partition.
	t.Run("an intervening owner holds it", func(t *testing.T) {
		const p = "detect:intervened-held"
		releasedPartition(t, dl, p)
		contender := handoverContender(dl, func() {
			if _, err := dl.Acquire(p); err != nil {
				t.Fatalf("the intervening owner could not acquire: %v", err)
			}
		})
		if _, err := contender.Acquire(p); !errors.Is(err, ErrLeaseHeld) {
			t.Fatalf("Acquire over a live intervening owner = %v, want ErrLeaseHeld", err)
		}
	})

	// An owner in between that released in its turn. The acquisition succeeds, and is
	// classified unclean: the release it read is not the one it replaced, and the
	// verdict leans only on the one it read. The cost is one handover wait.
	t.Run("an intervening owner released", func(t *testing.T) {
		const p = "detect:intervened-released"
		releasedPartition(t, dl, p)
		contender := handoverContender(dl, func() { releasedPartition(t, dl, p) })
		lease, err := contender.Acquire(p)
		if err != nil {
			t.Fatalf("Acquire after the intervening owner released: %v", err)
		}
		if lease.HandoverClean() {
			t.Fatal("an acquisition was called clean over a release it never read")
		}
	})
}
