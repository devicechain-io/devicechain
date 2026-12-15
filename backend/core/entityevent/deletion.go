// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package entityevent

import (
	"context"
	"errors"
	"strings"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deadletter"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// DecodeDeletion derives the tenant from the subject and decodes the wire event.
// The caller owns filtering, field requirements and acknowledgment.
func DecodeDeletion(ctx context.Context, msg messaging.Message) (context.Context, *EntityDeletedEvent, error) {
	tctx, _, ok := messaging.TenantContextFromSubject(ctx, msg.Subject)
	if !ok {
		return ctx, nil, errors.New("entity-deleted subject names no tenant")
	}
	event, err := UnmarshalEntityDeletedEvent(msg.Value)
	return tctx, event, err
}

// ExhaustionPolicy describes the letter to write or, without a sink, the reason
// the consumer can acknowledge an exhausted fact without writing one.
type ExhaustionPolicy struct {
	Sink           *deadletter.Sink
	Letter         deadletter.Exhausted
	NoLetterReason string
}

// SettleDeletion settles a failed application. Like Sink.Settle it requires a
// non-nil cause. A missing no-letter reason is a caller error, before any ack.
func SettleDeletion(ctx context.Context, msg messaging.Message, cause error, policy ExhaustionPolicy) messaging.Disposition {
	if policy.Sink == nil && strings.TrimSpace(policy.NoLetterReason) == "" {
		panic("entityevent: deletion settlement requires a sink or a no-letter reason")
	}
	d, _ := policy.Sink.Settle(ctx, msg, cause, policy.Letter)
	if d == messaging.Exhausted && policy.Sink == nil {
		logger := log.Ctx(ctx)
		if logger.GetLevel() == zerolog.Disabled {
			logger = &log.Logger
		}
		tenant, _ := core.TenantFromContext(ctx)
		logger.Error().Err(cause).Str("tenant", tenant).Str("device", policy.Letter.Reference).
			Int("delivered", msg.NumDelivered).Msg(policy.NoLetterReason)
	}
	return d
}
