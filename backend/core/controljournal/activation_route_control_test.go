// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A routes request reaches the handler only signed under its own purpose, for
// this boot and in time.
func TestRouteControlTLS(t *testing.T) {
	f := newOperationFixture(t)
	applied := 0
	tr := NewOwnerTransport(f.p, nil)
	tr.Routes = func(_ context.Context, p *OwnerProcess, raw []byte) ([]byte, error) {
		return p.AnswerRoutes(raw, func(q RouteControl) ([]RouteState, error) {
			applied++
			return []RouteState{{Route: "MQTT5", State: "OPEN"}}, nil
		})
	}
	addr := serveWire(t, tr, nil)
	good := RouteControl{Verb: RouteCheck, Tenant: "acme", RequestID: "one", Actor: "operator", Reason: "test",
		Boot: f.op.Boot, Deadline: time.Now().UTC().Add(5 * time.Second)}
	send := func(q RouteControl, purpose ActivationPurpose) ([]byte, []byte, error) {
		payload, err := q.Encode()
		require.NoError(t, err)
		request := signed(t, purpose, f.issuer, payload)
		answer, _, err := callOwner(t.Context(), addr, f.op.Boot, f.keys(), "routes", request)
		return request, answer, err
	}
	request, answer, err := send(good, PurposeRouteControl)
	require.NoError(t, err)
	routes, err := OpenRouteControlAnswer(request, answer)
	require.NoError(t, err)
	require.Equal(t, "MQTT5", routes[0].Route)
	require.Equal(t, 1, applied)

	other := good
	other.Verb = RouteClose
	otherRequest, _, err := send(other, PurposeRouteControl)
	require.NoError(t, err)
	_, err = OpenRouteControlAnswer(otherRequest, answer)
	require.ErrorIs(t, err, ErrOwnerProof, "an answer to another request")

	expired, long, elsewhere := good, good, good
	expired.Deadline = time.Now().UTC().Add(-time.Second)
	long.Deadline = time.Now().UTC().Add(OperationLifetime + time.Minute)
	elsewhere.Boot.KeyID = "another"
	for name, q := range map[string]RouteControl{"expired": expired, "too long": long, "another boot": elsewhere} {
		_, _, err = send(q, PurposeRouteControl)
		require.Error(t, err, name)
	}
	_, _, err = send(good, PurposeActivationBinding)
	require.Error(t, err, "another purpose's signature")
	payload, err := good.Encode()
	require.NoError(t, err)
	_, _, err = callOwner(t.Context(), addr, f.op.Boot, f.keys(), "routes", payload)
	require.Error(t, err, "unsigned")
	require.Equal(t, 2, applied)

	// An owner whose query finds no user hands over an empty list, not nil.
	empty := NewOwnerTransport(f.p, nil)
	names := []string{"HTTP_PULL", "DESIRED_CONFIGURATION", "MQTT5", "MARK_COMMAND_SENT", "CONFIRM_COMMAND_DISPATCH"}
	for _, name := range names {
		empty.Routes = func(_ context.Context, p *OwnerProcess, raw []byte) ([]byte, error) {
			return p.AnswerRoutes(raw, func(RouteControl) ([]RouteState, error) {
				return []RouteState{{Route: name, State: "OPEN", Users: []string{}}}, nil
			})
		}
		answer, _, err := callOwner(t.Context(), serveWire(t, empty, nil), f.op.Boot, f.keys(), "routes", request)
		require.NoError(t, err, name)
		routes, err := OpenRouteControlAnswer(request, answer)
		require.NoError(t, err, name)
		require.Equal(t, []RouteState{{Route: name, State: "OPEN"}}, routes)
	}

	closed := serveWire(t, NewOwnerTransport(f.p, nil), nil)
	_, _, err = callOwner(t.Context(), closed, f.op.Boot, f.keys(), "routes", request)
	require.Error(t, err, "a build with no handler")
}
