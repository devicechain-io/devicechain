// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"container/list"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
	"golang.org/x/time/rate"

	"github.com/devicechain-io/dc-edge-agent/config"
	"github.com/devicechain-io/dc-microservice/messaging"
)

// RETIRE ON ACCEPTANCE.
//
// A spool entry is the only copy of an event the box holds, so what retires it decides what a
// failure can lose. A PUBACK says the broker took the message and nothing more (MQTT 3.1.1
// cannot refuse a publish): the platform can still shed the event at the tenant's ingest
// ceiling, or fail to store it. An agent that retires on PUBACK has deleted the event by then.
//
// With uplink.retireOn "accept" the entry stays in the spool, un-acked, after its PUBACK, and
// leaves it in exactly one of three ways:
//
//   - the platform sends an acceptance naming its idempotency key (handleAccept): durably
//     held on a platform stream, so the entry is acked;
//   - the platform sends a terminal refusal (handleNotice): the event is in the dead-letter
//     file, so the entry is acked;
//   - the payload is not a JSON object, so it carries no key and the platform can never name it
//     (keyless): it is acked on PUBACK and counted (keyless_retired_total), because holding it
//     would resend it for ever;
//   - neither happens within the accept timeout: the spool's own redelivery offers it again,
//     with the same key, and the platform suppresses a duplicate.
//
// A shed at the ceiling is the fourth answer and is NOT terminal: the entry is kept and offered
// again after a delay (handleOverCeiling), because the same event is acceptable once the tenant
// is back under its ceiling.

// defaultOverCeilingRetry is how long a shed event waits before it is offered again.
const defaultOverCeilingRetry = 30 * time.Second

func (a *Agent) retireOnAccept() bool { return a.cfg.Uplink.RetireOn == config.RetireOnAccept }

// pendingAccepts holds the spool messages published and not yet accepted, by idempotency key.
type pendingAccepts struct {
	mu   sync.Mutex
	m    map[string]pendingEntry
	fifo list.List
	size int
	pace map[string]*childPace
}

type pendingEntry struct {
	msg  *spoolMessage
	node *list.Element
	cost int
	// at is when the event was FIRST held. A redelivery replaces msg but keeps at, so an event
	// the platform never answers ages out (and is counted) instead of being refreshed forever.
	at time.Time
}

func newPendingAccepts() *pendingAccepts {
	return &pendingAccepts{m: map[string]pendingEntry{}, pace: map[string]*childPace{}}
}

// Only a shed creates a bucket. Start at one publish window per second,
// then probe for headroom by one event/s per window of accepted events.
// Coalesce a wave of refusals into one decrease per second.
type childPace struct {
	bucket *rate.Limiter
	active time.Time
	cut    time.Time
	next   time.Time
	good   int
}

func (p *pendingAccepts) refused(child string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	c := p.pace[child]
	if c == nil {
		// Bound child churn between expiry passes, even for unsolicited notices.
		if len(p.pace) >= recentSentMaxEntries {
			for victim := range p.pace {
				delete(p.pace, victim)
				break
			}
		}
		c = &childPace{bucket: rate.NewLimiter(uplinkWindow, uplinkWindow/4), cut: now}
		p.pace[child] = c
	} else if now.Sub(c.cut) >= time.Second {
		c.bucket.SetLimitAt(now, max(1, c.bucket.Limit()*0.75))
		c.cut = now
	}
	c.active, c.good = now, 0
}

func (p *pendingAccepts) accepted(child string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if c := p.pace[child]; c != nil {
		c.active = time.Now()
		c.good++
		if c.good == uplinkWindow {
			c.bucket.SetLimitAt(c.active, c.bucket.Limit()+1)
			c.good = 0
		}
	}
}

// At 125/s a 20,000-entry backlog takes 160s. Wrap after three minutes
// to bound recovery time even if feedback cuts the rate to one per second.
// The bucket still decides at publish time, including for overlapping turns.
const maxPaceDelay = 3 * time.Minute

func (p *pendingAccepts) delay(child string) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	c := p.pace[child]
	if c == nil {
		return 0
	}
	now := time.Now()
	c.active = now
	if c.bucket.AllowN(now, 1) {
		return 0
	}
	step := time.Duration(float64(time.Second) / float64(c.bucket.Limit()))
	if c.next.Before(now) || c.next.Sub(now)+step > maxPaceDelay {
		c.next = now
	}
	c.next = c.next.Add(step)
	return c.next.Sub(now)
}

// put holds msg under altId. A redelivery of the same event replaces the earlier delivery and
// keeps the time the event was first held.
func (p *pendingAccepts) put(altId string, msg *spoolMessage) {
	if altId == "" {
		return
	}
	// Keep just the settlement address. Subject and Reply can share a large
	// receive buffer with Data. The file stream already holds the body.
	cost := len(altId)
	if msg != nil {
		cost += len(msg.Subject) + len(msg.Reply)
		msg = &spoolMessage{Msg: &nats.Msg{
			Subject: strings.Clone(msg.Subject), Reply: strings.Clone(msg.Reply), Sub: msg.Sub,
		}, direct: msg.direct}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	at := time.Now()
	if prev, ok := p.m[altId]; ok {
		at = prev.at
		p.remove(altId)
	}
	p.m[altId] = pendingEntry{msg: msg, at: at, node: p.fifo.PushBack(altId), cost: cost}
	p.size += cost
	// Evict only the lookup. An unmatched reply leaves the original
	// sequence for redelivery with the same key.
	for len(p.m) > acceptWindow || p.size > recentSentMaxBytes {
		p.remove(p.fifo.Front().Value.(string))
	}
}

func (p *pendingAccepts) remove(key string) {
	e := p.m[key]
	p.size -= e.cost
	p.fifo.Remove(e.node)
	delete(p.m, key)
}

func (p *pendingAccepts) take(altId string) (*spoolMessage, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	e, ok := p.m[altId]
	if ok {
		p.remove(altId)
	}
	return e.msg, ok
}

func (p *pendingAccepts) len() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.m)
}

// expire forgets entries held longer than olderThan and returns how many. Their messages are
// redelivered by the spool on its own (the ack wait is at least the accept timeout), and the
// redelivery holds them again; forgetting only bounds memory.
func (p *pendingAccepts) expire(olderThan time.Duration) int {
	now := time.Now()
	cutoff := now.Add(-olderThan)
	p.mu.Lock()
	defer p.mu.Unlock()
	// A quiet child can still have a scheduled turn beyond the idle cutoff.
	idleBefore := now.Add(-2 * defaultOverCeilingRetry)
	for child, c := range p.pace {
		if c.active.Before(idleBefore) && c.next.Before(now) {
			delete(p.pace, child)
		}
	}
	n := 0
	for k, e := range p.m {
		if e.at.Before(cutoff) {
			p.remove(k)
			n++
		}
	}
	return n
}

// handleAccept retires the spool entries the platform says it durably accepted.
func (a *Agent) handleAccept(altIds []string) {
	for _, id := range altIds {
		// The local copy kept for a late refusal is no longer needed: an accepted event is not
		// refused afterwards.
		a.sent.take(id)
		if msg, ok := a.pending.take(id); ok {
			_, child, _ := messaging.ParseDeviceEventsSubject(msg.Subject)
			a.pending.accepted(child)
			a.ackAndCount(msg)
			a.accepted.Add(1)
		}
	}
}

// retirePending acks the spool entry for altId, if it is held in accept mode.
func (a *Agent) retirePending(altId string) {
	if !a.retireOnAccept() {
		return
	}
	if msg, ok := a.pending.take(altId); ok {
		a.ackAndCount(msg)
	}
}

func (a *Agent) overCeilingRetryDelay() time.Duration {
	if a.overCeilingRetry > 0 {
		return a.overCeilingRetry
	}
	return defaultOverCeilingRetry
}

// JetStream deliveries support exactly one settlement. Tests substitute a
// virtual durable so both positive and negative replies drive the same clock.
type spoolDelivery interface {
	AckSync(...nats.AckOpt) error
	NakWithDelay(time.Duration, ...nats.AckOpt) error
}

func (a *Agent) delivery(msg *nats.Msg) spoolDelivery {
	if a.deliveryOverride != nil {
		return a.deliveryOverride(msg)
	}
	return msg
}

// handleOverCeiling is the answer to an event the platform shed at the tenant's ingest ceiling.
// It is counted (a refusal is never silent) and the event stays in the spool, offered again
// after a delay: nothing is dead-lettered, because the event is not bad and the spool still
// holds it.
func (a *Agent) handleOverCeiling(n messaging.GatewayNotice) {
	a.pending.refused(n.Device)
	a.overCeiling.Add(1)
	a.refused.Add(1)
	if a.metrics != nil {
		a.metrics.refused.WithLabelValues(messaging.GatewayNoticeReasonOverCeiling).Inc()
	}
	if a.refusalLog.allow("refused:"+messaging.GatewayNoticeReasonOverCeiling+":"+n.Device, refusalLogEvery) {
		a.log.Warn("the platform shed an event at the tenant's ingest ceiling: keeping it in the spool and offering it again",
			"device", n.Device, "retry_in", a.overCeilingRetryDelay())
	}
	if msg, ok := a.pending.take(n.AltId); ok {
		a.retryLater(msg, a.overCeilingRetryDelay())
	}
}

func (a *Agent) retryLater(msg *spoolMessage, delay time.Duration) {
	if msg.direct != 0 {
		return // the next scan retries unretired sequences
	}
	if err := a.delivery(msg.Msg).NakWithDelay(delay); err != nil {
		// The entry is still in the spool; the ack wait offers it again.
		a.log.Warn("could not schedule an event for retry; the spool will offer it again at its ack wait", "err", err)
	}
}

// expirePending drops pending entries old enough that their redelivery has come and gone.
func (a *Agent) expirePending() {
	if !a.retireOnAccept() {
		return
	}
	if n := a.pending.expire(2 * a.ackWait()); n > 0 {
		a.unaccepted.Add(int64(n))
		a.log.Warn("events were not accepted by the platform within the accept timeout and are being offered again",
			"count", n, "accept_timeout_seconds", a.cfg.Uplink.AcceptTimeoutSeconds)
	}
}
