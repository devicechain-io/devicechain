// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intentseam_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"gorm.io/gorm"
)

// burstReadiness runs n non-heavy readiness statements at once on one seam, each held through the
// held hook until every one has either entered or been refused, and returns the peak number that
// held a slot together. Only the shared (total) limiter bounds a readiness statement; the digest
// limiter does not apply to it.
func burstReadiness(t *testing.T, s *intentseam.Seam, n int) int {
	t.Helper()
	var cur, peak atomic.Int32
	hold := make(chan struct{})
	intentseam.SetHeldHook(s, func(string) {
		c := cur.Add(1)
		for {
			p := peak.Load()
			if c <= p || peak.CompareAndSwap(p, c) {
				break
			}
		}
		<-hold
	})
	intentseam.SetReleaseHook(s, func(string) { cur.Add(-1) })
	db := sqlitetest.OpenMemory(t, nil)
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = s.Run(context.Background(), db, intentseam.OpReadiness, func(tx *gorm.DB) (bool, error) { return false, nil })
		}()
	}
	// The busy wait is short, so the statements beyond the limit are refused while the admitted
	// ones are still held; then the holds are released.
	time.Sleep(300 * time.Millisecond)
	close(hold)
	wg.Wait()
	return int(peak.Load())
}

// The total statement limiter alone bounds non-heavy statements: a burst of readiness calls never
// holds more than MaxConcurrentStatements slots, and lifting only that limiter shows the burst
// would otherwise all run at once.
func TestTheTotalLimiterBoundsNonHeavyStatementsOnItsOwn(t *testing.T) {
	const burst = 8
	s := intentseam.NewWithBudgets(50*time.Millisecond, nil, 0)
	if peak := burstReadiness(t, s, burst); peak < 1 || peak > intentseam.MaxConcurrentStatements {
		t.Fatalf("peak readiness occupancy = %d; want 1..%d", peak, intentseam.MaxConcurrentStatements)
	}

	lifted := intentseam.NewWithBudgets(50*time.Millisecond, nil, 0)
	intentseam.LiftTotalLimit(lifted)
	if peak := burstReadiness(t, lifted, burst); peak <= intentseam.MaxConcurrentStatements {
		t.Fatalf("with the total limit lifted the peak = %d; the control must exceed %d", peak, intentseam.MaxConcurrentStatements)
	}
}
