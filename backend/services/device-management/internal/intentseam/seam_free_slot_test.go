// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intentseam

import (
	"context"
	"errors"
	"testing"
)

// A caller that was descheduled past busyWait finds its timer already fired. With a slot free
// it must still get the slot: SEAM_BUSY is for a seam that is full, not for a slow caller.
func TestAcquireTakesAFreeSlotEvenWhenItsWaitHasPassed(t *testing.T) {
	s := New()
	s.busyWait = 0 // the wait has passed by the time acquire looks at the slot
	for i := range 200 {
		release, err := s.acquire(context.Background(), OpDigest)
		if err != nil {
			t.Fatalf("attempt %d: a free slot was refused: %v", i, err)
		}
		release()
	}
}

func TestAcquireRefusesAFullSeamOnceTheWaitHasPassed(t *testing.T) {
	s := New()
	s.busyWait = 0
	for range MaxDigestStatements {
		if _, err := s.acquire(context.Background(), OpDigest); err != nil {
			t.Fatalf("filling the seam: %v", err)
		}
	}
	if _, err := s.acquire(context.Background(), OpDigest); err == nil {
		t.Fatal("a full seam was not refused")
	}
}

func TestAcquireRefusesACancelledContextEvenWithASlotFree(t *testing.T) {
	s := New()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for i := range 50 {
		if _, err := s.acquire(ctx, OpDigest); !errors.Is(err, context.Canceled) {
			t.Fatalf("attempt %d: want context.Canceled, got %v", i, err)
		}
	}
	// Nothing was left held by the refusals.
	for range MaxDigestStatements {
		if _, err := s.acquire(context.Background(), OpDigest); err != nil {
			t.Fatalf("a refusal leaked a slot: %v", err)
		}
	}
}
