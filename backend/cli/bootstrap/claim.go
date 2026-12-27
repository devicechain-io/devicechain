// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/user"
	"sync"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"

	"github.com/devicechain-io/dcctl/operator"
)

// The claim is the lock one dcctl run holds while it mutates a cluster.
//
// WHY A LEASE AND NOT A FIELD ON THE INSTANCE. The operator writes
// status.conditions on that object. A controller-runtime Status().Update() is a
// PUT of the WHOLE subresource carrying the resourceVersion it read, so the
// collision is not a silent overwrite — a stale writer gets a Conflict. The real
// cost is quieter: each writer serialises its own typed struct, so a field the
// other declares and this one does not is dropped on the round trip. Two writers
// with two views of one subresource lose exactly what they disagree about, which
// here would be the liveness signal a reclaim decision is made from. Server-side
// apply with distinct field managers arbitrates that correctly, but only by
// binding every future status writer to SSA to solve a problem that does not have
// to exist. A separate object has one writer by construction.
//
// 🔴 WHY THE LOCK IS PER-CLUSTER AND NOT PER-INSTANCE, WHICH IS THE PART THAT IS
// EASY TO GET WRONG. The obvious design gives each instance its own Lease, and it
// locks the wrong thing. A cluster now holds any number of instances, and most of
// what they are built ON is still a cluster singleton: the shared relational store
// in dc-system, into which every bootstrap creates its own login and database; the
// install record that says how this cluster was prepared; the cluster-scoped
// Instance declarations that step 4 lists to ask what the others hold; and the
// cluster prerequisites `dcctl install` applied (cnpg-system, cert-manager, the
// monitoring stack, the operator Deployment). Two runs holding two different
// per-instance Leases are both "legal" and still race on all of it, because the
// resources they contend for have no instance in their names. The instance id is
// recorded on the Lease so the refusal can say WHICH instance holds it, but it is
// not the key.
//
// 🔑 What this lock does NOT do, and must not be read as doing: it enforces "one
// dcctl run at a time on this cluster", which is a different claim from anything
// about how many instances a cluster may hold. It holds several — the per-instance
// isolation that makes that safe is namespaces, logins and databases, none of
// which is this Lease's business.
//
// WHY IT HAS TO WORK NOW. The OpenTofu state backend is still local (see
// instanceStateDir), so the state lock that will eventually block a concurrent
// apply does not exist yet, and a design leaning on it would be a lock arriving
// several releases after the races it is meant to stop.
const (
	// claimLeaseName is the single Lease every dcctl run contends for. See above:
	// the contended resources are cluster-scoped, so the lock is too.
	claimLeaseName = "dcctl"

	// claimLeaseDuration is how long a Lease stays valid after its last renewal.
	claimLeaseDuration = 60 * time.Second

	// claimRenewInterval is how often the holder renews, and therefore also how
	// often it notices it has been reclaimed.
	//
	// The 6:1 ratio against claimLeaseDuration is the point of both numbers. A
	// ratio near 1:1 makes one slow API call indistinguishable from a dead
	// process, which is the misreading this whole mechanism exists to avoid.
	claimRenewInterval = 10 * time.Second

	// annotationClaimInstance records which instance the holder is working on.
	// Reporting only — the lock is not keyed by it.
	annotationClaimInstance  = "core.devicechain.io/instance"
	annotationClaimOperation = "core.devicechain.io/claim-operation"
	observerClaimOperation   = "fleet-observer"
)

// ErrClaimLost is what a fenced run reports once the claim is no longer its own.
var ErrClaimLost = errors.New("this cluster was reclaimed by another operator")

// Claim is a held Lease plus the goroutine renewing it.
type Claim struct {
	instance string
	ns       string
	holder   string
	client   kubernetes.Interface

	stop     chan struct{}
	stopOnce sync.Once
	done     chan struct{}

	mu           sync.Mutex
	lost         error
	cancelOnLoss context.CancelFunc
	lastHeld     time.Time
	checkCluster func(context.Context) error
}

// Holder reports the identity this run wrote into the Lease.
func (c *Claim) Holder() string { return c.holder }

// newHolderIdentity builds the string a second operator reads when told the
// cluster is taken. It names a person, a machine and a process, because all three
// are things they can go and check — and it ends in a nonce, which is the part
// the protocol uses rather than the part a human reads.
//
// The nonce is what makes a reclaim detectable. Without it, a process that was
// reclaimed and then re-acquired by the same user on the same host with a
// recycled pid would compare equal to itself and carry on applying.
func newHolderIdentity() (string, error) {
	name := "unknown"
	if u, err := user.Current(); err == nil && u.Username != "" {
		name = u.Username
	}
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "unknown"
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		// Fail loudly. A holder identity that is not unique is not a holder
		// identity, and every safety property here is built on this string.
		return "", fmt.Errorf("generating a claim nonce: %w", err)
	}
	return fmt.Sprintf("%s@%s/%d/%s", name, host, os.Getpid(), hex.EncodeToString(b[:])), nil
}

// 🔴 THE LOCK LIVES IN THE OPERATOR'S NAMESPACE, which is read from the rendered
// overlay and never written down as a constant — see operator.Namespace for why.
//
// 🔴 That namespace is SHARED with the operator and is never in destroy's deletion
// set. Deleting it would delete the Lease of whichever run is holding it,
// including destroy's own.

// ClaimHeldError is the refusal a second operator meets. It carries the facts a
// human needs in order to decide what to do, because "the cluster is locked"
// without a holder and an age is an instruction to guess.
//
// 🔴 IT DOES NOT ASSERT THAT THE HOLDER IS DEAD, and the wording matters as much
// as the mechanism. renewTime was written by another machine's clock and is being
// read by this one; a stale-looking timestamp is evidence, not a verdict. Deciding
// the holder is really gone is Reclaim's job, and it uses a test that does not
// depend on the two clocks agreeing.
type ClaimHeldError struct {
	Instance string
	Holder   string
	// KubeContext is named in the refusal because the operator being refused is
	// often the one on the OTHER machine, who has no local record of this instance
	// and therefore needs to pass it explicitly to every verb that acts on it.
	KubeContext string
	Renewed     time.Time
	// LooksStale is a skew-dependent hint. Takeover needs a full observation window.
	LooksStale bool
	observer   bool
}

func (e *ClaimHeldError) Error() string {
	ago := "at an unknown time"
	if !e.Renewed.IsZero() {
		ago = fmt.Sprintf("%s ago", time.Since(e.Renewed).Round(time.Second))
	}
	what := "this cluster"
	if e.Instance != "" {
		what = fmt.Sprintf("this cluster (working on instance %q)", e.Instance)
	}
	if e.LooksStale {
		reclaim := "`dcctl instances reclaim` (pass --kube-context explicitly for context " + operatorValue(e.KubeContext) + ")"
		if pasteSafeWord(e.KubeContext) {
			reclaim = "`dcctl instances reclaim --kube-context " + e.KubeContext + "`"
		}
		msg := fmt.Sprintf(
			"%s is claimed by %s, which last renewed %s — by this machine's clock that looks stale, "+
				"but a clock that disagrees looks the same. If that process is genuinely gone, "+
				"take the claim with %s, which checks properly "+
				"before it steals",
			what, operatorValue(e.Holder), ago, reclaim)
		// What THIS machine can add: a holder that is a process here which is no longer
		// running is the killed-run case, and worth saying. Evidence only — the claim is
		// still taken by the explicit reclaim, never implicitly, and the reclaim still
		// asks for the identity to be typed back, so it is printed to copy from.
		if pid, gone := holderIsGoneFromThisMachine(e.Holder); gone {
			msg += fmt.Sprintf(".\n  The holder is process %d on this machine, which is no longer running."+
				"\n  Reclaim asks for the holder identity to be typed back; it is:\n\n    %s",
				pid, operatorValue(e.Holder))
		}
		if e.observer {
			msg += ". For a fleet observer claim you can also rerun dcctl fleet-manager install or uninstall"
		}
		return msg
	}
	return fmt.Sprintf(
		"%s is being worked on by %s, which renewed %s; wait for it to finish rather than "+
			"running a second apply against the same cluster",
		what, operatorValue(e.Holder), ago)
}

// AcquireClaim takes the cluster lock for the duration of this run.
//
// Create is the whole of the mutual exclusion: two dcctls racing here produce one
// success and one AlreadyExists, decided by the API server. Everything after that
// is about reporting the refusal usefully, not about deciding it.
//
// Other operations use explicit reclaim. Observer commands may also take over
// abandoned claims marked as observer operations.
func AcquireClaim(ctx context.Context, client kubernetes.Interface, ns, instance, kubeContext string) (*Claim, error) {
	return acquireClaim(ctx, client, ns, instance, kubeContext, nil, nil)
}

func acquireClaim(ctx context.Context, client kubernetes.Interface, ns, instance, kubeContext string,
	checkCluster func(context.Context) error, observerWait func(context.Context, time.Duration) error) (*Claim, error) {
	holder, err := newHolderIdentity()
	if err != nil {
		return nil, err
	}
	secs := int32(claimLeaseDuration / time.Second)
	now := metav1.NewMicroTime(time.Now())
	annotations := map[string]string{annotationClaimInstance: instance}
	if observerWait != nil {
		annotations[annotationClaimOperation] = observerClaimOperation
	}

	if checkCluster != nil {
		if err := checkCluster(ctx); err != nil {
			return nil, err
		}
	}
	_, err = client.CoordinationV1().Leases(ns).Create(ctx, &coordinationv1.Lease{
		ObjectMeta: metav1.ObjectMeta{
			Name:        claimLeaseName,
			Namespace:   ns,
			Annotations: annotations,
		},
		Spec: coordinationv1.LeaseSpec{
			HolderIdentity:       &holder,
			LeaseDurationSeconds: &secs,
			AcquireTime:          &now,
			RenewTime:            &now,
		},
	}, metav1.CreateOptions{})
	if err == nil {
		return startClaim(client, ns, instance, holder, checkCluster), nil
	}
	if apierrors.IsForbidden(err) {
		// 🔴 SURFACE THE API SERVER'S OWN SENTENCE, UNWRAPPED. dcctl acts as the
		// person running it, and on a cluster somebody else administers that person
		// may simply not hold `create leases` here. Wrapping that in "could not take
		// the cluster lock" turns a precise, actionable message — which verb, which
		// resource, which namespace, which user — into one that reads like an
		// outage. This is invisible on a local cluster, where the operator is
		// cluster-admin, and is exactly the case an adopted cluster produces.
		return nil, fmt.Errorf("this account cannot take the cluster lock: %w.\n"+
			"  dcctl needs get/create/update/delete on leases.coordination.k8s.io in namespace %q, "+
			"and get/create/update on instances.core.devicechain.io cluster-wide", err, ns)
	}
	if !apierrors.IsAlreadyExists(err) {
		return nil, fmt.Errorf("taking the cluster lock: %w", err)
	}

	existing, gerr := client.CoordinationV1().Leases(ns).Get(ctx, claimLeaseName, metav1.GetOptions{})
	if gerr != nil {
		if apierrors.IsNotFound(gerr) {
			// Released between our Create and our Get. Say so rather than looping:
			// a retry here is how two appliers are produced out of one honest race.
			return nil, errors.New("the cluster lock was released while we were reading it; run the same command again")
		}
		return nil, fmt.Errorf("reading the cluster lock: %w", gerr)
	}
	held := heldError(existing, kubeContext)
	if observerWait == nil || !held.observer || !held.LooksStale {
		return nil, held
	}
	abandoned, watched, err := confirmAbandoned(ctx, client, ns, observerWait)
	if err != nil {
		return nil, fmt.Errorf("checking the fleet observer claim: %w", err)
	}
	if !abandoned || watched.UID != existing.UID || ptrString(watched.Spec.HolderIdentity) != held.Holder ||
		watched.Annotations[annotationClaimOperation] != observerClaimOperation {
		return nil, held
	}
	transferClaim(watched, holder)
	if _, err := client.CoordinationV1().Leases(ns).Update(ctx, watched, metav1.UpdateOptions{}); err != nil {
		return nil, fmt.Errorf("taking over the fleet observer claim: %w", err)
	}
	return startClaim(client, ns, instance, holder, checkCluster), nil
}

func heldError(l *coordinationv1.Lease, kubeContext string) *ClaimHeldError {
	e := &ClaimHeldError{
		KubeContext: kubeContext,
		Holder:      ptrString(l.Spec.HolderIdentity),
		Instance:    l.Annotations[annotationClaimInstance],
		LooksStale:  looksStale(l, time.Now()),
		observer:    l.Annotations[annotationClaimOperation] == observerClaimOperation,
	}
	if l.Spec.RenewTime != nil {
		e.Renewed = l.Spec.RenewTime.Time
	}
	return e
}

// looksStale is a cheap hint for what to say and whether to start watching a lease.
//
// 🔴 It compares a timestamp written by another machine's clock against this
// one's, so it is wrong by exactly the skew between them — and the dangerous
// direction is the one that calls a live holder dead. Takeover requires independent evidence.
// confirmAbandoned is what decides.
func looksStale(l *coordinationv1.Lease, now time.Time) bool {
	if l.Spec.RenewTime == nil {
		return true
	}
	d := claimLeaseDuration
	if l.Spec.LeaseDurationSeconds != nil && *l.Spec.LeaseDurationSeconds > 0 {
		d = time.Duration(*l.Spec.LeaseDurationSeconds) * time.Second
	}
	return now.After(l.Spec.RenewTime.Add(d))
}

func ptrString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// confirmAbandoned decides whether the holder of the Lease is really gone.
//
// 🔴 THE TEST IS THAT THE OBJECT DID NOT CHANGE OVER A WINDOW THIS MACHINE TIMED,
// and every word of that is load-bearing. It reads resourceVersion — assigned by
// the API server, bumped by any write — and re-reads it a full claimLeaseDuration
// later, measured on the OBSERVER's clock. A live holder renews six times inside
// that window, so an unchanged resourceVersion means no renewal reached the API
// server at all.
//
// Nothing here compares two machines' clocks. renewTime is written by the holder
// and read by the reclaimer, so any comparison between them is wrong by the skew
// between the two, and the dangerous direction — declaring a live holder dead —
// is the one a laptop with a drifting clock produces for free. That is why the
// cheap check cannot decide a takeover. This observation is required.
//
// It is still not a proof of death: a process stopped (SIGSTOP, a closed lid, a
// suspended VM) for longer than the window also fails to renew. Nothing a second
// machine can observe distinguishes those two, which is precisely why a reclaim is
// explicit, typed, and fenced rather than automatic.
func confirmAbandoned(ctx context.Context, client kubernetes.Interface, ns string, sleep func(context.Context, time.Duration) error) (abandoned bool, l *coordinationv1.Lease, err error) {
	return leaseAbandoned(ctx, client, ns, claimLeaseName, claimLeaseDuration, sleep)
}

// leaseAbandoned is confirmAbandoned for any lease: whether nothing wrote it for a whole window.
func leaseAbandoned(ctx context.Context, client kubernetes.Interface, ns, name string, window time.Duration, sleep func(context.Context, time.Duration) error) (abandoned bool, l *coordinationv1.Lease, err error) {
	leases := client.CoordinationV1().Leases(ns)
	first, err := leases.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil, nil
		}
		return false, nil, err
	}

	if err := sleep(ctx, window); err != nil {
		return false, first, err
	}

	second, err := leases.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			// The holder exited while we watched and deleted its own Lease. The
			// lock is FREE, which is a different answer from "may be stolen" and
			// leads the caller somewhere different.
			return false, nil, nil
		}
		return false, first, err
	}
	if second.ResourceVersion != first.ResourceVersion {
		return false, second, nil
	}
	return true, second, nil
}

// sleepCtx waits, or returns early if the caller gave up.
func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func newClaim(client kubernetes.Interface, ns, instance, holder string) *Claim {
	return startClaim(client, ns, instance, holder, nil)
}

func startClaim(client kubernetes.Interface, ns, instance, holder string, checkCluster func(context.Context) error) *Claim {
	c := &Claim{
		instance:     instance,
		ns:           ns,
		holder:       holder,
		client:       client,
		stop:         make(chan struct{}),
		done:         make(chan struct{}),
		lastHeld:     time.Now(),
		checkCluster: checkCluster,
	}
	go c.renewLoop()
	return c
}

// renewLoop keeps the Lease alive and — the part that matters — notices when it
// has stopped being ours.
func (c *Claim) renewLoop() {
	defer close(c.done)
	t := time.NewTicker(claimRenewInterval)
	defer t.Stop()
	for {
		select {
		case <-c.stop:
			return
		case <-t.C:
			if lost := c.renewOnce(); lost != nil {
				c.setLost(lost)
				return
			}
		}
	}
}

// renewOnce re-reads the Lease, checks it is still ours, and extends it. A nil
// return means "carry on", which is not the same as "renewed".
//
// The read is not redundant with the write. It is the fence: a reclaim writes a
// new holder identity, and this comparison is how the original process finds out,
// at most one renewal interval later. Without it a reclaimed process would carry
// on applying, which turns the reclaim into the very thing it was meant to prevent.
//
// 🔴 A RUN THAT CANNOT RENEW FOR A FULL LEASE DURATION DECLARES ITSELF LOST, and
// that symmetry is the point. The reclaimer's test is "nothing changed for a lease
// duration on MY clock"; this is the same window on the holder's own clock. Without
// it, a holder partitioned from the API server keeps applying with total confidence
// while a reclaimer correctly and honestly concludes it is gone — the one
// interleaving where both sides follow the rules and both are wrong.
func (c *Claim) renewOnce() error {
	return c.renew(context.Background(), false)
}

// renew can require a successful update rather than tolerating failures within the lease window.
func (c *Claim) renew(ctx context.Context, requireUpdate bool) error {
	ctx, cancel := context.WithTimeout(ctx, claimRenewInterval)
	defer cancel()

	leases := c.client.CoordinationV1().Leases(c.ns)
	cur, err := leases.Get(ctx, claimLeaseName, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			// Deleted out from under us. Never recreate it: a holder that
			// recreates its own Lease on NotFound is a second holder the moment
			// somebody else has already taken it.
			return fmt.Errorf("%w: the cluster lock was deleted", ErrClaimLost)
		}
		if requireUpdate {
			return err
		}
		return c.staleness()
	}
	if got := ptrString(cur.Spec.HolderIdentity); got != c.holder {
		return fmt.Errorf("%w: it is now held by %s", ErrClaimLost, got)
	}

	now := metav1.NewMicroTime(time.Now())
	cur.Spec.RenewTime = &now
	// Update, carrying the resourceVersion the Get returned — never Patch. A Patch
	// would write our holder identity over whatever is there, so a reclaimed
	// process would silently steal the lock BACK from the operator who took it.
	if c.checkCluster != nil {
		if err := c.checkCluster(ctx); err != nil {
			return err
		}
	}
	if _, err := leases.Update(ctx, cur, metav1.UpdateOptions{}); err != nil {
		if requireUpdate {
			return err
		}
		return c.staleness()
	}

	c.mu.Lock()
	c.lastHeld = time.Now()
	c.mu.Unlock()
	return nil
}

// staleness reports lost once this run has gone a full lease duration with no
// successful renewal, and nil before that — so a few failures in a row are
// survivable, which is what the 6:1 interval ratio is for.
func (c *Claim) staleness() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if since := time.Since(c.lastHeld); since > claimLeaseDuration {
		return fmt.Errorf("%w: this run has not renewed the cluster lock for %s, so another operator "+
			"may already have reclaimed it", ErrClaimLost, since.Round(time.Second))
	}
	return nil
}

func (c *Claim) setLost(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lost == nil {
		c.lost = err
		if c.cancelOnLoss != nil {
			c.cancelOnLoss()
		}
	}
}

// Bind the install's database work even if renewal lost the lease just
// before registration. Release has its own detached context.
func (c *Claim) cancelWorkOnLoss(cancel context.CancelFunc) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cancelOnLoss = cancel
	if c.lost != nil {
		cancel()
	}
}

// CheckHeld is the fence, and it runs at every step boundary.
//
// 🔴 IT ASKS THE API SERVER RATHER THAN READING A FLAG. The renewal goroutine sets
// that flag on a 10s ticker, and a step can finish and the next one begin inside
// that window — so a cached answer can be a full interval out of date at exactly
// the moment it is consulted.
//
// The cost is one extra GET per step boundary after the claim is taken, which is
// a handful per run — not a trade worth making for a possibly-stale answer.
//
// A transient API failure falls back to what the renewal loop knows. That is
// deliberate in both directions: it does not abort a healthy run over one failed
// call, and it cannot mask a genuine loss, because a run that has been unable to
// renew for a full lease duration has already declared itself lost (staleness).
//
// 🔑 WHAT IT CANNOT DO is stop a step already in flight. The bound on the exposure
// is the remainder of the CURRENT STEP — see Pipeline.Run, where the honest size
// of that window is written down rather than rounded off to the renewal interval.
func (c *Claim) CheckHeld(ctx context.Context) error {
	if cached := c.cachedLoss(); cached != nil {
		return cached
	}
	cur, err := c.client.CoordinationV1().Leases(c.ns).Get(ctx, claimLeaseName, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			lost := fmt.Errorf("%w: the cluster lock was deleted", ErrClaimLost)
			c.setLost(lost)
			return lost
		}
		return c.cachedLoss()
	}
	if got := ptrString(cur.Spec.HolderIdentity); got != c.holder {
		lost := fmt.Errorf("%w: it is now held by %s", ErrClaimLost, got)
		c.setLost(lost)
		return lost
	}
	return nil
}

// ConfirmHeld is CheckHeld without the fallback: an API server that does not answer is an
// error, not "carry on". CheckHeld's fallback suits a step boundary, where aborting a healthy run
// over one failed GET costs more than the bounded staleness it accepts; a read-only command that
// is about to report a verdict as judged under the lease has nothing to lose by asking again,
// and must not claim a lease it could not confirm.
func (c *Claim) ConfirmHeld(ctx context.Context) error {
	if cached := c.cachedLoss(); cached != nil {
		return cached
	}
	cur, err := c.client.CoordinationV1().Leases(c.ns).Get(ctx, claimLeaseName, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			lost := fmt.Errorf("%w: the cluster lock was deleted", ErrClaimLost)
			c.setLost(lost)
			return lost
		}
		return fmt.Errorf("confirming this run still holds the cluster lock: %w", err)
	}
	if got := ptrString(cur.Spec.HolderIdentity); got != c.holder {
		lost := fmt.Errorf("%w: it is now held by %s", ErrClaimLost, got)
		c.setLost(lost)
		return lost
	}
	// Still named as the holder is not enough: a run that has not renewed for a full lease
	// duration is reclaimable by anyone who has watched the Lease that long, whether or not
	// its own renewal goroutine has got round to saying so (its latest attempt may still be
	// in flight). The window is this run's own clock, as staleness reads it.
	if stale := c.staleness(); stale != nil {
		c.setLost(stale)
		return stale
	}
	// 🔴 THE MONOTONIC CLOCK DOES NOT ALWAYS COUNT A SLEEP. time.Since reads the process's
	// monotonic clock, which on some platforms stops while the machine is suspended, so a run
	// that slept through several lease durations can still look freshly renewed to staleness
	// above while a second operator has long since reclaimed the Lease. The Lease's own
	// renewTime was written by THIS run, on THIS machine's wall clock (the holder matched
	// above), so reading it back against this machine's wall clock compares one clock with
	// itself, which the cross-machine rule at the top of this file does not forbid.
	if rt := cur.Spec.RenewTime; rt != nil && time.Now().Round(0).Sub(rt.Time) > claimLeaseDuration {
		// 🔴 A WALL CLOCK THAT STEPPED FORWARD, OR A READ THAT RETURNED AN OLDER RENEWAL, LOOKS THE SAME
		// AS A SLEEP, AND LOSS IS LATCHED FOR GOOD. So the suspicion is settled with evidence: a
		// renewal that carries the resourceVersion just read succeeds only if nobody has written
		// the Lease since, i.e. nobody reclaimed it. Only a renewal that fails is a loss.
		rerr := c.renewOnce()
		if rerr == nil {
			// renewOnce tolerates a failed write while the monotonic clock is fresh, so a conflict
			// from a reclaim between its read and its update looks like success. Proof is read back:
			// still this run's holder identity, and renewed just now.
			back, gerr := c.client.CoordinationV1().Leases(c.ns).Get(ctx, claimLeaseName, metav1.GetOptions{})
			switch {
			case gerr != nil:
				rerr = gerr
			case ptrString(back.Spec.HolderIdentity) != c.holder:
				rerr = fmt.Errorf("it is now held by %s", ptrString(back.Spec.HolderIdentity))
			case back.Spec.RenewTime == nil || time.Now().Round(0).Sub(back.Spec.RenewTime.Time) > claimLeaseDuration:
				rerr = errors.New("the renewal was not acknowledged")
			}
		}
		if rerr != nil {
			lost := fmt.Errorf("%w: the cluster lock was last renewed %s ago by this machine's own clock and "+
				"could not be renewed now (%v), so another operator may already have reclaimed it", ErrClaimLost,
				time.Now().Round(0).Sub(rt.Time).Round(time.Second), rerr)
			c.setLost(lost)
			return lost
		}
	}
	return nil
}

// ConfirmHeldFor is ConfirmHeld for a write that starts now and may take up to window. Being
// confirmed is not enough when the last renewal is old: the lease can expire, and a successor
// reclaim it, inside the write. So the lease must outlast the window by BOTH clocks this run
// can read: its own monotonic one (lastHeld) and the Lease's renewTime on its own wall clock,
// which keeps counting while a machine is suspended and the monotonic clock may not (see
// ConfirmHeld). When either falls short it renews once and asks again; a renewal that does not
// land refuses the write rather than running it on an expiring lease.
func (c *Claim) ConfirmHeldFor(ctx context.Context, window time.Duration) error {
	if err := c.ConfirmHeld(ctx); err != nil {
		return err
	}
	if c.outlasts(ctx, window) == nil {
		return nil
	}
	if err := c.renewOnce(); err != nil {
		return err
	}
	if err := c.ConfirmHeld(ctx); err != nil {
		return err
	}
	return c.outlasts(ctx, window)
}

// outlasts reports whether the lease still has window left by both clocks.
func (c *Claim) outlasts(ctx context.Context, window time.Duration) error {
	short := func(age time.Duration, clock string) error {
		return fmt.Errorf("the cluster lock was last renewed %s ago by %s and could not be renewed now, so it "+
			"may expire inside a write of up to %s; nothing was written, try again", age.Round(time.Second), clock, window)
	}
	if age := c.heldFor(); age+window > claimLeaseDuration {
		return short(age, "this run's own clock")
	}
	cur, err := c.client.CoordinationV1().Leases(c.ns).Get(ctx, claimLeaseName, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("confirming this run still holds the cluster lock: %w", err)
	}
	if got := ptrString(cur.Spec.HolderIdentity); got != c.holder {
		lost := fmt.Errorf("%w: it is now held by %s", ErrClaimLost, got)
		c.setLost(lost)
		return lost
	}
	if cur.Spec.RenewTime == nil {
		return errors.New("the cluster lock carries no renewal time, so how long it has left cannot be told")
	}
	if age := time.Now().Round(0).Sub(cur.Spec.RenewTime.Time); age+window > claimLeaseDuration {
		return short(age, "the lock's own renewal time")
	}
	return nil
}

// heldFor is how long ago this run last renewed the lease, by its own monotonic clock.
func (c *Claim) heldFor() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Since(c.lastHeld)
}

func (c *Claim) cachedLoss() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lost
}

// Lost reports whether this run has already been fenced. Callers use it to stay
// silent: a fenced run must not write anything further to the cluster, the phase
// annotation included, because the object it would be writing to now belongs to
// whoever reclaimed it.
func (c *Claim) Lost() bool { return c.cachedLoss() != nil }

// Release gives the claim up.
//
// The Lease is DELETED rather than left to expire, because a CLI that has exited
// holds nothing. Leaving it behind would send the next run — most often the same
// operator retrying — down the reclaim path, which costs a full lease duration of
// waiting and a typed confirmation, to answer a question the exiting process
// already knew the answer to.
//
// A Lease that is no longer ours is left exactly where it is. Deleting it would
// destroy the claim of whoever reclaimed it, which is the one thing a losing
// process must never do on its way out.
func (c *Claim) Release(ctx context.Context) {
	_ = c.ReleaseChecked(ctx)
}

// ReleaseChecked is Release for a caller that must not report anything over a lease it could
// not give back. It answers nil when the lease is gone or belongs to someone else (both are
// "this run holds nothing"), and an error when the API server would not say, or refused the
// delete: that lease is still on the cluster in this run's name.
func (c *Claim) ReleaseChecked(ctx context.Context) error {
	_, err := c.release(ctx)
	return err
}

// errClaimNotHeld is a release that found the lease already gone or held by someone else.
var errClaimNotHeld = errors.New("the cluster lock was already gone or held by another run")

// ReleaseHeld is ReleaseChecked for a caller whose result is only true if the lease was its own to
// the end: giving back a lease this run no longer held is an error too. Lost cannot answer that,
// because the renewal loop may not have looked since.
func (c *Claim) ReleaseHeld(ctx context.Context) error {
	held, err := c.release(ctx)
	if err == nil && (!held || c.Lost()) {
		return errClaimNotHeld
	}
	return err
}

func (c *Claim) stopRenewing() {
	c.stopOnce.Do(func() { close(c.stop) })
	<-c.done
}

// release reports whether this run still held the lease when it gave it back.
func (c *Claim) release(ctx context.Context) (held bool, err error) {
	c.stopRenewing()

	// 🔴 DETACHED FROM THE CALLER'S CANCELLATION, AND DONE HERE SO EVERY CALLER
	// GETS IT. Ctrl+C is the case where giving the lock back matters most, and it
	// is also the case where the caller's context is already dead — so a Release
	// that inherited it would fail its first Get and return having deleted
	// nothing, stranding the lock for a full lease duration plus a typed
	// confirmation to recover from a keystroke. Two of the three call sites passed
	// the run context and would have done exactly that.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()

	leases := c.client.CoordinationV1().Leases(c.ns)
	// A Conflict means the Lease changed between the read and the delete. That may be a
	// reclaim (no longer ours: left alone) or anything else that writes it, an annotation say,
	// with this run still the holder: so it is read again and the delete retried, a few times.
	for range releaseAttempts {
		cur, err := leases.Get(ctx, claimLeaseName, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("reading the cluster lock to give it back: %w", err)
		}
		if ptrString(cur.Spec.HolderIdentity) != c.holder {
			return false, nil
		}
		uid := cur.UID
		rv := cur.ResourceVersion
		if c.checkCluster != nil {
			if err := c.checkCluster(ctx); err != nil {
				return false, err
			}
		}
		err = leases.Delete(ctx, claimLeaseName, metav1.DeleteOptions{
			Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &rv},
		})
		switch {
		case err == nil:
			return true, nil
		case apierrors.IsNotFound(err):
			return false, nil
		case apierrors.IsConflict(err):
			continue
		default:
			return false, fmt.Errorf("deleting the cluster lock %s/%s: %w", c.ns, claimLeaseName, err)
		}
	}
	return false, fmt.Errorf("the cluster lock %s/%s kept changing while this run, still its holder, tried to delete it", c.ns, claimLeaseName)
}

// ReleaseSaying gives the lock back like Release, but a lock that could not be given back is
// said, with the remedy, instead of being left on the cluster in silence: the next run is refused
// by it, and the operator who is refused has no way to know this run could not delete it.
func (c *Claim) ReleaseSaying(ctx context.Context, say func(format string, args ...any)) {
	if err := c.ReleaseChecked(ctx); err != nil {
		say("warning: this run could not give the cluster lock back (%v). The next run will be refused by "+
			"it until it is reclaimed: run `dcctl instances reclaim` once this process has ended", err)
	}
}

// releaseAttempts bounds ReleaseChecked's read-and-delete retries after a Conflict.
const releaseAttempts = 5

// Reclaim takes an abandoned cluster lock for a new holder.
//
// It refuses unless confirmAbandoned says nothing has touched the Lease for a full
// lease duration, and it writes a fresh nonce so the previous holder's own renewal
// loop discovers the loss within one interval. The Update carries the
// resourceVersion from the confirming read, so a holder that wakes up and renews
// between the confirmation and the steal wins — the reclaim fails with a Conflict
// instead of silently overwriting a live claim.
//
// confirmed is the Lease the operator was shown and typed the holder of. The reclaim
// takes only that Lease from that holder: one that was released and taken by somebody
// else before the window was watched is refused, however abandoned it then looks,
// because nobody confirmed its holder was gone.
func Reclaim(ctx context.Context, client kubernetes.Interface, ns, kubeContext string, confirmed *coordinationv1.Lease) (*Claim, error) {
	dyn, _, _, err := executorClients(kubeContext)
	if err != nil {
		return nil, err
	}
	return reclaim(ctx, client, dyn, ns, kubeContext, confirmed, sleepCtx)
}

// reclaim is Reclaim with its wait injected.
//
// The seam exists because the alternative is untested branches. confirmAbandoned
// already takes its sleep as a parameter so a test can reach its decision without
// waiting a minute for it; Reclaim had no equivalent, which left the refusal, the
// success path and the Conflict-means-alive branch reachable only by a test
// willing to spend a real lease duration each. A branch nobody can afford to
// exercise is a branch nobody exercises.
//
// A parameter rather than a package var: a var is mutable global state that one
// test can leave pointing somewhere the next test does not expect.
func reclaim(ctx context.Context, client kubernetes.Interface, dyn dynamic.Interface, ns, kubeContext string, confirmed *coordinationv1.Lease,
	sleep func(context.Context, time.Duration) error) (*Claim, error) {
	// The Lease is cluster-wide. Its instance annotation cannot narrow the scan.
	if err := RefuseForPendingOperation(ctx, dyn, "", "a lock reclaim"); err != nil {
		return nil, err
	}
	abandoned, existing, err := confirmAbandoned(ctx, client, ns, sleep)
	if err != nil {
		return nil, fmt.Errorf("checking the cluster lock: %w", err)
	}
	if existing == nil {
		return nil, errors.New("this cluster is not claimed; there is nothing to reclaim")
	}
	if confirmed == nil {
		return nil, errors.New("no confirmed holder to reclaim the cluster lock from")
	}
	if existing.UID != confirmed.UID || ptrString(existing.Spec.HolderIdentity) != ptrString(confirmed.Spec.HolderIdentity) {
		return nil, fmt.Errorf("the cluster lock changed hands after you confirmed its holder (%s, now %s); "+
			"nothing was taken. Rerun `dcctl instances reclaim` to see and confirm the current holder",
			ptrString(confirmed.Spec.HolderIdentity), ptrString(existing.Spec.HolderIdentity))
	}
	if !abandoned {
		return nil, heldError(existing, kubeContext)
	}

	holder, err := newHolderIdentity()
	if err != nil {
		return nil, err
	}
	instance := existing.Annotations[annotationClaimInstance]
	delete(existing.Annotations, annotationClaimOperation)
	transferClaim(existing, holder)

	if err := RefuseForPendingOperation(ctx, dyn, "", "a lock reclaim"); err != nil {
		return nil, err
	}
	if _, err := client.CoordinationV1().Leases(ns).Update(ctx, existing, metav1.UpdateOptions{}); err != nil {
		if apierrors.IsConflict(err) {
			return nil, errors.New("the cluster lock changed while we were confirming it was abandoned, " +
				"which means the previous holder is alive — the reclaim was refused")
		}
		return nil, fmt.Errorf("reclaiming the cluster lock: %w", err)
	}
	return newClaim(client, ns, instance, holder), nil
}

func transferClaim(lease *coordinationv1.Lease, holder string) {
	secs := int32(claimLeaseDuration / time.Second)
	now := metav1.NewMicroTime(time.Now())
	if lease.Spec.LeaseTransitions == nil {
		lease.Spec.LeaseTransitions = new(int32)
	}
	*lease.Spec.LeaseTransitions++
	lease.Spec.HolderIdentity = &holder
	lease.Spec.LeaseDurationSeconds = &secs
	lease.Spec.AcquireTime = &now
	lease.Spec.RenewTime = &now
}

// PeekClaim reports the current lock without taking it — used by the reclaim
// command's confirmation prompt and by the dry-run report. A nil Lease means the
// lock is free.
//
// (An earlier version of this comment also named `instances list`, which does not
// call it. That command DOES contact a cluster now — it asks the provider whether
// the cluster is still there, and reads each instance's declaration for its phase —
// but it never asks about the LOCK, which is the only thing this function answers.
// The correction is the same one either way: naming a caller that does not exist is
// how a reader concludes a surface is covered when it is not.)
func PeekClaim(ctx context.Context, client kubernetes.Interface, ns string) (*coordinationv1.Lease, error) {
	l, err := client.CoordinationV1().Leases(ns).Get(ctx, claimLeaseName, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return l, nil
}

// ClaimLeaseDuration is how long a lock survives without renewal, exported so a
// command can tell the operator how long its check is going to take before it
// starts rather than after.
func ClaimLeaseDuration() time.Duration { return claimLeaseDuration }

// ClaimClients resolves where the cluster lock lives and how to reach it, for the
// commands that act on the lock without running a pipeline.
func ClaimClients(kubeContext string) (string, kubernetes.Interface, error) {
	ns, err := operator.Namespace()
	if err != nil {
		return "", nil, err
	}
	_, _, typed, err := kubeClients(kubeContext)
	if err != nil {
		return "", nil, fmt.Errorf("connecting to the cluster: %w", err)
	}
	return ns, typed, nil
}

// ClaimCluster creates the namespace the lock lives in and takes the lock.
//
// 🔴 THE TWO HALVES ARE ONE FUNCTION BECAUSE THE SECOND CANNOT HAPPEN WITHOUT THE
// FIRST, and a caller that remembered only one of them would be a caller with no
// lock. The namespace is the operator's own — the same object the overlay
// declares, created here idempotently so that the lock can be taken BEFORE the
// operator is applied rather than after. That ordering is the whole point: the
// objects the lock exists to serialize are the cluster-scoped ones the operator
// overlay carries, so a lock taken after applying them excludes the runs and not
// the writes.
//
// 🔴 IT IS SHARED BY `install` AND `bootstrap` RATHER THAN BEING A PIPELINE STEP
// ONE OF THEM REACHES INTO. Both verbs write cluster-scoped objects and so both
// must hold the same Lease in the same namespace; `install` used to take no lock
// at all, which was survivable only while it wrote nothing bootstrap also wrote.
// Two implementations of "where does the cluster lock live" is how a lock ends up
// protecting nothing.
//
// The instance id is recorded on the Lease for reporting only — the lock is
// per-CLUSTER, and an install legitimately passes no instance at all.
func ClaimCluster(ctx context.Context, kubeContext, instance string) (*Claim, string, error) {
	ns, err := operator.Namespace()
	if err != nil {
		return nil, "", err
	}
	_, _, typed, err := kubeClients(kubeContext)
	if err != nil {
		return nil, ns, fmt.Errorf("building kube clients: %w", err)
	}
	if _, err := typed.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{Name: ns},
	}, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
		return nil, ns, fmt.Errorf("creating namespace %s: %w", ns, err)
	}
	claim, err := AcquireClaim(ctx, typed, ns, instance, kubeContext)
	return claim, ns, err
}
