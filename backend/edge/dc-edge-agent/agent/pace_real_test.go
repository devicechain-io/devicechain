// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"github.com/devicechain-io/dc-edge-agent/config"
	"github.com/devicechain-io/dc-microservice/messaging"
	dctest "github.com/devicechain-io/dc-microservice/test"
)

// paceStore keeps the spool off the disk where it can. The spool syncs every event it
// stores, so on a disk of a hundred syncs a second these tests would time the disk, not the pacing.
func paceStore(t *testing.T) func(*config.Configuration, *Agent) {
	dir := dctest.JetStreamMemoryStoreDir(t)
	return func(cfg *config.Configuration, _ *Agent) { cfg.Local.StoreDir = dir }
}

// Use the agent's own file stream, durable, pull loop and settlements. Only
// platform feedback is scripted. Seed a shed child at the scaled test rate.
func paceBacklog(t *testing.T, a *Agent, n int, limit rate.Limit) {
	t.Helper()
	a.pending.refused("hot")
	a.pending.mu.Lock()
	a.pending.pace["hot"].bucket.SetLimit(limit)
	a.pending.mu.Unlock()
	for range n {
		if err := a.nc.Publish(messaging.DeviceEventsSubject("test", "tenant1", "hot"), []byte(`{}`)); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.nc.Flush(); err != nil {
		t.Fatal(err)
	}
}

func TestSpoolPacedDrain(t *testing.T) {
	t.Parallel()
	a, sent := retireAgent(t, config.RetireOnAccept, paceStore(t))
	// Twelve seconds of work spans three of the old four-second schedules.
	const n = 1500
	start := time.Now()
	paceBacklog(t, a, n, 125)
	seen := make(map[string]bool)
	waitUntil(t, 16*time.Second, func() bool {
		sent.mu.Lock()
		ids := sent.alts
		sent.alts = nil
		sent.mu.Unlock()
		for _, id := range ids {
			if id == "" || seen[id] {
				t.Fatalf("missing or repeated key %q", id)
			}
			seen[id] = true
		}
		a.handleAccept(ids)
		return len(seen) == n
	})
	elapsed := time.Since(start)
	pulls := a.received.Load()
	t.Logf("%d deliveries / %d accepted in %v (%.1f/s)", pulls, a.accepted.Load(), elapsed, n/elapsed.Seconds())
	if pulls > 3*n || elapsed > 15*time.Second || a.ackedCount.Load() != n || a.spoolDepth() != 0 {
		t.Fatalf("%d deliveries for %d events in %v, acked %d, remaining %d", pulls, n, elapsed, a.ackedCount.Load(), a.spoolDepth())
	}
}

func TestSpoolPacedSibling(t *testing.T) {
	t.Parallel()
	a, sent := retireAgent(t, config.RetireOnAccept, paceStore(t))
	// The old PullSubscribe window is larger than the target backlog.
	for _, n := range []int{20000, messaging.ReaderMaxAckPending} {
		paceBacklog(t, a, n-int(a.spoolDepth()), 1)
		// Filling the window is set-up, slow under the race detector. The sibling's 2 s is the test.
		waitUntil(t, time.Minute, func() bool {
			ci, err := a.js.ConsumerInfo(captureStream, forwarderDurable)
			return err == nil && ci.NumAckPending == n
		})
		ci, err := a.js.ConsumerInfo(captureStream, forwarderDurable)
		if err != nil {
			t.Fatal(err)
		}
		key := fmt.Sprintf("cold-%d", n)
		start := time.Now()
		if err := a.nc.Publish(messaging.DeviceEventsSubject("test", "tenant1", "cold"), fmt.Appendf(nil, `{"altId":"%s"}`, key)); err != nil {
			t.Fatal(err)
		}
		waitUntil(t, 2*time.Second, func() bool {
			sent.mu.Lock()
			defer sent.mu.Unlock()
			return slices.Contains(sent.alts, key)
		})
		a.handleAccept([]string{key})
		if time.Since(start) >= 2*time.Second {
			t.Fatalf("sibling blocked with %d/%d pending, %d pulls", ci.NumAckPending, ci.Config.MaxAckPending, a.received.Load())
		}
		t.Logf("sibling after %v with %d/%d pending, %d pulls", time.Since(start), ci.NumAckPending, ci.Config.MaxAckPending, a.received.Load())
	}
}

func TestSpoolPacedRestart(t *testing.T) {
	t.Parallel()
	store := paceStore(t)
	cfg := func(cfg *config.Configuration, a *Agent) {
		store(cfg, a)
		cfg.Uplink.AcceptTimeoutSeconds = 2
	}
	const n = 96
	var first time.Time
	t.Run("hold", func(t *testing.T) {
		a, _ := retireAgent(t, config.RetireOnAccept, cfg)
		paceBacklog(t, a, n, 64)
		waitUntil(t, 2*time.Second, func() bool { return a.received.Load() >= n })
		msg, err := a.js.GetMsg(captureStream, 1)
		if err != nil {
			t.Fatal(err)
		}
		first = msg.Time
		// Leave the durable as an earlier accept-mode build created it.
		ci, err := a.js.ConsumerInfo(captureStream, forwarderDurable)
		if err != nil {
			t.Fatal(err)
		}
		ci.Config.MaxAckPending = messaging.ReaderMaxAckPending
		if _, err := a.js.UpdateConsumer(captureStream, &ci.Config); err != nil {
			t.Fatal(err)
		}
		if a.spoolDepth() != n {
			t.Fatalf("only %d of %d retained before acceptance", a.spoolDepth(), n)
		}
	})
	a, sent := retireAgent(t, config.RetireOnAccept, cfg)
	ci, err := a.js.ConsumerInfo(captureStream, forwarderDurable)
	if err != nil || ci.Config.MaxAckPending != -1 {
		t.Fatalf("failed to align restored consumer: %v, %v", ci, err)
	}
	msg, err := a.js.GetMsg(captureStream, 1)
	if err != nil || !msg.Time.Equal(first) || a.spoolDepth() != n {
		t.Fatalf("lost or re-aged oldest event on restart, depth %d, err %v", a.spoolDepth(), err)
	}
	waitUntil(t, 5*time.Second, func() bool { return sent.count() >= n })
	sent.mu.Lock()
	ids := slices.Clone(sent.alts)
	sent.mu.Unlock()
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) != n {
		t.Fatal("restart did not recover every key")
	}
	a.handleAccept(ids)
	if a.spoolDepth() != 0 {
		t.Fatal("acceptances did not drain the restored spool")
	}
}
