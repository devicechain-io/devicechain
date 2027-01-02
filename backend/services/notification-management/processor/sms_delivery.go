// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"time"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/egress"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/httpsink"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-notification-management/model"
	"github.com/rs/zerolog/log"
)

// minSMSBudget is the least dispatch time worth starting a text with. With less, the reservation
// could be made and the provider not reached, which uses up the one try the text has.
const minSMSBudget = 2 * time.Second

// smsStepOf names the step an alarm event is. Its facts are the event's own, which a redelivery and
// a held copy carry unchanged. An event that never pages has no step.
func smsStepOf(e *dmcontract.AlarmStateChangeEvent) model.SMSStep {
	switch e.EventType {
	case dmcontract.AlarmEventRaised:
		return model.NewSMSStep(e.AlarmToken, e.RaisedTime, model.SMSStepRaised, e.OccurredTime)
	case dmcontract.AlarmEventEscalated:
		return model.NewSMSStep(e.AlarmToken, e.RaisedTime, model.SMSStepEscalated, e.OccurredTime)
	case dmcontract.AlarmEventCleared:
		// A cycle clears once, and the scheduler does not know the clear's time as exactly.
		return model.SMSStep{AlarmToken: e.AlarmToken, Cycle: e.RaisedTime, Kind: model.SMSStepCleared}
	}
	return model.SMSStep{}
}

// deliverSMS sends one text for the alarm step msg describes, at most once across replicas, retries,
// redeliveries and restarts. The step is reserved first, and only the one caller that gets the
// reservation calls the provider, once. Everybody else reads what became of it.
//
// A failure before the reservation is an ordinary one and is tried again within the dispatch's own
// limits; storeErr then says the store was the reason. After the reservation nothing is tried again.
func (n *PolicyNotifier) deliverSMS(ctx context.Context, d delivery, msg *RenderedNotification) (result deliveryResult, storeErr error) {
	tenant, _ := core.TenantFromContext(ctx)
	logger := log.With().Str("tenant", tenant).Str("channel", d.channel.Token).Str("alarm", msg.SMSStep.AlarmToken).Logger()
	if n.tenantDeleted(ctx) {
		logger.Warn().Msg("Refusing to send a text message for a deleted tenant.")
		return deliveryRefused, nil
	}
	if d.escalation != nil && !d.escalation.canSend(ctx, n.api) {
		return deliveryUnattempted, nil
	}
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < minSMSBudget {
		return deliveryUnattempted, nil
	}
	record := func(status string, started time.Time, latency time.Duration, err error) {
		attempt, called := 1, status != model.AttemptStatusNotAttempted
		if !called {
			attempt = 0
		}
		n.Ledger.record(ctx, d.attempt.row(d, status, attempt, 1, started, latency, called && latency > 0, err))
	}
	refuse := func(err error) (deliveryResult, error) {
		logger.Error().Err(err).Msg("A text message is refused; not retrying.")
		n.countRefusal(refusalReasonCredential)
		record(model.AttemptStatusRefused, time.Now(), 0, err)
		d.escalation.decided(n.clock())
		return deliveryRefused, nil
	}
	if len(d.recipients) > 0 {
		d.recipients = nil // it may be a number, which the ledger must not keep
		return refuse(errSMSRecipients)
	}
	// Anything that cannot be written is found out before it uses up the step.
	cfg, err := model.ParseSMSConfig(d.channel.Token, dcgraphql.MetadataStr(d.channel.Config))
	if err == nil {
		_, err = renderSMS(cfg.Locale, msg.Alarm)
	}
	if err == nil && msg.SMSStep.Kind == "" {
		err = errNoAlarm
	}
	if err != nil {
		return refuse(errors.Join(httpsink.ErrAuthRefused, err))
	}

	cctx, cancel := context.WithTimeout(ctx, recordTimeout)
	claim, err := n.api.ClaimSMS(cctx, d.channel.ID, msg.SMSStep, n.clock)
	cancel()
	switch {
	case errors.Is(err, model.ErrSMSNotAllowed):
		return refuse(errors.Join(httpsink.ErrAuthRefused, err))
	case errors.Is(err, rdb.ErrTenantPurged):
		return deliveryRefused, nil
	case err != nil:
		logger.Error().Err(err).Msg("A text message could not be reserved; it was not sent.")
		record(model.AttemptStatusNotAttempted, time.Now(), 0, err)
		return deliveryFailed, err
	}
	d.escalation.decided(n.clock())
	if !claim.Send() {
		switch {
		case claim.Status == model.SMSAccepted:
			return deliveryOK, nil
		case claim.Status == model.SMSCapped && claim.New:
			logger.Error().Msg("A text message was not sent: the tenant's daily limit is reached.")
			n.countRefusal(refusalReasonDailyLimit)
			record(model.AttemptStatusNotAttempted, time.Now(), 0, errSMSDailyLimit)
			return deliveryRefused, nil
		case claim.Status == model.SMSSending, claim.Status == model.SMSUnknown:
			if claim.Stranded {
				logger.Error().Msg("The sender of a text message stopped before its answer; it may have been sent and is not sent again.")
				record(model.AttemptStatusUnknown, time.Now(), 0, errSMSUnconfirmed)
			}
			return deliveryUnknown, nil
		}
		return deliveryRefused, nil
	}

	sctx, cancel := context.WithTimeout(ctx, n.timeout)
	started := time.Now()
	err = n.adapters[model.ChannelTypeSMS].Deliver(sctx, d.channel, claim.Secret, nil, msg)
	latency := max(time.Since(started), 1)
	cancel()
	status, reason, attempt := model.SMSUnknown, model.SMSReasonUnconfirmed, model.AttemptStatusUnknown
	result = deliveryUnknown
	switch {
	case err == nil:
		status, reason, attempt, result = model.SMSAccepted, "", model.AttemptStatusSent, deliveryOK
	case errors.Is(err, egress.ErrBlocked):
		n.countRefusal(refusalReasonEgress)
		status, reason, attempt, result = model.SMSRefused, model.SMSReasonEgress, model.AttemptStatusRefused, deliveryRefused
	case errors.Is(err, httpsink.ErrAuthRefused):
		n.countRefusal(refusalReasonCredential)
		status, reason, attempt, result = model.SMSRefused, model.SMSReasonCredential, model.AttemptStatusRefused, deliveryRefused
	case errors.Is(err, errSMSRejected):
		status, reason, attempt, result = model.SMSRefused, model.SMSReasonRejected, model.AttemptStatusRefused, deliveryRefused
	}
	if err != nil {
		logger.Error().Err(err).Str("outcome", status).Msg("A text message was not confirmed as accepted; it is not sent again.")
	}
	record(attempt, started, latency, err)
	n.settleSMS(ctx, claim.ID, status, reason)
	return result, nil
}

var (
	errSMSRecipients = errors.Join(httpsink.ErrAuthRefused,
		errors.New("an sms channel sends to its own recipient; the policy rule must not name any"))
	errSMSDailyLimit = errors.New("the tenant's daily text message limit is reached")
)

// settleSMS stores what became of a text. Only the write is repeated. It is not held through an
// outage, because the destinations after this one are waiting: a row left SENDING reads as not
// known, and the text is not sent again either way.
func (n *PolicyNotifier) settleSMS(ctx context.Context, id uint, status, reason string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer cancel()
	for try := 1; ; try++ {
		err := n.api.SettleSMS(ctx, id, status, reason)
		if err == nil || errors.Is(err, rdb.ErrTenantPurged) {
			return
		}
		if !waitDeliveryRetry(ctx, try) {
			log.Error().Err(err).Uint("send", id).Str("outcome", status).
				Msg("The outcome of a text message could not be stored; it stays unknown.")
			return
		}
	}
}

// decided notes when the tier's first destination was decided, which is what lets the tier settle.
func (d *escalationDispatch) decided(at time.Time) {
	if d != nil && d.firstAt.IsZero() {
		d.firstAt = at
	}
}

// attemptsFor is how many tries a channel gets: a text has one.
func (n *PolicyNotifier) attemptsFor(d delivery) int {
	if d.channel.ChannelType == model.ChannelTypeSMS {
		return 1
	}
	return n.attempts
}

// countUnknown turns texts that may have gone into pages, once nothing else can still be tried: the
// alarm is then recorded as paged, so that it throttles, escalates and clears as if the text had
// arrived. While a retry could still page somebody for certain, they are left out.
func (t *dispatchTally) countUnknown() {
	if t.delivered > 0 || t.retryable() == 0 {
		t.delivered += len(t.unknown)
		t.targets = append(t.targets, t.unknown...)
		t.unknown = nil
	}
}
