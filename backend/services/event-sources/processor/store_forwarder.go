// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"

	core "github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
)

// ReportSourceGone is the drop reason when a held report has lost its store copy.
const ReportSourceGone = "source_gone"

type storeReader interface {
	messaging.MessageReader
	WaitForReportLink(context.Context) error
	ReportPresent(context.Context, messaging.Message) (bool, error)
}

// StoreForwarder forwards one kind of device publish that is not an event (command responses,
// device reports) from the MQTT gateway's message store into the platform stream its direct
// copy lands in, with infrastructure.nats.mqttFailClosed on.
//
// The direct copy of such a publish lands in that stream already, through the broker's subject
// space; but it is published there with no reply, so a stream that cannot take it loses it
// while the device has been PUBACKed on the store copy. With the fail-closed store in force the
// readers of that stream skip the QoS 1 direct copies the store holds (messaging, see
// mqtt_failclosed_view.go), and this puts the store copy there in their place: the same
// payload on the same subject, published and acknowledged by the stream before the store copy
// is acked, under a dedup id (messaging.MqttMessageStoreDedupID) so a redelivery of it is
// stored once within the dedup window. Responses and reports are a few per command or per device, not telemetry, so it
// normally publishes on the reader's goroutine. One disconnected final delivery can outlive its turn.
type StoreForwarder struct {
	suffix      string
	readPacer   *core.ReadPacer
	reader      storeReader
	writer      messaging.MessageWriter
	ReportDrops *prometheus.CounterVec

	cancel    context.CancelFunc
	drained   chan struct{}
	finalDone chan struct{} // one outstanding final report, owned by the reader
	backoffMu sync.Mutex
	// failUntil is when the writer may be tried again after a failed publish: until then a
	// message is left unacked at once rather than waiting out another publish timeout, so a
	// fetched batch clears while the stream refuses.
	failUntil     time.Time
	progressEvery time.Duration
}

// storeForwarderBackoff is how long a failed publish holds the next ones back.
var storeForwarderBackoff = 2 * time.Second

// NewStoreForwarder builds the forwarder of the device-scoped stream suffix, reading reader
// (the store durable of the same kind) and writing writer (a writer to suffix).
//
// ms is the microservice a read loop that gives up is reported to (nil in tests, where the loop
// stops and logs instead), as for the gateway source.
func NewStoreForwarder(ms *core.Microservice, suffix string, reader storeReader, writer messaging.MessageWriter) *StoreForwarder {
	return &StoreForwarder{suffix: suffix, reader: reader, writer: writer, progressEvery: messaging.AckWait / 3,
		readPacer: core.NewReadPacer(ms, "mqtt message store "+suffix)}
}

// Start starts the read loop.
func (f *StoreForwarder) Start() {
	ctx, cancel := context.WithCancel(context.Background())
	f.cancel = cancel
	f.drained = make(chan struct{})
	go f.readLoop(ctx, f.drained)
	log.Info().Str("stream", f.suffix).Msg("Forwarding device publishes from the MQTT message store.")
}

// Stop cancels the reader and its outstanding recovery and waits up to ctx.
// A message already handed over still gets one bounded publish attempt.
// An unacknowledged final delivery has no successor.
func (f *StoreForwarder) Stop(ctx context.Context) {
	if f.cancel == nil {
		return
	}
	f.cancel()
	select {
	case <-f.drained:
	case <-ctx.Done():
		log.Warn().Str("stream", f.suffix).
			Msg("The MQTT message store forwarder did not stop before the shutdown deadline. Unacknowledged final deliveries may be lost.")
	}
}

func (f *StoreForwarder) readLoop(ctx context.Context, drained chan struct{}) {
	defer close(drained)
	ctx, cancel := context.WithCancel(ctx)
	defer func() {
		cancel()
		if f.finalDone != nil {
			<-f.finalDone
		}
	}()
	messaging.RunConsumer(ctx, f.reader, f.readPacer, func(msg messaging.Message) bool {
		f.forward(ctx, msg)
		return true
	})
}

// forward publishes one store message to its stream and acks it once the stream has it.
func (f *StoreForwarder) forward(ctx context.Context, msg messaging.Message) {
	// Unreachable for a message the durable's filter delivered, as on the capture path; kept
	// for the same reason (see GatewayJetStreamSource.handle). ACKED, not left: a message
	// that cannot be addressed is dropped the same way on every delivery (the ACK TRAP).
	tenant, ok := tenantFromSubject(msg.Subject)
	if !ok || core.ValidateToken(tenant) != nil {
		log.Warn().Str("subject", msg.Subject).Msg("Dropping a message store copy with no valid tenant.")
		ackDrop(msg, "no valid tenant")
		return
	}
	device, ok := messaging.ParseDeviceFromScopedSubject(msg.Subject, f.suffix)
	if !ok {
		log.Warn().Str("subject", msg.Subject).Msg("Dropping a message store copy with no parseable device.")
		ackDrop(msg, "no parseable device")
		return
	}
	f.backoffMu.Lock()
	backingOff := time.Now().Before(f.failUntil)
	f.backoffMu.Unlock()
	if backingOff {
		return // left unacked, subject to the delivery cap
	}
	out := messaging.Message{
		Key:     []byte(device),
		Value:   msg.Value,
		DedupID: msg.DedupID, // named by the reader over the store
		Headers: messaging.StampDeviceAccepted(msg.Headers, msg.AppendTime),
	}
	// Only reports wait for the device link. Fetch one at a time so no
	// unattended batch burns through MaxDeliver. The response writer uses
	// the usual main connection and keeps its original retry behavior.
	tenantCtx := core.WithTenant(ctx, tenant)
	report := f.suffix == messaging.SubjectDeviceReports
	if report {
		// A store report must return here even for a brief reconnect inside WriteToDevice.
		out = out.WithOrigin(msg.Origin())
	}
	// Like every publish, this one ignores cancellation and keeps its own
	// budget. Fetch can hand over a last delivery after shutdown began, and
	// skipping it would lose the message.
	// ackBy is set for a held report only: when its acknowledgement window ends.
	publish := func(parent context.Context, ackBy time.Time) error {
		attempt := parent
		cancel := func() {}
		if report {
			attempt, cancel = context.WithTimeout(parent, f.progressEvery)
		}
		err := f.writer.WriteToDevice(attempt, device, out)
		cancel()
		if err != nil {
			return err
		}
		if !ackBy.IsZero() && !f.provenPresent(parent, msg, ackBy) {
			return nil // already published, never retry on an uncertain ack subject
		}
		if err := msg.Ack(); err != nil {
			log.Warn().Err(err).Str("stream", f.suffix).Uint64("storeSeq", msg.StreamSeq).
				Msg("Failed to ack a forwarded message store copy.")
		}
		return nil
	}
	final := report && messaging.FinalDelivery(msg)
	if final && f.finalDone != nil {
		select {
		case <-f.finalDone:
			f.finalDone = nil
		default:
			f.forwardSecondFinal(tenantCtx, msg, publish)
			return
		}
	}
	// Retry only a proven pre-send refusal. In particular, a failed
	// check AFTER a PubAck must never cause a second publish.
	send := func(ackBy time.Time) bool {
		err := publish(tenantCtx, ackBy)
		if err == nil || ctx.Err() != nil {
			return true
		}
		if report && errors.Is(err, messaging.ErrDevicePublishUnavailable) {
			return false
		}
		// A lost PubAck can mean the report is already committed. Retrying
		// inline after a long outage could append it again beyond the dedup
		// window. Leave ambiguous sends to the ordinary counted redeliveries.
		f.backoffMu.Lock()
		f.failUntil = time.Now().Add(storeForwarderBackoff)
		f.backoffMu.Unlock()
		log.Warn().Err(err).Str("stream", f.suffix).Str("tenant", tenant).Uint64("storeSeq", msg.StreamSeq).
			Int("attempt", msg.NumDelivered).
			Msg("A message store copy was not forwarded; leaving it unacked.")
		return true
	}
	if send(time.Time{}) {
		return
	}
	if !final {
		f.resumeReport(ctx, msg, send, nil)
		return
	}

	// No successor. Stop fetching while disconnected, but once the link
	// returns let fresh reports pass even if this lookup stays unavailable.
	ready, done := make(chan struct{}), make(chan struct{})
	f.finalDone = done
	go func() {
		defer close(done)
		f.resumeReport(ctx, msg, send, ready)
	}()
	select {
	case <-ready:
	case <-done:
	}
}

// Only one final report can be held for recovery. Give a second one the
// usual five-second publish budget, including any reconnect and source
// checks. If this attempt fails the report is lost, as on the buffered
// path when the buffer fails to deliver. There is no sixth delivery.
func (f *StoreForwarder) forwardSecondFinal(ctx context.Context, msg messaging.Message, publish func(context.Context, time.Time) error) {
	attempt, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err := publish(attempt, time.Time{})
	if errors.Is(err, messaging.ErrDevicePublishUnavailable) {
		if err = f.reader.WaitForReportLink(attempt); err == nil {
			var present bool
			present, err = f.reportPresent(attempt, msg)
			if present {
				err = publish(attempt, time.Now().Add(f.ackWindow()))
			}
		}
	}
	if err == nil || ctx.Err() != nil {
		return
	}
	log.Warn().Err(err).Uint64("storeSeq", msg.StreamSeq).
		Msg("Final report could not be confirmed while another report was held for recovery.")
	// Pause before fetching so the next report gets its own attempt.
	select {
	case <-ctx.Done():
	case <-time.After(storeForwarderBackoff):
	}
}

func (f *StoreForwarder) resumeReport(ctx context.Context, msg messaging.Message, send func(time.Time) bool, ready chan struct{}) {
	final := ready != nil
	start := time.Now()
	renewed := start
	for ctx.Err() == nil {
		wait, cancel := context.WithTimeout(ctx, f.progressEvery)
		err := f.reader.WaitForReportLink(wait)
		cancel()
		if err != nil && ctx.Err() != nil || errors.Is(err, nats.ErrConnectionClosed) {
			return
		}
		if err == nil && ready != nil {
			close(ready)
			ready = nil
		}
		// The ACK subject does not identify the store incarnation.
		// Neither +WPI nor a send is safe on an inconclusive lookup.
		present, lookupErr := f.reportPresent(ctx, msg)
		if final && messaging.PublishQueueExpired(start) {
			log.Warn().Uint64("storeSeq", msg.StreamSeq).Msg("Final report reached the reconnect buffer outage limit")
			return
		}
		if lookupErr != nil && final {
			select {
			case <-ctx.Done():
				return
			case <-time.After(min(f.progressEvery, time.Second)):
				continue
			}
		}
		if !present {
			return
		}
		if err != nil {
			renewed = time.Now()
			if err := msg.InProgress(); err != nil {
				log.Warn().Err(err).Uint64("storeSeq", msg.StreamSeq).Msg("Could not extend a held report's acknowledgement window")
				if !final {
					return
				}
			}
			continue
		}
		if final {
			renewed = time.Now() // no redelivery to race
		}
		if send(renewed.Add(f.ackWindow())) {
			return
		}
	}
}

// ackWindow is the durable's AckWait: progress is due three times in each.
func (f *StoreForwarder) ackWindow() time.Duration { return 3 * f.progressEvery }

// provenPresent settles a report that was just published. A failed lookup is
// repeated until ackBy, since a redelivery after the dedup window would append
// the report again. Shutdown allows one more lookup.
func (f *StoreForwarder) provenPresent(ctx context.Context, msg messaging.Message, ackBy time.Time) bool {
	ctx, cancel := context.WithDeadline(ctx, ackBy)
	defer cancel()
	for {
		present, err := f.reportPresent(ctx, msg)
		if err == nil {
			return present
		}
		if ctx.Err() != nil {
			return false
		}
		select {
		case <-ctx.Done():
		case <-time.After(min(f.progressEvery, time.Second)):
		}
	}
}

// The check-to-send gap remains bounded by the publish deadline, short
// beside the purge hold. Never acknowledge on an inconclusive lookup.
// Like a publish, a lookup keeps the caller's deadline and ignores cancellation,
// so shutdown does not abandon a report between its lookup and its publish.
func (f *StoreForwarder) reportPresent(ctx context.Context, msg messaging.Message) (bool, error) {
	until := time.Now().Add(min(f.progressEvery, 5*time.Second))
	if d, ok := ctx.Deadline(); ok && d.Before(until) {
		until = d
	}
	check, cancel := context.WithDeadline(context.WithoutCancel(ctx), until)
	defer cancel()
	present, err := f.reader.ReportPresent(check, msg)
	if err != nil {
		log.Warn().Err(err).Uint64("storeSeq", msg.StreamSeq).Msg("Could not check a held report in the MQTT store")
		return false, err
	}
	if !present {
		if f.ReportDrops != nil {
			f.ReportDrops.WithLabelValues(ReportSourceGone).Inc()
		}
		log.Info().Str("reason", ReportSourceGone).Uint64("storeSeq", msg.StreamSeq).
			Msg("Dropping a held report no longer in the MQTT store without acknowledging a possibly reused sequence")
	}
	return present, nil
}
