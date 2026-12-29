// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/devicechain-io/dc-edge-agent/config"
	"github.com/devicechain-io/dc-microservice/messaging"
)

// skipFullSpoolUnderRace leaves the tests that fill the 32,768-event window or the whole spool to the
// plain build. Under the race detector the agent cannot offer that many events before their accept
// timeout, so the wait never ends. The pacing, restart and lost-answer tests run in both builds.
func skipFullSpoolUnderRace(t *testing.T) {
	t.Helper()
	if raceEnabled {
		t.Skip("a full window is judged by the plain build")
	}
}

// Fill the default file stream with one-field readings, then open it
// with an unanswered uplink. Short runs still saturate both windows.
// Preload without per-reading fsync, like the pacing fixture.
func TestSpoolPendingHeap(t *testing.T) {
	skipFullSpoolUnderRace(t)
	const sample = messaging.ReaderMaxAckPending
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	dir := t.TempDir()
	var full uint64
	func() {
		srv := newCloudBroker(t, -1, dir)
		defer func() {
			srv.Shutdown()
			srv.WaitForShutdown()
		}()
		nc, err := nats.Connect("", nats.InProcessServer(srv))
		if err != nil {
			t.Fatal(err)
		}
		defer nc.Close()
		js, err := jetStreamOf(nc)
		if err != nil {
			t.Fatal(err)
		}
		filter := messaging.DeviceEventsSubject("test", "tenant1", "*")
		if _, err := ensureStream(js, filter, dir, config.DefaultSpoolMaxBytes); err != nil {
			t.Fatal(err)
		}
		subject, body := messaging.DeviceEventsSubject("test", "tenant1", "hot"), []byte(`{"v":1}`)
		if _, err := js.Publish(subject, body); err != nil {
			t.Fatal(err)
		}
		info, err := js.StreamInfo(captureStream)
		if err != nil {
			t.Fatal(err)
		}
		full = uint64(config.DefaultSpoolMaxBytes) / info.State.Bytes
		count := full
		if testing.Short() {
			count = sample
		}
		for i := uint64(2); i <= count; i++ {
			// Fence each chunk with a confirmed write so the producer
			// cannot outrun the embedded server's ingest queue.
			if i%8192 == 0 || i == count {
				ack, err := js.Publish(subject, body)
				if err != nil || ack.Sequence != i {
					t.Fatalf("fill at %d: %v, %v", i, ack, err)
				}
			} else if err := nc.Publish(subject, body); err != nil {
				t.Fatal(err)
			}
		}
	}()
	a, sent := retireAgent(t, config.RetireOnAccept, func(c *config.Configuration, _ *Agent) { c.Local.StoreDir = dir })
	waitUntil(t, 2*time.Minute, func() bool { return a.forwarded.Load() >= sample })
	if got := a.spoolDepth(); !testing.Short() && uint64(got) != full {
		t.Fatalf("unaccepted events missing: got %d, want %d", got, full)
	}
	// Exclude the test publisher's key history.
	sent.mu.Lock()
	sent.alts = nil
	sent.mu.Unlock()
	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&after)
	delta := int64(after.HeapAlloc) - int64(before.HeapAlloc)
	ci, err := a.js.ConsumerInfo(captureStream, forwarderDurable)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d events at default, %d local, %d durable, %d heap bytes (%.1f/held)",
		full, a.pending.len(), ci.NumAckPending, delta, float64(delta)/float64(a.pending.len()))
	if delta <= 0 || delta >= 64<<20 || a.pending.len() != sample/2 || ci.NumAckPending != sample/2 {
		t.Fatalf("unbounded pending state: heap=%d local=%d durable=%d", delta, a.pending.len(), ci.NumAckPending)
	}
}

// Send past the durable window. Withhold all answers and
// require every key back from the same file store, including the oldest.
func TestSpoolAcrossWindow(t *testing.T) {
	skipFullSpoolUnderRace(t)
	store := paceStore(t)
	cfg := func(c *config.Configuration, a *Agent) {
		store(c, a)
		c.Uplink.AcceptTimeoutSeconds = 2
	}
	const n = messaging.ReaderMaxAckPending/2 + 1
	var ids []string
	keys := func(sent *capturedPublishes) []string {
		sent.mu.Lock()
		got := slices.Clone(sent.alts)
		sent.mu.Unlock()
		slices.Sort(got)
		return slices.Compact(got)
	}
	if !t.Run("hold", func(t *testing.T) {
		a, sent := retireAgent(t, config.RetireOnAccept, cfg)
		for i := range n {
			body := []byte(`{}`)
			if i == n-1 {
				body = []byte(`{"altId":"zz-tail"}`)
			}
			if err := a.nc.Publish(messaging.DeviceEventsSubject("test", "tenant1", "hot"), body); err != nil {
				t.Fatal(err)
			}
		}
		waitUntil(t, time.Minute, func() bool {
			return sent.count() >= n && len(keys(sent)) == n
		})
		ids = keys(sent)
		if a.spoolDepth() != n || a.ackedCount.Load() != 0 {
			t.Fatal("unaccepted entry retired at the window boundary")
		}
	}) {
		return
	}
	a, sent := retireAgent(t, config.RetireOnAccept, cfg)
	waitUntil(t, time.Minute, func() bool {
		return sent.count() >= n && slices.Equal(ids, keys(sent))
	})
	if a.spoolDepth() != n {
		t.Fatal("restart lost an unanswered event")
	}
	a.handleAccept(ids[n-1:])
	if a.spoolDepth() != n-1 {
		t.Fatal("the accepted tail should retire alone")
	}
}
