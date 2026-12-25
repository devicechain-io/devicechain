// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
)

// CONTROL-ADMISSION EVIDENCE on a command (ADR-088 C3, the recording-only release).
//
// After an enqueue has passed every existing check, and BEFORE its transaction opens, this
// service asks device-management what control admission WOULD say about the effect on each
// device, and the insert writes the answer beside the command. The ask sites are a closed list,
// one per path that creates a command (TestEveryCommandWriteSiteStampsControlEvidence):
//
//	CreateCommand                 DIRECT, the caller's class and writer
//	decideCommandBatch            BULK: a person's batch, a retry (the retrying caller), and a
//	                              campaign's cycle (SCHEDULE, written by this service)
//	executeCommandProposalAttempt DIRECT, OPTIMIZATION, the proposer; never the approver
//
// 🔴 IT IS EVIDENCE, AND NOTHING ELSE. EACH RULE HAS A TEST THAT FAILS WITHOUT IT:
//
//  1. No answer changes what happens. A command whose evidence says CONTROL_HOLD is created,
//     queued, claimed and sent exactly like one whose evidence says ADMITTED and exactly like one
//     with none. Nothing in this service branches on the answer; it is copied into two columns.
//  2. No failure changes what happens. Every way of not getting an answer (an older
//     device-management that does not serve the question, an error, a timeout, an answer that
//     does not parse) records NULL and the enqueue goes on. An evidence error is never returned.
//  3. The ask is bounded and takes no lock. It runs before the creating transaction and before
//     any advisory lock, under a deadline of its own, so a slow device-management costs an
//     enqueue a bounded wait and never a held lock.
//  4. The ask leaves a write reserve when the caller has a deadline. The read uses a child
//     context and the insert uses the caller's own context. A campaign has a separate evidence
//     allowance outside its firing and settlement budgets.
//  5. A recent proof of no claim head lets the enqueue stamp confirmed devices ADMITTED at
//     generation 0 while the cache refreshes in the background. See control_evidence_never_held.go
//     for the hard staleness ceiling.

// MaxControlEvidenceDevices is how many DISTINCT devices one evidence question may name:
// device-management refuses more.
const MaxControlEvidenceDevices = 500

// The bounds on the evidence read. One question waits at most controlEvidenceCallTimeout; all the
// questions of one enqueue (a ten-thousand-device batch asks twenty) share
// controlEvidenceBudget, and whatever has not been answered when it runs out records no evidence
// without being asked.
const (
	controlEvidenceCallTimeout = time.Second
	controlEvidenceBudget      = 5 * time.Second

	// Leave this much of a caller's remaining time for the enqueue transaction.
	controlEvidenceWriteReserve = 500 * time.Millisecond
)

var errEvidenceReaderPanic = errors.New("control evidence reader panicked")

// campaignEvidenceShare: a tenant's firing pass may spend at most 1/campaignEvidenceShare of its
// firing budget (campaignTenantBudget) reading evidence, across every batch and token it fires.
// The firing budget is an admission bound between campaigns; the evidence time a pass really
// spent is excluded from it. The tenth stops new reads once the allowance has been spent.
const campaignEvidenceShare = 10

// sharedEvidenceBudget is one allowance of time drawn on by several evidence reads, measured on
// the clock of whoever gave it (the campaign scheduler's), so that what it reports spent is in
// the same time as the deadline it is excluded from.
type sharedEvidenceBudget struct {
	mu        sync.Mutex
	clock     func() time.Time
	allowance time.Duration
	remaining time.Duration
}

// spent includes overruns. The allowance limits admission of reads, and the business clock
// must still exclude all time that a read actually took.
func (b *sharedEvidenceBudget) spent() time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.allowance - b.remaining
}

func (b *sharedEvidenceBudget) left() time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.remaining
}

func (b *sharedEvidenceBudget) spend(d time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.remaining -= d
}

type sharedEvidenceBudgetKey struct{}

// withCampaignEvidenceBudget gives everything fired under ctx one evidence allowance to share,
// its reads timed on clock. The budget is returned so the caller can exclude what was spent from
// its own admission deadline.
func withCampaignEvidenceBudget(ctx context.Context, firingBudget time.Duration,
	clock func() time.Time) (context.Context, *sharedEvidenceBudget) {
	allowance := firingBudget / campaignEvidenceShare
	budget := &sharedEvidenceBudget{clock: clock, allowance: allowance, remaining: allowance}
	return context.WithValue(ctx, sharedEvidenceBudgetKey{}, budget), budget
}

func creditCampaignEvidence(ctx context.Context) func() {
	shared, _ := ctx.Value(sharedEvidenceBudgetKey{}).(*sharedEvidenceBudget)
	if shared == nil {
		return func() {}
	}
	started := shared.clock()
	resume := func() {}
	if timer, _ := ctx.Value(campaignPassTimerKey{}).(*campaignPassTimer); timer != nil {
		resume = timer.pause()
	}
	return func() {
		shared.spend(shared.clock().Sub(started))
		resume()
	}
}

func (api *Api) evidenceAllowance(ctx context.Context) (time.Duration, *sharedEvidenceBudget, bool) {
	allowance := api.evidenceBudget()
	shared, _ := ctx.Value(sharedEvidenceBudgetKey{}).(*sharedEvidenceBudget)
	deadlineCtx := ctx
	if timer, _ := ctx.Value(campaignPassTimerKey{}).(*campaignPassTimer); timer != nil {
		deadlineCtx = timer.parent
	}
	if deadline, bounded := deadlineCtx.Deadline(); bounded {
		allowance = min(allowance, time.Until(deadline)-controlEvidenceWriteReserve)
	}
	if shared != nil {
		allowance = min(allowance, shared.left())
	}
	if allowance <= 0 {
		return 0, shared, false
	}
	return allowance, shared, true
}

// ControlEffect describes the effect the evidence is about. It is the EFFECT's origin, not the
// origin of whoever is asking: Class is exactly what the command's origin_class records, and
// Writer is whoever initiated it, "" when nobody is known.
type ControlEffect struct {
	Class  control.Class
	Kind   control.Kind
	Writer string
}

func (e ControlEffect) writerValue() sql.NullString {
	return sql.NullString{String: e.Writer, Valid: e.Writer != ""}
}

// ControlEvidence is what control admission said about the effect on one device.
type ControlEvidence struct {
	// WouldRefuse is ADMITTED, MANUAL_OVER_HOLD, CONTROL_HOLD or CONTROL_CLAIM.
	WouldRefuse string
	// Generation is the tenant's claim generation the answer was judged at; zero for a tenant
	// that has never held a claim.
	Generation int64
}

// recordable reports whether the evidence is one of the four values a command row may carry.
// Anything else, the empty string included, is not evidence and is recorded as none.
func (e ControlEvidence) recordable() bool {
	if e.Generation < 0 {
		return false
	}
	switch e.WouldRefuse {
	case string(control.OutcomeAdmitted), string(control.OutcomeManualOverHold),
		control.CodeControlHold, control.CodeControlClaim:
		return true
	}
	return false
}

// ControlEvidenceAnswer is the answer to one evidence question. A device that was asked about
// and is in neither count is one device-management could not find.
type ControlEvidenceAnswer struct {
	// Evidence holds the devices that were judged, by device token.
	Evidence map[string]ControlEvidence
	// Unavailable counts the devices that were asked about and could not be judged.
	Unavailable int
	// Decisions holds typed evidence from readers that can supply it, including
	// failure reasons for individual devices.
	Decisions map[string]control.Decision
}

// ControlEvidenceReader asks device-management what control admission would say about one effect
// on at most MaxControlEvidenceDevices distinct devices. An error means the whole question went
// unanswered. The reader must honor the context deadline and return promptly when it is canceled.
// The caller treats every error alike and never returns it.
type ControlEvidenceReader interface {
	ReadControlEvidence(ctx context.Context, deviceTokens []string, pointKey string, effect ControlEffect) (ControlEvidenceAnswer, error)
}

// The paths an enqueue can take, as a metric label. Wire format: renaming one breaks a dashboard.
const (
	evidencePathSingle   = "single"
	evidencePathBatch    = "batch"
	evidencePathRetry    = "retry"
	evidencePathCampaign = "campaign"
	evidencePathProposal = "proposal"

	evidenceRecorded     = "recorded"
	evidenceUnavailable  = "unavailable"
	evidenceNotFound     = "not_found"
	evidenceShortCircuit = "shortcircuit"
)

// allCached covers the confirmed target set passed to controlEvidenceFor.
type enqueueControlEvidence struct {
	devices   map[string]ControlEvidence
	cached    map[string]*neverHeldStamp
	allCached neverHeldStamp
	api       *Api
	path      string
}

// controlEvidenceFor reads the evidence for one enqueue, keyed by device token. A device absent
// from the result has no evidence. It never fails: see the rules at the top of this file.
//
// The devices are deduplicated and asked about in chunks of MaxControlEvidenceDevices, one
// question per chunk.
//
// confirmed says the enqueue validator has already answered that every one of deviceTokens
// exists. Only then may a chunk be stamped from the never-held short-circuit instead of being
// asked about (control_evidence_never_held.go); a caller that cannot say so passes false and
// every chunk is asked.
func (api *Api) controlEvidenceFor(ctx context.Context, path string, deviceTokens []string, pointKey string,
	effect ControlEffect, confirmed bool, receipt ...*enqueueControlReceipt) enqueueControlEvidence {
	var audit *enqueueControlReceipt
	if len(receipt) > 0 {
		audit = receipt[0]
	}
	if api.ControlEvidence == nil || len(deviceTokens) == 0 {
		return enqueueControlEvidence{}
	}
	defer creditCampaignEvidence(ctx)()
	distinct := deviceTokens
	if len(distinct) > 1 {
		distinct = dedupeBatchTokens(distinct)
	}
	// The short-circuit is per tenant. With no tenant there is nothing to remember under, and
	// with no point key device-management refuses the question, so both are asked as before.
	tenant, _ := core.TenantFromContext(ctx)
	window, remembering := api.neverHeldWindow()
	enforcing := audit != nil && audit.activation.Verified
	remembering = remembering && !enforcing && tenant != "" && api.neverHeld != nil
	skippable := remembering && confirmed && pointKey != ""
	evidence := enqueueControlEvidence{api: api, path: path}
	if skippable {
		// Before the allowance: stamping from memory takes no time from anybody, so a caller
		// with too little left to be asked for is still served.
		chunk := distinct[:min(len(distinct), MaxControlEvidenceDevices)]
		if proof := api.cachedNeverHeld(tenant, window, chunk, pointKey, effect); proof.entry != nil {
			evidence.allCached = proof
			if audit != nil {
				if path == evidencePathCampaign {
					// Campaign recovery persists decisions by device in its batch receipt.
					audit.cacheHit(distinct)
				} else {
					audit.allCached = true
				}
			}
			return evidence
		}
	}
	started := time.Now()
	allowance, _, ask := api.evidenceAllowance(ctx)
	if !ask {
		// No time the enqueue can spare: every device is recorded without evidence, unasked.
		api.ControlEvidenceMetrics.record(path, evidenceUnavailable, len(distinct))
		audit.unknown(distinct, control.UnknownDecision(control.ReasonBudgetExhausted), 0)
		return enqueueControlEvidence{}
	}
	// A context of the read's own, derived from the caller's so that it ends with the request,
	// and never handed back: the insert that follows runs on the caller's context.
	// Computing the allowance after started keeps setup time inside the read window.
	budget, cancel := context.WithDeadline(ctx, started.Add(allowance))
	defer cancel()
	// An enqueue's evidence read may queue briefly for a free reader slot, within this budget, and so
	// may a send's own read (ReadDispatch). The cached dispatch refresh never does: it has a tick to keep.
	budget = core.WithEvidenceWait(budget)

	evidence.devices = make(map[string]ControlEvidence, len(distinct))
	var recorded, unavailable, notFound int
	for start := 0; start < len(distinct); start += MaxControlEvidenceDevices {
		chunk := distinct[start:min(start+MaxControlEvidenceDevices, len(distinct))]
		sent := api.evidenceNow()
		exhausted := errors.Is(budget.Err(), context.DeadlineExceeded)
		var answer ControlEvidenceAnswer
		var err error
		if remembering {
			var proof neverHeldStamp
			answer, proof, err = api.readWithNeverHeldDiscovery(budget, tenant, window, skippable, chunk, pointKey, effect)
			if proof.entry != nil {
				evidence.addCached(chunk, proof, audit)
				continue
			}
		} else {
			answer, err = api.readControlEvidenceChunk(budget, chunk, pointKey, effect, enforcing)
		}
		duration := api.evidenceNow().Sub(sent)
		if err != nil {
			log.Debug().Err(err).Str("path", path).Int("devices", len(chunk)).
				Msg("Control-admission evidence could not be read; the commands are recorded without it.")
			unavailable += len(chunk)
			decision := controljournal.ClaimReadFailure(err)
			if errors.Is(err, errEvidenceReaderPanic) {
				decision = control.UnknownDecision(control.ReasonReaderPanic)
			} else if exhausted {
				decision = control.UnknownDecision(control.ReasonBudgetExhausted)
			}
			audit.unknown(chunk, decision, duration)
			continue
		}
		judged := 0
		for _, device := range chunk {
			found, ok := answer.Evidence[device]
			audit.record(device, answer.Decisions[device], found, duration)
			if !ok {
				continue
			}
			judged++
			if !found.recordable() {
				unavailable++
				continue
			}
			evidence.devices[device] = found
			recorded++
		}
		// The reader's own count is trusted only as far as it fits: no chunk can report more
		// devices than it asked about.
		lost := min(max(answer.Unavailable, 0), len(chunk)-judged)
		unavailable += lost
		notFound += len(chunk) - judged - lost
	}
	api.ControlEvidenceMetrics.record(path, evidenceRecorded, recorded)
	api.ControlEvidenceMetrics.record(path, evidenceUnavailable, unavailable)
	api.ControlEvidenceMetrics.record(path, evidenceNotFound, notFound)
	return evidence
}

// A clean proof can satisfy a confirmed waiter for any device and effect. Other answers are
// specific to the leader's question. If the leader's allowance ends, a waiter can join or
// lead another discovery with the time left in its own allowance.
func (api *Api) readWithNeverHeldDiscovery(budget context.Context, tenant string, window time.Duration,
	confirmed bool, chunk []string, pointKey string, effect ControlEffect) (ControlEvidenceAnswer, neverHeldStamp, error) {
	coalesce := true
	for {
		if err := budget.Err(); err != nil {
			return ControlEvidenceAnswer{}, neverHeldStamp{}, err
		}
		proof, read, waiting := api.beginNeverHeldRead(tenant, confirmed, coalesce)
		if proof.entry != nil {
			return ControlEvidenceAnswer{}, proof, nil
		}
		if waiting == nil {
			if read.entry == nil && !read.overflow {
				return ControlEvidenceAnswer{}, neverHeldStamp{}, errNeverHeldReadLimit
			}
			sent := api.evidenceNow()
			answer, err := api.readControlEvidenceChunk(budget, chunk, pointKey, effect)
			clean := err == nil && neverHeldProof(chunk, answer)
			retry := err != nil && budget.Err() != nil
			api.finishNeverHeldRead(tenant, read, sent, window, clean, err, retry)
			return answer, neverHeldStamp{}, err
		}
		select {
		case <-waiting.done:
		case <-budget.Done():
			return ControlEvidenceAnswer{}, neverHeldStamp{}, budget.Err()
		}
		if !waiting.retry {
			if waiting.err != nil {
				return ControlEvidenceAnswer{}, neverHeldStamp{}, waiting.err
			}
			coalesce = false
		}
	}
}

func (e *enqueueControlEvidence) addCached(devices []string, proof neverHeldStamp, audit *enqueueControlReceipt) {
	// Record the proof observed at the enqueue read. The command stamp separately checks
	// that this proof still holds when the command is about to be inserted.
	audit.cacheHit(devices)
	if e.cached == nil {
		e.cached = make(map[string]*neverHeldStamp, len(devices))
	}
	for _, device := range devices {
		e.cached[device] = &proof
	}
}

// readControlEvidenceChunk asks one question under its own deadline. A budget that has already
// run out answers without asking.
func (api *Api) readControlEvidenceChunk(budget context.Context, chunk []string, pointKey string,
	effect ControlEffect, dispatch ...bool) (ControlEvidenceAnswer, error) {
	if err := budget.Err(); err != nil {
		return ControlEvidenceAnswer{}, err
	}
	call, cancel := context.WithTimeout(budget, api.evidenceCallTimeout())
	defer cancel()
	return callControlEvidenceReader(call, api.ControlEvidence, chunk, pointKey, effect, len(dispatch) != 0 && dispatch[0])
}

func callControlEvidenceReader(ctx context.Context, reader ControlEvidenceReader, chunk []string, pointKey string,
	effect ControlEffect, dispatch bool) (answer ControlEvidenceAnswer, err error) {
	defer func() {
		if recover() != nil {
			answer, err = ControlEvidenceAnswer{}, errEvidenceReaderPanic
		}
	}()
	if dispatch {
		if dispatchReader, ok := reader.(interface {
			ReadDispatchEvidence(context.Context, []string, string, ControlEffect) (ControlEvidenceAnswer, error)
		}); ok {
			return dispatchReader.ReadDispatchEvidence(ctx, chunk, pointKey, effect)
		}
	}
	return reader.ReadControlEvidence(ctx, chunk, pointKey, effect)
}

func (api *Api) evidenceCallTimeout() time.Duration {
	if api.controlEvidenceCallTimeout > 0 {
		return api.controlEvidenceCallTimeout
	}
	return controlEvidenceCallTimeout
}

func (api *Api) evidenceBudget() time.Duration {
	if api.controlEvidenceBudget > 0 {
		return api.controlEvidenceBudget
	}
	return controlEvidenceBudget
}

// stampControlEvidence writes a device's evidence onto the command about to be inserted, or
// leaves both columns NULL when there is none. It is the only writer of the two columns.
func stampControlEvidence(cmd *Command, evidence enqueueControlEvidence) {
	proof := evidence.cached[cmd.DeviceToken]
	if evidence.allCached.entry != nil {
		proof = &evidence.allCached
	}
	if proof != nil {
		api := evidence.api
		c := api.neverHeld
		c.mu.Lock()
		now := api.evidenceNow()
		api.proofLocked(proof.entry, now)
		outcome := evidenceUnavailable
		if proof.epoch == proof.entry.epoch && now.Before(proof.until) {
			cmd.ControlWouldRefuse = sql.NullString{String: neverHeldEvidence.WouldRefuse, Valid: true}
			cmd.ControlGeneration = sql.NullInt64{Int64: neverHeldEvidence.Generation, Valid: true}
			outcome = evidenceShortCircuit
		}
		c.mu.Unlock()
		api.ControlEvidenceMetrics.record(evidence.path, outcome, 1)
		return
	}
	found, ok := evidence.devices[cmd.DeviceToken]
	if !ok || !found.recordable() {
		return
	}
	cmd.ControlWouldRefuse = sql.NullString{String: found.WouldRefuse, Valid: true}
	cmd.ControlGeneration = sql.NullInt64{Int64: found.Generation, Valid: true}
}

// callerWriter is the writer reference of the token the request carries, "" when it names nobody.
func callerWriter(ctx context.Context) string {
	return control.WriterFor(callerClaims(ctx))
}

// principalWriter is the writer reference of a person or agent named by sign-in name, "" for an
// empty name.
func principalWriter(name string) string {
	if name == "" {
		return ""
	}
	return control.WriterPrincipalPrefix + name
}

// ControlEvidenceMetrics tracks enqueue outcomes and background refresh load with fixed labels.
type ControlEvidenceMetrics struct {
	devices         *prometheus.CounterVec
	expiries        prometheus.Counter
	refreshAttempts prometheus.Counter
	refreshOutcomes *prometheus.CounterVec
	refreshInflight prometheus.Gauge
	refreshLimited  *prometheus.CounterVec
}

// NewControlEvidenceMetrics registers the metrics, every series seeded at zero, or returns nil
// when there is no microservice to register against.
func NewControlEvidenceMetrics(ms *core.Microservice) *ControlEvidenceMetrics {
	if ms == nil {
		return nil
	}
	m := &ControlEvidenceMetrics{
		devices: ms.NewCounterVec("control_evidence_devices_total",
			"Devices a command enqueue sought control-admission evidence for, by the enqueue path "+
				"and what came back: recorded (the answer is on the command), unavailable (no "+
				"answer could be read; the command was enqueued without one), not_found, or "+
				"shortcircuit (the command records ADMITTED at generation 0 from cached proof). "+
				"Background refreshes are counted separately.",
			[]string{"path", "outcome"}),
		expiries: ms.NewCounter("control_evidence_cache_expiries_total",
			"Cached proofs observed at or after their hard expiry."),
		refreshAttempts: ms.NewCounter("control_evidence_refresh_attempts_total",
			"Background control-evidence refreshes started."),
		refreshOutcomes: ms.NewCounterVec("control_evidence_refresh_outcomes_total",
			"Completed background control-evidence refreshes by outcome.", []string{"outcome"}),
		refreshInflight: ms.NewGauge("control_evidence_refresh_inflight",
			"Background control-evidence refresh workers currently in flight."),
		refreshLimited: ms.NewCounterVec("control_evidence_refresh_limited_total",
			"Eligible control-evidence refreshes deferred by the shared limit.", []string{"limit"}),
	}
	m.seedZero()
	return m
}

// seedZero exports every series at zero before the first enqueue, so a panel reads 0 rather than
// "No data" and an increase() sees the first event.
func (m *ControlEvidenceMetrics) seedZero() {
	if m == nil {
		return
	}
	for _, path := range []string{evidencePathSingle, evidencePathBatch, evidencePathRetry,
		evidencePathCampaign, evidencePathProposal} {
		for _, outcome := range []string{evidenceRecorded, evidenceUnavailable, evidenceNotFound,
			evidenceShortCircuit} {
			m.devices.WithLabelValues(path, outcome)
		}
	}
	for _, outcome := range []string{"renewed", "invalidated", "failed", "superseded"} {
		m.refreshOutcomes.WithLabelValues(outcome)
	}
	for _, limit := range []string{"concurrency", "rate"} {
		m.refreshLimited.WithLabelValues(limit)
	}
}

func (m *ControlEvidenceMetrics) recordRefreshLimited(limit string) {
	if m != nil {
		m.refreshLimited.WithLabelValues(limit).Inc()
	}
}

func (m *ControlEvidenceMetrics) record(path, outcome string, n int) {
	if m == nil || n <= 0 {
		return
	}
	m.devices.WithLabelValues(path, outcome).Add(float64(n))
}
