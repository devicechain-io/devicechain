// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package coverage

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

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
	inv := NewInventory(true)
	inv.Declare("capture/mqtt1", rc.ClassAssertedCapture)
	inv.Declare("http/http1", rc.ClassBoundHTTP)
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
	require.NoError(t, h.CensusNew(ctx))
	require.NoError(t, h.BeforeStreamRecreate(ctx, "inst-device-events-capture"))
	require.Nil(t, h.RecreateHook(), "a nil Hooks installs no recreate hook")
	h.Run(ctx, 0) // returns at once
	require.Zero(t, tenants.calls, "a locked instance listed tenants")
}

func TestCensusDeclaresTheWholeRouteSetForEveryTenant(t *testing.T) {
	ledger := &fakeLedger{}
	tenants := &fakeTenants{list: []string{"acme", "globex"}}
	h := newHooks(ledger, tenants, testRoutes())
	require.NoError(t, h.CensusNew(context.Background()))
	require.Equal(t, []string{"acme", "globex"}, ledger.tenants("census"))
	for _, c := range ledger.calls {
		require.Equal(t, testRoutes(), c.routes)
	}
}

// A tenant is censused once per process: a second census of a bypassable route would drop the
// proof made after the first, so the periodic pass censuses only tenants it has not reached.
func TestTheNextPassCensusesOnlyNewTenants(t *testing.T) {
	ledger := &fakeLedger{}
	tenants := &fakeTenants{list: []string{"acme"}}
	h := newHooks(ledger, tenants, testRoutes())
	require.NoError(t, h.CensusNew(context.Background()))
	tenants.list = []string{"acme", "globex"}
	require.NoError(t, h.CensusNew(context.Background()))
	require.Equal(t, []string{"acme", "globex"}, ledger.tenants("census"))
}

// ANY ERROR IS AN ANSWER NOT TO GO ON: the caller starts no source after a failed census, and a
// tenant whose census failed is tried again on the next pass rather than counted as done.
func TestAFailedCensusIsReportedAndRetried(t *testing.T) {
	refused := errors.New("ledger refused")
	ledger := &fakeLedger{fail: map[string]error{"globex": refused}}
	tenants := &fakeTenants{list: []string{"acme", "globex"}}
	h := newHooks(ledger, tenants, testRoutes())
	require.ErrorIs(t, h.CensusNew(context.Background()), refused)

	delete(ledger.fail, "globex")
	require.NoError(t, h.CensusNew(context.Background()))
	require.Equal(t, []string{"acme", "globex", "globex"}, ledger.tenants("census"))
}

func TestAFailedTenantListingIsReported(t *testing.T) {
	listing := errors.New("user-management down")
	ledger := &fakeLedger{}
	h := newHooks(ledger, &fakeTenants{err: listing}, testRoutes())
	require.ErrorIs(t, h.CensusNew(context.Background()), listing)
	require.ErrorIs(t, h.BeforeStreamRecreate(context.Background(), "s"), listing)
	require.Empty(t, ledger.calls)
}

// A tenant deleted between the listing and the call has no coverage to keep; it is not a failure.
func TestADeletedTenantIsSkipped(t *testing.T) {
	ledger := &fakeLedger{fail: map[string]error{"gone": rc.ErrTenantGone}}
	h := newHooks(ledger, &fakeTenants{list: []string{"acme", "gone"}}, testRoutes())
	require.NoError(t, h.CensusNew(context.Background()))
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

	refused := errors.New("ledger refused")
	ledger.fail = map[string]error{"acme": refused}
	require.ErrorIs(t, hook(context.Background(), "inst-device-events-capture"), refused)
}

// CLASSIFICATION. Every event-sources route comes from mounted configuration, which a rollout
// replaces without passing any hook, so every route is declared bypassable; and a route the
// process serves with no reading-quota source capability charges nothing, whatever its shape.
func TestInventoryClassifiesHonestly(t *testing.T) {
	with := NewInventory(true)
	with.Declare("capture/mqtt1", rc.ClassAssertedCapture)
	with.Declare("http/http1/integrations", rc.ClassIntegration)
	for _, r := range with.Routes() {
		require.True(t, r.Bypassable, "%s was declared as if no rollout could change it", r.Key)
		require.Equal(t, rc.OwnerEventSources, r.Owner)
		require.NoError(t, r.Validate())
	}
	require.Equal(t, rc.ClassAssertedCapture, with.Routes()[0].Class)
	require.Equal(t, rc.ClassIntegration, with.Routes()[1].Class)

	without := NewInventory(false)
	without.Declare("capture/mqtt1", rc.ClassAssertedCapture)
	without.Declare("http/http1/integrations", rc.ClassIntegration)
	require.Equal(t, rc.ClassNoSourceCapability, without.Routes()[0].Class,
		"a provable shape with no source capability charges nothing")
	require.Equal(t, rc.ClassIntegration, without.Routes()[1].Class, "a blocked class stays what it is")
}
