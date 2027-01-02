// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

// The limits are pinned here independently of the constants, so changing a constant changes a test too.
func TestCommandEvidenceLimitsArePinned(t *testing.T) {
	require.Equal(t, 2, commandEvidenceSlots)
	require.Equal(t, 100*time.Millisecond, commandEvidenceSlotWait)
	require.Equal(t, 8, commandEvidenceMaxQueued)
}

func slotCount(outcome string) float64 {
	return testutil.ToFloat64(commandEvidenceSlotTotal.WithLabelValues(outcome))
}

// holdBoth takes every slot, as two readers that never wait would, and returns the function that frees them.
func holdBoth(t *testing.T, p *commandEvidencePools) func() {
	t.Helper()
	for range commandEvidenceSlots {
		require.True(t, p.trySlot())
	}
	var once sync.Once
	return func() { once.Do(func() { p.releaseSlot(); p.releaseSlot() }) }
}

// allFree proves both slots and the turn came back: two non-waiting reads and a waiting one all start.
func allFree(t *testing.T, p *commandEvidencePools) {
	t.Helper()
	require.True(t, p.trySlot())
	require.True(t, p.trySlot())
	require.False(t, p.trySlot())
	p.releaseSlot()
	p.releaseSlot()
	require.NoError(t, p.withSlotWithin(context.Background(), func() error { return nil }))
}

// Twelve campaigns fire in the same instant: the first eight enqueue-time reads are answered in turn, one at
// a time, and the four beyond the queue are refused at once.
func TestCommandEvidenceQueuedReadsTakeTurnsAndTheQueueIsBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var p commandEvidencePools
		waited, immediate, busy := slotCount("waited"), slotCount("immediate"), slotCount("busy")
		var running, peak, answered, refused atomic.Int32
		var wg sync.WaitGroup
		for range 12 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				err := p.withSlotWithin(context.Background(), func() error {
					peak.Store(max(peak.Load(), running.Add(1)))
					time.Sleep(5 * time.Millisecond)
					running.Add(-1)
					return nil
				})
				if err == nil {
					answered.Add(1)
				} else if errors.Is(err, errCommandEvidenceBusy) {
					refused.Add(1)
				}
			}()
		}
		wg.Wait()
		require.Equal(t, int32(8), answered.Load())
		require.Equal(t, int32(4), refused.Load())
		require.Equal(t, int32(1), peak.Load(), "enqueue-time reads held more than one slot")
		require.Equal(t, 1.0, slotCount("immediate")-immediate)
		require.Equal(t, 7.0, slotCount("waited")-waited)
		require.Equal(t, 4.0, slotCount("busy")-busy)
		allFree(t, &p)
	})
}

// Sustained contention from several tenants never takes the last slot from the readers that do not wait
// (the readiness probe, the relay, the attribute prefetch): every attempt of theirs finds it.
func TestCommandEvidenceSustainedContentionLeavesASlotForNonWaitingReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var p commandEvidencePools
		stop := make(chan struct{})
		var wg sync.WaitGroup
		for range 6 { // six tenants' campaigns, back to back
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					select {
					case <-stop:
						return
					default:
					}
					_ = p.withSlotWithin(context.Background(), func() error { time.Sleep(10 * time.Millisecond); return nil })
					time.Sleep(time.Millisecond)
				}
			}()
		}
		attempts, refused := 0, 0
		for range 200 {
			time.Sleep(time.Millisecond)
			attempts++
			if err := p.withSlot(func() error { return nil }); err != nil {
				refused++
			}
		}
		close(stop)
		wg.Wait()
		require.Equal(t, 200, attempts)
		require.Zero(t, refused, "a read that never waits found no slot under sustained enqueue contention")
	})
}

// The wait ends with the caller's deadline, never after it, and says capacity, not time.
func TestCommandEvidenceWaitEndsAtTheCallersDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var p commandEvidencePools
		defer holdBoth(t, &p)()
		busy := slotCount("busy")
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
		defer cancel()
		start := time.Now()
		err := p.withSlotWithin(ctx, func() error { t.Fatal("ran without a slot"); return nil })
		require.ErrorIs(t, err, errCommandEvidenceBusy)
		require.False(t, errors.Is(err, context.DeadlineExceeded), "capacity was reported as a timeout")
		require.Equal(t, 60*time.Millisecond, time.Since(start))
		require.Equal(t, 1.0, slotCount("busy")-busy)
	})
}

// A caller with no deadline still waits only the cap, written here as a literal.
func TestCommandEvidenceWaitIsCappedWithoutADeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var p commandEvidencePools
		defer holdBoth(t, &p)()
		start := time.Now()
		err := p.withSlotWithin(context.Background(), func() error { return nil })
		require.ErrorIs(t, err, errCommandEvidenceBusy)
		require.Equal(t, 100*time.Millisecond, time.Since(start))
	})
}

// A slot that frees inside the wait serves the waiting read.
func TestCommandEvidenceWaiterTakesAFreedSlot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var p commandEvidencePools
		free := holdBoth(t, &p)
		go func() { time.Sleep(40 * time.Millisecond); free() }()
		ran := false
		require.NoError(t, p.withSlotWithin(context.Background(), func() error { ran = true; return nil }))
		require.True(t, ran)
		synctest.Wait() // the read can end before free has given back the second slot
		allFree(t, &p)
	})
}

// A caller that already gave up is refused before the read runs, and cancelling mid-wait or panicking in
// the read gives every slot and the turn back.
func TestCommandEvidenceCancellationAndPanicReturnEverySlot(t *testing.T) {
	t.Run("cancelled before", func(t *testing.T) {
		var p commandEvidencePools
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := p.withSlotWithin(ctx, func() error { t.Fatal("ran for a cancelled caller"); return nil })
		require.ErrorIs(t, err, context.Canceled)
		allFree(t, &p)
	})
	t.Run("cancelled while waiting", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var p commandEvidencePools
			free := holdBoth(t, &p)
			ctx, cancel := context.WithCancel(context.Background())
			go func() { time.Sleep(20 * time.Millisecond); cancel() }()
			require.ErrorIs(t, p.withSlotWithin(ctx, func() error { t.Fatal("ran"); return nil }), errCommandEvidenceBusy)
			free()
			allFree(t, &p)
		})
	})
	t.Run("cancelled as the slot frees", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var p commandEvidencePools
			free := holdBoth(t, &p)
			ctx, cancel := context.WithCancel(context.Background())
			go func() { time.Sleep(20 * time.Millisecond); cancel(); free() }()
			err := p.withSlotWithin(ctx, func() error { return nil })
			require.True(t, err == nil || errors.Is(err, errCommandEvidenceBusy) || errors.Is(err, context.Canceled), "%v", err)
			synctest.Wait()
			allFree(t, &p)
		})
	})
	t.Run("the read panics", func(t *testing.T) {
		var p commandEvidencePools
		require.Panics(t, func() { _ = p.withSlotWithin(context.Background(), func() error { panic("boom") }) })
		allFree(t, &p)
	})
}

// The readiness probe, the relay and the attribute writers still refuse at once: they never wait.
func TestCommandEvidenceNonWaitingReadersStillRefuseAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var p commandEvidencePools
		defer holdBoth(t, &p)()
		busy := slotCount("busy")
		start := time.Now()
		require.ErrorIs(t, p.withSlot(func() error { return nil }), errCommandEvidenceBusy)
		require.Equal(t, time.Duration(0), time.Since(start))
		require.False(t, p.trySlot())
		require.Equal(t, 0.0, slotCount("busy")-busy, "a reader that never waits was counted as an enqueue read")
	})
}

// A refused read is what command-delivery journals as CLAIM_STORE_UNAVAILABLE; the counter is what tells that
// from a broken store.
func TestCommandEvidenceBusyBecomesClaimStoreUnavailable(t *testing.T) {
	require.Equal(t, control.ReasonClaimStoreUnavailable,
		controljournal.ClaimReadFailure(&ControlAdmissionUnavailableError{Cause: errCommandEvidenceBusy}).Reason)
}

// Only a read marked as an enqueue's waits; a dispatch refresh (no mark) refuses at once, even though a slot
// would have come free inside the wait.
func TestCommandCoverageWaitsOnlyWhenAskedTo(t *testing.T) {
	api := newEnqueueTestApi(t)
	ctx := core.WithTenant(context.Background(), "evidence-wait")
	controlObservationTables(t, api, ctx)
	for _, tc := range []struct {
		name string
		ctx  context.Context
		ok   bool
	}{{"unmarked", ctx, false}, {"marked", core.WithEvidenceWait(ctx), true}} {
		free := holdBoth(t, &api.commandEvidence)
		timer := time.AfterFunc(40*time.Millisecond, free)
		_, _, err := api.commandControlCoverage(tc.ctx, []string{"nobody"})
		timer.Stop()
		free()
		if tc.ok {
			require.NoError(t, err, "the enqueue-time read was refused although a slot freed inside its wait")
		} else {
			require.ErrorIs(t, err, errCommandEvidenceBusy, "an unmarked read waited")
		}
	}
}

// Over a real HTTP client: a caller whose allowance is nearly spent (30ms against a 100ms wait) ends the wait
// with its request, so the read never outlives the deadline the caller gave it, and the turn comes back.
func TestCommandEvidenceWaitEndsWithTheCallersHTTPRequest(t *testing.T) {
	var p commandEvidencePools
	free := holdBoth(t, &p)
	defer free()
	result := make(chan error, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		result <- p.withSlotWithin(r.Context(), func() error { return nil })
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
	require.NoError(t, err)
	_, err = http.DefaultClient.Do(req)
	require.Error(t, err, "the caller's own deadline did not end its request")
	select {
	case got := <-result:
		require.ErrorIs(t, got, errCommandEvidenceBusy)
	case <-time.After(10 * time.Second):
		t.Fatal("the wait outlived the request that asked for it")
	}
	free()
	allFree(t, &p)
}

// A reader that takes a free slot after the 100 ms cutoff has passed (descheduled between taking the turn
// and the slot, say) is refused, and its callback never runs.
func TestCommandEvidenceSlotTakenAfterTheCutoffIsRefused(t *testing.T) {
	var p commandEvidencePools
	t0 := time.Now()
	calls := 0
	commandEvidenceNow = func() time.Time {
		calls++
		if calls == 1 {
			return t0
		}
		return t0.Add(commandEvidenceSlotWait + time.Millisecond)
	}
	defer func() { commandEvidenceNow = time.Now }()
	ran := false
	err := p.withSlotWithin(context.Background(), func() error { ran = true; return nil })
	require.ErrorIs(t, err, errCommandEvidenceBusy)
	require.False(t, ran, "the callback ran after the queue cutoff")
	commandEvidenceNow = time.Now
	allFree(t, &p)
}
