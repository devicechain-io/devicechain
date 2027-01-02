// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deadletter"
	"github.com/devicechain-io/dc-microservice/egress"
	"github.com/devicechain-io/dc-microservice/httpsink"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-microservice/storehold"
	"github.com/devicechain-io/dc-notification-management/model"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"
	"gorm.io/datatypes"
)

// retryBackoffBase is the base gap between per-channel delivery attempts; the nth
// retry waits n × base, so the dispatcher's own retry is bounded and short (the
// durable consumer, not this loop, is the reliability backstop for a longer outage).
const retryBackoffBase = 500 * time.Millisecond

// The budgets one alarm's dispatch is spent against.
//
// 🔴 THE PER-ATTEMPT TIMEOUT IS NOT A WHOLE-DISPATCH BOUND, AND READING IT AS ONE COST US
// A DUPLICATE PAGE. The config's DeliverySeconds bounds a SINGLE adapter call; a channel
// then gets DeliveryAttempts of them with a backoff between each, and dispatch walks the
// planned channels SEQUENTIALLY. At the shipped defaults that retry loop alone was
// 3 × 10s + 1.5s of backoff = 31.5s per channel, so two slow-but-alive channels on one
// alarm spent 63s against the consumer's 60s AckWait — and the secret lookup in front of
// each of them was not bounded at all. JetStream redelivered a message a worker was still
// working, a second worker re-sent every channel from the top, and a human was paged
// twice. Nothing capped the walk: plan() emits as many deliveries as the tenant's policies
// match.
//
// So the bound is enforced here, as a deadline on the dispatch, rather than asserted in
// prose about the per-attempt number. dispatch and Escalate both derive their context from
// dispatchBudget and deliverAll stops walking channels once it is spent. perChannelWorstCase
// is the post-fix unit the budget is SIZED against (36.5s at the defaults, the secret
// lookup now included); the 31.5s above is what the defect actually cost, and the two are
// different numbers on purpose.
const (
	// secretResolveTimeout covers the entire snapshot (channel and secret together). It is
	// separate from the per-attempt delivery timeout because it is different work — a
	// local envelope decrypt against this service's own database, not a call to a
	// tenant-supplied endpoint — and because the whole-dispatch budget has to afford BOTH
	// for every channel it plans.
	secretResolveTimeout = 5 * time.Second

	// dispatchMargin is the headroom deliberately left between the whole-dispatch budget
	// and messaging.AckWait. It has to cover everything that happens to a message OUTSIDE
	// the budgeted section and still leave the broker's ack window unspent: the ADR-077
	// lifecycle gate's cold-cache fetch to user-management (bounded by governance's own
	// fetch timeout), the post-delivery bookkeeping write (recordTimeout, which is
	// deliberately smaller than this margin), and the ack round trip.
	dispatchMargin = 20 * time.Second

	// dispatchBudget bounds ONE alarm's whole dispatch — policy load, state load, and
	// every planned channel's secret resolve and delivery attempts together. It is
	// DERIVED from messaging.AckWait rather than copied from it, because AckWait is
	// exported precisely so callers stop copying the number (see its comment): if the
	// platform's ack window ever moves, this budget moves with it.
	dispatchBudget = messaging.AckWait - dispatchMargin

	// recordTimeout bounds a state write that is NOT part of the delivery budget: the
	// post-delivery RecordNotification, and the three lifecycle stamps in applyLifecycle.
	// The first is run off the PARENT context on purpose — a dispatch that spent its whole
	// budget delivering must still be able to record that it delivered, or the alarm never
	// enters the escalation substrate at all.
	recordTimeout = 5 * time.Second
)

// perChannelWorstCase is the longest ONE channel's delivery can take: its secret resolve,
// then every attempt at the full per-attempt timeout, plus the linear backoffs between
// them.
//
// It is a function rather than a sentence in a comment because the sentence was there,
// and it was wrong — it described this quantity as if it bounded the whole dispatch. The
// relation between it, dispatchBudget and messaging.AckWait is pinned in
// TestDispatchBudgetFitsUnderAckWait so a change to any of the three constants fails for
// the stated reason instead of silently re-opening the duplicate-page path.
func perChannelWorstCase(attempts int, timeout time.Duration) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	total := secretResolveTimeout + time.Duration(attempts)*timeout
	for i := 1; i < attempts; i++ {
		total += time.Duration(i) * retryBackoffBase
	}
	return total
}

// PolicyNotifier is the real dispatch Notifier (ADR-017 N.C) that replaces the
// first-slice LogNotifier: for each alarm transition it evaluates the tenant's
// notification policies, delivers matching alarms through the configured channels
// (SMTP, webhook), and maintains the per-alarm NotificationState the escalation
// scheduler (N.D) reads. It retries within the dispatch and marks partial sends
// final so the consumer can acknowledge them without repeating accepted pages.
type PolicyNotifier struct {
	SuppressionLookup SuppressionLookup
	suppression       *prometheus.CounterVec
	unverified        *prometheus.CounterVec
	oldestDue         prometheus.Gauge
	AlarmLookup       AlarmLookup
	lookupErrors      prometheus.Counter
	api               *model.Api
	store             channelResolver
	adapters          map[string]ChannelAdapter
	attempts          int
	timeout           time.Duration

	// budget is the whole-dispatch deadline one alarm is worth, defaulted from
	// dispatchBudget by the constructor. It is a FIELD rather than the constant read
	// directly because a mutation run showed the constant made an entire input class
	// unreachable: with a 40-second budget, nothing can exercise "the budget is already
	// spent when the deliveries finish", which is the exact state the post-delivery
	// bookkeeping has to survive. Zero means the constant (this struct is also built by
	// literal in tests) — read it through wholeDispatchBudget, never directly.
	budget time.Duration

	// Hold holds the post-release state write through a store outage (storehold). The release
	// path runs on the scheduler, with no message to beat. MAY BE NIL (struct-literal fixtures):
	// the write then runs once, as before; read it through settle.
	Hold *storehold.Holder

	// TenantDeleted reports whether a tenant has been through the ADR-077 delete door.
	// A closure rather than the governance resolver type so this package needs no live
	// user-management to test. MAY BE NIL — read it through tenantDeleted, never
	// directly: the test fixtures in this package build a PolicyNotifier by struct
	// literal, so the constructor is not the only way one comes into existence.
	TenantDeleted func(tenant string) bool

	// refused counts deliveries refused as terminal, by reason (refusalReasonEgress,
	// refusalReasonCredential). A refused delivery is acked, not redelivered and not
	// dead-lettered, so without this its only trace is a log line — and a credential
	// refusal is what every webhook channel saved without `auth` hits on its first alarm.
	// MAY BE NIL (struct-literal test fixtures); read it through countRefusal.
	refused *prometheus.CounterVec

	// quiet counts quiet-hours outcomes. MAY BE NIL; read it through countQuiet.
	quiet          *prometheus.CounterVec
	sliceExhausted prometheus.Counter
	unfinished     *prometheus.CounterVec

	// dead records a held notification whose release will never be sent. Set once the
	// dead-letter stream exists (UseDeadLetters, from the NATS callback), read on the
	// scheduler's goroutine — hence atomic. Nil disables it, as for the processor.
	dead atomic.Pointer[deadletter.Sink]

	// now is the clock quiet hours are evaluated against. Nil means time.Now; read it
	// through clock. A field so a test can stand at a chosen instant of a chosen week.
	now func() time.Time

	// Ledger records every delivery attempt in the delivery ledger, off the delivery path.
	// MAY BE NIL (struct-literal fixtures): nothing is then recorded and delivery is
	// unchanged. See AttemptLedger for why it can never delay a page.
	Ledger *AttemptLedger
}

// UseDeadLetters hands the notifier the sink a held notification that can never be sent is
// recorded on. Safe to call while the scheduler runs.
func (n *PolicyNotifier) UseDeadLetters(sink *deadletter.Sink) {
	n.dead.Store(sink)
}

// clock is the notifier's current time.
func (n *PolicyNotifier) clock() time.Time {
	if n.now != nil {
		return n.now()
	}
	return time.Now()
}

// countQuiet records one quiet-hours outcome, tolerating a notifier built without metrics.
func (n *PolicyNotifier) countQuiet(outcome string, by int) {
	if n.quiet != nil && by > 0 {
		n.quiet.WithLabelValues(outcome).Add(float64(by))
	}
}

// The reasons devicechain_notificationmanagement_deliveries_refused_total is labelled with. A closed set: the
// label is never fed from an error string.
const (
	refusalReasonEgress     = "egress"
	refusalReasonCredential = "credential"
	// refusalReasonSigning: a webhook channel is set to sign but cannot (no signing key is stored,
	// or the stored key is not a valid signing secret). The delivery is refused, never sent unsigned.
	refusalReasonSigning = "signing"
	// refusalReasonNoAdapter: the channel's type has no delivery adapter in this build, so the
	// channel was skipped from the plan and nobody was paged through it.
	refusalReasonNoAdapter = "no_adapter"
	// refusalReasonDailyLimit: the tenant's text messages for the day are used up.
	refusalReasonDailyLimit = "daily_limit"
)

// countRefusal records one terminal refusal, tolerating a notifier built without metrics.
func (n *PolicyNotifier) countRefusal(reason string) {
	if n.refused != nil {
		n.refused.WithLabelValues(reason).Inc()
	}
}

// NewPolicyNotifier uses the API to read the channel and its credential
// together at delivery time. The webhook adapter uses store for its separate
// signing keys. Each channel gets up to attempts tries, with timeout
// bounding a single attempt. tenantDeleted is the ADR-077 lifecycle gate (nil disables
// the refusal). metrics supplies the refused-delivery counter; build it once, in the
// initialize phase (see NewNotifyMetrics).
func NewPolicyNotifier(api *model.Api, store secrets.SecretStore, attempts int, timeout time.Duration,
	tenantDeleted func(string) bool, guard *egress.Guard, metrics NotifyMetrics) *PolicyNotifier {
	if attempts < 1 {
		attempts = 1
	}
	// An operator can configure a retry policy a single channel cannot finish inside the
	// whole-dispatch budget. That is not unsafe — the budget still stops the overlap — but
	// it means the configured attempts are not all reachable, which is worth saying once at
	// startup rather than leaving as a silent truncation at 3am.
	if worst := perChannelWorstCase(attempts, timeout); worst > dispatchBudget {
		log.Warn().Dur("perChannelWorstCase", worst).Dur("dispatchBudget", dispatchBudget).
			Msg("The configured delivery attempts and timeout cannot all be spent on one channel " +
				"inside the whole-dispatch budget; a channel's last retries will be cut short.")
	}
	adapters := newAdapterRegistry(guard, store)
	if api != nil && api.SMS != nil && len(api.SMS.Tenants) > 0 {
		adapters[model.ChannelTypeSMS] = &smsAdapter{client: egressClient(guard)}
	}
	return &PolicyNotifier{
		api:            api,
		store:          api,
		adapters:       adapters,
		attempts:       attempts,
		timeout:        timeout,
		budget:         dispatchBudget,
		TenantDeleted:  tenantDeleted,
		refused:        metrics.deliveriesRefused,
		lookupErrors:   metrics.escalationLookupErrors,
		quiet:          metrics.quietHours,
		suppression:    metrics.suppression,
		unverified:     metrics.unverified,
		oldestDue:      metrics.deferralOldestDue,
		sliceExhausted: metrics.tenantSliceExhausted,
		unfinished:     metrics.unfinished,
	}
}

// wholeDispatchBudget is the deadline one alarm's dispatch runs under, falling back to
// the platform-derived constant when the field is unset — which is how every struct-literal
// construction in this package's tests comes into existence.
func (n *PolicyNotifier) wholeDispatchBudget() time.Duration {
	if n.budget > 0 {
		return n.budget
	}
	return dispatchBudget
}

// tenantDeleted reads the ADR-077 lifecycle gate, treating an unconfigured gate as "not
// deleted". Every consultation goes through here so the nil check and the call cannot be
// separated — the field is exported and built by literal in tests, so a direct call is a
// nil-dereference waiting for a deployment without user-management configured.
func (n *PolicyNotifier) tenantDeleted(ctx context.Context) bool {
	if n.TenantDeleted == nil {
		return false
	}
	tenant, ok := core.TenantFromContext(ctx)
	// A context with no tenant cannot be attributed, so it cannot be refused. Both entry
	// points scope their context before calling (the consumer from the message subject,
	// the scheduler from its own tenant list), so this is unreachable rather than lenient
	// — but the alternative, refusing everything an unscoped context carries, would turn a
	// missing scope into a silent instance-wide notification outage.
	return ok && n.TenantDeleted(tenant)
}

// ErrUnknownAlarmEventType is returned by Notify for an alarm event whose type it cannot route.
// It is permanent: the processor dead-letters it on the first delivery rather than retrying.
var ErrUnknownAlarmEventType = errors.New("alarm event type is not one this service routes")

// Notify routes one alarm transition. RAISED/ESCALATED are delivered through the
// matching channels; the lifecycle transitions only update the per-alarm state so the
// escalation scheduler (N.D) can stop or re-tier — none of them page. A returned
// error means the transition was not applied and is safe to redeliver (no delivery
// was attempted); a delivery failure is handled inside dispatch and never surfaced,
// so the processor acks.
//
// Every branch goes through a guarded helper — dispatch for the two that page,
// applyLifecycle for the three that only write. That symmetry is the fix for a real gap:
// the three write-only branches used to call straight through to the api, so they were
// the one door into this service that neither consulted the ADR-077 lifecycle gate nor
// recognized the erasure fence's refusal.
func (n *PolicyNotifier) Notify(ctx context.Context, event *dmcontract.AlarmStateChangeEvent) error {
	switch event.EventType {
	case dmcontract.AlarmEventRaised, dmcontract.AlarmEventEscalated, dmcontract.AlarmEventAcknowledged,
		dmcontract.AlarmEventCleared, dmcontract.AlarmEventDeescalated:
		if err := n.applyLifecycle(ctx, event.AlarmToken, "position classification", func(c context.Context) error {
			return n.api.RecordAlarmPosition(c, event.AlarmToken, event.PositionDerived)
		}); err != nil {
			return err
		}
	}
	switch event.EventType {
	case dmcontract.AlarmEventAcknowledged:
		// Idempotent tombstone upsert; a DB error is safe to retry (no side effects).
		return n.applyLifecycle(ctx, event.AlarmToken, "acknowledgement", func(c context.Context) error {
			if err := n.api.MarkAcknowledged(c, event.AlarmToken, event.AlarmKey, event.Severity,
				event.RaisedTime, event.OccurredTime, event.PositionDerived); err != nil {
				return err
			}
			return n.resolveHeld(c, event)
		})
	case dmcontract.AlarmEventCleared:
		// Stamp the clear FIRST: that is what stops escalation. Announcing it (to the policies
		// that opted in) comes after, claimed separately so it is sent once; see announceClear.
		if err := n.applyLifecycle(ctx, event.AlarmToken, "clear", func(c context.Context) error {
			if err := n.api.MarkCleared(c, event.AlarmToken, event.AlarmKey, event.Severity,
				event.RaisedTime, event.OccurredTime, event.PositionDerived); err != nil {
				return err
			}
			return n.resolveHeld(c, event)
		}); err != nil {
			return err
		}
		if n.tenantDeleted(ctx) {
			return nil
		}
		return n.announceClear(ctx, event, false, false)
	case dmcontract.AlarmEventDeescalated:
		return n.applyLifecycle(ctx, event.AlarmToken, "de-escalation", func(c context.Context) error {
			return n.api.TouchSeverity(c, event.AlarmToken, event.AlarmKey, event.Severity, event.RaisedTime, event.OccurredTime)
		})
	case dmcontract.AlarmEventRaised, dmcontract.AlarmEventEscalated:
		return n.dispatch(ctx, event)
	default:
		// Not a silent ack: an event type this build cannot route is a notification nobody
		// will send, so it fails (and the processor dead-letters it) rather than vanishing.
		return fmt.Errorf("%w: %q (alarm %q)", ErrUnknownAlarmEventType, event.EventType.String(), event.AlarmToken)
	}
}

// resolveHeld drops what quiet hours are holding about an alarm that has just been
// acknowledged or cleared. It is idempotent, so it shares the transition's redelivery.
//
// The release checks the notification state too, but that is not enough on its own: the
// state's terminal stamps describe the cycle the row is ON, and a cycle whose only page so
// far is held has never been recorded there (nothing was sent, so nothing was written; a
// lifecycle transition can also be stale for the row and change nothing). The held row is
// what knows about that cycle, so it is resolved here directly, by event time.
func (n *PolicyNotifier) resolveHeld(ctx context.Context, event *dmcontract.AlarmStateChangeEvent) error {
	dropped, suppressed, err := n.api.ResolveNotificationDeferralsWithAudit(ctx, event.AlarmToken, event.OccurredTime)
	if err != nil {
		return fmt.Errorf("dropping held notifications for a resolved alarm: %w", err)
	}
	n.countQuiet(quietDroppedResolved, int(dropped)-suppressed)
	n.countSuppression("dropped_resolved", suppressed)
	return nil
}

// applyLifecycle runs one of the three state-only transitions (acknowledge, clear,
// de-escalate) under the two guards the paging path already had. Neither guard is about
// paging, which is why "these branches do not notify anyone" was never a reason to skip
// them: both are about WRITING for a tenant.
//
// 🔴 THE ADR-077 GATE BELONGS HERE. Each of these transitions is an upsert on this
// service's own tenant-scoped table — markTerminal CREATES a row when none exists — so a
// deleted tenant's late CLEARED wrote a fresh row into a schema the purge sweep was in
// the middle of erasing. That is the same failure Escalate refuses above ClaimEscalation
// (a store that erases rows loses its clean-since, so the settle window restarts and the
// purge cannot complete), reached through a different door.
//
// 🔴 AND ErrTenantPurged IS PERMANENT, NOT TRANSIENT. The gate above fails open by design
// — 60s TTL, and it goes blind the moment completion removes the tenant row — so the
// erasure FENCE is what actually refuses the write. That refusal used to reach the
// processor as an ordinary error, which the processor reads as retryable: five
// redeliveries, AckWait apart, refused identically every time, and then a dead letter
// claiming an alarm reached nobody — for a tenant there is nobody left to page for. Ack
// and drop instead. The row this write would have stamped is one the sweep is erasing.
//
// The write also gets a bounded context. It had none: the consumer's workers run on
// context.Background(), so a stalled database held a worker on a state stamp with nothing
// to stop it, which the Notifier contract's "bound its own duration" clause forbids.
func (n *PolicyNotifier) applyLifecycle(ctx context.Context, alarm, transition string,
	write func(context.Context) error) error {
	if n.tenantDeleted(ctx) {
		log.Debug().Str("alarm", alarm).Str("transition", transition).
			Msg("Not recording an alarm transition: the tenant has been deleted.")
		return nil
	}
	wctx, cancel := context.WithTimeout(ctx, recordTimeout)
	defer cancel()
	err := write(wctx)
	if errors.Is(err, rdb.ErrTenantPurged) {
		log.Info().Str("alarm", alarm).Str("transition", transition).
			Msg("Dropping an alarm transition for a deleted tenant; this area's notification " +
				"state has been erased, so there is nothing left to stamp and no attempt that " +
				"could succeed.")
		return nil
	}
	return err
}

// dispatch evaluates policies and delivers a RAISED/ESCALATED transition.
func (n *PolicyNotifier) dispatch(ctx context.Context, event *dmcontract.AlarmStateChangeEvent) error {
	tenant, _ := core.TenantFromContext(ctx)

	// ADR-077: a deleted tenant is not paged. Refused here, at the top, rather than left
	// to the funnel in deliverWithRetry, because everything below this line either queries
	// or writes on the tenant's behalf — and returning nil is what tells the durable
	// consumer to ACK the event. Refusing further down would leave it unacked and churn
	// the redelivery cap for a tenant that will never be notified.
	if n.tenantDeleted(ctx) {
		log.Debug().Str("tenant", tenant).Str("alarm", event.AlarmToken).
			Msg("Not notifying: the tenant has been deleted.")
		return nil
	}

	// 🔴 THE WHOLE-DISPATCH DEADLINE, and it starts HERE rather than around the delivery
	// loop alone: the policy and state queries are work this dispatch does on the same
	// message, so they belong inside the same budget the broker is timing. See
	// dispatchBudget — this is the mechanism that makes "the dispatch finishes inside
	// AckWait" true, instead of a claim about the per-attempt timeout that never was.
	//
	// 🔑 AND IT IS MEASURED FROM THE BROKER'S CLOCK WHEN THE MESSAGE CARRIES IT. The broker
	// started timing this alarm when it was FETCHED, so a budget counted from now is only
	// right if the alarm went straight to a worker. The message's AckDeadline says when the
	// broker will actually redeliver it; the dispatch ends dispatchMargin before that if that
	// is earlier, leaving the margin for the bookkeeping below exactly as the fixed budget
	// does. Only the delivery context gets the deadline — ctx itself gets none, so the
	// post-delivery RecordNotification keeps its own bound.
	deadline := time.Now().Add(n.wholeDispatchBudget())
	if ackDeadline, ok := messaging.AckDeadlineFrom(ctx); ok {
		if capped := ackDeadline.Add(-dispatchMargin); capped.Before(deadline) {
			deadline = capped
		}
	}
	dctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	policies, err := n.api.EnabledNotificationPolicies(dctx)
	if err != nil {
		// Nothing attempted yet: safe to leave unacked for redelivery.
		return fmt.Errorf("loading notification policies: %w", err)
	}
	if len(policies) == 0 {
		return nil
	}

	// Load the current per-alarm state once as the throttle basis.
	states, err := n.api.NotificationStatesByAlarmToken(dctx, []string{event.AlarmToken})
	if err != nil {
		return fmt.Errorf("loading notification state: %w", err)
	}
	var state *model.NotificationState
	if len(states) > 0 {
		state = states[0]
	}

	// An escalation that arrives after its alarm cleared (the pool is unordered) would page
	// "worse" about an alarm that is over.
	if event.EventType == dmcontract.AlarmEventEscalated && state != nil && state.ClearedAt.Valid &&
		state.SameCycleAs(event.RaisedTime) {
		log.Debug().Str("tenant", tenant).Str("alarm", event.AlarmToken).
			Msg("Not paging an escalation: the alarm has already cleared")
		return nil
	}

	// Quiet hours come BEFORE the plan: a policy that holds this notification is taken out
	// of the policies the plan sends through, and what it holds is written FIRST — before
	// anything is sent. The write is an idempotent upsert, so a failure here returns an
	// error with nothing delivered, and the redelivery that follows is double-send-safe for
	// exactly the reason the all-failed case below is.
	sendNow, held := n.holdQuiet(event, policies, state, n.clock())
	if len(held) > 0 {
		if err := n.api.DeferNotifications(dctx, held); err != nil {
			return fmt.Errorf("holding notification for quiet hours: %w", err)
		}
		for _, d := range held {
			if d.HeldByWindow.Valid {
				n.countSuppression("held", 1)
			} else {
				n.countQuiet(quietHeld, 1)
			}
		}
		log.Debug().Str("tenant", tenant).Str("alarm", event.AlarmToken).Int("policies", len(held)).
			Msg("Holding the notification for quiet hours or an alarm suppression window; it is sent when the hold ends")
	}

	// An uncertain text armed the throttle for this event. Intersect the
	// current routes with the first plan before bypassing that one stamp.
	// A policy edit replaces its rules with fresh IDs.
	if n.api.SMS != nil && state != nil {
		step := smsStepOf(event)
		if allowed, _ := state.SMSPage(step.PageKey()); len(allowed) > 0 {
			retry, err := n.api.UnconfirmedSMS(dctx, step)
			if err != nil {
				return err
			}
			if retry {
				for _, policy := range sendNow {
					policy.Rules = slices.DeleteFunc(policy.Rules, func(rule model.NotificationRule) bool {
						return !slices.Contains(allowed, rule.ID)
					})
					policy.ThrottleSeconds.Valid = false
				}
			}
		}
	}
	deliveries := n.plan(event, sendNow, state)
	if len(deliveries) == 0 {
		return nil
	}

	tally, unfinished := n.deliverImmediate(dctx, deliveries, renderNotification(event), event.AlarmToken)

	// Nothing delivered though targets existed: return an error so the durable consumer
	// redelivers (its own retry is the reliability backstop for an outage longer than
	// this dispatcher's in-line retry). This is double-send-safe precisely because NO
	// channel succeeded — there is nothing to re-send twice. Once any channel succeeds
	// we must ack so redelivery can't double-send the ones that worked.
	//
	// 🔴 Unless every target was REFUSED rather than failed. Redelivery exists to ride
	// out an endpoint being down; it cannot make a private address public, or supply a
	// credential a channel does not have. Returning an error here would churn the
	// redelivery budget to reach the same refusal and then dead-letter it as an ordinary
	// exhausted delivery — which tells an operator the endpoint is unreachable when the
	// truth is that the channel is pointed somewhere this platform will not go, or its
	// credential is refused. A mix still redelivers, because the failed ones deserve
	// the retry the refused ones do not — and so does a channel the budget never let us
	// try, which is why unattempted counts against the ack too.
	if tally.delivered == 0 && len(tally.unknown) == 0 {
		if tally.retryable() == 0 && tally.refused > 0 {
			log.Error().Str("tenant", tenant).Str("alarm", event.AlarmToken).Int("channels", tally.refused).
				Msg("Every channel for this alarm was refused or is no longer available. Acking the event.")
			return nil
		}
		if tally.storeErr != nil {
			return fmt.Errorf("all %d channel deliveries failed for alarm %q: %w", len(deliveries), event.AlarmToken, tally.storeErr)
		}
		return fmt.Errorf("all %d channel deliveries failed for alarm %q", len(deliveries), event.AlarmToken)
	}

	// At least one channel delivered: record the notification so the throttle/escalation
	// state reflects it. A failure here must not be left for redelivery -- the sends
	// already happened, and redelivery would double-send them.
	//
	// 🔴 BUT IT MUST NOT BE DROPPED EITHER, which is what this used to do. A database outage
	// that began after the page went out failed both writes below with a log line and an ack.
	// The consequences were real: with no state row the alarm never entered the escalation
	// substrate (the page is never followed up) and the throttle had no basis (the next
	// transition of the same alarm paged again at once); with a row, NotifyCount and
	// LastNotifiedAt stayed behind, so the throttle window opened early and the escalation
	// timer ran from an older page. And the held quiet-hours deferral survived, so its release
	// later paged a SECOND time about an older event and stamped that older severity.
	//
	// So the writes are SETTLED: held in place (storehold.Settle) while the store cannot take
	// them, with the message beaten in progress and outside its delivery budget, then run once
	// it answers. Only the write is retried, never the send. Both are idempotent on a re-run
	// (the supersede is a delete; the record is one atomic transaction).
	//
	// 🔑 THE RESIDUAL WINDOW, honestly: a webhook or SMTP send cannot be made exactly-once, and
	// this is at-least-once with the page done before the record. Shutdown can interrupt the
	// record and logs that loss. A process crash before acknowledgement can cause broker
	// redelivery and repeat a page. A write applied just before the connection dropped is re-run and
	// may count the notification twice: an over-count only ever delays an escalation or widens a
	// throttle by one page, never repeats one.
	//
	// 🔑 IT RUNS OFF THE PARENT CONTEXT, NOT dctx, ON PURPOSE. A dispatch that spent its
	// whole budget delivering would otherwise find its own budget already expired at the
	// one write that has to happen: with no state row the alarm never enters the
	// escalation substrate, so the page that just went out would never be followed up.
	// recordTimeout bounds each ATTEMPT and is smaller than dispatchMargin so the first
	// still lands inside AckWait; a held re-run is kept alive by the hold's beats.
	// The escalation window starts when the page went out, so the time is taken once here: a
	// write held through a store outage must not move the window to when the write landed.
	at, pagedAt := event.OccurredTime, n.clock()
	record := n.api.RecordPagedFrom
	if original := tally.replayedSMS(false); !original.IsZero() {
		record, at, pagedAt = n.api.RecoverSMSPage, original, original
	}
	var retryPlan []delivery
	if len(tally.unknown) > 0 {
		retryPlan = deliveries
	}
	var recorded *model.NotificationState
	if err := storehold.Settle(ctx, func(c context.Context) error {
		rctx, rcancel := context.WithTimeout(c, recordTimeout)
		defer rcancel()
		var err error
		recorded, err = record(rctx, event.AlarmToken, event.AlarmKey, event.Severity,
			event.RaisedTime, at, pagedTargets(tally.targets, retryPlan...), eventSource(event), event.OccurredTime, pagedAt)
		return err
	}); err != nil {
		log.Error().Err(err).Str("tenant", tenant).Str("alarm", event.AlarmToken).
			Msg("Delivered notification but failed to record notification state; the alarm " +
				"will not escalate and its throttle is not armed")
	}
	// A page about the alarm as it is NOW has gone out through these policies, so whatever
	// they were holding about it from earlier is answered. Released later it would page a
	// second time, about an older event — and stamp the notification state with that older
	// severity, which the escalation that follows would then page at.
	if ids := n.pagingPolicyIDs(event, sendNow, state); len(ids) > 0 {
		var superseded int64
		var suppressed int
		if err := storehold.Settle(ctx, func(c context.Context) error {
			rctx, rcancel := context.WithTimeout(c, recordTimeout)
			defer rcancel()
			var err error
			superseded, suppressed, err = n.api.SupersedeNotificationDeferralsWithAudit(rctx, event.AlarmToken, ids, event.OccurredTime)
			return err
		}); err != nil {
			log.Error().Err(err).Str("tenant", tenant).Str("alarm", event.AlarmToken).
				Msg("Paged, but could not drop what quiet hours held about the alarm; it will be " +
					"sent again when released")
		}
		n.countQuiet(quietSuperseded, int(superseded)-suppressed)
		n.countSuppression(quietSuperseded, suppressed)
	}
	n.announceLateClear(ctx, event, recorded)
	if tally.delivered == 0 {
		if tally.storeErr != nil {
			return tally.storeErr
		}
		return fmt.Errorf("retrying %d siblings of an unconfirmed text for alarm %q", tally.retryable(), event.AlarmToken)
	}
	return n.unfinishedDestinations(ctx, unfinished)
}

// partialNotification is final because redelivery would repeat an accepted page.
type partialNotification []string

func (p partialNotification) Error() string { return strings.Join(p, ", ") }
func (p partialNotification) Unwrap() error { return core.ErrPassPartial }

func (n *PolicyNotifier) unfinishedDestinations(ctx context.Context, deliveries []delivery) error {
	tenant, _ := core.TenantFromContext(ctx)
	var unfinished partialNotification
	for _, d := range deliveries {
		rule := fmt.Sprint(d.ruleID)
		unfinished = append(unfinished, d.channel.Token+" (rule "+rule+")")
		if n.unfinished != nil {
			n.unfinished.WithLabelValues(tenant, d.channel.Token).Inc()
		}
	}
	if len(unfinished) == 0 {
		return nil
	}
	return unfinished
}

// pagingPolicyIDs is the ids of the policies plan routed this event through: the same
// filters plan applies (not scoped, not throttled, a rule matching the severity).
func (n *PolicyNotifier) pagingPolicyIDs(event *dmcontract.AlarmStateChangeEvent,
	policies []*model.NotificationPolicy, state *model.NotificationState) []uint {
	var ids []uint
	for _, p := range policies {
		if p.DeviceTypeToken.Valid && p.DeviceTypeToken.String != "" ||
			n.throttled(event, p, state) || !anyRuleMatches(p, event.Severity) {
			continue
		}
		ids = append(ids, p.ID)
	}
	return ids
}

// dispatchTally counts how one alarm's planned deliveries ended. delivered/refused/failed
// mirror deliveryResult; unattempted is the channels the whole-dispatch budget ran out
// before reaching.
//
// unattempted is kept APART from failed rather than folded into it because the two say
// different things to an operator reading the log: "we tried and the endpoint would not
// take it" versus "we never got to this channel". They agree on disposition — both want
// the redelivery — which is what retryable() expresses, and the fold is written once
// there so a later reader cannot accidentally make only one of them count.
type dispatchTally struct {
	// storeErr is the first store error that stopped a channel being tried at all (its delivery
	// secret could not be read). It is kept so that when nothing was delivered the error handed
	// back says the STORE failed, and a consumer holding for a store outage can see it.
	storeErr    error
	delivered   int
	refused     int
	failed      int
	unattempted int
	// targets are the deliveries that went out, for the state row's paged set.
	targets []delivery
	// unknown are text messages that may have gone out; see countUnknown.
	unknown []delivery
}

// retryable is the count of outcomes a redelivery could still turn into a page. A refusal
// is not one of them: no number of retries makes an address the egress boundary blocks
// reachable.
func (t dispatchTally) retryable() int { return t.failed + t.unattempted }

// deliverImmediate gives each sibling a turn before retrying, inside one shared
// deadline. The complete successful set is returned for a single state write.
func (n *PolicyNotifier) deliverImmediate(ctx context.Context, deliveries []delivery,
	rendered *RenderedNotification, alarm string) (dispatchTally, []delivery) {
	pending := slices.Clone(deliveries)
	var tally dispatchTally
	round := 0
	if len(pending) > 1 && n.attempts > 1 {
		round = 1
		for i := range pending {
			pending[i].messageID = newMessageID()
		}
	}
	var accepted, refused, unknown []delivery
	for {
		tally = n.deliverRound(ctx, pending, rendered, alarm, model.AttemptTriggerAlarm, round)
		accepted = append(accepted, tally.targets...)
		unknown = append(unknown, tally.unknown...)
		pending = slices.DeleteFunc(pending, func(d delivery) bool {
			if d.result == deliveryRefused {
				refused = append(refused, d)
			}
			return d.result == deliveryOK || d.result == deliveryRefused || d.result == deliveryUnknown
		})
		if round == 0 || round == n.attempts || tally.retryable() == 0 {
			break
		}
		if !waitDeliveryRetry(ctx, round) {
			break
		}
		round++
	}
	tally.targets, tally.delivered, tally.refused = accepted, len(accepted), len(refused)
	tally.unknown = unknown
	tally.countUnknown()
	return tally, append(pending, refused...)
}

// deliverAll is the scheduled fan-out. Each destination spends its retries in
// place under the same whole-dispatch deadline.
func (n *PolicyNotifier) deliverAll(ctx context.Context, deliveries []delivery,
	rendered *RenderedNotification, alarm, trigger string) dispatchTally {
	return n.deliverRound(ctx, deliveries, rendered, alarm, trigger, 0)
}

func (n *PolicyNotifier) deliverRound(ctx context.Context, deliveries []delivery,
	rendered *RenderedNotification, alarm, trigger string, round int) dispatchTally {
	tenant, _ := core.TenantFromContext(ctx)
	ac := newAttemptContext(alarm, trigger, rendered)
	var tally dispatchTally
	for i, d := range deliveries {
		deliveries[i].result = deliveryUnattempted
		if pass := passFromContext(ctx); pass != nil && pass.timedOut[d.channel.ID] {
			tally.unattempted++
			n.Ledger.record(ctx, ac.row(d, model.AttemptStatusNotAttempted, 0, n.attemptsFor(d),
				time.Now(), 0, false, errChannelTimedOutThisPass))
			continue
		}
		if ctx.Err() != nil {
			tally.unattempted += len(deliveries) - i
			for _, skipped := range deliveries[i:] {
				n.Ledger.record(ctx, ac.row(skipped, model.AttemptStatusNotAttempted, 0, n.attemptsFor(skipped),
					time.Now(), 0, false, nil))
			}
			log.Error().Str("tenant", tenant).Str("alarm", alarm).
				Int("channels", tally.unattempted).Dur("budget", n.wholeDispatchBudget()).
				Msg("The whole-dispatch budget was spent before every channel had been tried.")
			break
		}
		targetCtx, cancel := ctx, func() {}
		if deadline, ok := ctx.Deadline(); round > 0 && ok && i+1 < len(deliveries) {
			targetCtx, cancel = context.WithTimeout(ctx, time.Until(deadline)/time.Duration(len(deliveries)-i))
		}
		current, secret := d.channel, d.secret
		var err error
		if !d.resolved {
			current, secret, err = n.resolveChannel(targetCtx, d.channel)
			if err == nil && current != nil && round != 0 {
				deliveries[i].channel, deliveries[i].secret, deliveries[i].resolved = current, secret, true
			}
		}
		if err != nil {
			cancel()
			// A store error (not "no secret") is transient infra: this channel FAILED. It is
			// counted, and counting it is the point — it used to `continue` without being
			// counted anywhere, so a plan of one secret-error channel plus one refused channel
			// looked like "every target was refused" and got acked, silently dropping the
			// retry the store error had earned.
			log.Error().Err(err).Str("tenant", tenant).Str("channel", d.channel.Token).
				Msg("Skipping channel: failed to resolve delivery secret")
			tally.failed++
			deliveries[i].result = deliveryFailed
			if tally.storeErr == nil {
				tally.storeErr = err
			}
			n.Ledger.record(ctx, ac.row(d, model.AttemptStatusNotAttempted, 0, n.attemptsFor(d),
				time.Now(), 0, false, err))
			continue
		}
		if current == nil || n.adapters[current.ChannelType] == nil {
			// A removed or disabled route is terminal, as it was at planning.
			deliveries[i].result = deliveryRefused
		} else if targetCtx.Err() != nil {
			tally.unattempted++
			deliveries[i].result = deliveryUnattempted
			n.Ledger.record(ctx, ac.row(d, model.AttemptStatusNotAttempted, 0, n.attemptsFor(d),
				time.Now(), 0, false, nil))
			cancel()
			continue
		} else {
			d.channel = current
			d.secret = secret
			d.attempt = ac
			d.round = round
			if current.ChannelType == model.ChannelTypeSMS {
				var storeErr error
				if deliveries[i].result, storeErr = n.deliverSMS(targetCtx, &d, rendered); tally.storeErr == nil {
					tally.storeErr = storeErr
				}
			} else {
				deliveries[i].result = n.deliverWithRetry(targetCtx, d, rendered)
			}
		}
		cancel()
		switch deliveries[i].result {
		case deliveryOK:
			tally.delivered++
			tally.targets = append(tally.targets, d)
		case deliveryRefused:
			tally.refused++
		case deliveryUnknown:
			tally.unknown = append(tally.unknown, d)
		case deliveryUnattempted:
			tally.unattempted++
			n.Ledger.record(ctx, ac.row(d, model.AttemptStatusNotAttempted, 0, n.attemptsFor(d),
				time.Now(), 0, false, nil))
		default:
			tally.failed++
		}
	}
	return tally
}

// delivery is one deduplicated (channel, recipients) target the dispatcher will send
// the rendered notification to. secret is the channel's delivery secret, resolved
// from the store server-internal just before delivery (empty when unconfigured); it
// is not persisted on the channel model.
type delivery struct {
	channel    *model.NotificationChannel
	recipients []string
	secret     string
	// policy is the token of the policy whose rule planned this delivery (the first one,
	// when two policies route to the same target), for the delivery ledger.
	policy    string
	ruleID    uint
	round     int
	resolved  bool
	messageID string
	// attempt is what the delivery ledger records alongside each try; deliverAll sets it.
	attempt attemptContext
	// A held page can share this result across multiple policies.
	result     deliveryResult
	escalation *escalationDispatch
	heldSMS    *RenderedNotification
	covered    []model.SMSStep
	replayAt   time.Time
	smsPage    string
	clearClaim time.Time
	clearAlarm string
	clearCycle time.Time
}

// plan resolves the enabled policies to the deduplicated set of channel deliveries for
// this event. It matches each rule by severity, drops rules whose channel is missing,
// disabled, or has no adapter, and collapses duplicate (channel, recipients) targets
// so two policies routing to the same place send once.
func (n *PolicyNotifier) plan(event *dmcontract.AlarmStateChangeEvent,
	policies []*model.NotificationPolicy, state *model.NotificationState) []delivery {
	seen := make(map[string]int)
	out := make([]delivery, 0)
	for _, p := range policies {
		// Device-type scoping is deferred within N.C: evaluating it needs a
		// cross-service originator→device-type resolution (ADR-044), and the alarm
		// event still carries the originator as an id, not a token. Until that lands,
		// a device-type-scoped policy is skipped (not applied tenant-wide, which would
		// over-notify) so only tenant-wide policies deliver.
		if p.DeviceTypeToken.Valid && p.DeviceTypeToken.String != "" {
			log.Debug().Str("policy", p.Token).Str("deviceType", p.DeviceTypeToken.String).
				Msg("Skipping device-type-scoped policy (scoping deferred to a later slice)")
			continue
		}
		if n.throttled(event, p, state) {
			log.Debug().Str("policy", p.Token).Str("alarm", event.AlarmToken).
				Msg("Skipping policy: within throttle window")
			continue
		}
		out = n.appendRuleDeliveries(p.Token, event.Severity, p.Rules, seen, out, nil)
	}
	return out
}

// throttled reports whether the policy's minimum-gap throttle suppresses this
// notification. An ESCALATED transition always passes (a worsening alarm is a new
// fact worth paging); otherwise a notification within ThrottleSeconds of the last one
// for this alarm is suppressed. It is the substrate the scheduled re-notification in
// N.D enforces.
//
// 🔴 AN ALARM TOKEN OUTLIVES A CLEAR, so this is NOT inert for a re-raise — an earlier
// version of this comment said it was, on the premise that "a re-raise is a new alarm
// token with no prior state". device-management reactivates the SAME alarm row on a fresh
// cycle (same token, state back to ACTIVE, Acknowledged reset), so a re-raise arrives
// carrying whatever state its previous cycle left behind, and the throttle window is
// measured against the LAST cycle's notification. That is the behaviour a minimum gap is
// for — a flapping sensor re-raising inside the window is exactly what it suppresses —
// but it is behaviour, not a no-op, and the state it reads is the same row
// Api.PruneResolvedStates eventually removes. That is why a new cycle resets the row's
// per-cycle fields but NOT LastNotifiedAt (see NotificationState.CycleRaisedAt). A
// re-raise the throttle suppresses records nothing, so its cycle is not escalated either:
// escalation follows up a page, and that cycle was never paged.
func (n *PolicyNotifier) throttled(event *dmcontract.AlarmStateChangeEvent,
	p *model.NotificationPolicy, state *model.NotificationState) bool {
	if event.EventType == dmcontract.AlarmEventEscalated {
		return false
	}
	if state == nil || !state.LastNotifiedAt.Valid || !p.ThrottleSeconds.Valid {
		return false
	}
	gap := event.OccurredTime.Sub(state.LastNotifiedAt.Time)
	return gap < time.Duration(p.ThrottleSeconds.Int64)*time.Second
}

// Escalate re-notifies one open alarm on the escalation scheduler's tick (ADR-017 N.D).
// It re-evaluates the tenant's enabled policies against the alarm's persisted state and,
// when any escalation-enabled policy's window has elapsed and its cap is not yet reached,
// reserves the next tier and delivers through the currently eligible policies.
// defaultMax is the service-wide escalation cap applied to a policy that does not set its
// own MaxEscalations.
//
// Recovery can repeat a page when a send outlasts its reservation or the sender
// stops before settlement. Later tiers wait until the exhausted tier's dead letter is written.
//
// Escalation uses ONE shared clock and tier per alarm (escalationBase(state) /
// EscalationLevel), not per policy: when several escalation-enabled policies match one
// alarm, the shortest window drives re-notification and every policy's cap is measured
// against the shared tier. See NotificationPolicy.EscalateAfterSeconds for the semantics
// and the deferred per-policy-clock enhancement.
func (n *PolicyNotifier) Escalate(ctx context.Context, state *model.NotificationState,
	policies []*model.NotificationPolicy, now time.Time, defaultMax int) error {
	// ADR-077: a deleted tenant's open alarms stop escalating.
	//
	// Refuse before reserving, since a write to a purging tenant would reset
	// its clean-since window on every tick.
	if n.tenantDeleted(ctx) {
		log.Debug().Str("alarm", state.AlarmToken).
			Msg("Not escalating: the tenant has been deleted.")
		return nil
	}

	if n.AlarmLookup != nil {
		alarms, err := n.lookupAlarms(ctx, []string{state.AlarmToken})
		if err == nil && (alarms[state.AlarmToken] == "" || alarms[state.AlarmToken] == "CLEARED") {
			return n.endOrphan(ctx, state, now)
		}
		// D4: deliberately FAIL OPEN on a lookup error. An unavailable owner must
		// not suppress an escalation page; lookupAlarms counts every errored call.
	}

	// A v1.16 severity-only write can restore the ordered value, leaving no
	// evidence when an older event arrives late. Check even apparently clean
	// rows against the same batch used for suppression. Replan after a repair.
	var statuses map[string]SuppressionStatus
	if pass := passFromContext(ctx); pass != nil {
		statuses = pass.statuses
	} else if n.escalationCandidate(state, policies, now, defaultMax) {
		statuses = n.lookupSuppressionStatuses(ctx, []string{state.AlarmToken}, 5*time.Second)
	}
	status, present := statuses[state.AlarmToken]
	var fallback string
	switch {
	case status.State == "CLEARED":
		return n.endOrphan(ctx, state, now)
	case statuses == nil:
		fallback = "unavailable"
	case !present:
		fallback = "missing"
	case status.State != "ACTIVE" || !model.SeverityAtOrAbove(status.Severity, "INDETERMINATE"):
		fallback = "invalid"
	case state.NeedsSeverityCheck() || status.Severity != state.Severity:
		return n.api.ReconcileSeverity(ctx, state, status.Severity, n.clock())
	}

	deliveries := n.planEscalation(state, policies, now, defaultMax)
	if len(deliveries) == 0 {
		if state.HasPendingEscalation() && !n.hasEscalationRoute(state, policies, defaultMax) {
			return n.api.ClearExpiredEscalation(ctx, state)
		}
		return nil
	}
	if status.suppressedAt(now) {
		n.countSuppression("escalation_skipped", 1)
		return nil
	}
	// Do not burn a tier when every destination already exhausted its timeout
	// attempts in this tenant job. A new job probes again; no memo is persisted.
	if pass := passFromContext(ctx); pass != nil && state.EscalationPending.Attempts.Int64 < model.MaxEscalationReservations {
		allTimedOut := true
		for _, d := range deliveries {
			if !pass.timedOut[d.channel.ID] {
				allTimedOut = false
				break
			}
		}
		if allTimedOut {
			return fmt.Errorf("alarm %q: %w", state.AlarmToken, errChannelTimedOutThisPass)
		}
	}
	// Each admitted alarm retains the full dispatch budget, independent of the
	// tenant slice. Claim-before-send still arbitrates overlapping replicas.
	ectx, cancel := context.WithTimeout(ctx, n.wholeDispatchBudget())
	defer cancel()

	// D4: an inconclusive answer never silences a reminder. Count the
	// decision separately from the winner of the bounded tier claim.
	if fallback != "" && n.unverified != nil {
		n.unverified.WithLabelValues(fallback, "decision").Inc()
	}
	claim, err := n.api.ReserveEscalation(ectx, state, n.releaseLease())
	if err != nil {
		// The erasure fence also covers a tenant deleted after the lifecycle check.
		// There is nothing to claim and no tier worth advancing: report success and let
		// the sweep finish.
		if errors.Is(err, rdb.ErrTenantPurged) {
			log.Info().Str("alarm", state.AlarmToken).
				Msg("Not escalating: the tenant has been deleted and this area's notification " +
					"state has been erased.")
			return nil
		}
		return fmt.Errorf("claiming escalation tier for alarm %q: %w", state.AlarmToken, err)
	}
	if claim == nil {
		// Another replica escalated this tier first, or the alarm resolved between the
		// scheduler's read and here. Either way we must not deliver.
		return nil
	}
	if fallback != "" && n.unverified != nil {
		n.unverified.WithLabelValues(fallback, "claim").Inc()
	}
	if claim.Exhausted {
		return n.deadLetterEscalation(ectx, claim, state)
	}
	gate := &escalationDispatch{claim: claim}
	for i := range deliveries {
		deliveries[i].escalation = gate
	}
	tally := n.deliverAll(ectx, deliveries, renderEscalation(state, claim.Tier), state.AlarmToken,
		model.AttemptTriggerEscalation)
	tally.countUnknown()
	var settleErr error
	// An ownership read failure leaves the unattempted sibling for recovery. So does a stale
	// snapshot that stopped the dispatch before any destination accepted the page.
	if !gate.firstAt.IsZero() && gate.checkErr == nil && (!gate.lost || tally.delivered > 0) {
		settleErr = n.settleEscalation(ctx, claim, gate.firstAt)
	}
	if len(tally.targets) > 0 {
		// Best effort: a missed record can omit a clear notice to an escalation-only target.
		if err := n.api.AddPagedTargets(ctx, state.AlarmToken, state.CycleRaisedAt, pagedTargets(tally.targets)); err != nil {
			log.Warn().Err(err).Str("alarm", state.AlarmToken).
				Msg("Could not record the targets an escalation reached")
		}
	}
	if err := errors.Join(settleErr, gate.checkErr); err != nil && !errors.Is(err, rdb.ErrTenantPurged) {
		return fmt.Errorf("recording escalation tier for alarm %q: %w", state.AlarmToken, err)
	}
	if gate.lost {
		return nil
	}
	if tally.delivered > 0 && tally.retryable() > 0 {
		return fmt.Errorf("%d of %d escalation deliveries failed for alarm %q: %w",
			tally.retryable(), len(deliveries), state.AlarmToken, core.ErrPassPartial)
	}
	if tally.delivered == 0 {
		if tally.retryable() == 0 && tally.refused > 0 {
			log.Error().Str("alarm", state.AlarmToken).Int("channels", tally.refused).
				Msg("Every escalation channel was refused or is no longer available.")
			return nil
		}
		return fmt.Errorf("all %d escalation deliveries failed for alarm %q",
			len(deliveries), state.AlarmToken)
	}
	return nil
}

// Check for a possible route without logging or counting refusals. The stored
// severity may be wrong, including whether it bypasses quiet hours.
func (n *PolicyNotifier) escalationCandidate(state *model.NotificationState,
	policies []*model.NotificationPolicy, now time.Time, defaultMax int) bool {
	for _, p := range policies {
		if p.DeviceTypeToken.Valid && p.DeviceTypeToken.String != "" || !escalationDue(state, p, now, defaultMax) {
			continue
		}
		if q, err := p.QuietHours(); err == nil {
			if held, _ := q.Holds("CRITICAL", now); held {
				continue
			}
		}
		for _, rule := range p.Rules {
			if rule.Channel == nil || !rule.Channel.Enabled {
				continue
			}
			if _, ok := n.adapters[rule.Channel.ChannelType]; ok {
				return true
			}
		}
	}
	return false
}

// A matching route can be temporarily held by its window or quiet hours.
func (n *PolicyNotifier) hasEscalationRoute(state *model.NotificationState, policies []*model.NotificationPolicy, defaultMax int) bool {
	for _, p := range policies {
		if p.DeviceTypeToken.Valid && p.DeviceTypeToken.String != "" || !escalationEnabledBelowCap(state, p, defaultMax) {
			continue
		}
		for _, rule := range p.Rules {
			if severityMatches(rule.Severity, state.Severity) && rule.Channel != nil && rule.Channel.Enabled &&
				n.adapters[rule.Channel.ChannelType] != nil {
				return true
			}
		}
	}
	return false
}

// planEscalation resolves the enabled policies to the deduplicated channel deliveries
// for re-notifying an open alarm. A policy contributes only when escalation is enabled
// (EscalateAfterSeconds > 0), its window has elapsed since the alarm's last
// notification, and the alarm's current EscalationLevel is below the policy's effective
// cap. Matching, channel filtering, and (channel, recipients) dedup reuse the same
// per-rule logic as the event-driven plan. Device-type-scoped policies are skipped
// (scoping deferred, ADR-044), as in dispatch.
func (n *PolicyNotifier) planEscalation(state *model.NotificationState,
	policies []*model.NotificationPolicy, now time.Time, defaultMax int) []delivery {
	seen := make(map[string]int)
	out := make([]delivery, 0)
	for _, p := range policies {
		if p.DeviceTypeToken.Valid && p.DeviceTypeToken.String != "" {
			continue
		}
		if !escalationDue(state, p, now, defaultMax) {
			continue
		}
		// A policy in quiet hours does not re-page an alarm it would hold. Nothing is
		// written: the tier is not claimed, so when the stretch ends the window has long
		// elapsed and the first pass after it re-pages — escalation resumes, it is not lost.
		if held, _ := quietHold(p, state.Severity, now); held {
			continue
		}
		out = n.appendRuleDeliveries(p.Token, state.Severity, p.Rules, seen, out, nil)
	}
	return out
}

// appendRuleDeliveries appends the deduplicated (channel, recipients) deliveries for the
// rules of one policy that match severity, skipping — and warning about — a rule whose
// channel is missing, disabled, or has no adapter. seen dedups across the whole plan so
// two policies routing to the same place send once. Shared by the event-driven plan and
// the escalation plan so a misconfigured channel is logged on both paths.
func (n *PolicyNotifier) appendRuleDeliveries(policyToken, severity string,
	rules []model.NotificationRule, seen map[string]int, out []delivery, indices *[]int) []delivery {
	for i := range rules {
		rule := rules[i]
		if !severityMatches(rule.Severity, severity) {
			continue
		}
		if rule.Channel == nil {
			log.Warn().Str("policy", policyToken).Msg("Rule references a missing channel; skipping")
			continue
		}
		if !rule.Channel.Enabled {
			continue
		}
		if _, ok := n.adapters[rule.Channel.ChannelType]; !ok {
			log.Warn().Str("channel", rule.Channel.Token).Str("type", rule.Channel.ChannelType).
				Msg("No adapter for channel type; skipping")
			n.countRefusal(refusalReasonNoAdapter)
			continue
		}
		recipients := parseRecipients(rule.Recipients)
		if rule.Channel.ChannelType == model.ChannelTypeSMS && len(recipients) > 0 {
			log.Error().Str("policy", policyToken).Str("channel", rule.Channel.Token).
				Msg("An sms channel sends to its own recipient, but the rule names others; skipping")
			n.countRefusal(refusalReasonCredential)
			continue
		}
		key := rule.Channel.Token + "|" + strings.Join(recipients, ",")
		index, exists := seen[key]
		if !exists {
			index = len(out)
			seen[key] = index
			out = append(out, delivery{channel: rule.Channel, recipients: recipients, policy: policyToken, ruleID: rule.ID})
		}
		if indices != nil {
			*indices = append(*indices, index)
		}
	}
	return out
}

func escalationEnabledBelowCap(state *model.NotificationState, p *model.NotificationPolicy, defaultMax int) bool {
	return p.EscalateAfterSeconds.Valid && p.EscalateAfterSeconds.Int64 > 0 &&
		state.EscalationLevel < effectiveMaxEscalations(p, defaultMax)
}

// escalationDue reports whether policy p wants to re-notify the open alarm now: it has
// escalation enabled, its per-alarm window has elapsed since the last notification, and
// the alarm has not yet reached the policy's effective escalation cap.
//
// The window starts at the notifier-clock page time. Legacy rows fall back to their
// last notification stamp; an old pod's later escalation claim takes precedence during
// rolling upgrades so overlapping versions cannot shorten the next tier's window.
func escalationDue(state *model.NotificationState, p *model.NotificationPolicy,
	now time.Time, defaultMax int) bool {
	if !escalationEnabledBelowCap(state, p, defaultMax) {
		return false
	}
	base := escalationBase(state)
	if !base.Valid {
		return false
	}
	window := time.Duration(p.EscalateAfterSeconds.Int64) * time.Second
	return now.Sub(base.Time) >= window
}

// escalationBase uses the most recent page or claim, including claims by old pods
// which only update LastEscalatedAt. Legacy rows retain their previous clock basis.
func escalationBase(state *model.NotificationState) sql.NullTime {
	base := state.EscalationBaseAt
	if state.LastEscalatedAt.Valid && (!base.Valid || state.LastEscalatedAt.Time.After(base.Time)) {
		base = state.LastEscalatedAt
	}
	if !base.Valid {
		return state.LastNotifiedAt
	}
	return base
}

// effectiveMaxEscalations is the policy's own MaxEscalations when set (> 0), else the
// service-wide default cap. Escalation is always bounded so a lost terminal event
// (a CLEARED/ACK dropped after the consumer's redelivery cap) can re-page at most this
// many times, not forever.
func effectiveMaxEscalations(p *model.NotificationPolicy, defaultMax int) int {
	if p.MaxEscalations.Valid && p.MaxEscalations.Int64 > 0 {
		return int(p.MaxEscalations.Int64)
	}
	return defaultMax
}

// deliveryResult says how one delivery ended.
//
// It replaced a bool because "did not deliver" turned out to be two facts with OPPOSITE
// dispositions, and collapsing them meant the caller could only pick one. A transient
// failure should be redelivered by the durable consumer; a destination the egress
// boundary refuses should not, because no amount of redelivery makes an address public.
// With a bool, refusing a channel still returned "not delivered", the caller still
// returned an error, and the event still churned the redelivery budget and died as an
// ordinary exhausted delivery — the exact operator-facing outcome the refusal exists to
// replace, one layer up from where it was fixed.
var errChannelTimedOutThisPass = errors.New("channel exhausted its timeout attempts in this tenant pass")

type deliveryResult int

const (
	// Untouched entries include the entire tail after budget expiry.
	deliveryUnattempted deliveryResult = iota
	// deliveryOK — the adapter accepted it.
	deliveryOK
	// deliveryFailed — a transient failure worth redelivering.
	deliveryFailed
	// deliveryRefused — the destination is one this platform will not connect to, or the
	// channel's credential configuration is refused (a declared credential is missing, or
	// a secret is stored that the channel never presents). Terminal by construction.
	deliveryRefused
	// deliveryUnknown — a text message the provider may or may not have taken. It is final.
	deliveryUnknown
)

// deliverWithRetry sends one delivery, retrying up to n.attempts with a short linear
// backoff and bounding each attempt by n.timeout. With a round number, it runs
// only that attempt and the fan-out waits between rounds.
func (n *PolicyNotifier) deliverWithRetry(ctx context.Context, d delivery, rendered *RenderedNotification) deliveryResult {
	adapter := n.adapters[d.channel.ChannelType]
	tenant, _ := core.TenantFromContext(ctx)
	// One webhook-id for the whole delivery: a retry of this message re-sends it under the same id
	// (with a fresh timestamp), so a receiver that deduplicates on webhook-id sees one message.
	if d.messageID == "" {
		d.messageID = newMessageID()
	}
	ctx = withMessageID(ctx, d.messageID)
	first, last := 1, n.attempts
	if d.round != 0 {
		first, last = d.round, d.round
	}
	for attempt := first; attempt <= last; attempt++ {
		// Deletion can become visible during a previous attempt or its backoff.
		if n.tenantDeleted(ctx) {
			log.Warn().Str("tenant", tenant).Str("channel", d.channel.Token).
				Msg("Refusing to deliver a notification for a deleted tenant.")
			return deliveryRefused
		}
		if d.escalation != nil && !d.escalation.canSend(ctx, n.api) {
			return deliveryUnattempted
		}
		dctx, cancel := context.WithTimeout(ctx, n.timeout)
		// Wall time, not n.clock(): that is the quiet-hours clock a test can pin, and a
		// ledger row's time and latency are measurements of this attempt.
		started := time.Now()
		err := adapter.Deliver(dctx, d.channel, d.secret, d.recipients, rendered)
		latency := time.Since(started)
		if d.escalation != nil && d.escalation.firstAt.IsZero() {
			d.escalation.firstAt = n.clock()
		}
		// Memoise only an endpoint timeout that exhausted the configured attempts,
		// not cancellation or a whole-dispatch budget cutting the channel short.
		var timeoutErr net.Error
		if attempt == n.attempts && ctx.Err() == nil &&
			(errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &timeoutErr) && timeoutErr.Timeout())) {
			if pass := passFromContext(ctx); pass != nil {
				pass.timedOut[d.channel.ID] = true
			}
		}
		cancel()
		status := attemptStatus(err)
		ledgerErr := err
		if status == model.AttemptStatusFailed && ctx.Err() != nil {
			// The DISPATCH budget (ctx), not this attempt's own timeout (dctx), ended the
			// attempt: the platform cut it short, and the ledger must not charge the
			// channel with a timeout it did not have.
			ledgerErr = fmt.Errorf("%w: %w", errDispatchBudgetSpent, err)
		}
		n.Ledger.record(ctx, d.attempt.row(d, status, attempt, n.attempts,
			started, latency, true, ledgerErr))
		if err == nil {
			return deliveryOK
		}
		// A destination the egress boundary refused is terminal: retrying cannot make an
		// address public, so the remaining attempts would be pure delay in front of the
		// same answer, and the log line an operator eventually reads would say
		// "exhausted attempts" when the truth is "this channel points somewhere it may
		// not go". Stop on the first one and say so.
		if errors.Is(err, egress.ErrBlocked) {
			log.Error().Err(err).Str("tenant", tenant).Str("channel", d.channel.Token).Str("type", d.channel.ChannelType).
				Msg("Notification channel points at an address outbound traffic is not permitted to reach; not retrying.")
			n.countRefusal(refusalReasonEgress)
			return deliveryRefused
		}
		// A refused credential configuration is terminal for the same reason: redelivery sends
		// the same config and the same (missing, or unwanted) secret. It says what is wrong
		// instead of "exhausted attempts". The tenant is logged because a channel token is
		// unique only within its tenant — on a shared instance, the token alone names nothing.
		if errors.Is(err, httpsink.ErrAuthRefused) {
			log.Error().Err(err).Str("tenant", tenant).Str("channel", d.channel.Token).Str("type", d.channel.ChannelType).
				Msg("Notification channel's credential configuration is refused (a declared credential " +
					"is missing, or a secret is stored that the channel never presents); not retrying. " +
					"Fix the channel's config or secret.")
			n.countRefusal(refusalReasonCredential)
			return deliveryRefused
		}
		// A channel set to sign that cannot is terminal too: a redelivery finds the same missing or
		// invalid key. It is refused rather than sent unsigned, because the receiver was promised a
		// signature and may be dropping what lacks one.
		if errors.Is(err, httpsink.ErrSigningRefused) {
			log.Error().Err(err).Str("tenant", tenant).Str("channel", d.channel.Token).Str("type", d.channel.ChannelType).
				Msg("Notification channel is set to sign its deliveries but cannot (no signing secret is " +
					"stored, or it is not valid); not retrying and not sending unsigned. Generate a signing " +
					"secret for the channel, or turn signing off in its config.")
			n.countRefusal(refusalReasonSigning)
			return deliveryRefused
		}
		log.Warn().Err(err).Str("channel", d.channel.Token).Str("type", d.channel.ChannelType).
			Int("attempt", attempt).Int("attempts", n.attempts).Msg("Notification delivery attempt failed")
		if attempt < last && !waitDeliveryRetry(ctx, attempt) {
			logBudgetCut(d, attempt, n.attempts)
			return deliveryFailed
		}
	}
	if last < n.attempts {
		return deliveryFailed
	}
	// 🔴 TWO DIFFERENT FAILURES REACH THIS LINE, AND SAYING "exhausted attempts" FOR BOTH
	// IS THE ONE THING AN OPERATOR CANNOT AFFORD HERE. The loop also ends when the
	// whole-dispatch budget expired underneath it: every remaining attempt then fails
	// instantly, so a 1-attempt channel logs "attempt 1/1, context deadline exceeded" and
	// then this line — which reads as "your endpoint is slow" when the truth is "the
	// platform stopped this dispatch". Both surface as context.DeadlineExceeded from the
	// adapter, so the error text cannot separate them; only ctx.Err() can. The startup
	// warning does not cover this either: it fires only for a SINGLE channel that
	// statically cannot fit, so a two-channel plan cut at runtime has no other signal.
	if ctx.Err() != nil {
		logBudgetCut(d, n.attempts, n.attempts)
		return deliveryFailed
	}
	log.Error().Str("channel", d.channel.Token).Str("type", d.channel.ChannelType).
		Int("attempts", n.attempts).Msg("Notification permanently dropped for channel after exhausting attempts")
	return deliveryFailed
}

func waitDeliveryRetry(ctx context.Context, attempt int) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(time.Duration(attempt) * retryBackoffBase):
		return ctx.Err() == nil
	}
}

// attemptStatus is the ledger status of one adapter call's result. It mirrors the
// terminal classification deliverWithRetry applies just below the call, so a row the
// ledger calls REFUSED is exactly an attempt after which no retry was made.
func attemptStatus(err error) string {
	switch {
	case err == nil:
		return model.AttemptStatusSent
	case errors.Is(err, egress.ErrBlocked), errors.Is(err, httpsink.ErrAuthRefused):
		return model.AttemptStatusRefused
	default:
		return model.AttemptStatusFailed
	}
}

// logBudgetCut reports a channel abandoned because the whole-dispatch budget ran out
// rather than because its own attempts did. It names the attempt it reached out of the
// attempts it was configured for, which is the distinction an operator is trying to read:
// "1 of 3" says the platform cut a retry policy short, "3 of 3" says this channel spent
// the budget itself.
func logBudgetCut(d delivery, attempt, attempts int) {
	log.Error().Str("channel", d.channel.Token).Str("type", d.channel.ChannelType).
		Int("attempt", attempt).Int("attempts", attempts).
		Msg("Notification dropped for channel because the whole-dispatch budget was spent, " +
			"not because its own attempts were: the remaining retries were not made.")
}

type channelResolver interface {
	ResolveDeliveryChannel(context.Context, *model.NotificationChannel) (*model.NotificationChannel, []byte, error)
}

// resolveChannel shares the existing five-second lookup deadline across the
// whole read. A tighter dispatch deadline wins. Adapter timeouts start only
// after resolution, and a read error never enters the adapter retry loop.
func (n *PolicyNotifier) resolveChannel(ctx context.Context, channel *model.NotificationChannel) (*model.NotificationChannel, string, error) {
	sctx, cancel := context.WithTimeout(ctx, secretResolveTimeout)
	defer cancel()
	current, value, err := n.store.ResolveDeliveryChannel(sctx, channel)
	return current, string(value), err
}

// severityMatches reports whether a rule's severity selector matches an alarm's
// severity: the wildcard matches anything, otherwise an exact match.
func severityMatches(ruleSeverity, alarmSeverity string) bool {
	return ruleSeverity == model.SeverityAny || ruleSeverity == alarmSeverity
}

// parseRecipients decodes a rule's opaque recipients JSON array into strings. The
// value was validated as a string array on write, so a decode error yields no
// recipients rather than failing the dispatch.
func parseRecipients(raw *datatypes.JSON) []string {
	if raw == nil {
		return nil
	}
	var recipients []string
	if err := json.Unmarshal([]byte(*raw), &recipients); err != nil {
		log.Warn().Err(err).Msg("Ignoring unparseable rule recipients")
		return nil
	}
	return recipients
}
