// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/stretchr/testify/require"
)

// fakeRoutes is both owners' route records: a state per route, and which of
// them a request closed, the only ones OPEN may lift.
type fakeRoutes struct {
	state   map[string]string
	mine    map[string]bool
	closes  int
	refuse  string // the route a check refuses
	fenced  string // the route only a close refuses
	drain   string // the route a close leaves CLOSING
	lose    string // the owner whose next answer is lost after it acted
	lostFor string // the verb that loses it
	dirty   bool   // an adapter's history holds a send no closure can clear
}

var fakeOwned = map[string][]string{
	cj.DeviceManagement: {"HTTP_PULL", "DESIRED_CONFIGURATION", "MQTT5"},
	cj.CommandDelivery:  {"MARK_COMMAND_SENT", "CONFIRM_COMMAND_DISPATCH"},
	cj.UpdateManagement: {"OTA"},
}

func installRoutes(c *Coordinator) *fakeRoutes {
	f := &fakeRoutes{state: map[string]string{}, mine: map[string]bool{}}
	c.routes = f.control
	whole := c.scan
	c.scan = func(ctx context.Context, tenant, revision string) cr.Census {
		v := whole(ctx, tenant, revision)
		// As command-delivery judges them: the adapters need both command routes closed.
		adapters := !f.dirty && f.state["MARK_COMMAND_SENT"] == "CLOSED" && f.state["CONFIRM_COMMAND_DISPATCH"] == "CLOSED"
		for _, e := range v.Evidence {
			for i, r := range e.Routes {
				_, closable := routeCosts[r.Route]
				adapter := r.Route == "LORAWAN" || r.Route == "LWM2M" || r.Route == "SPARKPLUG"
				if closable && f.state[r.Route] != "CLOSED" || adapter && !adapters {
					e.Routes[i].Excluded = false
				}
			}
		}
		return v
	}
	return f
}

func (f *fakeRoutes) control(_ context.Context, _ cr.Census, area string, q cj.RouteControl) ([]cj.RouteState, error) {
	var out []cj.RouteState
	for _, route := range fakeOwned[area] {
		switch {
		case q.Verb == cj.RouteClose:
			f.closes++
			if route == f.fenced {
				break
			}
			if f.state[route] == "" || f.state[route] == "OPEN" {
				f.mine[route] = true
			}
			f.state[route] = "CLOSED"
			if route == f.drain {
				f.state[route] = "CLOSING"
			}
		case q.Verb == cj.RouteOpen && f.mine[route]:
			f.state[route], f.mine[route] = "OPEN", false
		}
		s := cj.RouteState{Route: route, State: f.state[route]}
		if s.State == "" {
			s.State = "OPEN"
		}
		if route == f.refuse {
			s.Refusal = "still used"
		}
		if route == f.fenced && q.Verb == cj.RouteClose {
			s.Refusal = cj.RouteFencedRefusal
		}
		out = append(out, s)
	}
	if f.lose == area && f.lostFor == q.Verb {
		f.lose = ""
		return nil, errors.New("answer lost")
	}
	return out, nil
}

func (f *fakeRoutes) closed() (out []string) {
	for route, state := range f.state {
		if state != "OPEN" {
			out = append(out, route)
		}
	}
	slices.Sort(out)
	return out
}

func codes(s *ControlStatus, code string) (n int) {
	for _, b := range s.Blockers {
		if b.Code == code {
			n++
		}
	}
	return n
}

func withdrawal(id string) ControlRequest {
	in := requested("acme")
	in.Target, in.RequestID = control.ModeShadow, id
	return in
}

func TestRouteClosureWaitsForTheOperator(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	f := installRoutes(c)
	ctx := t.Context()
	got, err := c.Request(ctx, in)
	require.NoError(t, err)
	require.Equal(t, confirmRouteClosures, got.Phase)
	require.Equal(t, 6, codes(got, "ROUTE_WILL_CLOSE"), "%+v", got.Blockers)
	require.Zero(t, f.closes)

	in.ConfirmRouteClosures = true
	stale := in
	stale.ExpectedRevision = 7
	_, err = c.Request(ctx, stale)
	require.Error(t, err)
	require.Zero(t, f.closes, "nothing closes for a request that would be refused")

	whole := c.scan
	c.scan = func(ctx context.Context, tenant, revision string) cr.Census {
		v := whole(ctx, tenant, revision)
		v.Blockers = append(v.Blockers, cj.ReadinessBlocker{Code: "ANY_OPEN_BLOCKER"})
		return v
	}
	got, err = c.Request(ctx, in)
	require.NoError(t, err)
	require.Equal(t, "BLOCKED", got.Phase)
	require.Zero(t, f.closes, "nothing closes while another blocker stands")
	c.scan = whole

	f.refuse = "HTTP_PULL"
	got, err = c.Request(ctx, in)
	require.NoError(t, err)
	require.Equal(t, "BLOCKED", got.Phase)
	require.Equal(t, 1, codes(got, "ROUTE_CLOSURE_REFUSED"), "%+v", got.Blockers)
	require.Zero(t, f.closes)
	f.refuse = ""

	got, err = c.Request(ctx, in)
	require.NoError(t, err)
	require.Equal(t, prepareActivation, got.Phase, "%+v", got.Blockers)
	require.Len(t, f.closed(), 6)

	// With that request open, another one closes nothing.
	clear(f.state)
	closes := f.closes
	second := in
	second.RequestID = "two"
	_, err = c.Request(ctx, second)
	require.ErrorIs(t, err, errActivationFenced)
	require.Equal(t, closes, f.closes)
}

// An owner answers one evidence read a second. One request reads twice, and a
// status read just before it takes a turn too; neither may refuse the request.
func TestRequestOutlastsTheReadSpacing(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	installRoutes(c)
	old := censusRetry
	t.Cleanup(func() { censusRetry = old })
	const spacing = 200 * time.Millisecond
	censusRetry = spacing + 20*time.Millisecond
	reads, whole := 0, c.scan
	var next time.Time
	c.scan = func(ctx context.Context, tenant, revision string) cr.Census {
		reads++
		v := whole(ctx, tenant, revision)
		if time.Now().Before(next) {
			v.Blockers = append(v.Blockers, cj.ReadinessBlocker{Area: cj.CommandDelivery, Code: "STORE_EVIDENCE_UNAVAILABLE"})
			return v
		}
		next = time.Now().Add(spacing)
		return v
	}
	_ = c.census(t.Context(), in.Tenant, in.ExpectedEffectiveRevision)
	in.ConfirmRouteClosures = true
	got, err := c.Request(t.Context(), in)
	require.NoError(t, err)
	require.Equal(t, prepareActivation, got.Phase, "%+v", got.Blockers)
	require.Equal(t, 5, reads, "the status read, then two reads that each waited once")
}

// However far a request got, withdrawing it opens every route it closed, and no
// route that was closed for another reason. Until then a status read names them.
func TestWithdrawnRequestReopensItsRoutes(t *testing.T) {
	for name, stop := range map[string]func(*fakeRoutes){
		"while closing":            func(f *fakeRoutes) { f.drain = "MARK_COMMAND_SENT" },
		"between close and settle": func(f *fakeRoutes) { f.drain, f.lose, f.lostFor = "HTTP_PULL", cj.DeviceManagement, cj.RouteClose },
	} {
		t.Run(name, func(t *testing.T) {
			c, in := placedCoordinatorFixture(t)
			f := installRoutes(c)
			ctx := t.Context()
			f.state["LORAWAN"] = "CLOSED" // closed by an operator, not by a request
			in.ConfirmRouteClosures = true
			stop(f)
			lost := f.lose != ""
			got, err := c.Request(ctx, in)
			if lost {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				require.Equal(t, closingRoutes, got.Phase)
				require.Equal(t, 1, codes(got, "ROUTE_CLOSING"), "%+v", got.Blockers)
			}
			require.Greater(t, len(f.closed()), 1)

			seen, err := c.StatusWithRoutes(ctx, in.Tenant)
			require.NoError(t, err)
			require.Equal(t, routesClosed, seen.Phase)
			require.NotEmpty(t, seen.Blockers)

			// A reopening cut short is finished by repeating the withdrawal.
			f.lose, f.lostFor = cj.DeviceManagement, cj.RouteOpen
			_, err = c.Request(ctx, withdrawal("back"))
			require.Error(t, err)
			_, err = c.Request(ctx, withdrawal("back"))
			require.NoError(t, err)
			require.Equal(t, []string{"LORAWAN"}, f.closed())
		})
	}
}

// Closing clears only "the route is still open". History that stays unproven
// keeps the request blocked, and withdrawing it reopens both command routes.
func TestUnprovenAdapterHistoryStaysBlocked(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	f := installRoutes(c)
	f.dirty = true
	ctx := t.Context()
	in.ConfirmRouteClosures = true
	for range 2 {
		got, err := c.Request(ctx, in)
		require.NoError(t, err)
		require.Equal(t, "BLOCKED", got.Phase)
		require.Equal(t, 1, codes(got, "LORAWAN_EXCLUSION_UNPROVEN"), "%+v", got.Blockers)
	}
	require.Contains(t, f.closed(), "MARK_COMMAND_SENT")
	require.Contains(t, f.closed(), "CONFIRM_COMMAND_DISPATCH")
	_, err := c.Request(ctx, withdrawal("back"))
	require.NoError(t, err)
	require.Empty(t, f.closed())
}

// A close refused because an activation relies on the record says so, and is
// not reported as a route still draining.
func TestFencedCloseIsRefused(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	f := installRoutes(c)
	f.fenced = "MQTT5"
	in.ConfirmRouteClosures = true
	got, err := c.Request(t.Context(), in)
	require.NoError(t, err)
	require.Equal(t, "BLOCKED", got.Phase)
	require.Equal(t, 1, codes(got, "ROUTE_CLOSURE_REFUSED"), "%+v", got.Blockers)
	require.Zero(t, codes(got, "ROUTE_CLOSING"))
	require.Contains(t, got.Blockers[len(got.Blockers)-1].Subject, "return the tenant to SHADOW first")
}

// A closure left behind is named even when nothing is under way, and an owner
// that cannot be asked is said so.
func TestStatusNamesRoutesLeftClosed(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	f := installRoutes(c)
	ctx := t.Context()
	got, err := c.StatusWithRoutes(ctx, in.Tenant)
	require.NoError(t, err)
	require.True(t, got == nil || len(got.Blockers) == 0, "%+v", got)

	f.state["MQTT5"] = "CLOSED"
	got, err = c.StatusWithRoutes(ctx, in.Tenant)
	require.NoError(t, err)
	require.Equal(t, routesClosed, got.Phase)
	require.Len(t, got.Blockers, 1)
	require.Equal(t, "ROUTE_CLOSED", got.Blockers[0].Code)
	require.Contains(t, got.Blockers[0].Subject, "MQTT5")
	routes, err := c.ClosedRoutes(ctx, in.Tenant)
	require.NoError(t, err)
	require.Equal(t, []ClosedRoute{{cj.DeviceManagement, "MQTT5", "CLOSED", routeCosts["MQTT5"], time.Time{}}}, routes)

	f.lose, f.lostFor = cj.CommandDelivery, cj.RouteCheck
	got, err = c.StatusWithRoutes(ctx, in.Tenant)
	require.NoError(t, err)
	require.Equal(t, 1, codes(got, "ROUTE_STATE_UNAVAILABLE"), "%+v", got.Blockers)
}

func TestReturnReopensRoutesBeforeCompleting(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	f := installRoutes(c)
	ctx := t.Context()
	in.ConfirmRouteClosures = true
	_, err := c.Request(ctx, in)
	require.NoError(t, err)
	for range 6 {
		require.NoError(t, c.Resume(ctx))
	}
	active, err := c.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.True(t, active.Active)
	require.Len(t, f.closed(), 6)

	back := withdrawal("back")
	back.ExpectedRevision, back.ExpectedEffectiveRevision = active.Revision, active.Revision
	_, err = c.Request(ctx, back)
	require.NoError(t, err)
	require.Len(t, f.closed(), 6, "the tenant still enforces")
	f.lose, f.lostFor = cj.CommandDelivery, cj.RouteOpen
	var failed error
	for range 8 {
		failed = errors.Join(failed, c.Resume(ctx))
		if f.lose == "" {
			break
		}
	}
	require.ErrorContains(t, failed, "answer lost")
	got, err := c.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.NotEqual(t, completeActivation, got.Phase, "a failed reopening is tried again")
	ExpireLeaseForTest(t, c.store)
	for range 4 {
		require.NoError(t, c.Resume(ctx))
	}
	got, err = c.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.Equal(t, completeActivation, got.Phase)
	require.Empty(t, f.closed())
}

func TestAbortReopensRoutesBeforeAborted(t *testing.T) {
	c, _, in := abortFixture(t, 2)
	f := installRoutes(c)
	ctx := t.Context()
	f.state["MQTT5"], f.mine["MQTT5"] = "CLOSED", true
	_, err := c.Abort(ctx, in)
	require.NoError(t, err)
	f.lose, f.lostFor = cj.DeviceManagement, cj.RouteOpen
	require.ErrorContains(t, c.Resume(ctx), "answer lost")
	got, err := c.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.Equal(t, abortingActivation, got.Phase)
	f.state["MQTT5"], f.mine["MQTT5"] = "CLOSED", true
	ExpireLeaseForTest(t, c.store)
	require.NoError(t, c.Resume(ctx))
	got, err = c.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.Equal(t, abortedActivation, got.Phase)
	require.Empty(t, f.closed())
}

// An aborted return leaves the tenant enforcing, so its routes stay closed.
func TestAbortedReturnKeepsRoutesClosed(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	installAbortOwners(c, c.store.sys(t.Context()))
	f := installRoutes(c)
	ctx := t.Context()
	in.ConfirmRouteClosures = true
	_, err := c.Request(ctx, in)
	require.NoError(t, err)
	for range 6 {
		require.NoError(t, c.Resume(ctx))
	}
	active, err := c.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.True(t, active.Active)

	back := withdrawal("back")
	back.ExpectedRevision, back.ExpectedEffectiveRevision = active.Revision, active.Revision
	status, err := c.Request(ctx, back)
	require.NoError(t, err)
	require.Equal(t, prepareActivation, status.Phase, "%+v", status.Blockers)
	abort := ControlAbort{Tenant: in.Tenant, RequestID: back.RequestID, ExpectedEpoch: status.Epoch,
		ExpectedIncarnation: status.Incarnation, Actor: "second operator", Reason: "keep enforcing"}
	_, err = c.Abort(ctx, abort)
	require.NoError(t, err)
	require.NoError(t, c.Resume(ctx))
	status, err = c.Abort(ctx, abort)
	require.NoError(t, err)
	require.Equal(t, abortedActivation, status.Phase)
	require.Len(t, f.closed(), 6)
}
