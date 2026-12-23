// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package deadletter

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// Exhausted describes the letter filed when a message runs out of deliveries.
type Exhausted struct {
	Summary    string
	Reference  string
	MaxPayload int // 0 = whole payload; positive values keep the first N bytes.
	// LeaveUnacked lets the broker recorder recover work even after an immediate letter.
	LeaveUnacked bool
	// Reason is the letter's reason; empty means ReasonExhausted.
	Reason Reason
	// Detail is the letter's detail; empty means the error's text.
	Detail string
	// DispatchNonce is recorded on the letter when the reader's settlement needs it.
	DispatchNonce string
}

// Settle leaves Retry untouched (never nak), acks TenantErased without a letter,
// and writes an exhausted letter before acking. If that write fails, it leaves
// the message unacked for the broker's max-delivery recorder.
// LeaveUnacked defers the exhausted ack even when the letter succeeds or the sink is nil.
// By default a nil sink acks without a letter. err must be non-nil, as for messaging.Dispose.
// A done ctx on the final delivery is left alone (Retry, unacked) rather than lettered or acked.
// ctx must carry the tenant. A failed write is already counted by the sink.
// lettered reports WriteFor success, including intentional tenant-gate suppression,
// preserving callers' existing success-counter semantics.
func (s *Sink) Settle(ctx context.Context, msg messaging.Message, err error, x Exhausted) (d messaging.Disposition, lettered bool) {
	d = messaging.Dispose(msg, err)
	if d == messaging.Retry {
		return d, false
	}
	// A done context on the final delivery is shutdown (or a deadline) arriving just before the
	// handler ran, not a verdict on the message: its failure is the context's. Neither letter nor
	// ack it. Unacked, it is Retry's outcome, and the broker's max-delivery recorder settles it.
	if d == messaging.Exhausted && ctx.Err() != nil {
		return messaging.Retry, false
	}
	if d == messaging.Exhausted && s != nil {
		payload := msg.Value
		if x.MaxPayload > 0 && len(payload) > x.MaxPayload {
			payload = payload[:x.MaxPayload]
		}
		reason, detail := x.Reason, x.Detail
		if reason == "" {
			reason = ReasonExhausted
		}
		if detail == "" {
			detail = err.Error()
		}
		if werr := s.WriteFor(ctx, msg, Envelope{
			Reason: reason, Summary: x.Summary, Reference: x.Reference, DispatchNonce: x.DispatchNonce,
			Detail: detail, OccurredAt: time.Now().UTC(), Payload: payload,
		}); werr != nil {
			logger := log.Ctx(ctx)
			if logger.GetLevel() == zerolog.Disabled {
				logger = &log.Logger
			}
			logger.Error().Err(werr).Str("subject", msg.Subject).Str("reference", x.Reference).
				Msg("Dead-letter write failed. The message was left unacknowledged for the recorder.")
			return d, false
		}
		lettered = true
	}
	if d != messaging.Exhausted || !x.LeaveUnacked {
		msg.Ack()
	}
	return d, lettered
}

// Result maps a failed message's disposition onto the processor result label.
func Result(d messaging.Disposition) string {
	switch d {
	case messaging.Retry:
		return core.ResultRetry
	case messaging.Exhausted:
		return core.ResultFailed
	case messaging.TenantErased:
		return core.ResultErased
	default:
		panic("deadletter: unknown disposition")
	}
}
