// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"fmt"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nats-io/nats.go"
	"golang.org/x/time/rate"

	"github.com/devicechain-io/dc-edge-agent/config"
	"github.com/devicechain-io/dc-microservice/messaging"
)

// Only the spool clock and the broker are simulated. Each pull goes through
// prepare, pending registration, publish, platform feedback and spool settlement.
type paceSpool struct {
	*Agent
	mu   sync.Mutex
	last int
	due  map[int]time.Time
	sent *capturedPublishes
}

func newPaceSpool(t *testing.T, mode string) *paceSpool {
	a := newAgent(t, config.Configuration{
		InstanceId: "test",
		Uplink: config.UplinkConfiguration{Tenant: "tenant1", GatewayToken: "gw1",
			BrokerURL: "tcp://127.0.0.1:1883", RetireOn: mode},
	}, nil)
	s := &paceSpool{Agent: a, due: make(map[int]time.Time), sent: &capturedPublishes{}}
	a.publishOverride = s.sent.publish
	a.deliveryOverride = func(m *nats.Msg) spoolDelivery {
		meta, err := m.Metadata()
		if err != nil {
			t.Error(err)
		}
		return paceDelivery{s, int(meta.Sequence.Stream)}
	}
	return s
}

type paceDelivery struct {
	s   *paceSpool
	seq int
}

func (d paceDelivery) AckSync(...nats.AckOpt) error {
	d.s.mu.Lock() // PUBACKs settle concurrently
	defer d.s.mu.Unlock()
	delete(d.s.due, d.seq)
	return nil
}

func (d paceDelivery) NakWithDelay(delay time.Duration, _ ...nats.AckOpt) error {
	d.s.due[d.seq] = time.Now().Add(delay)
	return nil
}

func (s *paceSpool) offer(t *testing.T, child string, first, count int) []string {
	t.Helper()
	var batch []*spoolMessage
	start := s.sent.count()
	for i := first; i < first+count; i++ {
		due, present := s.due[i]
		if !present && i <= s.last || time.Now().Before(due) {
			continue
		}
		s.last = max(s.last, i)
		s.due[i] = time.Now().Add(s.ackWait())
		batch = append(batch, &spoolMessage{Msg: &nats.Msg{
			Subject: messaging.DeviceEventsSubject("test", "tenant1", child), Data: []byte(`{}`),
			Sub: &nats.Subscription{}, Reply: fmt.Sprintf("$JS.ACK.spool.drain.1.%d.%d.1.0", i, i),
		}})
		if len(batch) == uplinkWindow {
			break
		}
	}
	s.forwardBatch(t.Context(), batch)
	return s.sent.alts[start:]
}

func (s *paceSpool) shed(id string) {
	s.handleNotice(messaging.GatewayNotice{Device: "hot", AltId: id, Reason: messaging.GatewayNoticeReasonOverCeiling})
}

func TestPacedDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newPaceSpool(t, config.RetireOnAccept)
		bucket := rate.NewLimiter(125, 250)
		accepted := map[string]bool{}
		end := time.Now().Add(time.Minute)
		for time.Now().Before(end) {
			for {
				ids := s.offer(t, "hot", 1, 4000)
				for _, id := range ids {
					if !bucket.Allow() {
						s.shed(id)
						continue
					}
					if id == "" || accepted[id] {
						t.Fatalf("missing or repeated acceptance %q", id)
					}
					accepted[id] = true
					s.handleAccept([]string{id})
				}
				if s.last == 4000 && len(ids) < uplinkWindow {
					break
				}
			}
			if len(s.due) == 0 {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if len(accepted) != 4000 || len(s.due) != 0 || s.ackedCount.Load() != 4000 || s.overCeiling.Load() >= 4000 {
			t.Fatalf("accepted %d, spool %d, acked %d, refusals %d", len(accepted), len(s.due), s.ackedCount.Load(), s.overCeiling.Load())
		}
		t.Logf("drained in %v with %d refusals", time.Minute-time.Until(end), s.overCeiling.Load())
	})
}

func TestPacedSibling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newPaceSpool(t, config.RetireOnAccept)
		s.shed(s.offer(t, "hot", 1, 1)[0])
		start := time.Now()
		if len(s.offer(t, "hot", 2, uplinkWindow)) == uplinkWindow {
			t.Fatal("hot child was not throttled")
		}
		if len(s.due) != 1+uplinkWindow || s.ackedCount.Load() != 0 {
			t.Fatal("held event retired before acceptance")
		}
		s.handleAccept(s.offer(t, "cold", 100, 4))
		if s.accepted.Load() != 4 || time.Since(start) != 0 {
			t.Fatalf("sibling accepted %d after %v", s.accepted.Load(), time.Since(start))
		}
	})
}

func TestPacePubackBypass(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newPaceSpool(t, config.RetireOnPuback)
		// Even with pressure recorded, the publish path must bypass pacing.
		s.handleOverCeiling(messaging.GatewayNotice{Device: "hot"})
		if len(s.offer(t, "hot", 1, uplinkWindow)) != uplinkWindow || len(s.due) != 0 {
			t.Fatal("PUBACK mode held back a publish")
		}
	})
}

func TestPaceLostAnswers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newPaceSpool(t, config.RetireOnAccept)
		s.shed(s.offer(t, "hot", 1, 1)[0])
		// Refusal for 2 and acceptance for 3 go missing.
		first := s.offer(t, "hot", 2, 2)
		time.Sleep(defaultOverCeilingRetry)
		s.handleAccept(s.offer(t, "hot", 1, 3))
		if len(s.due) != 2 || s.accepted.Load() != 1 {
			t.Fatal("lost feedback retired an event")
		}
		time.Sleep(s.ackWait())
		retry := s.offer(t, "hot", 2, 2)
		slices.Sort(first)
		slices.Sort(retry)
		if len(first) != 2 || first[0] == first[1] || !slices.Equal(first, retry) {
			t.Fatalf("keys %v replayed as %v", first, retry)
		}
		s.handleAccept(retry)
		if len(s.due) != 0 || s.accepted.Load() != 3 {
			t.Fatal("lost answers did not recover")
		}
	})
}

func TestPaceExpires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newPaceSpool(t, config.RetireOnAccept)
		s.shed(s.offer(t, "hot", 1, 1)[0])
		time.Sleep(10 * time.Minute)
		s.expirePending()
		if len(s.pending.pace) != 0 || len(s.offer(t, "hot", 1, uplinkWindow)) != uplinkWindow {
			t.Fatal("idle child still paced")
		}
	})
}

func TestPaceFeedback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newPaceSpool(t, config.RetireOnAccept)
		s.shed(s.offer(t, "hot", 1, 1)[0])
		bucket := s.pending.pace["hot"].bucket
		initial := bucket.Limit()
		for i := 0; i < uplinkWindow; i++ {
			time.Sleep(time.Second / uplinkWindow)
			s.handleAccept(s.offer(t, "hot", i+2, 1))
		}
		if bucket.Limit() <= initial {
			t.Fatal("acceptances did not raise the rate")
		}
		s.shed(s.offer(t, "hot", 100, 1)[0])
		if bucket.Limit() >= initial {
			t.Fatal("another refusal did not reduce the rate")
		}
	})
}
