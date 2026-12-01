// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package occupancy_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/devicechain-io/dc-microservice/occupancy"
	"github.com/devicechain-io/dc-microservice/occupancy/occupancytest"
)

const lease = 30 * time.Second

// counts is the metrics a ledger reports, as a test reads them.
type counts struct {
	mu        sync.Mutex
	outcomes  map[occupancy.Outcome]int
	syncFails int
	held      int
}

func (c *counts) outcome(o occupancy.Outcome) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.outcomes[o]
}

type world struct {
	clock *occupancytest.Clock
	store *occupancytest.Store
}

func newWorld() *world {
	clock := occupancytest.NewClock()
	return &world{clock: clock, store: occupancytest.NewStore(clock, lease)}
}

// replica builds a ledger over the world's store with one allowance for every tenant.
func (w *world) replica(max int) (*occupancy.Ledger, *counts) {
	return w.ledger(func(string) int { return max }, true)
}

func (w *world) ledger(limitFor func(string) int, shared bool) (*occupancy.Ledger, *counts) {
	c := &counts{outcomes: map[occupancy.Outcome]int{}}
	cfg := occupancy.Config{
		What:     "subscriptions per tenant",
		Limit:    limitFor,
		LeaseTTL: lease,
		Now:      w.clock.Now,
		OnAdmission: func(o occupancy.Outcome) {
			c.mu.Lock()
			c.outcomes[o]++
			c.mu.Unlock()
		},
		OnSync: func(ok bool) {
			if !ok {
				c.mu.Lock()
				c.syncFails++
				c.mu.Unlock()
			}
		},
		OnHeld: func(d int) {
			c.mu.Lock()
			c.held += d
			c.mu.Unlock()
		},
	}
	if shared {
		cfg.Store = w.store
	}
	return occupancy.New(cfg), c
}

func mustAdmit(t *testing.T, l *occupancy.Ledger, tenant string) func() {
	t.Helper()
	release, err := l.Admit(context.Background(), tenant)
	if err != nil {
		t.Fatalf("admission for %s refused: %v", tenant, err)
	}
	return release
}

func mustRefuse(t *testing.T, l *occupancy.Ledger, tenant string) *limit.Error {
	t.Helper()
	release, err := l.Admit(context.Background(), tenant)
	if err == nil {
		release()
		t.Fatalf("admission for %s was allowed past the allowance", tenant)
	}
	le, ok := limit.As(err)
	if !ok {
		t.Fatalf("a refusal must be a limit.Error so it carries the wire code, got %T: %v", err, err)
	}
	return le
}

// race runs n admissions for tenant at once, spread over the ledgers, and returns how
// many were admitted and the release functions of those that were.
func race(ledgers []*occupancy.Ledger, tenant string, n int) (int, []func()) {
	var admitted atomic.Int64
	var mu sync.Mutex
	var releases []func()
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(l *occupancy.Ledger) {
			defer wg.Done()
			<-start
			release, err := l.Admit(context.Background(), tenant)
			if err != nil {
				return
			}
			admitted.Add(1)
			mu.Lock()
			releases = append(releases, release)
			mu.Unlock()
		}(ledgers[i%len(ledgers)])
	}
	close(start)
	wg.Wait()
	return int(admitted.Load()), releases
}

// The allowance holds inside one process when admissions race: the check and the count
// are one step, so exactly the allowance gets in.
func TestConcurrentAdmissionsStopAtTheAllowanceInOneProcess(t *testing.T) {
	w := newWorld()
	l, c := w.ledger(func(string) int { return 25 }, false)
	got, _ := race([]*occupancy.Ledger{l}, "acme", 400)
	if got != 25 {
		t.Fatalf("admitted %d of 400 racing admissions, want exactly the allowance of 25", got)
	}
	if h := l.Held("acme"); h != 25 {
		t.Errorf("Held = %d, want 25", h)
	}
	if r := c.outcome(occupancy.Refused); r != 375 {
		t.Errorf("refused %d, want 375", r)
	}
}

// The allowance is the TENANT's, not a replica's: admissions racing on three replicas of
// a service get the allowance between them, not each.
func TestConcurrentAdmissionsStopAtTheAllowanceAcrossReplicas(t *testing.T) {
	w := newWorld()
	a, _ := w.replica(25)
	b, _ := w.replica(25)
	c, _ := w.replica(25)
	got, _ := race([]*occupancy.Ledger{a, b, c}, "acme", 300)
	if got != 25 {
		t.Fatalf("admitted %d across three replicas, want exactly the allowance of 25", got)
	}
	if sum := a.Held("acme") + b.Held("acme") + c.Held("acme"); sum != 25 {
		t.Errorf("the replicas hold %d between them, want 25", sum)
	}
	if doc := documentTotal(t, w, "acme"); doc != 25 {
		t.Errorf("the shared document counts %d, want 25", doc)
	}
}

// One tenant at its allowance takes nothing from another.
func TestTenantsDoNotShareAnAllowance(t *testing.T) {
	w := newWorld()
	a, _ := w.replica(2)
	b, _ := w.replica(2)
	mustAdmit(t, a, "acme")
	mustAdmit(t, b, "acme")
	mustRefuse(t, a, "acme")
	mustRefuse(t, b, "acme")
	// A second tenant still has all of its own, on either replica.
	mustAdmit(t, a, "globex")
	mustAdmit(t, b, "globex")
	mustRefuse(t, a, "globex")
}

// A tenant's allowance is read per tenant, so two tenants can hold different ones.
func TestTheAllowanceIsResolvedPerTenant(t *testing.T) {
	w := newWorld()
	l, _ := w.ledger(func(tenant string) int {
		if tenant == "big" {
			return 3
		}
		return 1
	}, true)
	mustAdmit(t, l, "small")
	mustRefuse(t, l, "small")
	for i := 0; i < 3; i++ {
		mustAdmit(t, l, "big")
	}
	mustRefuse(t, l, "big")
}

// The refusal says what was bounded, what was asked and what is allowed, counting what
// the OTHER replicas hold too.
func TestARefusalNamesTheTenantWideCount(t *testing.T) {
	w := newWorld()
	a, _ := w.replica(3)
	b, _ := w.replica(3)
	mustAdmit(t, a, "acme")
	mustAdmit(t, a, "acme")
	mustAdmit(t, b, "acme")
	le := mustRefuse(t, b, "acme")
	if le.What != "subscriptions per tenant" || le.Got != 4 || le.Max != 3 {
		t.Errorf("refusal = %+v, want subscriptions per tenant: 4 requested, at most 3", le)
	}
}

// Giving a holding back frees the place, for the replica that held it at once and for
// every other replica as soon as the release has been written.
func TestAReleaseFreesThePlaceOnEveryReplica(t *testing.T) {
	w := newWorld()
	a, _ := w.replica(2)
	b, _ := w.replica(2)
	r1 := mustAdmit(t, a, "acme")
	mustAdmit(t, a, "acme")
	mustRefuse(t, b, "acme")

	r1()
	if h := a.Held("acme"); h != 1 {
		t.Fatalf("Held after one release = %d, want 1", h)
	}
	a.Reconcile(context.Background(), false)
	mustAdmit(t, b, "acme")
	mustRefuse(t, a, "acme")
	mustRefuse(t, b, "acme")
}

// A release function counts once however often it is called. Two callers hold it in the
// subscription server (the client's complete and the stream's own end), so a second call
// that counted would hand the tenant a place it never gave up.
func TestAReleaseCountsOnce(t *testing.T) {
	for _, shared := range []bool{false, true} {
		t.Run(fmt.Sprintf("shared=%v", shared), func(t *testing.T) {
			w := newWorld()
			l, c := w.ledger(func(string) int { return 2 }, shared)
			r1 := mustAdmit(t, l, "acme")
			mustAdmit(t, l, "acme")
			r1()
			r1()
			r1()
			if h := l.Held("acme"); h != 1 {
				t.Fatalf("Held after releasing one holding three times = %d, want 1", h)
			}
			mustAdmit(t, l, "acme")
			mustRefuse(t, l, "acme")
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.held != 2 {
				t.Errorf("the held gauge reads %d, want 2", c.held)
			}
		})
	}
}

// A place this replica gave back and has not yet written is its own to reuse, with no
// store round trip.
func TestAReleasedPlaceIsReusedWithoutAskingTheStore(t *testing.T) {
	w := newWorld()
	a, _ := w.replica(2)
	r1 := mustAdmit(t, a, "acme")
	mustAdmit(t, a, "acme")
	r1()
	before := w.store.Calls()
	mustAdmit(t, a, "acme")
	if after := w.store.Calls(); after != before {
		t.Errorf("reusing a place this replica still holds made %d store calls, want none", after-before)
	}
	mustRefuse(t, a, "acme")
}

// A place written long ago is not reused on trust: by then this replica's liveness key
// or the document may have expired, and the place with it.
func TestAStaleReservationIsNotReusedOnTrust(t *testing.T) {
	w := newWorld()
	a, _ := w.replica(2)
	b, _ := w.replica(2)
	r1 := mustAdmit(t, a, "acme")
	mustAdmit(t, a, "acme")
	r1()
	// a goes quiet for longer than the lease; b takes the places a's expiry freed.
	w.clock.Advance(a.RecoveryBound() + time.Second)
	mustAdmit(t, b, "acme")
	mustAdmit(t, b, "acme")
	mustRefuse(t, a, "acme")
}

// A replica never refuses on a document it remembers. Replica a last saw b holding the
// rest of the allowance; b has since given it back, and a must find that out rather than
// refuse from memory.
func TestARefusalIsNeverDecidedFromARememberedDocument(t *testing.T) {
	w := newWorld()
	a, _ := w.replica(2)
	b, _ := w.replica(2)
	rb := mustAdmit(t, b, "acme")
	mustAdmit(t, a, "acme") // a now remembers {a:1, b:1}
	rb()
	b.Reconcile(context.Background(), false)
	mustAdmit(t, a, "acme")
}

// A replica that dies gives nothing back itself. What it held counts until its liveness
// key expires, and no longer than RecoveryBound.
func TestADeadReplicasHoldingsAreRecoveredWithinTheBound(t *testing.T) {
	w := newWorld()
	dead, _ := w.replica(3)
	live, _ := w.replica(3)
	for i := 0; i < 3; i++ {
		mustAdmit(t, dead, "acme")
	}
	mustRefuse(t, live, "acme")

	// The dead replica never runs again: no release, no reconcile, no beat.
	w.clock.Advance(lease - time.Second)
	live.Reconcile(context.Background(), true)
	mustRefuse(t, live, "acme")

	w.clock.Advance(live.RecoveryBound() - (lease - time.Second))
	for i := 0; i < 3; i++ {
		mustAdmit(t, live, "acme")
	}
	mustRefuse(t, live, "acme")
	if doc := documentTotal(t, w, "acme"); doc != 3 {
		t.Errorf("the shared document counts %d after recovery, want the 3 the live replica holds", doc)
	}
}

// The same recovery while another replica keeps the tenant's document alive: the dead
// replica's line is still written there, and it stops counting because its liveness key
// is gone, not because the document went with it.
func TestADeadReplicasLineStopsCountingInALiveDocument(t *testing.T) {
	w := newWorld()
	dead, _ := w.replica(3)
	live, _ := w.replica(3)
	mustAdmit(t, dead, "acme")
	mustAdmit(t, dead, "acme")
	mustAdmit(t, live, "acme")
	mustRefuse(t, live, "acme")

	for elapsed := time.Duration(0); elapsed < lease-lease/3; {
		w.clock.Advance(lease / 3)
		elapsed += lease / 3
		live.Reconcile(context.Background(), true)
		mustRefuse(t, live, "acme")
	}
	w.clock.Advance(live.RecoveryBound() - (lease - lease/3))
	live.Reconcile(context.Background(), true)
	mustAdmit(t, live, "acme")
	mustAdmit(t, live, "acme")
	mustRefuse(t, live, "acme")
	if doc := documentTotal(t, w, "acme"); doc != 3 {
		t.Errorf("the shared document counts %d, want the 3 the live replica holds", doc)
	}
}

// The counterweight: a replica that is alive and merely idle keeps what it holds for as
// long as it likes, because its reconcile keeps rewriting its liveness key and its lines.
func TestALiveReplicasHoldingsAreNeverRecovered(t *testing.T) {
	w := newWorld()
	holder, _ := w.replica(2)
	other, _ := w.replica(2)
	mustAdmit(t, holder, "acme")
	mustAdmit(t, holder, "acme")
	for i := 0; i < 30; i++ {
		w.clock.Advance(lease / 3)
		holder.Reconcile(context.Background(), true)
		other.Reconcile(context.Background(), true)
		mustRefuse(t, other, "acme")
	}
}

// A replica that leaves in order gives its places back at once, not at the lease.
func TestCloseGivesPlacesBackAtOnce(t *testing.T) {
	w := newWorld()
	leaving, _ := w.replica(2)
	staying, _ := w.replica(2)
	r1 := mustAdmit(t, leaving, "acme")
	r2 := mustAdmit(t, leaving, "acme")
	mustRefuse(t, staying, "acme")
	r1()
	r2()
	leaving.Close(context.Background())
	mustAdmit(t, staying, "acme")
	mustAdmit(t, staying, "acme")
}

// With the store away, an admission is decided against this replica's own count and
// reported as unshared: bounded, and not a refusal of every tenant.
func TestAnUnreachableStoreFallsBackToThisReplicasOwnCount(t *testing.T) {
	w := newWorld()
	a, c := w.replica(2)
	w.store.SetDown(true)
	mustAdmit(t, a, "acme")
	mustAdmit(t, a, "acme")
	mustRefuse(t, a, "acme")
	if got := c.outcome(occupancy.Unshared); got != 2 {
		t.Errorf("unshared admissions = %d, want 2", got)
	}
	if got := c.outcome(occupancy.Admitted); got != 0 {
		t.Errorf("an admission the store never saw was reported as shared (%d)", got)
	}
	c.mu.Lock()
	fails := c.syncFails
	c.mu.Unlock()
	if fails == 0 {
		t.Error("no store failure was reported")
	}
}

// A failed store is left alone for a while: the admissions that follow do not each wait
// on it.
func TestAFailedStoreIsNotAskedAgainStraightAway(t *testing.T) {
	w := newWorld()
	a, _ := w.replica(10)
	w.store.SetDown(true)
	mustAdmit(t, a, "acme")
	before := w.store.Calls()
	for i := 0; i < 5; i++ {
		mustAdmit(t, a, "acme")
	}
	if after := w.store.Calls(); after != before {
		t.Errorf("%d store calls while the store was known to be failing, want none", after-before)
	}
}

// A caller that goes away mid-decision (a subscribe on a socket that closed) says nothing
// about the store: it is not counted as a store failure, and the next admission still
// asks the store.
func TestACancelledCallerIsNotAStoreFailure(t *testing.T) {
	w := newWorld()
	a, c := w.replica(5)
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.Admit(gone, "acme"); err != nil {
		t.Fatalf("an admission whose caller had gone was refused: %v", err)
	}
	c.mu.Lock()
	fails := c.syncFails
	c.mu.Unlock()
	if fails != 0 {
		t.Errorf("a cancelled caller was counted as %d store failures", fails)
	}
	before := w.store.Calls()
	mustAdmit(t, a, "acme")
	if w.store.Calls() == before {
		t.Error("the store was left alone after a cancelled caller, as if it had failed")
	}
	if got := c.outcome(occupancy.Admitted); got != 1 {
		t.Errorf("shared admissions = %d, want the one made with a live caller", got)
	}
}

// What a replica admitted while the store was away is written once it is back, so the
// other replicas count it from then on.
func TestHoldingsTakenWhileTheStoreWasAwayAreWrittenWhenItReturns(t *testing.T) {
	w := newWorld()
	a, _ := w.replica(2)
	b, _ := w.replica(2)
	w.store.SetDown(true)
	mustAdmit(t, a, "acme")
	mustAdmit(t, a, "acme")
	w.store.SetDown(false)
	w.clock.Advance(6 * time.Second) // past the time a failed store is left alone
	a.Reconcile(context.Background(), false)
	if doc := documentTotal(t, w, "acme"); doc != 2 {
		t.Fatalf("the shared document counts %d, want the 2 taken during the outage", doc)
	}
	mustRefuse(t, b, "acme")
}

// A replica whose liveness key expired while the store was away writes itself back,
// and its holdings count again.
func TestAReplicaThatOutlivedAnOutageCountsAgain(t *testing.T) {
	w := newWorld()
	a, _ := w.replica(2)
	b, _ := w.replica(2)
	mustAdmit(t, a, "acme")
	mustAdmit(t, a, "acme")
	w.store.SetDown(true)
	a.Reconcile(context.Background(), true)
	w.clock.Advance(2 * lease) // a's key and line have both expired
	w.store.SetDown(false)
	a.Reconcile(context.Background(), true)
	mustRefuse(t, b, "acme")
}

// The directory holds only tenants with something open, on this replica or in the store.
func TestAnIdleTenantIsForgotten(t *testing.T) {
	for _, shared := range []bool{false, true} {
		t.Run(fmt.Sprintf("shared=%v", shared), func(t *testing.T) {
			w := newWorld()
			l, _ := w.ledger(func(string) int { return 5 }, shared)
			var releases []func()
			for i := 0; i < 50; i++ {
				releases = append(releases, mustAdmit(t, l, fmt.Sprintf("tenant-%d", i)))
			}
			for _, r := range releases {
				r()
			}
			l.Reconcile(context.Background(), false)
			if n := occupancy.TrackedTenants(l); n != 0 {
				t.Errorf("%d tenants still tracked after every holding was given back", n)
			}
			// And a forgotten tenant starts again from nothing.
			for i := 0; i < 5; i++ {
				mustAdmit(t, l, "tenant-0")
			}
			mustRefuse(t, l, "tenant-0")
		})
	}
}

// Forgetting an idle tenant must not split its count: an admission that fetched the
// entry just before it was dropped has to land on the entry everyone else uses.
func TestForgettingATenantDoesNotSplitItsCount(t *testing.T) {
	w := newWorld()
	l, _ := w.ledger(func(string) int { return 4 }, false)
	for round := 0; round < 200; round++ {
		got, releases := race([]*occupancy.Ledger{l}, "acme", 16)
		if got != 4 {
			t.Fatalf("round %d: admitted %d, want 4", round, got)
		}
		var wg sync.WaitGroup
		for _, r := range releases {
			wg.Add(1)
			go func(r func()) { defer wg.Done(); r() }(r)
		}
		wg.Wait()
	}
}

// documentTotal is what the shared document counts for a tenant across every replica.
func documentTotal(t *testing.T, w *world, tenant string) int {
	t.Helper()
	raw := w.store.Value(occupancy.TenantKey(tenant))
	if raw == nil {
		return 0
	}
	var doc struct {
		Replicas map[string]int `json:"r"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("the shared document does not parse: %v", err)
	}
	total := 0
	for _, n := range doc.Replicas {
		total += n
	}
	return total
}

// 🔴 THE RACE TestForgettingATenantDoesNotSplitItsCount IS NAMED FOR, DRIVEN RATHER THAN
// HOPED FOR. An admission fetches the tenant's entry and is parked before it locks it;
// the tenant's last holding is released, which forgets the entry; another admission
// creates the replacement entry and takes the only place; then the parked admission
// resumes. It holds a pointer to the forgotten entry, which reads zero held. Unless it
// notices the entry is gone and fetches again, it is admitted too, and the tenant holds
// two places at an allowance of one.
func TestAnAdmissionParkedOnAForgottenEntryCountsOnTheReplacement(t *testing.T) {
	for _, shared := range []bool{false, true} {
		t.Run(fmt.Sprintf("shared=%v", shared), func(t *testing.T) {
			w := newWorld()
			l, c := w.ledger(func(string) int { return 1 }, shared)
			first := mustAdmit(t, l, "acme")

			parked, resume := make(chan struct{}), make(chan struct{})
			// Only the first lookup parks. Not a sync.Once: its Do makes every later
			// caller wait for the first to return, which here is the parked one.
			var armed atomic.Bool
			armed.Store(true)
			occupancy.SetLookedUp(l, func(string) {
				if armed.CompareAndSwap(true, false) {
					close(parked)
					<-resume
				}
			})
			type result struct {
				release func()
				err     error
			}
			late := make(chan result, 1)
			go func() {
				release, err := l.Admit(context.Background(), "acme")
				late <- result{release, err}
			}()
			<-parked

			// The last holding goes; the entry the parked admission holds is forgotten.
			first()
			if shared {
				l.Reconcile(context.Background(), false)
			}
			if n := occupancy.TrackedTenants(l); n != 0 {
				t.Fatalf("the idle tenant was not forgotten (%d tracked), so this test drives nothing", n)
			}
			// A fresh admission creates the replacement entry and takes the only place.
			mustAdmit(t, l, "acme")

			close(resume)
			var r result
			select {
			case r = <-late:
			case <-time.After(5 * time.Second):
				t.Fatal("the parked admission never finished")
			}
			if r.err == nil {
				r.release()
				t.Fatalf("the parked admission counted on the forgotten entry: two places held at an allowance of one")
			}
			if _, ok := limit.As(r.err); !ok {
				t.Fatalf("want a limit refusal, got %v", r.err)
			}
			if got := l.Held("acme"); got != 1 {
				t.Errorf("held %d, want 1", got)
			}
			if got := c.outcome(occupancy.Admitted) + c.outcome(occupancy.Unshared); got != 2 {
				t.Errorf("%d admissions over the test, want 2 (the first and the replacement's)", got)
			}
		})
	}
}

// Close deletes this replica's liveness key, and that delete is what gives back places
// that were NEVER released: its lines in the document are still non-zero, so publishing
// zero is not what frees them here. A peer that last read the key as alive trusts that
// answer for its trust window and no longer; past it, and well inside the lease, the
// places are free.
func TestCloseGivesBackHoldingsThatWereNeverReleased(t *testing.T) {
	w := newWorld()
	leaving, _ := w.replica(2)
	staying, _ := w.replica(2)
	mustAdmit(t, leaving, "acme")
	mustAdmit(t, leaving, "acme")
	mustRefuse(t, staying, "acme")
	leaving.Close(context.Background())
	if documentTotal(t, w, "acme") != 2 {
		t.Fatalf("the document reads %d, want the two unreleased places still written", documentTotal(t, w, "acme"))
	}
	// Past the peer-trust window (a sixth of the lease), far short of the lease itself.
	w.clock.Advance(staying.RecoveryBound() - lease + time.Second)
	mustAdmit(t, staying, "acme")
	mustAdmit(t, staying, "acme")
}
