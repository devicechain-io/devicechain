// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package automationreview

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/svcclient"
)

// stalledServer answers only once release is closed (or the request is abandoned), and counts the
// requests that reached it. Cleanup closes release before the server, so a handler still holding a
// request returns and the server's Close does not wait on it.
func stalledServer(t *testing.T, answer http.HandlerFunc) (*httptest.Server, chan struct{}) {
	t.Helper()
	release, reached := make(chan struct{}), make(chan struct{}, 16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		if answer != nil {
			answer(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	return srv, reached
}

func promptServer(t *testing.T, answer http.HandlerFunc) (*httptest.Server, chan struct{}) {
	t.Helper()
	reached := make(chan struct{}, 16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached <- struct{}{}
		answer(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, reached
}

func mintAnswer(w http.ResponseWriter, _ *http.Request) {
	_ = json.NewEncoder(w).Encode(auth.ServiceTokenResponse{Token: "service-token", ExpiresAt: 1 << 40})
}

func standingAnswer(w http.ResponseWriter, _ *http.Request) {
	_, _ = w.Write([]byte(`{"data":{"principalStanding":[{"principal":"alice@example.com","qualifies":true}]}}`))
}

// The bulk-change standing question, asked through the real StandingClient and svcclient by a
// caller that set no deadline, returns no answer within FleetStandingTimeout whether the token
// mint or the standing query itself never answers. svcclient's own per-request bound is longer
// (10 s), so only the deadline BulkChangeGranteeStanding puts on the context it hands the client
// can end the wait in time: a client that dropped that context, or a mint that waited on its own
// clock instead of the caller's, fails here. A watchdog independent of the call fails the test
// rather than hanging the run.
func TestStandingThroughTheRealClientIsBoundedForACallerWithNoDeadline(t *testing.T) {
	if model.FleetStandingTimeout >= 10*time.Second {
		t.Fatalf("FleetStandingTimeout (%s) is not shorter than svcclient's own request bound (10s); "+
			"this test can no longer tell which bound ended the wait", model.FleetStandingTimeout)
	}
	const tolerance = 2 * time.Second
	for _, tc := range []struct {
		name         string
		stallMint    bool
		wantQueryHit bool
	}{
		{name: "the mint never answers", stallMint: true},
		{name: "the standing query never answers", stallMint: false, wantQueryHit: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var mint, endpoint *httptest.Server
			var mintHit, queryHit chan struct{}
			if tc.stallMint {
				mint, mintHit = stalledServer(t, mintAnswer)
				endpoint, queryHit = promptServer(t, standingAnswer)
			} else {
				mint, mintHit = promptServer(t, mintAnswer)
				endpoint, queryHit = stalledServer(t, standingAnswer)
			}
			host, portText, err := net.SplitHostPort(mint.Listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			port, err := strconv.Atoi(portText)
			if err != nil {
				t.Fatal(err)
			}
			client := svcclient.New(config.UserManagementConfiguration{Hostname: host, Port: uint32(port), InternalPort: uint32(port)},
				"secret", "device-management", []string{string(auth.TenantRead)})
			api := &model.Api{PrincipalStanding: NewStandingClient(client, endpoint.URL)}
			ctx := core.WithTenant(context.Background(), "acme")
			if _, bounded := ctx.Deadline(); bounded {
				t.Fatal("the caller's context must carry no deadline for this test to mean anything")
			}

			type result struct {
				got *bool
				err error
			}
			done := make(chan result, 1)
			start := time.Now()
			go func() {
				got, err := api.BulkChangeGranteeStanding(ctx, "alice@example.com")
				done <- result{got, err}
			}()
			var r result
			select {
			case r = <-done:
			case <-time.After(model.FleetStandingTimeout + 3*tolerance):
				t.Fatalf("no return %s after the call began; FleetStandingTimeout is %s", time.Since(start), model.FleetStandingTimeout)
			}
			elapsed := time.Since(start)
			if r.err != nil || r.got != nil {
				t.Fatalf("a stalled peer = %v, %v; want no answer and no error", r.got, r.err)
			}
			if elapsed > model.FleetStandingTimeout+tolerance {
				t.Fatalf("returned after %s; want within FleetStandingTimeout (%s) plus %s", elapsed, model.FleetStandingTimeout, tolerance)
			}
			if elapsed < model.FleetStandingTimeout-tolerance {
				t.Fatalf("returned after %s, well short of FleetStandingTimeout (%s): the stall was not what ended the call", elapsed, model.FleetStandingTimeout)
			}
			if len(mintHit) == 0 {
				t.Fatal("the mint was never reached")
			}
			if got := len(queryHit) > 0; got != tc.wantQueryHit {
				t.Fatalf("standing query reached = %v; want %v", got, tc.wantQueryHit)
			}
		})
	}
}
