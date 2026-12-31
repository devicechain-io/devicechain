// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/rs/zerolog/log"
)

// A DETECT replica may only fetch from its durables, ACK a fact, write the
// checkpoint or publish a derived event while it holds the partition lease. This
// file is what makes that true; ADR-070 is the design.
//
// WHAT WAS ACTUALLY BROKEN. The lease already existed and nothing consulted it.
// Its TTL is 30s and the consumers' AckWait is 60s, so a replica that lost the
// lease mid-batch still had messages in hand: the new leader restored from the
// snapshot, replayed to head and moved on, and 60s later the old replica's
// unacked batch redelivered — to an engine that had already advanced past it.
// applyResolved discards it as a duplicate and the next checkpoint ACKS it. The
// event is then gone from a stream nobody will re-read. The code that describes
// this failure has been sitting in checkpoint()'s neighbourhood unguarded.
//
// THE SHAPE OF A TERM:
//
//	acquire → watch → keepalive → WAIT out the old owner → build → run
//
// where the build binds the durables, restores the snapshot, catches the fact
// projections up, builds the three views and replays to head.
//
// The WAIT is the part that is easy to leave out and impossible to add later
// without an outage. A successful Acquire proves the SERVER expired the previous
// entry; it does not prove the previous OWNER has noticed. That replica may still
// be inside a fetch, a persist or a Save. So we wait out the worst case before
// restore reads the snapshot — see termSlack.

// PartitionLease is the acquisition half of a partition lease — the two questions the
// supervisor asks while it still owns nothing. *messaging.DistributedLease implements it,
// and is what main wires.
//
// The split is where it is because of what is on each side of it. Acquire's ANSWER is the
// standby posture: ErrLeaseHeld means another replica owns the partition and this one waits,
// which is the ordinary state of the second replica in a warm-standby deployment and cannot
// be produced from a single process holding a real lease. Everything the term does after a
// successful acquisition — the holder watch, the renewals, the release — is on the concrete
// *messaging.Lease handed back, whose mechanics are pinned against a real broker in
// core/messaging and are not usefully faked.
type PartitionLease interface {
	// Acquire takes ownership of a partition, or reports messaging.ErrLeaseHeld when
	// another replica already owns it. The returned lease's HandoverClean says whether
	// the previous owner released explicitly rather than expiring under a running
	// owner — the difference between skipping the handover wait and paying it.
	//
	// 🔴 THAT VERDICT COMES FROM THE ACQUISITION, NEVER FROM A SEPARATE READ BEFORE IT.
	// This interface used to carry a PriorOwnerReleasedCleanly asked before Acquire, and
	// the gap between the two was a race: another replica could acquire and then expire
	// in it, and the stale "clean" skipped the wait that protects against that replica's
	// remaining writes. Acquire binds the verdict to the revision it actually replaced.
	Acquire(partition string) (*messaging.Lease, error)
}

// termSlack is how long a fresh leader waits, after acquiring the lease and before
// reading any state, for the previous owner to stop writing.
//
// 🔴 EVERY INPUT HERE IS SECONDS, NOT MILLISECONDS, AND THAT IS THE WHOLE POINT.
// An earlier draft of this design budgeted "one round trip" and was wrong by three
// orders of magnitude. The bound is the sum of:
//
//   - the KeepAlive/Renew reply latency, ≤ 5s. This is the JetStream API timeout,
//     not a network RTT: the connection takes no request-wait option, so a reply
//     that lands at 4.9s stamps the old owner's validity window 4.9s after the
//     server had already refreshed its entry, and the window overshoots by that
//     much.
//   - a fetch long-poll, ~1s + RTT: a fetch the old owner issued just before its
//     window closed still lands.
//   - the old owner's window-end → term-cancel latency. A window that simply RUNS
//     OUT produces no watch event at all (a KV expiry is silent), so only the next
//     KeepAlive tick converts it into a cancel — and a Renew that is itself failing
//     can burn the 5s API timeout first. This is why renewInterval below is 1s
//     rather than the TTL/3 the other lease users take.
//   - the old owner's in-flight persist-and-ack, which is bounded only in practice.
//
// 20s is that sum with room, and it is spent ONCE per term on a path that already
// costs a snapshot restore plus a replay. It is deliberately not configurable:
// shortening it does not make handover faster, it makes handover wrong.
const termSlack = 20 * time.Second

// renewInterval is DETECT's own KeepAlive cadence, and it is a TENTH of what the
// other lease users take (each passes DefaultLeaseTTL/3 = 10s).
//
// It is not a robustness dial — it is the third input to termSlack. With no
// successor, an expired window is invisible until KeepAlive's next tick, so the
// interval IS the latency between losing ownership and stopping. At the TTL/3 that
// DefaultLeaseTTL suggests that would be ~10s, larger than every other input
// combined. At 1s it collapses to the API timeout floor, and it costs one KV write
// per second on a bucket sized for exactly this.
const renewInterval = time.Second

// maxConsecutiveTermBuildFailures fuses a leader that holds the lease and cannot
// build a term — a Ready pod that detects nothing, holding the partition against
// every standby. Blowing the fuse ends the PROCESS (see failProcess), which is what
// lets the scheduler place a replacement; returning would leave the pod up.
//
// 🔴 IT COUNTS TERM BUILDS, AND ONLY TERM BUILDS. It must never be applied to
// Acquire: a failed Acquire is either the normal standby answer or a NATS outage,
// and fusing there turns a 25s broker blip into a pod exit — then into a
// CrashLoopBackOff, because the replacement meets the same outage. Acquire retries
// forever, deliberately.
const maxConsecutiveTermBuildFailures = 5

// releaseShutdownHeadroom is what a stopping leader leaves of its teardown budget
// after its last release attempt may START: one JetStream API timeout (5s — an attempt
// started before the deadline can run that far past it) plus a second for the NATS and
// database managers that stop after this processor. Spending it would trade the
// release for a teardown that overruns its budget and abandons the same release, and
// the log line saying so.
const releaseShutdownHeadroom = 6 * time.Second

// releaseContext bounds endTerm's release (Lease.ReleaseWithin), which retries while
// the broker does not answer.
//
//   - Stopping already: the teardown deadline less releaseShutdownHeadroom.
//   - Not stopping: no deadline of its own, so the lease's validity window bounds the
//     retries — UNTIL a stop arrives. 🔴 That case is not hypothetical: a broker blip
//     is exactly what ends a term with the window still open (a watch or term build
//     that failed against it), and a stop landing during that release must not wait
//     out the rest of the window against a teardown budget shorter than it.
//     ExecuteStop records the deadline and then ends stopBegun, so the AfterFunc
//     below arms the same bound the moment the stop begins.
//
// 🔴 It watches stopBegun, NOT supCtx. supCtx also ends with no stop under way:
// haltStaleWriter cancels it and only then does FailNow's teardown call ExecuteStop.
// Armed on supCtx, the release saw that edge with no deadline recorded and never
// looked again, so a broker outage held it for the rest of the window, past the
// teardown budget. A stop that sends no deadline leaves the window as the bound. A
// deadline already in the past is fine: the first attempt is unconditional.
func (rp *ResolvedEventsProcessor) releaseContext() (context.Context, context.CancelFunc) {
	if n := rp.stopDeadline.Load(); n != 0 {
		return context.WithDeadline(context.Background(), time.Unix(0, n).Add(-releaseShutdownHeadroom))
	}
	ctx, cancel := context.WithCancel(context.Background())
	if rp.stopBegun == nil {
		return ctx, cancel
	}
	var mu sync.Mutex
	var timer *time.Timer
	stop := context.AfterFunc(rp.stopBegun, func() {
		n := rp.stopDeadline.Load()
		if n == 0 {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if ctx.Err() == nil {
			timer = time.AfterFunc(time.Until(time.Unix(0, n).Add(-releaseShutdownHeadroom)), cancel)
		}
	})
	return ctx, func() {
		stop()
		cancel()
		mu.Lock()
		defer mu.Unlock()
		if timer != nil {
			timer.Stop()
		}
	}
}

// acquireBackoff paces retries when the partition is held or the broker is down.
const (
	acquireBackoffMin = 500 * time.Millisecond
	acquireBackoffMax = 5 * time.Second
)

// newTermContext mints the context this term's loops and consumers select on, and
// publishes it for the tenant-purge responder to read.
//
// 🔴 A FRESH ONE PER TERM IS REQUIRED, NOT TIDY. catchUpFactProjections and every
// store call return immediately on a cancelled context, so a second term reusing
// the cancelled first one would race through its build doing nothing and then run a
// loop that reads nothing — reporting itself leader the whole way.
func (rp *ResolvedEventsProcessor) newTermContext() {
	rp.procMu.Lock()
	defer rp.procMu.Unlock()
	rp.procCtx, rp.procCancel = context.WithCancel(rp.supCtx)
}

// pctx returns the current term's context.
func (rp *ResolvedEventsProcessor) pctx() context.Context {
	rp.procMu.RLock()
	defer rp.procMu.RUnlock()
	return rp.procCtx
}

// pcancel ends the current term. It is nil-safe: the tenant-purge responder and the
// stale-checkpoint halt can both reach it before a term exists.
func (rp *ResolvedEventsProcessor) pcancel() {
	rp.procMu.RLock()
	cancel := rp.procCancel
	rp.procMu.RUnlock()
	if cancel != nil {
		cancel()
	}
}

// TermGate carries the current leadership term's ownership signal from the
// processor to the readers it gates.
//
// 🔴 IT IS A SEPARATE OBJECT BECAUSE OF CONSTRUCTION ORDER, NOT INDIRECTION FOR ITS
// OWN SAKE. A reader's gate predicate is fixed when the reader is created, and the
// readers are created before the processor that will lead with them — so the
// predicate has to be late-bound to something that exists first. Sharing this one
// object is what lets a reader built at process start gate correctly on a term
// acquired minutes later, and on every term after that.
type TermGate struct {
	// held is the current term's ownership predicate, or nil between terms. It is a
	// predicate rather than the lease's own signal object so that the gate knows
	// nothing about the broker: what a reader needs to answer is "am I inside a term",
	// and the term decides what that means.
	held atomic.Pointer[func() bool]
}

// NewTermGate returns a gate that is CLOSED: no term has been entered, so a reader
// holding it consumes nothing. That is the safe initial state — the alternative
// would let a reader drain messages in the window between process start and the
// first acquisition.
func NewTermGate() *TermGate { return &TermGate{} }

// Held reports whether a leadership term is currently held. No term means false.
func (g *TermGate) Held() bool {
	f := g.held.Load()
	return f != nil && (*f)()
}

// Enter opens the gate on a term whose ownership the given predicate reports.
func (g *TermGate) Enter(held func() bool) { g.held.Store(&held) }

// Exit closes the gate. Every reader holding it parks at its next message.
func (g *TermGate) Exit() { g.held.Store(nil) }

// heldNow is the checkpoint path's view of the same question.
func (rp *ResolvedEventsProcessor) heldNow() bool {
	return rp.Gate != nil && rp.Gate.Held()
}

// leadershipEnabled reports whether this processor takes a lease. It is false on
// the scaffold and unit-test paths, which run the engine directly with no broker
// coordination; those behave exactly as they did before ADR-070.
func (rp *ResolvedEventsProcessor) leadershipEnabled() bool {
	return (rp.Lease != nil || rp.supervised) && rp.Gate != nil
}

// termHandle is one live leadership term: the lease, its ownership signal, the
// context every loop in the term selects on, and the renewer to join at teardown.
type termHandle struct {
	lease         *messaging.Lease
	holder        *messaging.Holder
	ctx           context.Context
	keepAliveDone <-chan struct{}
	// handoverOwed is true from an UNCLEAN acquisition until its termSlack wait has run
	// out. While it is, this term cannot vouch that the previous owner has stopped
	// writing, so endTerm must not release (see there). Written by beginTermWithWait
	// only, on the supervisor goroutine that also runs endTerm.
	handoverOwed bool
}

// resetForTerm clears everything a previous term may have left behind. This is the
// re-entry contract, and it exists because every field it touches was written for a
// component that started exactly once.
//
// 🔴 THE BUFFERS ARE THE DANGEROUS HALF. A term that ends while holding buffered
// acks and undelivered detections runs finalCheckpoint, and that checkpoint can be
// REFUSED — by a lost holder, by a broker that is down, by the very outage that
// ended the term. What is left behind is then a set of messages this replica no
// longer owns. Carrying them into the next term would ack, under a new ownership
// epoch, messages fetched under an old one — and would publish detections derived
// from a window the new term is about to replay for itself. They are dropped here,
// not flushed: the messages were never acked, so the successor (or this replica's
// own next term) redelivers and re-derives them.
//
// The channel drains are the same argument for the fact consumers: residue queued
// by the previous term's consumers describes a membership, rule set or fence set
// that the new term's catch-up and reconciles are about to read from the durable
// projections anyway, in their proper order.
//
// The readers' own fetch buffers are the same argument once more, and are covered by
// BindTerm (bindTermReaders), which discards whatever a previous term left buffered
// before the new term's first read.
func (rp *ResolvedEventsProcessor) resetForTerm() {
	rp.pendingAcks = rp.pendingAcks[:0]
	rp.pendingEvents = 0
	rp.pendingDets = rp.pendingDets[:0]
	rp.waiting.clear()
	rp.dirty = false
	rp.idleUncommitted = false
	// A message held for an unread gap belongs to the term that fetched it; it was never
	// acked, so it redelivers and the new term's replay covers its range.
	rp.gapHeld = nil
	rp.gapFailLogged = false
	rp.gapParkedSince = time.Time{}
	drain(rp.ruleUpdates)
	drain(rp.armUpdates)
	drain(rp.attrUpdates)
	drain(rp.seriesDrops)
	drain(rp.fenceUpdates)
	// These two are maps of rechecks the previous term queued but never completed.
	// They are cleared rather than drained, for the same reason: the new term's
	// reconciles read the same durable projections from scratch.
	clear(rp.armRetries)
	clear(rp.attrRetries)
	// The fact reconcile starts every term from scratch: its first tick sweeps, and the rows it
	// had seen absent under the previous term are forgotten — another leader may have repaired
	// them in between, so a deletion is confirmed by two sweeps of THIS term.
	rp.lastFactReconcile = time.Time{}
	rp.factAbsent = newAbsentSeen()
}

// drain empties a buffered channel without blocking. The loop that would have
// consumed these has already exited (readerWG is joined before a term ends), so
// nothing is racing this.
func drain[T any](ch chan T) {
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}

// runTerms is the supervisor: it owns the lease for the process lifetime and drives
// one term after another. ExecuteStart backgrounds it and returns, so this replica is
// Ready as a WARM STANDBY from the moment it starts and leads whenever the partition
// becomes free (ADR-070 decision 4a).
//
// 🔴 THE FIRST TERM USED TO BE AWAITED, AND THE THING THAT MADE THAT NECESSARY WAS THE
// PURGE RESPONDER, NOT READINESS. Its answer was gated on the per-term context, and
// awaiting the first term is what kept that context CANCELLED between terms — which
// made an eviction reaching a term-less replica fail rather than answer "no work here"
// to the tenant-purge coordinator. That is a correctness property resting on a startup
// ordering, and it is now stated directly instead: the eviction answer is gated on the
// term (errNoTermHeld). With that in place a standby can be Ready, which is
// what turns the second replica from dead weight into a takeover that skips a cold
// start.
//
// WHAT THE STANDBY DOES AND DOES NOT DO. It holds no lease, so its readers park at the
// term gate and it fetches nothing from the shared durables; it has no engine, no
// restored snapshot and no fact-projection catch-up, so its takeover still pays the
// full term build. "Warm" here means the pod is scheduled and running, the broker and
// database connections are open, and the rule registry is loaded — not that the engine is
// pre-restored. Pre-restoring on a standby would mean reading a snapshot another replica
// is actively writing.
//
// 🔴 NOTHING HERE IS MEASURED AGAINST THE STARTUP PROBE, WHICH NEVER SEES IT. The probe
// polls /readyz, which reports the auth gate and is independent of this processor — so
// a slow term build cannot fail the probe, and no probe budget bounds it. That was true
// when the start blocked and it is still true; what has changed is that a slow build no
// longer delays the tenant-purge responder or the REACT dispatcher, both of which main()
// starts after ResolvedEventsProcessor.Start returns.
//
// The other consequence of backgrounding: a first term that cannot be BUILT is no longer
// a failed ExecuteStart. It is counted by the same fuse every later term is
// (maxConsecutiveTermBuildFailures), and blowing it ends the process — the same outcome,
// reached by the path that already existed rather than by a second one.
func (rp *ResolvedEventsProcessor) runTerms() {
	for {
		if rp.supCtx.Err() != nil {
			return
		}
		handle, err := rp.beginTermWithRetry()
		if err != nil {
			if rp.supCtx.Err() == nil {
				// 🔴 END THE PROCESS, DO NOT MERELY RETURN. Nothing else here can notice
				// that leadership has stopped: /healthz reads only the liveness latch,
				// which this supervisor does not trip, /readyz reports the auth gate, and
				// neither reads this supervisor — so a bare return
				// leaves a pod that is Ready, live-healthy and detecting nothing, for
				// every tenant, until a human looks at a gauge. That is precisely the
				// silently-dead singleton that buildTerm refuses to START as, and it must
				// not be reachable a minute later just because startup went well.
				// DetectHasNoLeader then covers the window while the pod is being
				// replaced; DetectLeaderIsNotConsuming covers the state this avoids.
				rp.supCancel()
				rp.failProcess(err)
			}
			return
		}
		rp.awaitTermEnd(handle)
	}
}

// beginTermWithRetry acquires the partition and builds a term on it, retrying a
// failed BUILD until the fuse blows.
//
// The two retry policies here are different on purpose and the difference is the
// point of the whole loss table: acquisition retries forever (inside
// acquireWithBackoff), because a failure there is either a healthy cluster with a
// leader or a broker outage, and neither is this pod's fault. A term BUILD that
// keeps failing is this pod's fault — it holds the partition and detects nothing,
// which is worse than not holding it — so that one is fused.
func (rp *ResolvedEventsProcessor) beginTermWithRetry() (*termHandle, error) {
	for {
		handle, err := rp.beginTerm()
		if err == nil {
			return handle, nil
		}
		if rp.supCtx.Err() != nil {
			return nil, rp.supCtx.Err()
		}
		if errors.Is(err, errTermBuildFailed) {
			rp.termBuildFailures++
			log.Error().Err(err).Int("consecutive", rp.termBuildFailures).Str("partition", rp.partitionID()).
				Msg("DETECT term build failed; the partition was released and will be re-acquired")
			if rp.termBuildFailures >= maxConsecutiveTermBuildFailures {
				return nil, fmt.Errorf("event-processing: %d consecutive DETECT term builds failed for partition %q; "+
					"this pod holds the lease and detects nothing, so it gives up and lets a replacement take the "+
					"partition: %w", rp.termBuildFailures, rp.partitionID(), err)
			}
			continue
		}
		// Not a build failure and not shutdown: the term could not be SET UP (no
		// holder signal). The partition is already released; go round again.
		continue
	}
}

// errTermBuildFailed marks the one failure the fuse counts.
var errTermBuildFailed = errors.New("event-processing: DETECT term build failed")

// acquireWithBackoff blocks until this replica owns the partition.
//
// It retries FOREVER on both failure modes, and the two are logged differently
// because they mean opposite things to whoever is reading: ErrLeaseHeld is the
// normal answer on a healthy cluster that already has a leader, while anything else
// is the broker. Neither is fused — see maxConsecutiveTermBuildFailures.
func (rp *ResolvedEventsProcessor) acquireWithBackoff() (*messaging.Lease, bool, error) {
	backoff := acquireBackoffMin
	logged := false
	for {
		if err := rp.supCtx.Err(); err != nil {
			return nil, false, err
		}
		// The handover verdict is the acquisition's own (see PartitionLease): a release
		// read in a separate call before Acquire can be stale by the time the write lands.
		lease, err := rp.Lease.Acquire(rp.partitionID())
		if err == nil {
			return lease, lease.HandoverClean(), nil
		}
		if errors.Is(err, messaging.ErrLeaseHeld) {
			if !logged {
				log.Info().Str("partition", rp.partitionID()).
					Msg("DETECT partition is held by another replica; standing by to take it over")
				logged = true
			}
		} else {
			log.Warn().Err(err).Str("partition", rp.partitionID()).
				Msg("DETECT lease acquisition failed; retrying, because a broker outage must not evict a pod")
		}
		select {
		case <-rp.supCtx.Done():
			return nil, false, rp.supCtx.Err()
		case <-time.After(backoff):
		}
		if backoff *= 2; backoff > acquireBackoffMax {
			backoff = acquireBackoffMax
		}
	}
}

// beginTerm acquires the partition, waits out the previous owner, and builds a term.
func (rp *ResolvedEventsProcessor) beginTerm() (*termHandle, error) {
	return rp.beginTermWithWait(time.After)
}

// beginTermWithWait lets tests control the handover timer without shortening the
// production safety bound or replacing the lease's watch, renew and release path.
func (rp *ResolvedEventsProcessor) beginTermWithWait(after func(time.Duration) <-chan time.Time) (*termHandle, error) {
	lease, priorReleasedCleanly, err := rp.acquireWithBackoff()
	if err != nil {
		return nil, err
	}
	log.Info().Str("partition", rp.partitionID()).Uint64("epoch", lease.Epoch()).
		Msg("DETECT acquired the partition lease")

	// A fresh context for this term's loops, consumers and store calls.
	rp.newTermContext()
	// A root build can fail before it reaches a child. Discard every child's old
	// term residue now, so failed setup cannot flush an earlier term's detections.
	for _, w := range rp.groupWorkers {
		w.resetForTerm()
		w.engine = nil
	}
	handle := &termHandle{lease: lease, ctx: rp.pctx(), handoverOwed: !priorReleasedCleanly}

	// is_leader goes up HERE, at acquire, not after the build. See setLeader.
	rp.metrics.setLeader(true)
	for _, w := range rp.termWorkers() {
		w.metrics.setDetectLive(false)
	}

	holder, err := lease.WatchHolder(handle.ctx)
	if err != nil {
		// No holder signal means no gate, and no gate means the readers would consume
		// ungoverned. Give the partition back rather than run unguarded.
		log.Error().Err(err).Str("partition", rp.partitionID()).
			Msg("DETECT could not watch its lease key; releasing the partition and standing by")
		rp.endTerm(handle)
		return nil, err
	}
	handle.holder = holder
	rp.Gate.Enter(holder.Held)

	keepAliveDone := make(chan struct{})
	go func() {
		defer close(keepAliveDone)
		if kerr := lease.KeepAlive(handle.ctx, renewInterval); kerr != nil {
			log.Warn().Err(kerr).Str("partition", rp.partitionID()).
				Msg("DETECT lease renewal has definitively failed; ending the term")
			rp.pcancel()
		}
	}()
	handle.keepAliveDone = keepAliveDone

	// 🔴 WAIT OUT THE PREVIOUS OWNER BEFORE READING ANY STATE — unless it is PROVEN
	// there is nothing to wait for. Acquire proves the SERVER forgot the old entry,
	// not that the old OWNER noticed; see termSlack for what the wait is made of.
	//
	// 🔴 "MY ACQUIRE SUCCEEDED FIRST TRY" IS NOT THAT PROOF, and an earlier version of
	// this used it. An absent key has three causes and that test only rules out one:
	// the previous entry may have EXPIRED under an owner that is still running, which
	// is exactly the case a partitioned-but-alive replica produces and exactly the one
	// this wait exists for. Only an explicit release proves the predecessor stopped —
	// endTerm releases last, after joining every loop and flushing — and that is what
	// the lease's HandoverClean reports, for the exact release this acquisition replaced.
	//
	// So an ordinary rollout, where the departing pod released, skips the wait; a fresh
	// install pays it once for want of evidence; and every ambiguous case pays it.
	//
	// A term that ends DURING the wait still owes it: handoverOwed stays set, and endTerm
	// then leaves the entry to expire rather than releasing, so the next owner pays the
	// wait in its turn instead of inheriting a clean verdict this term never earned.
	if !priorReleasedCleanly {
		log.Info().Str("partition", rp.partitionID()).Dur("slack", termSlack).
			Msg("DETECT cannot prove the previous owner released this partition; waiting it out before reading any state")
		select {
		case <-handle.ctx.Done():
			rp.endTerm(handle)
			return nil, handle.ctx.Err()
		case <-after(termSlack):
		}
		handle.handoverOwed = false
	}

	if err := rp.buildWorkers(handle.ctx); err != nil {
		rp.endTerm(handle)
		return nil, fmt.Errorf("%w: %w", errTermBuildFailed, err)
	}
	rp.termBuildFailures = 0
	for _, w := range rp.termWorkers() {
		w.metrics.setDetectLive(true)
	}
	log.Info().Str("partition", rp.partitionID()).Msg("DETECT term is live")
	return handle, nil
}

// awaitTermEnd blocks until this term ends, then tears it down.
//
// Two independent signals, because neither can see the other's case: the watch sees
// a takeover or a delete and nothing else, and the term context sees an EXPIRED
// window (converted into a cancel by KeepAlive, since an expiry emits no watch
// event at all), a stale checkpoint, or shutdown.
func (rp *ResolvedEventsProcessor) awaitTermEnd(handle *termHandle) {
	select {
	case <-handle.holder.Lost():
		log.Warn().Str("partition", rp.partitionID()).
			Msg("DETECT lost the partition to another owner; ending the term")
	case <-handle.ctx.Done():
	}
	rp.endTerm(handle)
}

// endTerm tears one term down, and the ORDER of these steps is the whole of it.
func (rp *ResolvedEventsProcessor) endTerm(handle *termHandle) {
	// 1. Stop everything that reads or writes. Cancelling the term context unwinds
	//    the six loop goroutines and the pump; readerWG joins them, so past this
	//    point nothing is mid-persist.
	rp.pcancel()
	for _, w := range rp.termWorkers() {
		w.readerWG.Wait()
	}
	if handle.keepAliveDone != nil {
		// 2. Join the renewer BEFORE releasing. The revision CAS is NOT what this
		//    buys any more: Lease.Release serializes itself against an in-flight
		//    Renew, so the ordering holds whether or not a caller joins first. What
		//    the join buys is that no goroutine from this term outlives the term. The
		//    renewer is term-scoped, step 1 has already cancelled its context, and
		//    joining it here means nothing from this term is still running — or still
		//    logging a renewal failure against a partition someone else now owns —
		//    once the entry is released.
		<-handle.keepAliveDone
	}
	// 3. Withdraw the readers' reply-inbox interest. This is what stops a pull
	//    request buffered across a disconnect from being served after the successor
	//    takes over. It is local and works while disconnected, unlike the bind.
	for _, w := range rp.termWorkers() {
		w.unbindTermReaders()
	}
	// 4. Flush LAST, and before the release. finalCheckpoint runs on a fresh
	//    background context so the term cancel above does not stop it, and it still
	//    holds the lease here, so its holder check passes.
	//
	//    🔴 NEVER RELEASE FIRST. A released lease reads as not-held, so every clean
	//    rollout would refuse its own final checkpoint; worse, a deleted key is
	//    acquirable immediately, so the successor could Load the snapshot before this
	//    Save landed — manufacturing the stale-checkpoint exit this design says
	//    cannot happen.
	//
	//    The release WAITS FOR THE BROKER, within releaseContext's bound. A leader
	//    stopped while the broker is briefly not answering — a server restarting, a
	//    stream leader moving — used to make one attempt and leave its entry to
	//    expire, and its successor then waited for the expiry and for termSlack. A
	//    release that lands leaves the marker the successor's acquisition replaces and
	//    reports as a clean handover, so the successor skips both.
	for _, w := range rp.termWorkers() {
		w.finalCheckpoint()
		w.closeDetector()
	}
	rp.Gate.Exit()
	// Not consuming from here on, though the entry may stay ours on the server for as
	// long as the release retries — which is why is_leader stays up until after it.
	// Nothing this replica reports about the term means anything from here on (the final
	// checkpoint above was the last write to them), and it may stay a standby for a long time.
	for _, w := range rp.termWorkers() {
		w.metrics.setDetectLive(false)
		w.metrics.clearTermGauges()
	}
	// 🔴 A TERM STILL OWING ITS HANDOVER WAIT DOES NOT RELEASE. A release is the clean
	// verdict the next owner skips its own wait on, and this term cannot give it: it
	// took the partition over an unclean handover and is ending before termSlack ran
	// out, so the owner before it may still be writing. Releasing here would let the
	// next owner read state inside the very interval this term was waiting out. The
	// entry is left to EXPIRE instead (the renewer is already joined), which every
	// successor, of this release or an earlier one, reads as unclean and waits out.
	//
	// The cost is the successor's: it waits for the entry to expire (up to one lease TTL)
	// and then for termSlack, instead of taking over at once. It is paid only by a term
	// stopped within termSlack of an unclean acquisition. This term's own stop is quicker,
	// since withholding makes no round trip.
	if handle.handoverOwed {
		handle.lease.Withhold()
		log.Info().Str("partition", rp.partitionID()).
			Msg("DETECT term ended before its wait for an unclean previous owner ran out; leaving its lease " +
				"entry to expire instead of releasing it, so the next leader waits that owner out as well")
	} else {
		rp.releaseLease(handle.lease)
	}
	rp.metrics.setLeader(false)
	// 5. The rule-health counters, AFTER the release: a health projection must not hold the
	//    partition from its successor. A graceful stop flushes within its budget; a lost
	//    term discards. Either way the worker is joined here, before another term can start.
	for _, w := range rp.termWorkers() {
		w.stopRuleHealth(rp.stopBegun != nil && rp.stopBegun.Err() != nil, context.Background())
	}
}

// releaseLease is endTerm's release of a term that owes no handover wait, within
// releaseContext's bound. Every outcome is informational: our own hold is relinquished
// regardless, and an entry the release did not reach ages out.
func (rp *ResolvedEventsProcessor) releaseLease(lease *messaging.Lease) {
	ctx, cancel := rp.releaseContext()
	err := lease.ReleaseWithin(ctx)
	cancel()
	switch {
	case err == nil:
	case errors.Is(err, messaging.ErrNotHolder):
		// Informational, like the case below: our own hold is relinquished regardless.
		// It also covers a release that DID land and lost its reply — the retry then
		// finds nothing of ours — so the message must not read as a failure.
		log.Info().Err(err).Str("partition", rp.partitionID()).
			Msg("DETECT found no lease entry of its own left to release (an earlier attempt may already have " +
				"released it, or it expired), or its validity window closed before the broker answered")
	default:
		// A release that never landed leaves the entry to age out — the crash-path
		// handover, no corruption.
		log.Warn().Err(err).Str("partition", rp.partitionID()).
			Msg("DETECT could not release its lease before its shutdown deadline; the entry will expire and " +
				"the next leader then waits out its handover period")
	}
}

// bindTermReaders attaches every durable this term consumes.
//
// 🔴 THE BIND IS AT TERM START AND THE UNBIND IS AT TERM END, AND THE ASYMMETRY IS
// THE POINT. Binding makes three JetStream API calls, so doing it at term END means
// doing it during exactly the outage that ended the term: each call times out, the
// bind fails, and the reader is left holding a CLOSED subscription. The next term's
// first fetch then reports ErrSubscriptionClosed, which the reader maps to io.EOF,
// which every one of the six loops treats as shutdown — a term that builds cleanly,
// reports is_leader=1 and detect_live=1, and reads nothing. Here, that same failure
// is a term-build failure that the fuse can see.
func (rp *ResolvedEventsProcessor) bindTermReaders() error {
	for _, r := range rp.termReaders() {
		if err := r.BindTerm(); err != nil {
			return err
		}
	}
	return nil
}

func (rp *ResolvedEventsProcessor) unbindTermReaders() {
	for _, r := range rp.termReaders() {
		if err := r.UnbindTerm(); err != nil {
			log.Warn().Err(err).Msg("DETECT could not unbind a durable at term end")
		}
	}
}

// termReaders is every reader whose consumption belongs to a term. A reader that
// does not implement TermBoundReader (the unit-test fakes) is skipped, which is what
// keeps the unleased path identical to what it was.
func (rp *ResolvedEventsProcessor) termReaders() []messaging.TermBoundReader {
	candidates := []messaging.MessageReader{
		rp.ResolvedEventsReader, rp.RuleUpdatesReader, rp.RosterReader,
		rp.EntityDeletedReader, rp.AttributeReader, rp.FenceSetReader,
	}
	bound := make([]messaging.TermBoundReader, 0, len(candidates))
	for _, c := range candidates {
		if c == nil {
			continue
		}
		if tb, ok := c.(messaging.TermBoundReader); ok {
			bound = append(bound, tb)
		}
	}
	return bound
}

// failProcess ends the process with a non-zero status.
//
// It runs on a goroutine in supWG, which the teardown's ExecuteStop waits on; that is safe
// because Microservice.FailNow returns at once and runs the teardown on its own goroutine.
// A nil Microservice is FailNow's to report.
func (rp *ResolvedEventsProcessor) failProcess(err error) {
	rp.Microservice.FailNow(fmt.Errorf("event-processing: DETECT leadership has stopped for partition %q and cannot resume; "+
		"this pod holds no partition and detects nothing, so it exits to be replaced: %w", rp.partitionID(), err))
}
