// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/rs/zerolog/log"
)

const (
	handoffPullWait   = time.Second
	handoffRetryDelay = time.Second
	handoffOperation  = 5 * time.Second
	handoffFreshness  = 2 * handoffOperation

	handoffRawDeferDelay = 5 * time.Second
)

// Raw-off workers give recent records ten minutes to reach a raw-capable worker.
var handoffRawFence = 10 * time.Minute

var (
	errHandoffRoute     = errors.New("malformed MQTT 5 queue route")
	errHandoffRawOff    = errors.New("MQTT 5 raw uplinks are disabled")
	errHandoffRawDefer  = errors.New("MQTT 5 raw uplink deferred for a raw-capable worker")
	errHandoffTenant    = errors.New("MQTT 5 handoff tenant is fenced or unavailable")
	errHandoffErased    = errors.New("MQTT 5 handoff tenant deletion is confirmed")
	errHandoffMetadata  = errors.New("missing MQTT 5 queue record identity")
	errHandoffRecreated = errors.New("MQTT 5 queue or reader was recreated")
	errHandoffAbsent    = errors.New("MQTT 5 queue is absent: nothing to drain")
)

// handoffAbsentRecheck is how often a draining worker looks again for a lane's absent queue.
const handoffAbsentRecheck = 5 * time.Second

// MQTT5DispositionReason identifies a terminal decision without copying a decoder error,
// which can contain untrusted input, into a broker header.
func MQTT5DispositionReason(err error) string {
	var decided mqtt5Disposition
	if errors.As(err, &decided) {
		return string(decided)
	}
	switch {
	case errors.Is(err, errHandoffErased):
		return "tenant-erased"
	case errors.Is(err, errHandoffRoute):
		return "invalid-route"
	case errors.Is(err, errHandoffRawOff):
		return "raw-uplinks-disabled"
	case errors.Is(err, ErrUplinkNoDecoder):
		return "no-decoder"
	case errors.Is(err, ErrUplinkDeviceUnknown):
		return "unknown-device"
	case errors.Is(err, ErrDeviceUplinksNotServed):
		return "device-uplinks-unavailable"
	case errors.Is(err, ErrEventNotBuilt):
		return "event-build-failed"
	default:
		return "ingest-policy-rejected"
	}
}

// MQTT5HandoffRoutes supplies the existing platform writers. Each successful return
// confirms a destination commit.
type MQTT5HandoffRoutes struct {
	Event      func(context.Context, messaging.Message) error
	Responses  messaging.MessageWriter
	Reports    messaging.MessageWriter
	Terminal   func(context.Context, string, messaging.Message, error) error
	TenantGone func(string) bool
	// TenantErased reports a confirmed deletion from user-management.
	TenantErased      func(string) bool
	TenantIncarnation func(context.Context, string) (time.Time, error)
	Decisions         *MQTT5Decisions
}

// MQTT5Handoff drains the three accepted QoS 1 work queues through one pull loop per lane.
type MQTT5Handoff struct {
	instance string
	raw      bool
	js       nats.JetStreamContext
	status   jetstream.JetStream
	limits   messaging.MQTT5QueueLimits
	routes   MQTT5HandoffRoutes
	drain    bool
	fresh    [messaging.MQTT5LaneCount]atomic.Pointer[time.Time]
	backlog  [messaging.MQTT5LaneCount]atomic.Int64
	cancel   context.CancelFunc
	done     chan struct{}
}

// StartMQTT5Handoff starts the workers and their versioned admission responder. Provisioning
// retries alongside the legacy transports if the broker is temporarily unavailable.
func StartMQTT5Handoff(parent context.Context, nc *nats.Conn, instance string, raw bool,
	limits messaging.MQTT5QueueLimits, routes MQTT5HandoffRoutes) (*MQTT5Handoff, error) {
	return startMQTT5Handoff(parent, nc, instance, raw, limits, routes, false)
}

// StartMQTT5HandoffDrain starts the workers with the Preview turned off: they hand off whatever
// the queues still hold, never create a queue, and never answer the admission probe, so no
// listener can be made ready by them. Backlog reports what is left.
func StartMQTT5HandoffDrain(parent context.Context, nc *nats.Conn, instance string, raw bool,
	routes MQTT5HandoffRoutes) (*MQTT5Handoff, error) {
	return startMQTT5Handoff(parent, nc, instance, raw, messaging.MQTT5QueueLimits{}, routes, true)
}

func startMQTT5Handoff(parent context.Context, nc *nats.Conn, instance string, raw bool,
	limits messaging.MQTT5QueueLimits, routes MQTT5HandoffRoutes, drain bool) (*MQTT5Handoff, error) {
	if routes.Event == nil || routes.Responses == nil || routes.Reports == nil ||
		routes.Terminal == nil || routes.TenantGone == nil {
		return nil, errors.New("MQTT 5 handoff requires all downstream writers and the tenant fence")
	}
	js, err := nc.JetStream()
	if err != nil {
		return nil, err
	}
	status, err := jetstream.New(nc)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	w := &MQTT5Handoff{instance: instance, raw: raw, js: js, status: status, limits: limits, routes: routes, drain: drain,
		cancel: cancel, done: make(chan struct{})}
	for lane := range w.backlog {
		w.backlog[lane].Store(-1)
	}
	if drain {
		go func() {
			defer close(w.done)
			var workers sync.WaitGroup
			for _, lane := range messaging.MQTT5Lanes() {
				workers.Go(func() { w.runLane(ctx, lane) })
			}
			workers.Wait()
		}()
		return w, nil
	}
	subject := messaging.MQTT5HandoffHealthSubject(instance)
	replyPrefix := messaging.MQTT5HandoffHealthReply(instance, "")
	mode := messaging.MQTT5HandoffMode(raw)
	sub, err := messaging.QueueSubscribeSynced(nc, subject, "", func(msg *nats.Msg) {
		token, ok := strings.CutPrefix(msg.Reply, replyPrefix)
		if !ok || token == "" || strings.ContainsAny(token, ".*> \t\r\n") {
			return
		}
		if tenant, ok := strings.CutPrefix(string(msg.Data), messaging.MQTT5TenantIncarnationRequest); ok {
			if routes.TenantIncarnation != nil && w.healthy(time.Now()) && core.ValidateToken(tenant) == nil {
				check, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
				defer cancel()
				created, err := routes.TenantIncarnation(check, tenant)
				if err == nil && !created.IsZero() {
					_ = msg.Respond([]byte(created.UTC().Format(time.RFC3339Nano)))
				}
			}
			return
		}
		if string(msg.Data) == mode && ctx.Err() == nil && w.healthy(time.Now()) {
			_ = msg.Respond([]byte(mode))
			return
		}
		_ = msg.Respond(nil)
	})
	if err != nil {
		cancel()
		return nil, err
	}
	go func() {
		defer close(w.done)
		defer func() { _ = sub.Unsubscribe() }()
		var workers sync.WaitGroup
		for _, lane := range messaging.MQTT5Lanes() {
			workers.Go(func() { w.runLane(ctx, lane) })
		}
		workers.Wait()
	}()
	return w, nil
}

func (w *MQTT5Handoff) Stop(ctx context.Context) {
	w.cancel()
	select {
	case <-w.done:
	case <-ctx.Done():
	}
}

// Backlog is each lane's records still held, as last observed while the lane's reader was idle: 0
// for an absent queue, -1 while not yet known. All zero means the queues are drained.
func (w *MQTT5Handoff) Backlog() [messaging.MQTT5LaneCount]int64 {
	var out [messaging.MQTT5LaneCount]int64
	for lane := range out {
		out[lane] = w.backlog[lane].Load()
	}
	return out
}

func (w *MQTT5Handoff) healthy(now time.Time) bool {
	for _, lane := range messaging.MQTT5Lanes() {
		until := w.fresh[lane].Load()
		if until == nil || !now.Before(*until) {
			return false
		}
	}
	return true
}

func (w *MQTT5Handoff) runLane(ctx context.Context, lane messaging.MQTT5Lane) {
	for ctx.Err() == nil {
		err := w.readLane(ctx, lane)
		w.fresh[lane].Store(nil)
		if ctx.Err() != nil {
			return
		}
		wait := handoffRetryDelay
		if errors.Is(err, errHandoffAbsent) {
			w.backlog[lane].Store(0)
			wait = handoffAbsentRecheck
		} else {
			log.Warn().Err(err).Str("lane", lane.String()).Msg("MQTT 5 handoff reader will rebind")
		}
		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-ctx.Done():
		}
		timer.Stop()
	}
}

func (w *MQTT5Handoff) provision(ctx context.Context, lane messaging.MQTT5Lane) error {
	ctx, cancel := context.WithTimeout(ctx, handoffOperation)
	defer cancel()
	var err error
	if w.drain {
		// 🔴 Draining never provisions: a queue that is gone has nothing left to hand off, and
		// creating one would invite appends nobody will admit.
		var found bool
		found, err = messaging.AdoptMQTT5Queue(ctx, w.js, w.instance, lane)
		if err == nil && !found {
			return errHandoffAbsent
		}
	} else {
		_, err = messaging.EnsureMQTT5Queue(ctx, w.js, w.instance, lane, w.limits)
	}
	if err == nil && lane == messaging.MQTT5LaneEvents && w.routes.Decisions != nil {
		return w.routes.Decisions.ensure(ctx)
	}
	return err
}

func (w *MQTT5Handoff) readLane(ctx context.Context, lane messaging.MQTT5Lane) error {
	if err := w.provision(ctx, lane); err != nil {
		return err
	}
	stream := messaging.MQTT5QueueStream(w.instance, lane)
	check, cancel := context.WithTimeout(ctx, handoffOperation)
	epoch, reader, err := messaging.CheckMQTT5QueueReader(check, w.js, w.instance, lane)
	cancel()
	if err != nil {
		return err
	}
	durable := messaging.MQTT5QueueDurable(w.instance, lane, epoch)
	// The context on PullSubscribe owns the subscription's lifetime. The loop
	// bounds each fetch below and unsubscribes when it exits.
	sub, err := w.js.PullSubscribe("", durable, nats.Bind(stream, durable))
	if err != nil {
		return err
	}
	defer func() { _ = sub.Unsubscribe() }()

	// 🔴 EVERY unsettled sequence is tracked, not just the first: with several records failing,
	// settling the first must not report the lane healthy while a later one is still held.
	unsettled := map[uint64]struct{}{}
	for ctx.Err() == nil {
		pull, cancel := context.WithTimeout(ctx, handoffPullWait)
		// A pull with no reply or heartbeat cannot establish worker health.
		msgs, err := sub.Fetch(1, nats.Context(pull), nats.PullHeartbeat(handoffPullWait/3))
		cancel()
		if err != nil && !errors.Is(err, nats.ErrTimeout) && !errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		attempt, cancel := context.WithTimeout(ctx, handoffOperation)
		current, bound, err := messaging.CheckMQTT5QueueReader(attempt, w.js, w.instance, lane)
		if err != nil || !epoch.Equal(current) || !reader.Equal(bound) {
			cancel()
			return errors.Join(errHandoffRecreated, err)
		}
		consumer, err := w.status.Consumer(attempt, stream, durable)
		if err != nil {
			cancel()
			return err
		}
		if info := consumer.CachedInfo(); info.Paused || info.Config.HeadersOnly {
			cancel()
			return fmt.Errorf("MQTT 5 handoff lane %s has a paused or headers-only reader", lane)
		}
		if len(msgs) != 0 {
			msg := msgs[0]
			if err := w.settleBound(attempt, lane, epoch, reader, msg); errors.Is(err, errHandoffRecreated) {
				cancel()
				return err
			} else if errors.Is(err, errHandoffRawDefer) {
				// A raw-capable replica can settle the next delivery. This lane remains healthy.
				_ = msg.NakWithDelay(handoffRawDeferDelay)
			} else if err != nil {
				w.fresh[lane].Store(nil)
				var sequence uint64
				if md, mdErr := msg.Metadata(); mdErr == nil {
					sequence = md.Sequence.Stream
				}
				if _, known := unsettled[sequence]; !known {
					unsettled[sequence] = struct{}{}
					log.Warn().Err(err).Str("lane", lane.String()).Uint64("sequence", sequence).
						Msg("MQTT 5 handoff will retry an unsettled record")
				}
				_ = msg.NakWithDelay(handoffRetryDelay)
			} else if md, mdErr := msg.Metadata(); mdErr == nil {
				delete(unsettled, md.Sequence.Stream)
			}
		} else if info, err := w.js.StreamInfo(stream, nats.Context(attempt)); err == nil {
			// Idle: what the queue still holds is this lane's backlog.
			w.backlog[lane].Store(int64(info.State.Msgs))
			if lane == messaging.MQTT5LaneEvents && info.State.Msgs == 0 && w.routes.Decisions != nil {
				if err := w.routes.Decisions.reclaimIdle(attempt); err != nil {
					log.Warn().Err(err).Msg("MQTT 5 handoff could not reclaim idle decisions")
				}
			}
		}
		if len(msgs) == 0 && len(unsettled) != 0 {
			// Another replica may have completed the retry, or tenant purge may have
			// removed it. A pending delivery keeps this worker's health withdrawn.
			ci, err := w.js.ConsumerInfo(stream, durable, nats.Context(attempt))
			if err == nil && ci.NumAckPending == 0 && ci.NumPending == 0 {
				clear(unsettled)
			}
		}
		cancel()
		if len(unsettled) == 0 {
			until := time.Now().Add(handoffFreshness)
			w.fresh[lane].Store(&until)
		}
	}
	return ctx.Err()
}

func (w *MQTT5Handoff) settle(ctx context.Context, lane messaging.MQTT5Lane, epoch time.Time, msg *nats.Msg) error {
	current, reader, err := messaging.CheckMQTT5QueueReader(ctx, w.js, w.instance, lane)
	if err != nil || !epoch.Equal(current) {
		return errors.Join(errHandoffRecreated, err)
	}
	return w.settleBound(ctx, lane, epoch, reader, msg)
}

func (w *MQTT5Handoff) settleBound(ctx context.Context, lane messaging.MQTT5Lane, epoch, reader time.Time, msg *nats.Msg) error {
	if err := w.forward(ctx, lane, epoch, msg); err != nil && !errors.Is(err, errHandoffErased) {
		return err
	}
	// The write may have outlived the reader and its queue. Check both identities before
	// releasing an ACK addressed to the consumer, including when dropping an erased record.
	current, bound, err := messaging.CheckMQTT5QueueReader(ctx, w.js, w.instance, lane)
	if err != nil || !epoch.Equal(current) || !reader.Equal(bound) {
		return errors.Join(errHandoffRecreated, err)
	}
	if err := msg.AckSync(nats.Context(ctx)); err != nil {
		return err
	}
	if lane == messaging.MQTT5LaneEvents && w.routes.Decisions != nil {
		md, _ := msg.Metadata() // forward already validated message metadata and the tenant route
		original, _ := messaging.MQTT5QueueOriginal(w.instance, lane, msg.Subject)
		tenant, _ := tenantFromSubject(original)
		id := messaging.MQTT5QueueDedupID(tenant, epoch, lane, md.Sequence.Stream)
		if err := w.routes.Decisions.Complete(ctx, id, md.Sequence.Stream); err != nil {
			log.Warn().Err(err).Msg("MQTT 5 handoff could not reclaim a settled decision")
		}
	}
	return nil
}

func (w *MQTT5Handoff) forward(ctx context.Context, lane messaging.MQTT5Lane, epoch time.Time, msg *nats.Msg) error {
	if msg.Header.Get("Nats-Msg-Size") != "" {
		return errHandoffMetadata
	}
	md, err := msg.Metadata()
	if err != nil || epoch.IsZero() || md.Sequence.Stream == 0 || md.Timestamp.IsZero() ||
		md.Stream != messaging.MQTT5QueueStream(w.instance, lane) {
		return errHandoffMetadata
	}
	subject, ok := messaging.MQTT5QueueOriginal(w.instance, lane, msg.Subject)
	tenant, scoped := tenantFromSubject(subject)
	if !ok || !scoped || core.ValidateToken(tenant) != nil {
		// There is no tenant destination for this record. Keep it for investigation.
		return errHandoffRoute
	}
	if w.routes.TenantGone != nil && w.routes.TenantGone(tenant) {
		// An older purge coordinator may have skipped these queues. ACK a confirmed
		// deletion to remove the record without writing it to a downstream stream.
		if w.routes.TenantErased != nil && w.routes.TenantErased(tenant) {
			return errHandoffErased
		}
		return errHandoffTenant
	}
	stamp, err := time.Parse(time.RFC3339Nano, msg.Header.Get(messaging.MQTT5HeaderTenantIncarnation))
	ctx = core.WithTenant(ctx, tenant)
	if err != nil || stamp.IsZero() {
		return w.discardErased(ctx, tenant, epoch, lane, md.Sequence.Stream)
	}
	if w.routes.TenantIncarnation == nil {
		return errHandoffTenant
	}
	current, err := w.routes.TenantIncarnation(ctx, tenant)
	if err != nil || current.IsZero() {
		return errors.Join(errHandoffTenant, err)
	}
	if !current.Equal(stamp) {
		return w.discardErased(ctx, tenant, epoch, lane, md.Sequence.Stream)
	}
	in := messaging.Message{Subject: subject, Value: msg.Data, StreamSeq: md.Sequence.Stream,
		AppendTime: md.Timestamp, NumDelivered: int(md.NumDelivered),
		DedupID: messaging.MQTT5QueueDedupID(tenant, epoch, lane, md.Sequence.Stream),
		Headers: map[string]string{
			messaging.MQTT5HeaderSubject: subject, messaging.MQTT5HeaderAppendTime: md.Timestamp.UTC().Format(time.RFC3339Nano),
		}}
	for _, key := range []string{messaging.MQTT5HeaderOrigin, messaging.MQTT5HeaderQoS,
		messaging.MQTT5HeaderProperties, messaging.HeaderCorrelationID, "traceparent", "tracestate"} {
		if value := msg.Header.Get(key); value != "" {
			in.Headers[key] = value
		}
	}
	target, enabled := messaging.MQTT5QueueFor(w.instance, subject, true)
	if !enabled || target.Lane != lane {
		return w.routes.Terminal(ctx, tenant, in, errHandoffRoute)
	}
	if _, raw := messaging.ParseDeviceUplinkSubject(subject); raw && !w.raw {
		// A recent append was accepted by a listener serving raw uplinks. Give a
		// raw-capable replica time to take it before recording a disabled disposition.
		if time.Since(md.Timestamp) < handoffRawFence {
			return errHandoffRawDefer
		}
		return w.routes.Terminal(ctx, tenant, in, errHandoffRawOff)
	}
	switch lane {
	case messaging.MQTT5LaneEvents:
		gateway, _, _ := messaging.ParseDeviceEventsSubject(subject)
		if core.ValidateToken(deviceFromSubject(subject)) != nil || (gateway != "" && core.ValidateToken(gateway) != nil) {
			return w.routes.Terminal(ctx, tenant, in, errHandoffRoute)
		}
		return w.routes.Event(ctx, in)
	case messaging.MQTT5LaneResponses:
		return w.forwardDevice(ctx, tenant, in, messaging.SubjectCommandResponses, w.routes.Responses)
	case messaging.MQTT5LaneReports:
		return w.forwardDevice(ctx, tenant, in, messaging.SubjectDeviceReports, w.routes.Reports)
	default:
		return fmt.Errorf("%w: invalid lane %d", errHandoffRoute, lane)
	}
}

func (w *MQTT5Handoff) discardErased(ctx context.Context, tenant string, epoch time.Time, lane messaging.MQTT5Lane, sequence uint64) error {
	// This diagnostic can address a reused token. Preserve only the decision and a dedup key.
	return w.routes.Terminal(ctx, tenant,
		messaging.Message{DedupID: messaging.MQTT5QueueDedupID(tenant, epoch, lane, sequence)}, errHandoffErased)
}

func (w *MQTT5Handoff) forwardDevice(ctx context.Context, tenant string, msg messaging.Message, suffix string, writer messaging.MessageWriter) error {
	device, ok := messaging.ParseDeviceFromScopedSubject(msg.Subject, suffix)
	if !ok || core.ValidateToken(device) != nil {
		return w.routes.Terminal(ctx, tenant, msg, errHandoffRoute)
	}
	return writeStoreMessage(ctx, writer, device, msg)
}
