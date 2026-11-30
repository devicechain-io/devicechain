// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	nats "github.com/nats-io/nats.go"
)

// THE v1.10 FLAG-OFF STORE READER AND WATCH, FROZEN.
//
// SNAPSHOT of release v1.10.0 (commit f4dd7015c0b657c06d1adc6afd2b1fbdea05432b), taken from
// backend/core/messaging at that tag: mqtt_failclosed_reader.go (NewMqttMessageStoreReader,
// storeHandOut, storeSubjectMatches, storeLost, storeRebind), nats.go (the bind-only
// PullSubscribe in bind, ReadMessage's fetch / liveness probe / re-bind loop, msgMeta,
// natsHeaders, isConsumerGone), mqtt_failclosed_view.go (the store look, writerModeReady,
// epochOf, MqttMessageStoreMarked), mqtt_failclosed_mode.go (mqttFailClosedWriterMode),
// mqtt_failclosed.go (MqttFailClosedDurables, MqttMessageStoreDedupID, the metadata keys)
// and the event-sources start-up and watch callback that start the reader on a marked store.
// Recover any of it with `git show v1.10.0:backend/core/messaging/<file>`.
//
// NEVER call the live reader, view, durable or dedup helpers from here, and never "update" this file
// to follow them: its whole value is that it does not move. A rolling upgrade overlaps a pod
// running exactly this code with a current one, and the current tree must keep working beside it.
// Only what the overlap test exercises is frozen: the reader and the watch's mark detection. The
// release, finish and take-over are the CURRENT pass's, which the old pod's own manager runs.
// Left out, because the test never reaches them: the readiness gate, the backpressure park, capacity
// slots and the QoS 2 / other-kind durables.

const (
	frozenV110Release = "v1.10.0 f4dd7015c0b657c06d1adc6afd2b1fbdea05432b"

	frozenStoreName      = "$MQTT_msgs"
	frozenMsgsPrefix     = "$MQTT.msgs."
	frozenGatewayHeader  = "Nmqtt-Pub"
	frozenKeyPrefix      = "io.devicechain.mqtt-fail-closed."
	frozenOwnerKey       = frozenKeyPrefix + "owner"
	frozenReleasedKey    = frozenKeyPrefix + "released"
	frozenHolderKey      = frozenKeyPrefix + "holder"
	frozenFetchBatch     = 64
	frozenFetchTimeout   = 1 * time.Second
	frozenLivenessProbe  = 5
	frozenGatePoll       = 50 * time.Millisecond
	frozenBindRetry      = 2 * time.Second
	frozenViewRefresh    = 5 * time.Second
	frozenViewTTL        = 15 * time.Second
	frozenViewTimeout    = 2 * time.Second
	frozenPerMessageMode = "per-message"
)

// frozenEventsDurable is DurableName(instance, "event-sources", "mqtt-msgs-events") of v1.10.
func frozenEventsDurable(instance string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '.', '*', '>', '/', '\\', ' ', '\t', '\n':
			return '_'
		}
		return r
	}, instance+"_event-sources_mqtt-msgs-events")
}

// frozenEventsForwards are the subjects the events reader hands out: devices, gateways' children
// and raw device uplinks. The durable itself has NO broker filter (Filter: "").
func frozenEventsForwards(instance string) (string, []string) {
	return frozenMsgsPrefix + instance + ".*.devices.*.events",
		[]string{frozenMsgsPrefix + instance + ".*.gateways.*.devices.*.events",
			frozenMsgsPrefix + instance + ".*.devices.*.uplink"}
}

// frozenWriterMode is mqttFailClosedWriterMode: a two-part signature is per-message.
func frozenWriterMode(signature string) string {
	parts := strings.Split(signature, "/")
	switch len(parts) {
	case 2:
		return frozenPerMessageMode
	case 3:
		if parts[2] == frozenPerMessageMode || parts[2] == "envelopes" {
			return parts[2]
		}
	}
	return ""
}

// frozenDedupID is MqttMessageStoreDedupID: "<tenant>.m<epoch base 36>.<seq base 36>".
func frozenDedupID(tenant string, epoch time.Time, seq uint64) string {
	if tenant == "" || seq == 0 || epoch.IsZero() || epoch.UnixNano() <= 0 {
		return ""
	}
	return tenant + ".m" + strconv.FormatInt(epoch.UnixNano(), 36) + "." + strconv.FormatUint(seq, 36)
}

func frozenTenantOf(subject string) (string, bool) {
	parts := strings.SplitN(subject, ".", 3)
	if len(parts) < 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return "", false
	}
	return parts[1], true
}

func frozenSubjectMatches(pattern, subject string) bool {
	for {
		pt, prest, pmore := strings.Cut(pattern, ".")
		st, srest, smore := strings.Cut(subject, ".")
		if st == "" || (pt != "*" && pt != st) {
			return false
		}
		if !pmore || !smore {
			return pmore == smore
		}
		pattern, subject = prest, srest
	}
}

func frozenConsumerGone(err error) bool {
	return errors.Is(err, nats.ErrConsumerDeleted) || errors.Is(err, nats.ErrConsumerNotFound) ||
		errors.Is(err, nats.ErrConsumerNotActive) || errors.Is(err, nats.ErrNoResponders)
}

// frozenSnapshot is one look at the store (mqttStoreSnapshot).
type frozenSnapshot struct {
	at                time.Time
	present           bool
	created, lastTime time.Time
	owned, marked     bool
	holder            string
}

// frozenStoreView is the pod's look at the store, on the pod's own connection.
type frozenStoreView struct {
	js       nats.JetStreamContext
	instance string
	mu       sync.Mutex
	snap     frozenSnapshot
}

func (v *frozenStoreView) current() frozenSnapshot {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.snap
}

// look reads the store and records it. A failed look keeps the last one.
func (v *frozenStoreView) look() (frozenSnapshot, error) {
	ctx, cancel := context.WithTimeout(context.Background(), frozenViewTimeout)
	defer cancel()
	info, err := v.js.StreamInfo(frozenStoreName, nats.Context(ctx))
	if errors.Is(err, nats.ErrStreamNotFound) {
		info, err = nil, nil
	}
	if err != nil {
		return v.current(), err
	}
	snap := frozenSnapshot{at: time.Now()}
	if info != nil {
		snap.present = true
		snap.holder = info.Config.Metadata[frozenHolderKey]
		snap.created, snap.lastTime = info.Created, info.State.LastTime
		snap.owned = info.Config.Metadata[frozenOwnerKey] == v.instance
		snap.marked = snap.owned || info.Config.Metadata[frozenReleasedKey] == v.instance
	}
	v.mu.Lock()
	if !snap.at.Before(v.snap.at) {
		v.snap = snap
	}
	v.mu.Unlock()
	return snap, nil
}

// marked is MqttMessageStoreMarked after a fresh look: a mark of this instance is on the store.
func (v *frozenStoreView) marked() bool {
	s, err := v.look()
	return err == nil && s.present && s.marked
}

// writerModeReady is the v1.10 gate, for a pod whose writer mode is per-message.
func (v *frozenStoreView) writerModeReady() bool {
	if time.Since(v.current().at) >= frozenViewRefresh {
		_, _ = v.look()
	}
	s := v.current()
	if s.at.IsZero() || time.Since(s.at) >= frozenViewTTL || !s.present {
		return false
	}
	if !s.marked || (!s.owned && s.holder == "") {
		return true
	}
	return frozenWriterMode(s.holder) == frozenPerMessageMode
}

// epochOf is the creation time of the incarnation a message stored at stored belongs to.
func (v *frozenStoreView) epochOf(stored time.Time) time.Time {
	if stored.IsZero() {
		return time.Time{}
	}
	in := func(s frozenSnapshot) bool {
		return s.present && !s.created.IsZero() && !stored.Before(s.created) && !stored.After(s.lastTime)
	}
	if s := v.current(); in(s) {
		return s.created
	}
	if s, err := v.look(); err == nil && in(s) {
		return s.created
	}
	return time.Time{}
}

// frozenReader is the v1.10 reader over the events durable of the message store.
type frozenReader struct {
	js       nats.JetStreamContext
	view     *frozenStoreView
	durable  string
	forwards string
	also     []string
	// onAck is called with the message's body just before the source's ack reaches the broker.
	onAck func(body []byte, dedupID string)
	// onHandOut is called with the body and dedup id of each message the reader hands out.
	onHandOut func(body []byte, dedupID string)

	mu       sync.Mutex
	sub      *nats.Subscription
	unbound  bool
	pending  []*nats.Msg
	timeouts int
}

func newFrozenReader(js nats.JetStreamContext, view *frozenStoreView, instance string) *frozenReader {
	fw, also := frozenEventsForwards(instance)
	r := &frozenReader{js: js, view: view, durable: frozenEventsDurable(instance), forwards: fw, also: also}
	// NewMqttMessageStoreReader binds once, and tolerates a durable that is not there yet.
	if err := r.bind(); err != nil && !frozenConsumerGone(err) {
		panic("frozen v1.10 reader could not bind: " + err.Error())
	}
	return r
}

// bind attaches to the durable and NEVER creates it: the filter is the durable's own ("").
func (r *frozenReader) bind() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.unbound {
		return errors.New("reader closed")
	}
	if old := r.sub; old != nil {
		_ = old.Unsubscribe()
	}
	sub, err := r.js.PullSubscribe("", r.durable, nats.Bind(frozenStoreName, r.durable))
	if err != nil {
		return err
	}
	r.sub = sub
	return nil
}

func (r *frozenReader) subscription() *nats.Subscription {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sub
}

// Close releases the subscription; the durable is left alone.
func (r *frozenReader) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.unbound = true
	if r.sub != nil {
		_ = r.sub.Unsubscribe()
		r.sub = nil
	}
}

func (r *frozenReader) closed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.unbound
}

func (r *frozenReader) lost() {
	r.mu.Lock()
	if r.sub != nil {
		_ = r.sub.Unsubscribe()
		r.sub = nil
	}
	r.mu.Unlock()
	r.pending = nil
}

func (r *frozenReader) HandleResponse(error) {}

func (r *frozenReader) forwardsSubject(subject string) bool {
	if frozenSubjectMatches(r.forwards, subject) {
		return true
	}
	for _, p := range r.also {
		if frozenSubjectMatches(p, subject) {
			return true
		}
	}
	return false
}

func frozenWait(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// frozenAck records, then acknowledges.
type frozenAck struct {
	nm *nats.Msg
	r  *frozenReader
	id string
}

func (a frozenAck) Ack() error {
	if a.r.onAck != nil {
		a.r.onAck(a.nm.Data, a.id)
	}
	return a.nm.Ack()
}

func (r *frozenReader) ReadMessage(ctx context.Context) (messaging.Message, error) {
	for {
		if ctx.Err() != nil || r.closed() {
			return messaging.Message{}, io.EOF
		}
		// A different writer mode must not fetch or pop a buffered member.
		if !r.view.writerModeReady() {
			if !frozenWait(ctx, frozenGatePoll) {
				return messaging.Message{}, io.EOF
			}
			continue
		}
		if len(r.pending) == 0 {
			sub := r.subscription()
			if sub == nil {
				// The durable is missing or not created yet: look again every frozenBindRetry.
				if r.bind() == nil {
					continue
				}
				if !frozenWait(ctx, frozenBindRetry) {
					return messaging.Message{}, io.EOF
				}
				continue
			}
			msgs, err := sub.Fetch(frozenFetchBatch, nats.MaxWait(frozenFetchTimeout))
			if err != nil {
				if errors.Is(err, nats.ErrTimeout) {
					r.timeouts++
					if r.timeouts >= frozenLivenessProbe {
						r.timeouts = 0
						if _, cerr := r.js.ConsumerInfo(frozenStoreName, r.durable); errors.Is(cerr, nats.ErrConsumerNotFound) {
							r.lost()
						}
					}
					continue
				}
				r.timeouts = 0
				if errors.Is(err, nats.ErrConnectionClosed) || errors.Is(err, nats.ErrSubscriptionClosed) ||
					errors.Is(err, nats.ErrConnectionDraining) {
					return messaging.Message{}, io.EOF
				}
				if frozenConsumerGone(err) {
					r.lost()
					continue
				}
				return messaging.Message{}, err
			}
			if len(msgs) == 0 {
				continue
			}
			r.timeouts = 0
			r.pending = msgs
		}
		nm := r.pending[0]
		r.pending = r.pending[1:]
		var seq uint64
		var deliv int
		var appended time.Time
		if md, err := nm.Metadata(); err == nil {
			seq, deliv, appended = md.Sequence.Stream, int(md.NumDelivered), md.Timestamp
		}
		// The events durable is unfiltered: whatever is not this kind's subject is acked and dropped.
		if !r.forwardsSubject(nm.Subject) {
			_ = nm.Ack()
			continue
		}
		// QoS 1 only: a QoS 2 copy is acked and dropped (its direct copy is the one forwarded).
		if qos := nm.Header.Get(frozenGatewayHeader); qos != "" && qos[0] != '1' {
			_ = nm.Ack()
			continue
		}
		var headers map[string]string
		if len(nm.Header) > 0 {
			headers = make(map[string]string, len(nm.Header))
			for k := range nm.Header {
				headers[k] = nm.Header.Get(k)
			}
			delete(headers, frozenGatewayHeader)
			if len(headers) == 0 {
				headers = nil
			}
		}
		subject := strings.TrimPrefix(nm.Subject, frozenMsgsPrefix)
		dedup := ""
		if tenant, ok := frozenTenantOf(subject); ok {
			dedup = frozenDedupID(tenant, r.view.epochOf(appended), seq)
		}
		msg := messaging.NewConsumedMessage(subject, nm.Data, deliv, headers, frozenAck{nm: nm, r: r, id: dedup})
		msg.DedupID = dedup
		msg.StreamSeq = seq
		msg.AppendTime = appended
		if r.onHandOut != nil {
			r.onHandOut(nm.Data, dedup)
		}
		return msg, nil
	}
}

// frozenWatch is the event-sources callback of v1.10 for a pod with the setting off: a look at
// the store on an interval, and the reader started once a mark of the instance is on it.
type frozenWatch struct {
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func startFrozenWatch(view *frozenStoreView, interval time.Duration, onMarked func()) *frozenWatch {
	ctx, cancel := context.WithCancel(context.Background())
	w := &frozenWatch{cancel: cancel}
	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if view.marked() && ctx.Err() == nil {
					onMarked()
				}
			}
		}
	}()
	return w
}

func (w *frozenWatch) Stop() {
	if w == nil {
		return
	}
	w.cancel()
	w.wg.Wait()
}
