// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	nats "github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"

	"github.com/devicechain-io/dc-event-processing/internal/runtime"
)

// Evicting one tenant from the running DETECT engine (ADR-077 slice 2c).
//
// The engine is the only storage system in the platform whose contents no query can
// reach. Its windows, timers, accumulators and dead-man armings live in this process's
// memory, keyed by rule ids that carry the tenant as a prefix, and are checkpointed as
// one opaque blob per partition holding every tenant at once. So the purge coordinator
// cannot erase this the way it erases a table or a stream; it has to ask, and this file
// is the ear.
//
// Two properties make the answer worth trusting, and both are the reason this is not
// simply a subscription that calls into the engine:
//
//   - The eviction runs ON THE SINGLE-WRITER LOOP, marshalled through a channel exactly
//     like the three fact-consumer paths. The engine has no locks by design; touching it
//     from a NATS callback goroutine would be a data race that testing would find only
//     under load.
//   - The reply is sent only after the checkpoint COMMITS. An eviction that lives in
//     memory is undone by the next restart, which replays the tenant's still-pending
//     events into a rule set rebuilt from a projection the purge had not yet swept. So a
//     reply that said "evicted" off an in-memory change would be a claim the very next
//     crash falsifies — and the coordinator would already have written it into the
//     deletion record.
//
// What this deliberately does NOT do is fence future events for the tenant. The engine
// keeps no purge state, and it does not need to: the coordinator purges the tenant's
// subjects from the broker in the same pass, so the events that could rebuild the state
// are deleted rather than filtered, and the device-plane gate has already stopped new
// ones being admitted. If any do arrive late, they rebuild state that the NEXT pass
// evicts — and because a pass that evicts anything restarts the coordinator's settle
// window, completion cannot happen until a full window has passed with nothing found.
// That is the same convergence argument every other store rests on, and it is why the
// engine needs no notion of a purge that is "in progress".

// tenantEvictions counts the evictions a worker's loop has applied, per tenant. The loop
// writes it; rule senders read it from their own goroutines.
type tenantEvictions struct {
	mu     sync.Mutex
	counts map[string]uint64
}

func (e *tenantEvictions) get(tenant string) uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.counts[tenant]
}

func (e *tenantEvictions) bump(tenant string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.counts == nil {
		e.counts = make(map[string]uint64)
	}
	e.counts[tenant]++
}

// installMark is a rule sender's reading of the worker's eviction count for one tenant,
// taken BEFORE the sender's last check of the tenant's erasure fence.
//
// 🔴 THE FENCE CHECK ALONE CANNOT ORDER AN INSTALLATION AFTER AN EVICTION. It runs on the
// sender's goroutine, and the update then waits in the worker's channel, where the loop is
// free to apply an eviction of the same tenant first: its select chooses among ready cases
// at random. The installation that follows would put the purged tenant's rules back into an
// engine that has just answered that they are gone. The mark closes that gap from the side
// that owns the order: an eviction applied after the reading moves the count, and the loop
// refuses an update whose mark is behind it. An eviction applied BEFORE the reading was
// requested behind a fence the coordinator had planted, so the sender's check sees it.
type installMark struct {
	tenant string
	count  uint64
}

func (rp *ResolvedEventsProcessor) installMarkFor(tenant string) installMark {
	return installMark{tenant: tenant, count: rp.evictions.get(tenant)}
}

func (rp *ResolvedEventsProcessor) installMarkCurrent(m installMark) bool {
	return rp.evictions.get(m.tenant) == m.count
}

// tenantPurgeRequest is one eviction marshalled onto the single-writer loop.
type tenantPurgeRequest struct {
	tenant string
	// reply MUST be buffered with room for one value. The loop sends the result without
	// selecting on anything, so an unbuffered channel whose reader has already timed out
	// would wedge the entire DETECT loop — every tenant's detection stopped by one purge
	// request that gave up.
	reply chan tenantPurgeResult
}

// tenantPurgeResult is what the loop did.
type tenantPurgeResult struct {
	// evicted counts the state entries removed across the engine, the rule registry, the
	// dead-man armer and the attribute view.
	evicted int64
	// err is non-nil when the eviction could not be made durable. The entries are still
	// gone from memory, but that is not what was asked: the caller is entitled to treat
	// anything short of a committed checkpoint as data still held.
	err error
}

// EvictTenant removes every trace of one tenant from this partition's DETECT engine and
// commits the result, returning how many state entries went.
//
// It is safe to call from any goroutine — the work is marshalled onto the single-writer
// loop — and it is idempotent: a second call finds nothing and returns zero, which is
// what the purge coordinator's settle window is waiting to observe.
func (rp *ResolvedEventsProcessor) EvictTenant(ctx context.Context, tenant string) (int64, error) {
	// 🔴 VALIDATED AGAIN HERE, having already been validated by the caller that built the
	// request. This is the side that holds the data, and the check is what stands between a
	// malformed token and a prefix match that reaches other tenants' state: eviction matches
	// rule ids under "{tenant}/", so an empty token or one carrying "/" selects far more
	// than it names. A responder that trusts the sender is trusting anything that can reach
	// the subject.
	if err := core.ValidateToken(tenant); err != nil {
		return 0, fmt.Errorf("refusing to evict %q from the DETECT engine: %w", tenant, err)
	}
	// 🔴 A REPLICA THAT HOLDS NO TERM MUST NOT ANSWER FOR THIS PARTITION, and this check
	// is what says so rather than the shape of some other mechanism. See errNoTermHeld.
	if err := rp.termHeldForEviction(); err != nil {
		return 0, err
	}
	// A group worker is handed its term context only when the supervisor builds it, which
	// is after the shared gate opens (the predecessor wait and the topology check come in
	// between). Until then it has no term of its own to answer for.
	term := rp.pctx()
	if term == nil {
		return 0, errNoTermHeld
	}
	req := tenantPurgeRequest{tenant: tenant, reply: make(chan tenantPurgeResult, 1)}
	select {
	case rp.tenantPurges <- req:
	case <-ctx.Done():
		return 0, fmt.Errorf("the DETECT loop did not accept the eviction of %q: %w", tenant, ctx.Err())
	case <-term.Done():
		return 0, fmt.Errorf("the DETECT loop is shutting down, so %q was not evicted", tenant)
	}
	select {
	case res := <-req.reply:
		return res.evicted, res.err
	case <-ctx.Done():
		return 0, fmt.Errorf("the DETECT loop did not answer the eviction of %q: %w", tenant, ctx.Err())
	case <-term.Done():
		return 0, fmt.Errorf("the DETECT loop shut down mid-eviction of %q", tenant)
	}
}

// errNoTermHeld is what a replica that owns no leadership term answers with, and it is
// the piece of ADR-070's warm standby that had to land in the same change as the standby
// itself rather than after it.
//
// 🔴 THE ANSWER IS AN ERROR, NOT SILENCE, AND NOT A CLEAN ZERO. Those three are not
// interchangeable to the purge coordinator, and each maps to a different sentence in a
// tenant's deletion record:
//
//   - a clean zero says "this partition's checkpoint holds none of this tenant". A standby
//     is entitled to say nothing of the kind: it has no engine, no restored snapshot and no
//     term, so it knows nothing about the row's contents — and a partition is satisfied if
//     ANY reply erased and committed, so one clean zero from a standby completes the purge
//     over a checkpoint that still holds the tenant. Nothing re-checks that record.
//   - silence would be safer than a clean zero, but it costs the one distinction the
//     coordinator's no-responders branch rests on: with a subscription in place the broker
//     does not answer "no responders", and "no responder AND no checkpointed partition" is
//     the one observation it records as CLEAN. So the standby stays SUBSCRIBED (the
//     responder's lifetime is the process's, unchanged) and answers.
//   - an error defers the pass, and a deferral is free when a leader exists: the leader's
//     clean reply satisfies the same partition, and the coordinator weighs every reply from
//     one partition together. When no leader exists the deferral is exactly right — the
//     tenant's windows really are still in the checkpoint.
//
// 🔴 ONE CLEAN ZERO WAS ALREADY REACHABLE BEFORE THE STANDBY, and it is the reason this is
// not merely tidiness. A replica whose loop is still running after its term ended — the
// select below is racing the term cancel — asked to evict a tenant it holds nothing of,
// sweeps nothing, dirties nothing, never reaches checkpoint() (where every other ownership
// check lives) and answers CLEAN. That answer is about a durable snapshot the successor now
// owns and may already have rebuilt the tenant into. Narrow, but a warm standby makes
// handovers ordinary rather than exceptional.
//
// 🔴 AND WHAT GUARDED THE REST WAS AN ACCIDENT, WHICH IS WHY IT COULD NOT WAIT FOR A LATER
// SLICE. Before the standby, a term-less replica could not answer at all — not because
// anything said so, but because ExecuteStart awaited the first term (so the per-term context
// between terms was always CANCELLED) and tenantPurges is unbuffered (so a request reaching a
// processor with no running loop blocked until the caller's gather window expired). Neither
// is a property anyone would preserve on purpose. A Ready standby holds a live context it has
// not earned, which turns the first into a gather-window-long stall instead of a refusal; and
// the day the channel gains a buffer, the stall becomes a wrong answer with nothing in the
// file to say it moved.
var errNoTermHeld = errors.New("this DETECT replica holds no leadership term for this " +
	"partition, so it can say nothing about what the partition's checkpoint holds; a warm " +
	"standby has no engine and no restored snapshot, and the replica that owns the term " +
	"answers for it")

// termHeldForEviction reports whether this replica may answer for its partition.
//
// The unleased path (the scaffold and every unit test that drives the loop directly) has no
// term to hold and keeps its previous behaviour exactly, the same exemption checkpoint()
// makes — single writership there is a deployment convention, not something this process can
// check.
func (rp *ResolvedEventsProcessor) termHeldForEviction() error {
	if rp.leadershipEnabled() && !rp.heldNow() {
		return errNoTermHeld
	}
	return nil
}

// applyTenantPurge evicts a tenant on the single-writer loop and commits the result.
//
// The ORDER below is not arbitrary. The registry is swept first so it can report which
// rule ids it dropped, and the engine sweep is then given a predicate that covers both
// those ids AND anything else carrying the tenant's prefix. Sweeping the engine by prefix
// alone would leave state belonging to a rule the registry filed under this tenant with a
// mis-minted id; sweeping only the registry's ids would leave state that outlived its own
// rule, which the engine holds by design (a restored dead-man arming for a rule the
// rebuilt rule set no longer contains).
func (rp *ResolvedEventsProcessor) applyTenantPurge(tenant string) tenantPurgeResult {
	// First, before anything can refuse: every rule update sent for this tenant before this
	// point is now stale, whatever this pass manages to answer.
	rp.evictions.bump(tenant)
	if rp.stale {
		// A halted split-brain writer. Its engine is no longer the durable truth for this
		// partition and its checkpoint would be refused, so it must not answer for one.
		return tenantPurgeResult{err: errors.New("this DETECT writer is halted as a stale " +
			"split-brain loser; it cannot commit an eviction for this partition")}
	}
	// 🔴 ASKED AGAIN HERE, AND THE SECOND ASK IS NOT BELT-AND-BRACES. EvictTenant checks on
	// the RESPONDER's goroutine; this runs on the loop, and the term can end in between. The
	// window is not theoretical: run()'s select has both this case and the term context's
	// Done() arm, and Go picks uniformly among ready cases — so a request already queued when
	// the term is cancelled is serviced roughly half the time.
	//
	// It is also the only guard on the path that matters most. Below, an eviction that dirties
	// nothing returns CLEAN without reaching checkpoint(), which is where every other
	// ownership check in this loop lives — so a pass that finds the engine already empty is
	// precisely the pass that would answer for a partition this replica no longer owns, and
	// the answer would be the one the coordinator writes into the deletion record.
	if err := rp.termHeldForEviction(); err != nil {
		return tenantPurgeResult{err: err}
	}

	removed := rp.registry.RemoveTenant(tenant)
	byID := make(map[string]struct{}, len(removed))
	for _, id := range removed {
		byID[id] = struct{}{}
	}
	// victim selects a rule id belonging to this tenant on EITHER axis, and it is applied to
	// the engine and to the loop's buffers alike — see dropTenantBuffers for why the buffers
	// cannot use the id alone.
	//
	// 🔴 IT ASKS runtime.RuleTenant RATHER THAN SPELLING THE SEPARATOR HERE. The parse is
	// anchored by construction — the first segment of the id is the tenant, whole — which is
	// what rules out both ways a hand-written test goes wrong: a substring match takes
	// "other/acme@1/…" along with "acme/…", and a prefix with no separator takes "acme-2/…".
	// More to the point, "/" is that package's own unexported constant, and a copy of it here
	// would keep matching the old shape if it ever moved — an eviction that erases nothing
	// while reporting a number. The same question is already asked through RuleTenant twice
	// more in this changeset; this is the third caller, not a special case.
	victim := func(ruleID string) bool {
		if _, ok := byID[ruleID]; ok {
			return true
		}
		idTenant, ok := runtime.RuleTenant(ruleID)
		return ok && idTenant == tenant
	}

	// 🔴 ONLY THE ENGINE'S COUNT MAY DIRTY THE CHECKPOINT, and separating it from the total
	// is not bookkeeping fussiness. The engine is the ONLY thing swept here that is
	// serialized: the registry is rebuilt from the durable rule projection, the armer's views
	// and the attribute view from their projections, and the dead-letter ring and the two
	// buffers are not persisted at all. Folding them into the dirty test would force a full
	// snapshot rewrite for state a restart discards anyway — and, against a store that cannot
	// commit, would report "a restart would restore what was removed" about state a restart
	// provably clears.
	n := int64(len(removed))
	if evicted := rp.engine.RemoveMatching(victim); evicted > 0 {
		rp.dirty = true
		n += int64(evicted)
	}
	// The averaged readings are serialized with the engine, so they too need the checkpoint.
	if rp.averages.RemoveTenant(tenant) {
		rp.dirty = true
		n++
	}

	if rp.armer != nil {
		n += int64(rp.armer.RemoveTenant(tenant))
	}
	if rp.attrView != nil {
		n += int64(rp.attrView.RemoveTenant(tenant))
	}
	if rp.fenceView != nil {
		// Fence geometry is the tenant's own configuration — the coordinates of its sites, which
		// are about as identifying as a tenant's data gets — so the retained frozen fence sets go
		// with the tenant. Nothing else clears them before a restart.
		n += int64(rp.fenceView.RemoveTenant(tenant))
	}
	if g, ok := rp.FenceSets.(geometryPurger); ok {
		// The same geometry again, one layer down: the fence-set client's compiled-geometry
		// cache, keyed by tenant and shared by every fence-set read. It is not the loop's (it
		// is mutex-guarded, like the dead-letter ring), and nothing else clears it before a
		// restart.
		n += int64(g.PurgeTenant(tenant))
	}
	if rp.publisher != nil {
		// The dead-letter ring is the one thing swept here that the loop does not own — it is
		// mutex-guarded and shared with the publish path — and the one whose contents are pure
		// diagnostics. It is still the tenant's rule ids and device tokens, readable by an
		// operator after the deletion record says they are gone.
		n += int64(rp.publisher.RemoveTenant(tenant))
	}
	n += rp.dropTenantBuffers(victim, tenant)
	// A copy may outlive the windows. Refuse a clean answer until it settles,
	// without making the event loop wait on a database call.
	if rp.usage != nil && rp.usage.cancel != nil {
		rp.usage.cancel()
		select {
		case <-rp.usage.done:
		default:
			return tenantPurgeResult{evicted: n, err: errors.New("average usage write still in flight")}
		}
	}
	// The rule-health counters hold the tenant's rule ids, and a write of them may be in flight.
	// The store's erasure fence refuses any write that STARTS after the purge planted it; this
	// removes what has not started and waits out what has, so the answer below is not sent while
	// a write for the tenant is still on its way to the table.
	statsRemoved, err := rp.purgeRuleHealth(tenant)
	n += statsRemoved
	if err != nil {
		return tenantPurgeResult{evicted: n, err: err}
	}

	// 🔴 A CLEAN ANSWER REQUIRES A CLEAN CHECKPOINT, NOT A CLEAN ENGINE — including when this
	// pass evicted nothing at all.
	//
	// The tempting shortcut is "n == 0, so there was nothing to erase, so answer clean". It
	// is wrong, and the way it is wrong is this store's whole failure mode. An earlier pass
	// can have swept the tenant out of MEMORY and then failed to commit — that path exists a
	// few lines below and says so. The engine is then clean, `dirty` is still set, and the
	// committed blob still holds every one of the tenant's windows and buffered values. A
	// second pass moments later finds nothing, answers clean, and the coordinator starts its
	// settle window over data that is still on disk. The purge COMPLETES; a later restart
	// restores the tenant's state from the stale blob, and no pass remains that would ever
	// evict it again.
	//
	// So the condition is `dirty`, not `n`. While it is set, memory and disk may disagree,
	// and this process cannot say anything about what the snapshot holds until they agree.
	// When it is clear, memory IS the snapshot's content (a restore loads the whole payload),
	// and only then does an engine holding none of the tenant mean a snapshot holding none.
	if !rp.dirty {
		return tenantPurgeResult{evicted: n}
	}
	if !rp.forceCheckpoint(rp.pctx()) {
		return tenantPurgeResult{evicted: n, err: errors.New("the DETECT engine could not " +
			"commit a checkpoint, so it cannot establish that its durable snapshot is free of " +
			"this tenant — anything evicted from memory would be restored by a restart")}
	}
	log.Info().Str("tenant", tenant).Str("partition", rp.partitionID()).Int64("entries", n).
		Msg("Evicted a purged tenant from the DETECT engine and committed the checkpoint.")
	return tenantPurgeResult{evicted: n}
}

// dropTenantBuffers clears the loop-owned buffers that are keyed on a tenant but are not
// engine state: undelivered detections and the two pending-recheck sets.
//
// The detections matter most and are not merely hygiene. A buffered detection is
// published to its tenant's own subject on the next checkpoint, so leaving one would emit
// an alarm for a tenant whose erasure has just been reported — into a subject tree the
// broker purge has already swept. The recheck sets are smaller but are still the tenant's
// device tokens sitting in memory, and a retained entry would re-read a projection whose
// rows are being deleted underneath it.
//
// 🔴 IT TAKES THE SAME PREDICATE THE ENGINE SWEEP USES, not a fresh prefix test, and the
// difference is a residue nothing can ever clear. A detection from a rule this tenant OWNS
// but whose id was minted under another's prefix passes a prefix test and stays buffered.
// Its rule is gone from the registry by then, so the next publish dead-letters it as an
// orphan — and an orphan dead letter records no tenant fields at all, so no later
// Publisher.RemoveTenant, for this tenant or any other, can select it. The tenant's device
// token then sits in an operator-readable diagnostic permanently, after the deletion record
// has said it is gone. The recheck sets are keyed on an explicit tenant field, so they stay
// an equality test.
func (rp *ResolvedEventsProcessor) dropTenantBuffers(victim func(ruleID string) bool,
	tenant string) int64 {
	n := int64(0)
	rp.syncDetector() // detections the shards made for the tenant that the buffer has not taken in yet
	if len(rp.pendingDets) > 0 {
		kept := rp.pendingDets[:0]
		for _, d := range rp.pendingDets {
			if victim(d.RuleID) {
				n++
				continue
			}
			kept = append(kept, d)
		}
		rp.pendingDets = kept
	}
	n += int64(rp.waiting.keep(func(i int) bool { return rp.waiting.msgs[i].tenant != tenant }))
	for k := range rp.armRetries {
		if k.tenant == tenant {
			delete(rp.armRetries, k)
			n++
		}
	}
	for k := range rp.attrRetries {
		if k.tenant == tenant {
			delete(rp.attrRetries, k)
			n++
		}
	}
	return n
}

// TenantPurgeResponder answers the purge coordinator's eviction requests over NATS.
//
// It is a plain core-NATS responder rather than a stream consumer, and that is the right
// shape for what it is: the caller needs an ANSWER, and a durable fact would be worse than
// useless here — the coordinator purges the tenant's own subjects in the same pass, so a
// per-tenant fact carrying the eviction request would be deleted by the very purge it was
// driving.
//
// 🔴 ITS LIFETIME IS THE PROCESS'S, NOT THE LEADERSHIP TERM'S, AND THAT IS THE DELIBERATE
// HALF OF "TERM-SCOPED" (ADR-070). What is scoped to the term is the ANSWER — see
// errNoTermHeld — not the subscription. Unsubscribing on a warm standby looks like the
// tighter design and is the more dangerous one: the coordinator's one CLEAN-without-evidence
// branch is "the broker reported no responders AND no partition has checkpointed", and a
// standby that drops its subscription is how an instance reaches that state while an engine
// is running. Staying subscribed keeps the broker answering "there is interest here"; the
// refusal below supplies the rest.
type TenantPurgeResponder struct {
	conn       *nats.Conn
	instanceId string
	partition  string
	evict      func(ctx context.Context, tenant string) (int64, error)
	sub        *nats.Subscription
	// children are the group workers' partitions. They hold no subscription of their own:
	// the parent answers for them, in its one reply (see handle).
	children []*TenantPurgeResponder
}

// NewTenantPurgeResponder wires a responder to a running processor.
func NewTenantPurgeResponder(conn *nats.Conn, instanceId string,
	rp *ResolvedEventsProcessor) *TenantPurgeResponder {
	r := &TenantPurgeResponder{
		conn:       conn,
		instanceId: instanceId,
		partition:  rp.partitionID(),
		evict:      rp.EvictTenant,
	}
	if len(rp.groupWorkers) > 0 {
		for _, worker := range rp.groupWorkers {
			child := NewTenantPurgeResponder(conn, instanceId, worker)
			r.children = append(r.children, child)
		}
	}
	return r
}

// Start subscribes to this instance's eviction subject.
//
// A plain Subscribe, NOT a queue group: every partition must answer for itself. A queue
// group would deliver each request to exactly one subscriber, which on a sharded fleet
// would evict one partition and let the caller believe the whole engine was clean — the
// failure being invisible precisely because the reply it did get looked complete.
func (r *TenantPurgeResponder) Start() error {
	subject := messaging.DetectPurgeSubject(r.instanceId)
	// 🔴 HANDLED INLINE, NOT ON A GOROUTINE PER REQUEST, and the serial dispatch that costs
	// is the bound this needs rather than a limitation to work around.
	//
	// An earlier draft spawned one, copying the auth callout — where concurrency is the whole
	// point, because device connects arrive in storms and each is an independent credential
	// lookup. Nothing here is independent. Every request contends for the SAME single-writer
	// loop, and each one that reaches it runs a sweep over the whole instance's state plus a
	// synchronous snapshot and database commit, with detection stopped for every tenant
	// meanwhile. Spawning let anything that can reach this subject turn a burst of publishes
	// into that many live goroutines and that many serial checkpoints.
	//
	// One is all that is ever legitimately in flight: the coordinator holds an instance-wide
	// advisory lock for the whole of a purge pass. So nats.go's serial per-subscription
	// dispatch is exactly the right shape — a second request waits for the first, which is
	// what it would do anyway at the channel.
	// 🔴 SYNCED, because the window here is not merely a slow start. The requester is
	// user-management, on its own connection, so nothing orders its publish against our
	// SUB. A request that lands early gets ErrNoResponders — and while the caller
	// DEFERS when it knows of checkpointed partitions, the complement does not: with no
	// partition checkpointed it reports the tenant's DETECT state CLEAN (see the
	// no-responders branch in user-management/purge/detect.go). That record is
	// byte-identical to a real erasure. So an unflushed subscribe here can write a
	// false clean into the tenant-deletion ledger, which nothing later re-checks.
	//
	// The comment on that branch already names this shape — it attests to zero INTEREST,
	// and a reconnecting client briefly has none. Our own startup is the same gap, and
	// this is the half of it we control.
	//
	// 🔴 ONE SUBSCRIPTION PER PROCESS, EVEN WHEN THE PROCESS HOLDS SEVERAL PARTITIONS. The
	// reply goes to the requester's inbox, which this login may publish to only because it
	// received the request (allow_responses), and the broker counts that per connection and
	// reply subject: one reply, and a second delivery of the same request to the same
	// connection spends it. A subscription per partition, all on this connection, had every
	// answer of a sharded engine refused, so its tenant deletions never completed. The group
	// workers are answered for in handle, in this subscription's one reply.
	sub, err := messaging.SubscribeSynced(r.conn, subject, r.handle)
	if err != nil {
		return fmt.Errorf("subscribing to the DETECT tenant-eviction subject %q: %w", subject, err)
	}
	r.sub = sub
	partitions := []string{r.partition}
	for _, child := range r.children {
		partitions = append(partitions, child.partition)
	}
	log.Info().Str("subject", subject).Strs("partitions", partitions).
		Msg("DETECT tenant-eviction responder subscribed.")
	return nil
}

// Stop tears down the subscription.
func (r *TenantPurgeResponder) Stop() error {
	if r.sub == nil {
		return nil
	}
	return r.sub.Unsubscribe()
}

// purgeAnswerBudget bounds each partition's eviction inside one request. It is shorter than
// the caller's gather window because the reply is sent once, for every partition this
// process holds: a partition that ran out the whole window would make the reply late and
// silence its siblings with it. Past the budget the partition answers with an error, which
// the caller records as still held and asks again on its next pass.
const purgeAnswerBudget = messaging.DetectPurgeWindow - time.Second

// handle evicts one tenant from every partition this process holds and replies once, for
// all of them.
//
// Every partition reports failures explicitly, including before its first checkpoint
// row exists. Only a successful eviction can answer CLEAN. The partitions evict
// concurrently, each on its own single-writer loop, so a slow commit in one does not use up
// another's budget.
func (r *TenantPurgeResponder) handle(msg *nats.Msg) {
	if msg.Reply == "" {
		log.Warn().Msg("Ignoring a DETECT tenant-eviction request with no reply subject.")
		return
	}
	var req messaging.DetectPurgeRequest
	decodeErr := json.Unmarshal(msg.Data, &req)

	partitions := append([]*TenantPurgeResponder{r}, r.children...)
	answers := make([]messaging.DetectPurgeReply, len(partitions))
	var wg sync.WaitGroup
	for i, p := range partitions {
		wg.Add(1)
		go func() {
			defer wg.Done()
			answers[i] = p.answer(req.Tenant, decodeErr)
		}()
	}
	wg.Wait()
	reply := answers[0]
	reply.Siblings = answers[1:]
	if len(reply.Siblings) == 0 {
		reply.Siblings = nil
	}

	body, err := json.Marshal(reply)
	if err != nil {
		log.Error().Err(err).Msg("Could not encode a DETECT tenant-eviction reply.")
		return
	}
	if err := r.conn.Publish(msg.Reply, body); err != nil {
		log.Warn().Err(err).Msg("Could not send a DETECT tenant-eviction reply; the caller will " +
			"record these partitions as not having answered.")
	}
}

// answer evicts the tenant from this one partition and says what happened.
func (r *TenantPurgeResponder) answer(tenant string, decodeErr error) messaging.DetectPurgeReply {
	reply := messaging.DetectPurgeReply{PartitionId: r.partition}
	if decodeErr != nil {
		reply.Error = fmt.Sprintf("could not decode the eviction request: %v", decodeErr)
		return reply
	}
	// Bounded inside the caller's own gather window: past it the answer is unwanted, and an
	// unbounded wait would leak one goroutine per pass against a wedged loop.
	ctx, cancel := context.WithTimeout(context.Background(), purgeAnswerBudget)
	evicted, err := r.evict(ctx, tenant)
	cancel()
	reply.Evicted = evicted
	if err != nil {
		reply.Error = err.Error()
		log.Warn().Err(err).Str("tenant", tenant).Str("partition", r.partition).
			Msg("DETECT tenant eviction did not complete; reporting the tenant as still held.")
	}
	return reply
}
