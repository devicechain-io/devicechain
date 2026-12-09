// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package coverage

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	rc "github.com/devicechain-io/dc-microservice/replaycoverage"
	"github.com/stretchr/testify/require"
)

type call struct {
	op, tenant, stream string
	routes             []rc.Route
}

type fakeLedger struct {
	mu    sync.Mutex
	calls []call
	fail  map[string]error // tenant -> error
}

func (f *fakeLedger) record(ctx context.Context, c call) error {
	if _, ok := ctx.Deadline(); !ok {
		return rc.ErrNoDeadline
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, c)
	return f.fail[c.tenant]
}

func (f *fakeLedger) Census(ctx context.Context, tenant string, routes []rc.Route) (int64, error) {
	return 1, f.record(ctx, call{op: "census", tenant: tenant, routes: slices.Clone(routes)})
}

func (f *fakeLedger) InvalidateStream(ctx context.Context, tenant, stream string) (int64, error) {
	return 1, f.record(ctx, call{op: "stream", tenant: tenant, stream: stream})
}

func (f *fakeLedger) Depart(ctx context.Context, tenant string) (int64, error) {
	return 1, f.record(ctx, call{op: "depart", tenant: tenant})
}

// clock is a settable time for the hooks' lease arithmetic.
type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func (f *fakeLedger) tenants(op string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		if c.op == op {
			out = append(out, c.tenant)
		}
	}
	return out
}

type fakeTenants struct {
	list  []string
	err   error
	calls int
}

func (f *fakeTenants) TenantTokens(context.Context) ([]string, error) {
	f.calls++
	return slices.Clone(f.list), f.err
}

func testRoutes() []rc.Route {
	inv := NewInventory(true, true)
	inv.Declare(KeyCapture, "mqtt1", rc.ClassAssertedCapture)
	inv.Declare(KeyHttp, "http1", rc.ClassBoundHTTP)
	return inv.Routes()
}

// WHILE REPLAY IS LOCKED the client is nil, and the hooks must be nothing at all: no tenant
// listing, no call, no error, so a locked instance behaves exactly as it did before they existed.
func TestNoClientMeansNoHooks(t *testing.T) {
	var client *rc.Client
	tenants := &fakeTenants{list: []string{"acme"}, err: errors.New("must not be listed")}
	h := New(client, tenants, testRoutes())
	require.Nil(t, h)

	ctx := context.Background() // no deadline either: a nil Hooks must not need one
	require.NoError(t, h.Census(ctx, 0))
	require.NoError(t, h.BeforeStreamRecreate(ctx, "inst-device-events-capture"))
	require.Nil(t, h.RecreateHook(), "a nil Hooks installs no recreate hook")
	require.False(t, h.Blocked("acme"), "a locked instance reports nothing")
	h.Depart(ctx)
	h.Run(ctx, 0, 0) // returns at once
	require.Zero(t, tenants.calls, "a locked instance listed tenants")
}

func TestCensusDeclaresTheWholeRouteSetForEveryTenant(t *testing.T) {
	ledger := &fakeLedger{}
	tenants := &fakeTenants{list: []string{"acme", "globex"}}
	h := newHooks(ledger, tenants, testRoutes())
	require.NoError(t, h.Census(context.Background(), 0))
	require.Equal(t, []string{"acme", "globex"}, ledger.tenants("census"))
	for _, c := range ledger.calls {
		require.Equal(t, testRoutes(), c.routes)
	}
}

// THE CENSUS IS RENEWED FOR EVERY TENANT. The ledger counts a replica's census for
// rc.ReplicaLease only, so a census taken once per process would expire under a replica that is
// still serving; the renewal pass restates it for every tenant, new ones included, once the last
// confirmed census is renewAfter old, and leaves a fresh one alone.
func TestTheRenewalCensusesEveryTenant(t *testing.T) {
	ledger := &fakeLedger{}
	tenants := &fakeTenants{list: []string{"acme"}}
	h := newHooks(ledger, tenants, testRoutes())
	c := &clock{t: time.Unix(1_000_000, 0)}
	h.now = c.now
	require.NoError(t, h.Census(context.Background(), 0))
	tenants.list = []string{"acme", "globex"}
	c.t = c.t.Add(time.Minute)
	require.NoError(t, h.Census(context.Background(), rc.RenewEvery))
	require.Equal(t, []string{"acme", "globex"}, ledger.tenants("census"), "a fresh census was retaken, or a new tenant missed")
	c.t = c.t.Add(rc.RenewEvery)
	require.NoError(t, h.Census(context.Background(), rc.RenewEvery))
	require.Equal(t, []string{"acme", "globex", "acme", "globex"}, ledger.tenants("census"), "an aging census was not renewed")
}

// A FAILED CENSUS NEVER STOPS INGEST; IT BLOCKS COVERAGE. The tenant is reported blocked on this
// replica until a census is confirmed, retried on the next pass, and blocked again once its last
// confirmed census is older than the replica lease. The confirmed tenant is the control.
func TestAFailedCensusBlocksTheTenantAndIsRetried(t *testing.T) {
	refused := errors.New("ledger refused")
	ledger := &fakeLedger{fail: map[string]error{"globex": refused}}
	tenants := &fakeTenants{list: []string{"acme", "globex"}}
	h := newHooks(ledger, tenants, testRoutes())
	c := &clock{t: time.Unix(1_000_000, 0)}
	h.now = c.now
	require.ErrorIs(t, h.Census(context.Background(), 0), refused)
	require.False(t, h.Blocked("acme"))
	require.True(t, h.Blocked("globex"), "a tenant with no confirmed census was reported covered")
	require.True(t, h.Blocked("initech"), "a tenant never censused was reported covered")

	delete(ledger.fail, "globex")
	require.NoError(t, h.Census(context.Background(), rc.RenewEvery))
	require.Equal(t, []string{"acme", "globex", "globex"}, ledger.tenants("census"))
	require.False(t, h.Blocked("globex"))

	// The ledger goes away: once the last confirmed census is a lease old, the tenant is blocked.
	ledger.fail = map[string]error{"acme": refused, "globex": refused}
	c.t = c.t.Add(rc.ReplicaLease - time.Second)
	require.Error(t, h.Census(context.Background(), rc.RenewEvery))
	require.False(t, h.Blocked("acme"), "blocked before the lease ran out")
	c.t = c.t.Add(time.Second)
	require.True(t, h.Blocked("acme"), "a census older than the lease still counted")
}

// A census the ledger answers with ErrInvalidRoute (this replica superseded), ErrDeparted (this
// replica already withdrew from the tenant) or ErrTenantGone is final: the tenant is not censused
// again and stays blocked on this replica. An ordinary failure is the control: it is retried.
func TestAFinalCensusAnswerIsNotRetried(t *testing.T) {
	ledger := &fakeLedger{fail: map[string]error{"acme": rc.ErrInvalidRoute, "left": rc.ErrDeparted,
		"gone": rc.ErrTenantGone, "flaky": errors.New("ledger busy")}}
	h := newHooks(ledger, &fakeTenants{list: []string{"acme", "left", "gone", "flaky"}}, testRoutes())
	require.Error(t, h.Census(context.Background(), 0))
	require.Error(t, h.Census(context.Background(), 0))
	require.Equal(t, []string{"acme", "left", "gone", "flaky", "flaky"}, ledger.tenants("census"))
	require.True(t, h.Blocked("acme"))
	require.True(t, h.Blocked("left"))
}

func TestAFailedTenantListingIsReported(t *testing.T) {
	listing := errors.New("user-management down")
	ledger := &fakeLedger{}
	h := newHooks(ledger, &fakeTenants{err: listing}, testRoutes())
	require.ErrorIs(t, h.Census(context.Background(), 0), listing)
	require.NoError(t, h.BeforeStreamRecreate(context.Background(), "s"), "a recreate was refused over the tenant listing")
	require.Empty(t, ledger.calls)
}

// DEPARTURE withdraws this replica's census for every tenant it censused, once, and no census is
// taken after it.
func TestDepartWithdrawsEveryConfirmedCensusAndEndsCensusing(t *testing.T) {
	ledger := &fakeLedger{fail: map[string]error{"globex": errors.New("down")}}
	tenants := &fakeTenants{list: []string{"acme", "globex", "initech"}}
	h := newHooks(ledger, tenants, testRoutes())
	_ = h.Census(context.Background(), 0)
	h.Depart(context.Background())
	require.Equal(t, []string{"acme", "initech"}, ledger.tenants("depart"), "departed a tenant it never censused, or missed one")
	require.NoError(t, h.Census(context.Background(), 0))
	require.Equal(t, 3, len(ledger.tenants("census")), "a census was taken after the departure")
}

// A tenant deleted between the listing and the call has no coverage to keep; it is not a failure.
func TestADeletedTenantIsSkipped(t *testing.T) {
	ledger := &fakeLedger{fail: map[string]error{"gone": rc.ErrTenantGone}}
	h := newHooks(ledger, &fakeTenants{list: []string{"acme", "gone"}}, testRoutes())
	require.NoError(t, h.Census(context.Background(), 0))
	require.NoError(t, h.BeforeStreamRecreate(context.Background(), "s"))
}

func TestARecreatedStreamIsInvalidatedForEveryTenantFirst(t *testing.T) {
	ledger := &fakeLedger{}
	h := newHooks(ledger, &fakeTenants{list: []string{"acme", "globex"}}, testRoutes())
	hook := h.RecreateHook()
	require.NotNil(t, hook)
	require.NoError(t, hook(context.Background(), "inst-device-events-capture"))
	require.Equal(t, []string{"acme", "globex"}, ledger.tenants("stream"))
	for _, c := range ledger.calls {
		require.Equal(t, "inst-device-events-capture", c.stream)
	}

	// Best effort: the ledger's broker generation check withdraws the proofs of a recreated
	// stream, so a ledger that cannot be reached must not hold back (and so stop) the migration.
	ledger.fail = map[string]error{"acme": errors.New("ledger refused")}
	require.NoError(t, hook(context.Background(), "inst-device-events-capture"))
	require.Equal(t, []string{"acme", "globex", "acme", "globex"}, ledger.tenants("stream"), "a failure stopped the other tenants' invalidation")
}

// CLASSIFICATION. Every event-sources route comes from mounted configuration, which a rollout
// replaces without passing any hook, so every route is declared bypassable; and a route the
// process serves with no reading-quota source capability charges nothing, whatever its shape.
func TestInventoryClassifiesHonestly(t *testing.T) {
	with := NewInventory(true, true)
	with.Declare(KeyCapture, "mqtt1", rc.ClassAssertedCapture)
	with.Declare(KeyHttpIntegration, "http1", rc.ClassIntegration)
	for _, r := range with.Routes() {
		require.True(t, r.Bypassable, "%s was declared as if no rollout could change it", r.Key)
		require.Equal(t, rc.OwnerEventSources, r.Owner)
		require.NoError(t, r.Validate())
	}
	require.Equal(t, rc.ClassAssertedCapture, with.Routes()[0].Class)
	require.Equal(t, rc.ClassIntegration, with.Routes()[1].Class)

	without := NewInventory(false, true)
	without.Declare(KeyCapture, "mqtt1", rc.ClassAssertedCapture)
	without.Declare(KeyHttpIntegration, "http1", rc.ClassIntegration)
	require.Equal(t, rc.ClassNoSourceCapability, without.Routes()[0].Class,
		"a provable shape with no source capability charges nothing")
	require.Equal(t, rc.ClassIntegration, without.Routes()[1].Class, "a blocked class stays what it is")
}

// A broker that asserts no publisher (no device auth callout) confines nobody to their own
// subjects, so its capture and message-store routes are unasserted, capability or not.
func TestAnUnassertingBrokerMakesCaptureUnasserted(t *testing.T) {
	inv := NewInventory(true, false)
	inv.Declare(KeyCapture, "gw", rc.ClassAssertedCapture)
	inv.Declare(KeyMqttStore, "gw", rc.ClassDeviceMQTT)
	inv.Declare(KeyHttp, "web", rc.ClassBoundHTTP)
	got := inv.Routes()
	require.Equal(t, rc.ClassUnassertedCapture, got[0].Class)
	require.Equal(t, rc.ClassUnassertedCapture, got[1].Class)
	require.Equal(t, rc.ClassBoundHTTP, got[2].Class, "HTTP binds its own credential; the broker is not its judge")
}

// A source id is the operator's free text; its route key must still be a valid ledger key, and
// two ids must never share one.
func TestRouteKeysAreValidAndOneToOne(t *testing.T) {
	ids := []string{"web", "plant west", "plant:20west", "plant:west", "plant:3awest", "plant%20west", "café", "a/b", "::x",
		strings.Repeat("x", 300), strings.Repeat("x", 301), strings.Repeat(" ", 100)}
	seen := map[string]string{}
	for _, id := range ids {
		key := RouteKey(KeyHttp, id)
		require.NoError(t, rc.ValidateKey(key), "%q", id)
		require.True(t, strings.HasPrefix(key, KeyHttp))
		if other, dup := seen[key]; dup {
			t.Fatalf("%q and %q share the key %s", id, other, key)
		}
		seen[key] = id
	}
	require.Equal(t, "http/web", RouteKey(KeyHttp, "web"), "a plain id is its own key")
	require.Equal(t, "http/plant:20west", RouteKey(KeyHttp, "plant west"))
}
