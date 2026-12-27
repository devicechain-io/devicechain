// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deadletter"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/storehold"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// ConfigurationReportApi is the slice of the device-management API the device-reports consumer
// uses. It is narrow on purpose: the consumer can sync a device and record a report, and
// nothing else.
type ConfigurationReportApi interface {
	ApplyDeviceESIMReport(ctx context.Context, deviceToken string, observation model.ESIMInventory) error
	SyncDeviceConfiguration(ctx context.Context, deviceToken string, haveRevision int64) (*model.DeviceConfigurationRevision, error)
	ApplyDeviceConfigurationReport(ctx context.Context, deviceToken string, revision int64, digest string,
		status model.ConfigurationStatus, errs []string) error
	ApplyEdgeAgentStatus(ctx context.Context, gatewayToken string, s ota.EdgeAgentStatus, reportedAt time.Time) error
}

// Reasons a device message is counted as rejected, beyond the model's report refusals
// (model.ReportRejected*). A closed vocabulary: they are label values.
const (
	reportRejectedMalformed        = "malformed"
	reportRejectedUnattributable   = "unattributable"
	reportRejectedThrottled        = "throttled"
	reportRejectedClockSkew        = "clock_skew"
	maxDeadLetterReportPayloadByte = 4096
)

// DeviceReportsConsumer is the durable consumer of the device-reports channel: what a device
// says to the platform about itself. It handles four kinds,
//
//   - esim.inventory: a complete snapshot for the unit in service;
//   - sync: the device is connected and says what it holds; the consumer mints a revision when
//     the device's document has moved, and delivers the current one (Api.SyncDeviceConfiguration);
//   - config.status: the device reports RECEIVED, APPLIED or REJECTED for a revision; the
//     consumer records it when the device has that revision with that digest
//     (Api.ApplyDeviceConfigurationReport);
//   - edge.status: what the edge agent signed in as this device says about itself.
//
// 🔴 THE DEVICE AND THE TENANT COME FROM THE SUBJECT, NEVER FROM THE BODY. The broker confines
// a device's grant to publishing on its own device-reports subject, so the token in the subject
// is the one authenticated statement of who is reporting; the body has no identity field at all
// (the decoder rejects one). A device cannot report for its neighbour, and a device of one
// tenant cannot reach another's rows: the tenant context is built from the subject and the
// storage layer refuses a query without one.
//
// A device an operator has DISABLED is cut off here too, per message: a session it already had
// open stays open, so neither a sync nor a config.status from it is applied or answered. Both are
// settled on the first delivery, counted (device_disabled) and not dead-lettered.
//
// Anything that cannot be understood is DEAD-LETTERED, not dropped: a body that does not decode
// (malformed, oversized, a field it must not carry, a duplicate key), a kind this version does
// not understand, and a report naming a revision the device does not have or a digest that does
// not match. Reports that are merely old, and reports from a device the tenant does not have,
// are counted and acked: they are ordinary at-least-once traffic and need no operator.
//
// The update family (update.progress, update.inventory, download.request) is update-management's:
// it reads this channel on its own durable and applies those kinds to the device's update attempt.
// Both consumers see every message, so this one acknowledges the update kinds and says nothing
// about them, the way update-management acknowledges sync and config.status. A body that does not
// decode is lettered HERE, once, whichever family it was meant for.
type DeviceReportsConsumer struct {
	Microservice *core.Microservice
	Reader       messaging.MessageReader
	Api          ConfigurationReportApi

	// DeviceReportsMetrics is embedded by value and built once in the initialize phase, for the
	// reason given on RaiseAlarmMetrics.
	DeviceReportsMetrics

	dead *deadletter.Sink

	// Hold keeps a report unacked, outside its delivery budget, while the relational store
	// cannot take writes (core/storehold). Nil holds nothing.
	Hold *storehold.Holder

	procCtx    context.Context
	procCancel context.CancelFunc
	readerWG   sync.WaitGroup
	readPacer  *core.ReadPacer

	lifecycle core.LifecycleManager
}

// DeviceReportsMetrics is every Prometheus instrument the device-reports consumer exports.
type DeviceReportsMetrics struct {
	metrics      *core.ProcessorMetrics
	rejected     *prometheus.CounterVec
	deadLettered prometheus.Counter
}

// deviceReportRejectionReasons are every rejection label value, so each series exists at zero
// from startup and an alert on the rate sees a series rather than none.
var deviceReportRejectionReasons = []string{
	reportRejectedMalformed, reportRejectedUnattributable, reportRejectedThrottled, reportRejectedClockSkew,
	model.ReportRejectedUnknownDevice, model.ReportRejectedUnknownRevision,
	model.ReportRejectedDigestMismatch, model.ReportRejectedStale, model.ReportRejectedDeviceDisabled,
	model.ReportRejectedReplacedUnit,
}

// NewDeviceReportsMetrics builds the consumer's instruments. Call it from the initialize phase
// (see NewRaiseAlarmMetrics): the consumer is rebuilt on every NATS start, a collector must not be.
func NewDeviceReportsMetrics(ms *core.Microservice) DeviceReportsMetrics {
	m := DeviceReportsMetrics{
		metrics: ms.NewProcessorMetrics("device_reports"),
		rejected: ms.NewCounterVec("config_reports_rejected_total",
			"Device messages on the device-reports channel that were refused, by reason: malformed "+
				"(did not decode), throttled (a sync inside the per-device cooldown), clock_skew (an eSIM inventory report stamped more than five minutes ahead of this service, so the broker clock and the service clock disagree), unattributable (no tenant or device in the "+
				"subject), unknown_device, unknown_revision, digest_mismatch (the device named a "+
				"revision it was not sent), stale (older than what is recorded), and device_disabled (an operator has disabled the "+
				"device; its syncs and reports are discarded until it is enabled again), and replaced_unit (an eSIM "+
				"inventory report after a hardware replacement that does not show the unit now in the field sent it).",
			[]string{"reason"}),
		deadLettered: ms.NewCounter("device_reports_dead_lettered_total",
			"Device messages written to the dead-letter stream because they could not be "+
				"understood, named a configuration revision the device does not have, or (an eSIM "+
				"inventory report) could not be shown to come from the hardware now in the field."),
	}
	for _, r := range deviceReportRejectionReasons {
		m.rejected.WithLabelValues(r).Add(0)
	}
	return m
}

// NewDeviceReportsConsumer creates the consumer over its dedicated reader.
func NewDeviceReportsConsumer(ms *core.Microservice, reader messaging.MessageReader,
	callbacks core.LifecycleCallbacks, api ConfigurationReportApi, dead *deadletter.Sink,
	metrics DeviceReportsMetrics) *DeviceReportsConsumer {
	rc := &DeviceReportsConsumer{
		Microservice:         ms,
		Reader:               reader,
		Api:                  api,
		DeviceReportsMetrics: metrics,
		dead:                 dead,
	}
	name := fmt.Sprintf("%s-%s", ms.FunctionalArea, "device-reports-proc")
	rc.lifecycle = core.NewLifecycleManager(name, rc, callbacks)
	return rc
}

func (rc *DeviceReportsConsumer) pacer() *core.ReadPacer {
	if rc.readPacer == nil {
		rc.readPacer = core.NewReadPacer(rc.Microservice, "device-reports")
	}
	return rc.readPacer
}

// Initialize component.
func (rc *DeviceReportsConsumer) Initialize(ctx context.Context) error {
	return rc.lifecycle.Initialize(ctx)
}

// ExecuteInitialize builds the cancelable read context.
func (rc *DeviceReportsConsumer) ExecuteInitialize(ctx context.Context) error {
	rc.procCtx, rc.procCancel = context.WithCancel(ctx)
	return nil
}

// Start component.
func (rc *DeviceReportsConsumer) Start(ctx context.Context) error {
	return rc.lifecycle.Start(ctx)
}

// ExecuteStart launches the read loop.
func (rc *DeviceReportsConsumer) ExecuteStart(ctx context.Context) error {
	rc.readerWG.Add(1)
	go func() {
		defer rc.readerWG.Done()
		messaging.RunConsumer(rc.procCtx, rc.Reader, rc.pacer(), func(msg messaging.Message) bool {
			rc.handle(rc.procCtx, msg)
			return true
		})
	}()
	return nil
}

// held runs one store operation for msg under the consumer's store hold (core/storehold): while
// the store cannot take writes the message stays unacked, outside its delivery budget, and the
// operation runs again when the store answers. A nil Hold runs it once. Re-running is safe: a
// sync is throttled per device and a config.status report is recorded by revision and digest and
// refused when stale, which is what redelivery already relies on. Shutdown ends the hold with
// messaging.ErrHoldReleased, which retryOrDrop leaves unacked (Dispose answers Retry).
func (rc *DeviceReportsConsumer) held(msgctx context.Context, msg messaging.Message, op func(context.Context) error) error {
	ctx := rc.procCtx
	if ctx == nil {
		ctx = context.Background()
	}
	return rc.Hold.RunCtx(ctx, msgctx, []messaging.Message{msg}, op)
}

// handle applies one device message and acks it or leaves it unacked for redelivery.
func (rc *DeviceReportsConsumer) handle(ctx context.Context, msg messaging.Message) {
	done := rc.metrics.Start()

	msgctx, _, ok := messaging.TenantContextFromSubject(ctx, msg.Subject)
	token, tokenOK := messaging.ParseDeviceFromScopedSubject(msg.Subject, streams.DeviceReports)
	if !ok || !tokenOK {
		log.Warn().Str("subject", msg.Subject).Msg("Device report dropped: the subject names no tenant and device.")
		rc.rejected.WithLabelValues(reportRejectedUnattributable).Inc()
		msg.Ack()
		done(core.ResultInvalid)
		return
	}
	// A report on the topic a hardware replacement adds (token~replacementId) is the device's own:
	// only a session of the unit that replacement put in the field is granted it. The eSIM report
	// is the one that needs to know which unit sent it, so it alone takes the whole segment; every
	// other kind, and every log line and letter, names the device.
	segment := token
	if device, _, ok := messaging.ParseDeviceReportSegment(segment); ok {
		token = device
	}

	rep, err := ota.DecodeDeviceReport(msg.Value)
	if err != nil {
		// Even an unknown field name or a malformed value can be an identifier.
		log.Warn().Str("device", token).Int("bytes", len(msg.Value)).Msg("Device report refused: it does not decode.")
		rc.rejected.WithLabelValues(reportRejectedMalformed).Inc()
		msg.Value = nil
		rc.deadLetter(msgctx, msg, token, "malformed device report", nil)
		msg.Ack()
		done(core.ResultInvalid)
		return
	}

	msgctx = model.WithDeviceReportAppendTime(msgctx, msg.AppendTime)
	if at, ok := messaging.DevicePublishedAt(msg); ok {
		msgctx = model.WithDeviceReportPublishTime(msgctx, at)
	}
	switch {
	case rep.ESIM != nil:
		// Never pass inventory bytes to either letter path (including Settle
		// on the final delivery). Ack and origin live on the message copy.
		msg.Value = nil
		s := rep.ESIM
		err := rc.held(msgctx, msg, func(c context.Context) error {
			return rc.Api.ApplyDeviceESIMReport(c, segment, model.ESIMInventory{
				EID: s.EID, ICCID: s.ICCID, ActiveProfile: s.ActiveProfile, ConnectivityProvider: s.ConnectivityProvider,
			})
		})
		var refusal *model.ConfigurationReportRefusal
		var invalid *integrity.Refusal
		switch {
		case err == nil:
		case errors.Is(err, gorm.ErrRecordNotFound):
			rc.unknownDevice(msg, token, done)
			return
		case errors.As(err, &refusal):
			rc.refused(msgctx, msg, token, refusal, done)
			return
		case errors.Is(err, model.ErrESIMObservationInFuture):
			// Every report fails this way while the clocks disagree, so it is counted under its own
			// reason and logged without the device or the body.
			log.Warn().Msg("eSIM inventory report refused: its broker append time is more than five minutes ahead of this service; check the clocks.")
			rc.rejected.WithLabelValues(reportRejectedClockSkew).Inc()
			rc.deadLetter(msgctx, msg, token, "eSIM inventory refused: broker clock ahead of the service", nil)
			msg.Ack()
			done(core.ResultInvalid)
			return
		case errors.Is(err, model.ErrESIMIdentifierInUse), errors.As(err, &invalid):
			rc.rejected.WithLabelValues(reportRejectedMalformed).Inc()
			rc.deadLetter(msgctx, msg, token, "eSIM inventory refused", nil)
			msg.Ack()
			done(core.ResultInvalid)
			return
		default:
			rc.retryOrDrop(msgctx, msg, token, done, esimReportFailure{err}, ota.KindESIMInventory)
			return
		}
	case rep.Sync != nil:
		if err := rc.held(msgctx, msg, func(c context.Context) error {
			_, e := rc.Api.SyncDeviceConfiguration(c, token, rep.Sync.Config.HaveRevision)
			return e
		}); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				rc.unknownDevice(msg, token, done)
				return
			}
			var refusal *model.ConfigurationReportRefusal
			if errors.As(err, &refusal) {
				rc.refused(msgctx, msg, token, refusal, done)
				return
			}
			if errors.Is(err, model.ErrSyncThrottled) {
				rc.rejected.WithLabelValues(reportRejectedThrottled).Inc()
				msg.Ack()
				done(core.ResultInvalid)
				return
			}
			rc.retryOrDrop(msgctx, msg, token, done, err, "sync")
			return
		}
	case rep.ConfigStatus != nil:
		s := rep.ConfigStatus
		err := rc.held(msgctx, msg, func(c context.Context) error {
			return rc.Api.ApplyDeviceConfigurationReport(c, token, s.Revision, s.Digest,
				model.ConfigurationStatus(s.Status), s.Errors)
		})
		var refusal *model.ConfigurationReportRefusal
		switch {
		case err == nil:
		case errors.As(err, &refusal):
			rc.refused(msgctx, msg, token, refusal, done)
			return
		default:
			rc.retryOrDrop(msgctx, msg, token, done, err, "config.status")
			return
		}
	case rep.EdgeStatus != nil:
		at := msg.AppendTime
		if at.IsZero() {
			at = time.Now()
		}
		err := rc.held(msgctx, msg, func(c context.Context) error {
			return rc.Api.ApplyEdgeAgentStatus(c, token, *rep.EdgeStatus.Agent, at)
		})
		var refusal *model.ConfigurationReportRefusal
		switch {
		case err == nil:
		case errors.As(err, &refusal):
			rc.refused(msgctx, msg, token, refusal, done)
			return
		default:
			rc.retryOrDrop(msgctx, msg, token, done, err, rep.Kind)
			return
		}
	default:
		// An update-family report (update.progress, update.inventory, download.request):
		// well-formed, and update-management's to apply on its own durable.
		log.Trace().Str("device", token).Str("kind", rep.Kind).Msg("Device report left to update-management.")
	}

	msg.Ack()
	done(core.ResultOK)
}

func (rc *DeviceReportsConsumer) unknownDevice(msg messaging.Message, token string, done func(string)) {
	log.Warn().Str("device", token).Msg("Device report dropped: the tenant has no such device.")
	rc.rejected.WithLabelValues(model.ReportRejectedUnknownDevice).Inc()
	msg.Ack()
	done(core.ResultInvalid)
}

// refused handles a report the model understood and refused. Old and unknown-device reports are
// ordinary traffic: counted. A report for a revision the device was never sent, or with a
// digest that is not that revision's, is a confused or hostile device: counted and lettered.
func (rc *DeviceReportsConsumer) refused(ctx context.Context, msg messaging.Message, token string,
	refusal *model.ConfigurationReportRefusal, done func(string)) {
	rc.rejected.WithLabelValues(refusal.Reason).Inc()
	switch refusal.Reason {
	case model.ReportRejectedUnknownRevision, model.ReportRejectedDigestMismatch:
		log.Warn().Str("device", token).Str("reason", refusal.Reason).
			Msg("Device configuration report refused: it names a revision the device was not sent.")
		rc.deadLetter(ctx, msg, token, "device configuration report refused", refusal)
	case model.ReportRejectedReplacedUnit:
		// Lettered (without the inventory, which the caller has already dropped), because a counter
		// does not say WHICH device's current unit is publishing where nothing is recorded.
		log.Warn().Str("device", token).
			Msg("eSIM inventory report refused: the device's hardware was replaced, and this report may be from the outgoing unit.")
		rc.deadLetter(ctx, msg, token, "eSIM inventory refused after a hardware replacement: it may be from the outgoing unit. "+
			"The device's ordinary topic is accepted again 13 hours after the replacement (or after the last re-enabled "+
			"credential of the outgoing unit went), at QoS 0 or 1 only; the topic with the replacement id is accepted at once", nil)
	case model.ReportRejectedDeviceDisabled:
		// Discarded, as update-management and event resolution discard a disabled device's traffic.
		log.Debug().Str("device", token).Msg("Discarding a report from a disabled device.")
		msg.Ack()
		done(core.ResultUnwanted)
		return
	default:
		log.Debug().Str("device", token).Str("reason", refusal.Reason).Msg("Device report refused.")
	}
	msg.Ack()
	done(core.ResultInvalid)
}

// Keep the cause for messaging.Dispose (notably tenant erasure and hold
// release), but never copy a storage error's text into logs or a letter.
type esimReportFailure struct{ cause error }

func (esimReportFailure) Error() string   { return "could not apply eSIM inventory" }
func (e esimReportFailure) Unwrap() error { return e.cause }

// retryOrDrop leaves a transiently failed message unacked for AckWait-paced redelivery.
// At the cap it tries to dead-letter before acking.
//
// The decision is messaging.Dispose's. A deleted tenant is not transient: its erasure fence
// refuses the write on every delivery, and a dead letter would be a new row about a tenant
// whose data is being erased, so the report is settled on the delivery it arrived on and
// lettered nowhere.
func (rc *DeviceReportsConsumer) retryOrDrop(ctx context.Context, msg messaging.Message, token string,
	done func(string), err error, what string) {
	settleErr := err
	if len(msg.Value) > maxDeadLetterReportPayloadByte {
		settleErr = fmt.Errorf("%w (payload truncated to %d of %d bytes)", err, maxDeadLetterReportPayloadByte, len(msg.Value))
	}
	lossCtx := log.With().Str("device", token).Logger().WithContext(ctx)
	d, lettered := rc.dead.Settle(lossCtx, msg, settleErr, deadletter.Exhausted{
		Summary:   "a device report could not be applied after every delivery attempt",
		Reference: token, MaxPayload: maxDeadLetterReportPayloadByte,
	})
	switch d {
	case messaging.TenantErased:
		log.Info().Str("what", what).Str("device", token).
			Msg("Dropping a device report for a deleted tenant; this area's data has been erased.")
		done(deadletter.Result(d))
		return
	case messaging.Exhausted:
		log.Error().Err(err).Str("what", what).Str("device", token).Int("attempts", msg.NumDelivered).
			Msg("Device report failed past the redelivery cap; dead-lettering.")
		if lettered {
			rc.deadLettered.Inc()
		}
		done(deadletter.Result(d))
		return
	}
	log.Warn().Err(err).Str("what", what).Str("device", token).Msg("Device report failed; will retry on redelivery.")
	done(deadletter.Result(d))
}

func (rc *DeviceReportsConsumer) deadLetter(ctx context.Context, msg messaging.Message, token, summary string, cause error) {
	rc.deadLetterReason(ctx, msg, token, deadletter.ReasonUnprocessable, summary, cause)
}

// deadLetterReason files a letter about msg. The payload is bounded: a device chooses its bytes.
func (rc *DeviceReportsConsumer) deadLetterReason(ctx context.Context, msg messaging.Message, token string,
	reason deadletter.Reason, summary string, cause error) {
	if rc.dead == nil {
		return
	}
	detail := ""
	if cause != nil {
		detail = cause.Error()
	}
	payload := msg.Value
	if len(payload) > maxDeadLetterReportPayloadByte {
		payload = payload[:maxDeadLetterReportPayloadByte]
		detail += fmt.Sprintf(" (payload truncated to %d of %d bytes)", maxDeadLetterReportPayloadByte, len(msg.Value))
	}
	if err := rc.dead.WriteFor(ctx, msg, deadletter.Envelope{
		Reason:     reason,
		Summary:    summary,
		Detail:     detail,
		Reference:  token,
		OccurredAt: time.Now().UTC(),
		Payload:    payload,
	}); err != nil {
		log.Error().Err(err).Str("device", token).Msg("LOST device report: it could be neither applied nor dead-lettered.")
		return
	}
	rc.deadLettered.Inc()
}

// Stop component.
func (rc *DeviceReportsConsumer) Stop(ctx context.Context) error { return rc.lifecycle.Stop(ctx) }

// ExecuteStop cancels the read loop and waits for it to exit before the reader is torn down.
func (rc *DeviceReportsConsumer) ExecuteStop(context.Context) error {
	if rc.procCancel != nil {
		rc.procCancel()
	}
	rc.readerWG.Wait()
	return nil
}

// Terminate component.
func (rc *DeviceReportsConsumer) Terminate(ctx context.Context) error {
	return rc.lifecycle.Terminate(ctx)
}

// ExecuteTerminate is a no-op; the reader is owned by the NATS manager.
func (rc *DeviceReportsConsumer) ExecuteTerminate(context.Context) error { return nil }
