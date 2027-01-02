// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package consoleread

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/callerread"
	"github.com/devicechain-io/dc-microservice/callerread/callerreadtest"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

// as is the context the GraphQL handler gives a resolver for this caller's request.
func as(t *testing.T, c callerreadtest.Caller) context.Context {
	ctx := auth.WithClaims(core.WithTenant(t.Context(), c.Claims.Tenant), c.Claims)
	return auth.WithBearer(ctx, c.Token)
}

// Each person gets from the assistant's reads exactly what they get by asking the areas
// themselves, across two tenants and members limited to one customer. The MCP server's device
// tools are held to the same contract.
func TestConsoleReadsAnswerAsADirectReadDoes(t *testing.T) {
	world := callerreadtest.New(t)
	r := NewAt(world.URL)
	world.Check(t, callerreadtest.Reads{
		Devices: func(c callerreadtest.Caller, tokens []string) ([]callerread.Device, error) {
			return r.Devices(as(t, c), tokens)
		},
		ListDevices: func(c callerreadtest.Caller) ([]callerread.Device, int, error) {
			page, err := r.ListDevices(as(t, c), 1, DeviceFilter{})
			return page.Devices, page.Total, err
		},
		DeviceStates: func(c callerreadtest.Caller, tokens []string) ([]callerread.DeviceState, error) {
			return r.DeviceStates(as(t, c), tokens)
		},
		Measurements: func(c callerreadtest.Caller, token string) ([]callerread.Measurement, error) {
			return r.Measurements(as(t, c), token)
		},
		Alarms: func(c callerreadtest.Caller) ([]callerread.Alarm, int, error) {
			page, err := r.ActiveAlarms(as(t, c), 1, "")
			return page.Alarms, page.Total, err
		},
	})
}

// A request without a caller's token, and one that asks for too much or for nothing, is refused
// before anything is sent.
func TestConsoleReadsRefuseBeforeSending(t *testing.T) {
	world := callerreadtest.New(t)
	r := NewAt(world.URL)
	caller := as(t, world.Callers[0])
	many := make([]string, MaxRows+1)
	for i := range many {
		many[i] = fmt.Sprint("pump-", i)
	}

	for name, ctx := range map[string]context.Context{
		"no request": t.Context(), "claims without a token": auth.WithClaims(t.Context(), world.Callers[0].Claims),
	} {
		_, err := r.Devices(ctx, []string{"pump-1"})
		require.ErrorIs(t, err, auth.ErrUnauthenticated, name)
		_, err = r.ListDevices(ctx, 1, DeviceFilter{})
		require.ErrorIs(t, err, auth.ErrUnauthenticated, name)
		_, err = r.DeviceStates(ctx, []string{"pump-1"})
		require.ErrorIs(t, err, auth.ErrUnauthenticated, name)
		_, err = r.Measurements(ctx, "pump-1")
		require.ErrorIs(t, err, auth.ErrUnauthenticated, name)
		_, err = r.ActiveAlarms(ctx, 1, "")
		require.ErrorIs(t, err, auth.ErrUnauthenticated, name)
	}
	for name, tokens := range map[string][]string{"none": nil, "blank": {"pump-1", ""}, "too many": many} {
		_, err := r.Devices(caller, tokens)
		require.ErrorIs(t, err, ErrTokens, name)
		_, err = r.DeviceStates(caller, tokens)
		require.ErrorIs(t, err, ErrTokens, name)
	}
	_, err := r.Measurements(caller, "")
	require.ErrorIs(t, err, ErrTokens)
	require.Empty(t, world.Bearers())
	_, err = r.Devices(caller, many[:MaxRows])
	require.NoError(t, err)
}

// A page is never larger than MaxRows, and the page and filter asked for are the ones sent. The
// alarms are always the active ones.
func TestConsoleListsAreOneBoundedPage(t *testing.T) {
	var body struct {
		Variables struct{ Criteria map[string]any }
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body.Variables.Criteria = nil
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = w.Write([]byte(`{"data":{"devices":{"results":[],"pagination":{"totalRecords":60}}}}`))
	}))
	defer srv.Close()
	ctx := auth.WithBearer(t.Context(), "caller")
	r := NewAt(func(string) string { return srv.URL })

	page, err := r.ListDevices(ctx, 3, DeviceFilter{NameContains: "north", DeviceType: "pump"})
	require.NoError(t, err)
	require.Equal(t, 60, page.Total)
	require.Equal(t, map[string]any{"pageNumber": 3.0, "pageSize": 25.0, "deviceType": "pump", "nameContains": "north"}, body.Variables.Criteria)
	_, err = r.ListDevices(ctx, -1, DeviceFilter{})
	require.NoError(t, err)
	require.Equal(t, map[string]any{"pageNumber": 1.0, "pageSize": 25.0}, body.Variables.Criteria)

	_, err = r.ActiveAlarms(ctx, 2, "pump-1")
	require.NoError(t, err)
	require.Equal(t, map[string]any{"pageNumber": 2.0, "pageSize": 25.0, "state": "ACTIVE", "originatorType": "device",
		"originatorToken": "pump-1"}, body.Variables.Criteria)
	_, err = r.ActiveAlarms(ctx, 0, "")
	require.NoError(t, err)
	require.Equal(t, map[string]any{"pageNumber": 1.0, "pageSize": 25.0, "state": "ACTIVE"}, body.Variables.Criteria)
}

// The caller's token goes to the area that owns the data and nowhere else.
func TestConsoleReadsSendTheTokenOnlyToTheOwningArea(t *testing.T) {
	require.Equal(t, "http://device-state:8080/graphql", New().url("device-state"))

	var followed bool
	mux := http.NewServeMux()
	mux.HandleFunc("/graphql", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
	})
	mux.HandleFunc("/elsewhere", func(http.ResponseWriter, *http.Request) { followed = true })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	var areas []string
	r := NewAt(func(area string) string { areas = append(areas, area); return srv.URL + "/graphql" })
	ctx := auth.WithBearer(t.Context(), "caller")

	_, err := r.Devices(ctx, []string{"pump-1"})
	require.ErrorContains(t, err, "HTTP 307")
	_, err = r.ListDevices(ctx, 1, DeviceFilter{})
	require.ErrorContains(t, err, "HTTP 307")
	_, err = r.DeviceStates(ctx, []string{"pump-1"})
	require.ErrorContains(t, err, "HTTP 307")
	_, err = r.Measurements(ctx, "pump-1")
	require.ErrorContains(t, err, "HTTP 307")
	_, err = r.ActiveAlarms(ctx, 1, "")
	require.ErrorContains(t, err, "HTTP 307")
	require.False(t, followed, "a redirect was followed with the caller's token")
	require.Equal(t, []string{"device-management", "device-management", "device-state", "device-state", "device-management"}, areas)
}
