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
	"github.com/rs/zerolog/log"
)

const (
	handoffPullWait   = time.Second
	handoffRetryDelay = time.Second
	handoffOperation  = 5 * time.Second
	handoffFreshness  = 2 * handoffOperation
)

var (
	errHandoffRoute     = errors.New("malformed MQTT 5 queue route")
	errHandoffRawOff    = errors.New("MQTT 5 raw uplinks are disabled")
	errHandoffTenant    = errors.New("MQTT 5 handoff tenant is fenced or unavailable")
	errHandoffMetadata  = errors.New("missing MQTT 5 queue record identity")
	errHandoffRecreated = errors.New("MQTT 5 queue or reader was recreated")
)

// MQTT5DispositionReason identifies a terminal decision without copying a decoder error,
// which can contain untrusted input, into a broker header.
func MQTT5DispositionReason(err error) string {
	switch {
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
}

// MQTT5Handoff drains the three accepted QoS 1 work queues through one pull loop per lane.
type MQTT5Handoff struct {
	instance string
	raw      bool
	js       nats.JetStreamContext
	limits   messaging.MQTT5QueueLimits
	routes   MQTT5HandoffRoutes
	ensure   sync.Mutex
	fresh    [messaging.MQTT5LaneCount]atomic.Pointer[time.Time]
	cancel   context.CancelFunc
	done     chan struct{}
}

// StartMQTT5Handoff starts the workers and their versioned admission responder. Provisioning
// retries alongside the legacy transports if the broker is temporarily unavailable.
func StartMQTT5Handoff(parent context.Context, nc *nats.Conn, instance string, raw bool,
	limits messaging.MQTT5QueueLimits, routes MQTT5HandoffRoutes) (*MQTT5Handoff, error) {
	if routes.Event == nil || routes.Responses == nil || routes.Reports == nil ||
		routes.Terminal == nil || routes.TenantGone == nil {
		return nil, errors.New("MQTT 5 handoff requires all downstream writers and the tenant fence")
	}
	js, err := nc.JetStream()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	w := &MQTT5Handoff{instance: instance, raw: raw, js: js, limits: limits, routes: routes,
		cancel: cancel, done: make(chan struct{})}
	subject := messaging.MQTT5HandoffHealthSubject(instance)
	replyPrefix := messaging.MQTT5HandoffHealthReply(instance, "")
	mode := messaging.MQTT5HandoffMode(raw)
	sub, err := messaging.QueueSubscribeSynced(nc, subject, "", func(msg *nats.Msg) {
		token, ok := strings.CutPrefix(msg.Reply, replyPrefix)
		if !ok || token == "" || strings.ContainsAny(token, ".*> \t\r\n") {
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
		log.Warn().Err(err).Str("lane", lane.String()).Msg("MQTT 5 handoff reader will rebind")
		timer := time.NewTimer(handoffRetryDelay)
		select {
		case <-timer.C:
		case <-ctx.Done():
		}
		timer.Stop()
	}
}

func (w *MQTT5Handoff) provision(ctx context.Context) error {
	w.ensure.Lock()
	defer w.ensure.Unlock()
	ctx, cancel := context.WithTimeout(ctx, handoffOperation)
	defer cancel()
	return messaging.EnsureMQTT5Queues(ctx, w.js, w.instance, w.limits)
}

func (w *MQTT5Handoff) readLane(ctx context.Context, lane messaging.MQTT5Lane) error {
	if err := w.provision(ctx); err != nil {
		return err
	}
	stream, durable := messaging.MQTT5QueueStream(w.instance, lane), messaging.MQTT5QueueDurable(w.instance, lane)
	check, cancel := context.WithTimeout(ctx, handoffOperation)
	epoch, reader, err := messaging.CheckMQTT5QueueReader(check, w.js, w.instance, lane)
	cancel()
	if err != nil {
		return err
	}
	// The context on PullSubscribe owns the subscription's lifetime. The loop
	// bounds each fetch below and unsubscribes when it exits.
	sub, err := w.js.PullSubscribe("", durable, nats.Bind(stream, durable))
	if err != nil {
		return err
	}
	defer func() { _ = sub.Unsubscribe() }()

	var failed bool
	var unsettled uint64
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
		if len(msgs) != 0 {
			msg := msgs[0]
			if err := w.settle(attempt, lane, epoch, msg); err != nil {
				w.fresh[lane].Store(nil)
				var sequence uint64
				if md, mdErr := msg.Metadata(); mdErr == nil {
					sequence = md.Sequence.Stream
				}
				if !failed {
					failed, unsettled = true, sequence
					log.Warn().Err(err).Str("lane", lane.String()).Uint64("sequence", sequence).
						Msg("MQTT 5 handoff will retry an unsettled record")
				}
				_ = msg.NakWithDelay(handoffRetryDelay)
			} else if md, mdErr := msg.Metadata(); mdErr == nil && md.Sequence.Stream == unsettled {
				failed, unsettled = false, 0
			}
		} else if failed {
			// Another replica may have completed the retry, or tenant purge may have
			// removed it. A pending delivery keeps this worker's health withdrawn.
			ci, err := w.js.ConsumerInfo(stream, durable, nats.Context(attempt))
			if err == nil && ci.NumAckPending == 0 && ci.NumPending == 0 {
				failed, unsettled = false, 0
			}
		}
		cancel()
		if !failed {
			until := time.Now().Add(handoffFreshness)
			w.fresh[lane].Store(&until)
		}
	}
	return ctx.Err()
}

func (w *MQTT5Handoff) settle(ctx context.Context, lane messaging.MQTT5Lane, epoch time.Time, msg *nats.Msg) error {
	if err := w.forward(ctx, lane, epoch, msg); err != nil {
		return err
	}
	return msg.AckSync(nats.Context(ctx))
}

func (w *MQTT5Handoff) forward(ctx context.Context, lane messaging.MQTT5Lane, epoch time.Time, msg *nats.Msg) error {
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
		// The erasure sweep owns removal of these records. Keep payloads out of
		// both data and dead-letter streams once the tenant fence closes.
		return errHandoffTenant
	}
	ctx = core.WithTenant(ctx, tenant)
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

func (w *MQTT5Handoff) forwardDevice(ctx context.Context, tenant string, msg messaging.Message, suffix string, writer messaging.MessageWriter) error {
	device, ok := messaging.ParseDeviceFromScopedSubject(msg.Subject, suffix)
	if !ok || core.ValidateToken(device) != nil {
		return w.routes.Terminal(ctx, tenant, msg, errHandoffRoute)
	}
	return writeStoreMessage(ctx, writer, device, msg)
}
