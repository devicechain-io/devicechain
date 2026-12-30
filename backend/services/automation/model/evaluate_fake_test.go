// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/stretchr/testify/require"
)

// lamp is one device of the fake fleet, for the default spec's key.
type lamp struct {
	id       int64
	token    string
	declared *string
	present  bool
	vtype    string
	value    string
}

// The fake fleet's operations, as its call log and its failure and hook tables name them.
const (
	opDigest    = "digest"
	opPage      = "page"
	opPreview   = "preview"
	opStanding  = "standing"
	opReadiness = "readiness"
)

// fleet is a concurrency-safe fake of device-management's observation seam: one target whose
// digest is computed from its devices exactly as the real one is, so a walk of an unchanged fleet
// re-hashes to it and a fleet changed between the digest and the walk does not.
type fleet struct {
	mu      sync.Mutex
	version int64
	lamps   []lamp
	// reject, when set, is the code the digest rejects the target with; rejectPage is the same for
	// a page.
	reject     string
	rejectPage string
	// qualifies and ready are the standing and readiness answers; nil is an answered null.
	qualifies *bool
	ready     *bool
	// fail maps an operation to the error it returns instead of an answer.
	fail map[string]error
	// hook maps an operation to a function run before it answers, outside the lock.
	hook map[string]func(ctx context.Context)
	// pageCap, when positive, is the page size answered whatever was asked (a halved page).
	pageCap int
	calls   []string
	// previews is the device tokens of every preview asked.
	previews [][]string
	// principals is every principal standing was asked about.
	principals []string
	// limits is the page size every page asked for.
	limits []int
}

func newFleet(lamps ...lamp) *fleet {
	return &fleet{version: 3, lamps: lamps, qualifies: ptr(true), ready: ptr(true),
		fail: map[string]error{}, hook: map[string]func(context.Context){}}
}

// lamps builds n devices with ids from..from+n-1, all declaring LONG and holding value.
func lampsFrom(from, n int64, value string) []lamp {
	out := make([]lamp, n)
	for i := range out {
		id := from + int64(i)
		out[i] = lamp{id: id, token: fmt.Sprintf("lamp-%d", id), declared: ptr(intent.ValueTypeLong), present: true,
			vtype: intent.ValueTypeLong, value: value}
	}
	return out
}

func (f *fleet) set(fn func(f *fleet)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func (f *fleet) count(op string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == op {
			n++
		}
	}
	return n
}

func (f *fleet) total() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// enter logs the call, runs its hook and returns its injected failure.
func (f *fleet) enter(ctx context.Context, op string) error {
	f.mu.Lock()
	f.calls = append(f.calls, op)
	hook := f.hook[op]
	f.mu.Unlock()
	if hook != nil {
		hook(ctx)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fail[op]
}

func rowOf(l lamp) intent.Row {
	r := intent.Row{DeviceID: l.id, Token: l.token, DeclaredValueType: l.declared, Present: l.present}
	if l.present {
		d, err := intent.ValueDigest(l.vtype, l.value)
		if err != nil {
			panic(err)
		}
		r.ValueType, r.ValueDigest = l.vtype, d
	}
	return r
}

func (f *fleet) Digest(ctx context.Context, t Target, key string) (DigestAnswer, error) {
	return f.DigestBounded(ctx, t, key, intent.MaxDevicesPerIntent)
}

func (f *fleet) DigestBounded(ctx context.Context, _ Target, _ string, bound int64) (DigestAnswer, error) {
	if err := f.enter(ctx, opDigest); err != nil {
		return DigestAnswer{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.reject != "" {
		return DigestAnswer{Rejected: true, Code: ptr(f.reject), Reason: ptr(canary), ResolvedVersion: f.version}, nil
	}
	if int64(len(f.lamps)) > bound {
		return rejected(TargetTooLarge), nil
	}
	h := intent.NewObservationHasher()
	byType := map[string]int64{}
	var order []string
	var present int64
	for _, l := range f.lamps {
		if err := h.Add(rowOf(l)); err != nil {
			return DigestAnswer{}, err
		}
		key := ""
		if l.declared != nil {
			key = *l.declared
		}
		if _, ok := byType[key]; !ok {
			order = append(order, key)
		}
		byType[key]++
		if l.present {
			present++
		}
	}
	a := DigestAnswer{ResolvedVersion: f.version, MemberCount: int64(len(f.lamps)), Digest: ptr(h.Sum()), PresentCount: present}
	for _, key := range order {
		d := Declaration{Count: byType[key]}
		if key != "" {
			d.DeclaredValueType = ptr(key)
		}
		a.Declarations = append(a.Declarations, d)
	}
	return a, nil
}

func (f *fleet) Intersect(context.Context, Target, Target) (IntersectAnswer, error) {
	return IntersectAnswer{Intersects: ptr(false)}, nil
}

func (f *fleet) Page(ctx context.Context, _ Target, _ string, after int64, limit int) (PageAnswer, error) {
	if err := f.enter(ctx, opPage); err != nil {
		return PageAnswer{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.limits = append(f.limits, limit)
	if f.rejectPage != "" {
		return PageAnswer{Rejected: true, Code: f.rejectPage, ResolvedVersion: f.version, Limit: limit}, nil
	}
	if f.pageCap > 0 && f.pageCap < limit {
		limit = f.pageCap
	}
	a := PageAnswer{ResolvedVersion: f.version, Rows: []intent.Row{}, Limit: limit}
	for i, l := range f.lamps {
		if l.id <= after {
			continue
		}
		if len(a.Rows) == limit {
			a.Next = a.Rows[len(a.Rows)-1].DeviceID
			break
		}
		a.Rows = append(a.Rows, rowOf(f.lamps[i]))
	}
	return a, nil
}

func (f *fleet) Preview(ctx context.Context, _ string, _ intent.Value, tokens []string) (PreviewAnswer, error) {
	if err := f.enter(ctx, opPreview); err != nil {
		return PreviewAnswer{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.previews = append(f.previews, append([]string(nil), tokens...))
	return PreviewAnswer{AdmittedCount: int64(len(tokens)), RequestDigest: digest(101), PlanDigest: digest(102), ContractDigest: digest(103)}, nil
}

func (f *fleet) Standing(ctx context.Context, principal string) (StandingAnswer, error) {
	if err := f.enter(ctx, opStanding); err != nil {
		return StandingAnswer{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.principals = append(f.principals, principal)
	return StandingAnswer{Qualifies: copyBool(f.qualifies)}, nil
}

func (f *fleet) Readiness(ctx context.Context) (ReadinessAnswer, error) {
	if err := f.enter(ctx, opReadiness); err != nil {
		return ReadinessAnswer{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return ReadinessAnswer{Ready: copyBool(f.ready)}, nil
}

// canary is planted in every free text the fake seam can hand back (a rejection's reason, an
// error's message). Nothing an evaluation stores may contain it.
const canary = "CANARY-free-text-from-device-management"

// rig is one published SHADOW intent over a fake fleet, and the evaluator that evaluates it.
type rig struct {
	t     *testing.T
	st    storage
	api   *Api
	fleet *fleet
	ev    *Evaluator
	in    *Intent
	id    int64
	now   time.Time
}

// newRig publishes the spec s as intent token over fl and returns the rig. The readiness cache
// has no lifetime to speak of, so each evaluation asks afresh unless a test sets one.
func newRig(t *testing.T, st storage, fl *fleet, token string, s spec) *rig {
	t.Helper()
	api := st.api(fl)
	serialise(t, api)
	return publishRig(t, st, api, fl, token, s)
}

// publishRig is newRig over an Api the caller already built.
func publishRig(t *testing.T, st storage, api *Api, fl *fleet, token string, s spec) *rig {
	t.Helper()
	in := mustPublish(t, api, tenantA, create(t, api, tenantA, token, s))
	fl.set(func(f *fleet) { f.calls = nil })
	ev := NewEvaluator(api, fl)
	ev.Readiness.TTL, ev.Readiness.FalseTTL, ev.Readiness.UnknownTTL = 1, 1, 1
	// A coarse process clock (Windows) can read the same instant twice, which would keep a 1ns entry
	// alive; a clock that moves on every read makes "expired by the next evaluation" exact.
	var tick atomic.Int64
	ev.Readiness.Now = func() time.Time { return time.Unix(0, 0).Add(time.Duration(tick.Add(1)) * time.Millisecond) }
	return &rig{t: t, st: st, api: api, fleet: fl, ev: ev, in: in, id: int64(in.ID)}
}

// serialised is the SQLite pools serialise has already narrowed.
var serialised sync.Map

// serialise leaves a SQLite database one usable connection, so the claim heartbeat and two workers
// queue for it as they would for a row lock instead of failing on a locked table.
//
// A second connection is held open and never used: a shared-cache in-memory database lives only
// while a connection to it is open, and database/sql discards a connection whose query was
// cancelled (a heartbeat stopped mid-renewal), which with a pool of one would be the database.
func serialise(t *testing.T, api *Api) {
	t.Helper()
	if isPostgres(api.RDB.Database) {
		return
	}
	sqldb, err := api.RDB.Database.DB()
	require.NoError(t, err)
	if _, done := serialised.LoadOrStore(sqldb, true); done {
		return
	}
	sqldb.SetMaxOpenConns(2)
	pin, err := sqldb.Conn(context.Background())
	require.NoError(t, err)
	require.NoError(t, pin.PingContext(context.Background()))
	t.Cleanup(func() { _ = pin.Close(); serialised.Delete(sqldb) })
}

// claim makes the intent due and takes its claim.
func (r *rig) claim() *Claim {
	r.t.Helper()
	if hasRuntime(r.t, r.api, tenantA, r.id) {
		due(r.t, r.st, r.id)
	}
	return mustAcquire(r.t, r.api, tenantA, r.id)
}

// run is one whole evaluation: due, claim, evaluate. It must complete.
func (r *rig) run() Evaluation {
	r.t.Helper()
	// SQLite lifecycle writes use wall time, so catch up after a publish or resume.
	if r.api.Now == nil && !isPostgres(r.api.RDB.Database) {
		r.api.Now = func() time.Time { return r.now }
	}
	if wall := time.Now().UTC(); wall.After(r.now) {
		r.now = wall
	}
	ev, err := r.ev.Evaluate(context.Background(), r.claim())
	require.NoError(r.t, err)
	// Reports exclude their end. Even on a coarse clock, a promotion preview
	// needs the full microsecond after the last observation.
	r.now = r.now.Add(time.Microsecond)
	return ev
}

func (r *rig) runtime() IntentRuntime { return runtimeOf(r.t, r.api, tenantA, r.id) }
func (r *rig) plans() []IntentPlan    { return plansOf(r.t, r.api, tenantA, r.id) }

// journal is the reconciler's own entries (STATUS, OWNER_STANDING) as "KIND code", in order.
func (r *rig) journal() []string {
	var out []string
	for _, e := range eventsByID(r.t, r.api, tenantA, r.id) {
		if e.Kind == EventStatus || e.Kind == EventOwnerStanding {
			out = append(out, e.Kind+" "+e.Code)
		}
	}
	return out
}

// delay is how far the next due time is from the completion that set it.
func delay(row IntentRuntime) float64 {
	return row.NextDueAt.Time.Sub(row.StatusAt.Time).Seconds()
}
