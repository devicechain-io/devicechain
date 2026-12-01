// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// This file is the control-claim OBSERVER: after an effect on a device has COMMITTED, it works
// out what control.Admit would have said about it and counts the answer. That is all it does.
//
// 🔴 IT IS EVIDENCE, NEVER A GATE. An effect path hands a committed effect to
// observeControlEffect, which returns nothing, cannot fail and does not wait: it puts the effect
// on a bounded queue and returns. Nothing the observer later reads, fails to read or concludes
// can reach the effect's result, because the effect has already returned it. control.Enforced is
// a constant false and nothing here consults a verdict to decide anything.
//
// 🔴 ONLY COMMITTED WORK IS OBSERVED, ONCE. The call sits after the effect's transaction has
// returned success, at the effect's outermost caller: a rolled-back attempt, a retried attempt
// that lost, a dry run and a refused line never reach it, and a fleet line (which writes through
// the same attribute primitive a direct write uses) is observed where the line commits and
// nowhere beneath. The primitive itself and the transaction runner observe nothing, so
// maintenance work that happens to run in a device attribute transaction is not counted.
//
// 🔴 THE JUDGING HAPPENS OFF THE EFFECT'S PATH. One worker takes queued effects in batches, reads
// what covers their devices with the lock-free reader (ControlCoverageOf) and adds the outcomes
// to an in-memory buffer of hourly counts. The effect pays one non-blocking channel send. The
// read is taken after the commit and a moment later, so it describes the claims as they stood
// just AFTER the effect, not at the instant it was decided: a hold placed or released in that
// gap is judged as the worker found it. This is evidence of what would be refused, not a replay.
//
// 🔴 THE COUNTS ARE APPROXIMATE, AND SAID TO BE.
//   - Bounded: a full queue or a full buffer drops the observation and counts the drop
//     (dc_control_admission_dropped_total); it never blocks or grows without limit.
//   - Lost on a crash: counts not yet flushed die with the process. A graceful stop drains and
//     flushes.
//   - Possibly repeated: a flush whose statement committed but whose answer was lost is retried
//     and its counts are added twice. The flush is at-least-once, not exactly-once.
//   - Absent for a pod of the previous release, which observes nothing.
// So control_claim_events is neither an exact count nor a strict lower bound. It answers "what
// kind of effects met this hold, roughly how often", which is what it is for.
//
// What reaches control_claim_events: every outcome for a tenant that has ever held a claim, and
// UNAVAILABLE for any tenant. A tenant that has never held a claim is counted in the metric
// only, so it costs one read per batch and no row.

// The paths an observed effect arrives by: the stored and metric label vocabulary.
const (
	ControlPathSet     = "set"
	ControlPathUnset   = "unset"
	ControlPathRestore = "restore"
	ControlPathCopy    = "copy"
	ControlPathImport  = "import"
	ControlPathFleet   = "fleet"
)

// ControlOutcomeUnavailable is recorded when the admission could not be worked out: the read
// failed or timed out, the tenant's claims need a newer reader, a claim's stored points could
// not be read, or a claim whose scope could not be resolved might have covered the effect. The
// other recorded outcomes are control.Outcome's own spellings.
const ControlOutcomeUnavailable = "UNAVAILABLE"

// controlClassUnrecorded labels an effect whose stamp carries no valid class. It is judged as
// the lowest class, and recorded as what it is.
const controlClassUnrecorded = "UNRECORDED"

const (
	controlObservationQueue         = 4096
	controlObservationBatch         = 64
	controlObservationBufferKeys    = 8192
	controlObservationFlushInterval = 30 * time.Second
	controlObservationTick          = 5 * time.Second
	controlObservationReadTimeout   = 2 * time.Second
	controlObservationFlushTimeout  = 5 * time.Second
	controlObservationFlushRows     = 500
)

var (
	controlAdmissionTotal = promauto.NewCounterVec(prometheus.CounterOpts{Name: "dc_control_admission_total",
		Help: "Committed device effects by what control admission would have said. Evidence only: nothing is refused."},
		[]string{"path", "class", "outcome"})
	controlAdmissionDropped = promauto.NewCounterVec(prometheus.CounterOpts{Name: "dc_control_admission_dropped_total",
		Help: "Control admission observations or counts given up on, by reason. The effects themselves were unaffected."},
		[]string{"reason"})
)

// controlObservedEffect is one committed effect on one device, captured at its commit: who made
// it and which keys it changed. The stamp is the one the write recorded, never re-read from
// the row afterwards, where a later writer's could be found instead.
type controlObservedEffect struct {
	tenant string
	path   string
	device uint
	keys   []string
	stamp  control.Stamp
}

type controlEventKey struct {
	tenant, claim, path, class, outcome string
	hour                                time.Time
}

type controlObserver struct {
	once  sync.Once
	queue chan controlObservedEffect
	wake  chan struct{}
	// work is held from taking a batch off the queue until its outcomes are buffered, and by a
	// flush barrier, so the barrier never runs between the two.
	work sync.Mutex

	mu           sync.Mutex // guards the fields below
	buffer       map[controlEventKey]int64
	firstPending time.Time // when the oldest unflushed count was buffered; zero when none
	clock        func() time.Time

	runMu sync.Mutex
	stop  chan struct{}
	done  chan struct{}
}

func (api *Api) controlObserver() *controlObserver {
	o := &api.controlObs
	o.once.Do(func() {
		o.queue = make(chan controlObservedEffect, controlObservationQueue)
		o.wake = make(chan struct{}, 1)
		o.buffer = map[controlEventKey]int64{}
		o.clock = time.Now
	})
	return o
}

// observeControlAttributeEffect hands a COMMITTED attribute effect to the observer when it is
// one a claim can cover: a device's SHARED attributes, the same boundary the origin stamp is
// recorded on. Call it only after the effect's transaction returned success.
func (api *Api) observeControlAttributeEffect(ctx context.Context, path, entityType, scope string, entityId uint, keys []string, stamp control.Stamp) {
	if attributeOriginStamped(entityType, scope) {
		api.observeControlEffect(ctx, path, entityId, keys, stamp)
	}
}

// observeControlEffect queues one committed effect for judging. It returns nothing and never
// waits: a full queue drops the observation and counts the drop.
func (api *Api) observeControlEffect(ctx context.Context, path string, deviceID uint, keys []string, stamp control.Stamp) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || deviceID == 0 || len(keys) == 0 {
		return
	}
	o := api.controlObserver()
	select {
	case o.queue <- controlObservedEffect{tenant: tenant, path: path, device: deviceID, keys: slices.Clone(keys), stamp: stamp}:
		select {
		case o.wake <- struct{}{}:
		default:
		}
	default:
		controlAdmissionDropped.WithLabelValues("queue_full").Inc()
	}
}

// drainControlObservations judges everything queued, in batches, on the calling goroutine.
func (api *Api) drainControlObservations(ctx context.Context) {
	o := api.controlObserver()
	o.work.Lock()
	defer o.work.Unlock()
	api.drainControlObservationsLocked(ctx)
}

func (api *Api) drainControlObservationsLocked(ctx context.Context) {
	o := api.controlObserver()
	for {
		batch := make([]controlObservedEffect, 0, controlObservationBatch)
	take:
		for len(batch) < controlObservationBatch {
			select {
			case e := <-o.queue:
				batch = append(batch, e)
			default:
				break take
			}
		}
		if len(batch) == 0 {
			return
		}
		api.judgeControlBatch(ctx, batch)
	}
}

// judgeControlBatch reads the coverage once per tenant in the batch and buffers each effect's
// outcome. A failed read makes every effect of that tenant UNAVAILABLE; nothing is returned.
func (api *Api) judgeControlBatch(ctx context.Context, batch []controlObservedEffect) {
	defer func() {
		if r := recover(); r != nil {
			controlAdmissionDropped.WithLabelValues("error").Add(float64(len(batch)))
			log.Error().Interface("panic", r).Msg("control admission observation failed; the effects were unaffected")
		}
	}()
	o := api.controlObserver()
	byTenant := map[string][]controlObservedEffect{}
	var tenants []string
	for _, e := range batch {
		if _, seen := byTenant[e.tenant]; !seen {
			tenants = append(tenants, e.tenant)
		}
		byTenant[e.tenant] = append(byTenant[e.tenant], e)
	}
	for _, tenant := range tenants {
		effects := byTenant[tenant]
		ids := make([]uint, 0, len(effects))
		for _, e := range effects {
			ids = append(ids, e.device)
		}
		readCtx, cancel := context.WithTimeout(core.WithTenant(ctx, tenant), controlObservationReadTimeout)
		coverage, err := api.ControlCoverageOf(readCtx, ids)
		cancel()
		for _, e := range effects {
			outcome, claim, at, persist := ControlOutcomeUnavailable, "", o.now(), true
			if err == nil {
				outcome, claim = controlEffectOutcome(coverage.Devices[e.device], e, coverage.At)
				// A tenant that has never held a claim writes no row.
				at, persist = coverage.At, coverage.Generation > 0 || outcome == ControlOutcomeUnavailable
			}
			class := controlClassUnrecorded
			if e.stamp.Class.Valid() {
				class = string(e.stamp.Class)
			}
			controlAdmissionTotal.WithLabelValues(e.path, strings.ToLower(class), strings.ToLower(outcome)).Inc()
			if persist {
				o.add(controlEventKey{tenant: tenant, claim: claim, path: e.path, class: class, outcome: outcome,
					hour: at.UTC().Truncate(time.Hour)}, 1)
			}
		}
	}
}

// controlOutcomeRank orders the outcomes of one effect's keys: the effect is recorded under the
// gravest. A refusal of any key would refuse the effect; an answer that could not be worked
// out might have been one.
func controlOutcomeRank(outcome string) int {
	switch outcome {
	case string(control.OutcomeWouldRefuse):
		return 3
	case ControlOutcomeUnavailable:
		return 2
	case string(control.OutcomeManualOverHold):
		return 1
	}
	return 0
}

// controlEffectOutcome is the recorded outcome of one effect and the token of the claim that
// decided it ("" when none did). An effect that changed several keys is judged on each.
func controlEffectOutcome(d *ControlDeviceCoverage, e controlObservedEffect, at time.Time) (string, string) {
	if d == nil {
		return ControlOutcomeUnavailable, ""
	}
	effect := control.Effect{Stamp: e.stamp, Kind: control.KindOf(e.stamp)}
	outcome, claim := string(control.OutcomeAdmitted), ""
	for _, key := range e.keys {
		admission, err := d.Admit(effect, key, at)
		keyOutcome, keyClaim := string(admission.Verdict.Outcome), admission.Verdict.Claim.Token
		if err != nil || admission.Undecided {
			keyOutcome, keyClaim = ControlOutcomeUnavailable, ""
		}
		if controlOutcomeRank(keyOutcome) > controlOutcomeRank(outcome) {
			outcome, claim = keyOutcome, keyClaim
		}
	}
	return outcome, claim
}

func (o *controlObserver) now() time.Time {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.clock()
}

// add buffers n effects under key. A new key that would grow the buffer past its bound is
// dropped and counted.
func (o *controlObserver) add(key controlEventKey, n int64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if _, ok := o.buffer[key]; !ok && len(o.buffer) >= controlObservationBufferKeys {
		controlAdmissionDropped.WithLabelValues("buffer_full").Add(float64(n))
		return
	}
	o.buffer[key] += n
	if o.firstPending.IsZero() {
		o.firstPending = o.clock()
	}
}

// flushControlObservationsIfDue flushes when the oldest buffered count has waited the flush
// interval, or the buffer is at its bound.
func (api *Api) flushControlObservationsIfDue(ctx context.Context) error {
	o := api.controlObserver()
	o.mu.Lock()
	due := len(o.buffer) >= controlObservationBufferKeys ||
		(!o.firstPending.IsZero() && o.clock().Sub(o.firstPending) >= controlObservationFlushInterval)
	o.mu.Unlock()
	if !due {
		return nil
	}
	o.work.Lock()
	defer o.work.Unlock()
	return api.flushControlObservationBuffer(ctx)
}

// flushControlObservationBuffer ADDS the buffered counts to control_claim_events, tenant by
// tenant, each under that tenant's own context. Counts whose statement failed go back in the
// buffer for the next flush; see the file comment for why that can count an effect twice.
func (api *Api) flushControlObservationBuffer(ctx context.Context) error {
	o := api.controlObserver()
	o.mu.Lock()
	pending := o.buffer
	o.buffer = map[controlEventKey]int64{}
	o.firstPending = time.Time{}
	o.mu.Unlock()

	keys := make([]controlEventKey, 0, len(pending))
	for key := range pending {
		keys = append(keys, key)
	}
	// One order on every replica, so two replicas adding to the same rows take them alike.
	slices.SortFunc(keys, func(a, b controlEventKey) int {
		return strings.Compare(a.sortKey(), b.sortKey())
	})
	var firstErr error
	for start := 0; start < len(keys); {
		end := start
		for end < len(keys) && keys[end].tenant == keys[start].tenant && end-start < controlObservationFlushRows {
			end++
		}
		chunk := keys[start:end]
		start = end
		rows := make([]ControlClaimEvent, 0, len(chunk))
		for _, key := range chunk {
			rows = append(rows, ControlClaimEvent{ClaimToken: key.claim, Path: key.path, Class: key.class,
				Outcome: key.outcome, BucketHour: key.hour, Effects: pending[key]})
		}
		flushCtx, cancel := context.WithTimeout(core.WithTenant(controlFactContext(ctx), chunk[0].tenant), controlObservationFlushTimeout)
		err := addControlClaimEvents(api.RDB.DB(flushCtx), rows)
		cancel()
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("adding control admission counts: %w", err)
			}
			for _, key := range chunk {
				o.add(key, pending[key])
			}
		}
	}
	return firstErr
}

func (k controlEventKey) sortKey() string {
	return strings.Join([]string{k.tenant, k.claim, k.path, k.class, k.outcome, k.hour.UTC().Format(time.RFC3339)}, "\x00")
}

// addControlClaimEvents adds each row's effects to its bucket, creating the bucket when it is
// new. 🔴 It ADDS: several replicas, and several flushes of one replica, count into the same
// bucket, and a statement that replaced the stored count would keep only the last of them.
func addControlClaimEvents(db *gorm.DB, rows []ControlClaimEvent) error {
	if len(rows) == 0 {
		return nil
	}
	return db.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "tenant_id"}, {Name: "claim_token"}, {Name: "path"}, {Name: "class"},
			{Name: "outcome"}, {Name: "bucket_hour"}},
		DoUpdates: clause.Assignments(map[string]any{
			"effects":    gorm.Expr("control_claim_events.effects + EXCLUDED.effects"),
			"updated_at": gorm.Expr("EXCLUDED.updated_at"),
		}),
	}).Create(&rows).Error
}

// FlushControlObservations is the observer's barrier: it judges every effect observed before
// the call and writes every buffered count, now, on the calling goroutine. A graceful stop
// uses it, and so does a test that must not wait out the flush interval.
func (api *Api) FlushControlObservations(ctx context.Context) error {
	o := api.controlObserver()
	o.work.Lock()
	defer o.work.Unlock()
	api.drainControlObservationsLocked(ctx)
	return api.flushControlObservationBuffer(ctx)
}

// StartControlObservation starts the worker that judges queued effects and flushes their counts
// every controlObservationFlushInterval. It needs no configuration. Starting a started observer
// does nothing. Until it is started, observed effects wait in the bounded queue.
func (api *Api) StartControlObservation() {
	o := api.controlObserver()
	o.runMu.Lock()
	defer o.runMu.Unlock()
	if o.stop != nil {
		return
	}
	stop, done := make(chan struct{}), make(chan struct{})
	o.stop, o.done = stop, done
	go func() {
		defer close(done)
		// The worker's own context: a request's would be cancelled when the request returned.
		ctx := context.Background()
		ticker := time.NewTicker(controlObservationTick)
		defer ticker.Stop()
		for {
			select {
			case <-o.wake:
				api.drainControlObservations(ctx)
			case <-ticker.C:
				api.drainControlObservations(ctx)
				if err := api.flushControlObservationsIfDue(ctx); err != nil {
					log.Warn().Err(err).Msg("control admission counts were not written; they are kept for the next flush")
				}
			case <-stop:
				if err := api.FlushControlObservations(ctx); err != nil {
					log.Warn().Err(err).Msg("control admission counts were not written at stop and are lost")
				}
				return
			}
		}
	}()
}

// StopControlObservation stops the worker after it has judged what is queued and flushed what
// is buffered, or when ctx ends, whichever is first.
func (api *Api) StopControlObservation(ctx context.Context) {
	o := api.controlObserver()
	o.runMu.Lock()
	stop, done := o.stop, o.done
	o.stop, o.done = nil, nil
	o.runMu.Unlock()
	if stop == nil {
		return
	}
	close(stop)
	select {
	case <-done:
	case <-ctx.Done():
	}
}
