// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && claimsfixture

package model

import (
	"crypto/ed25519"
	"testing"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/stretchr/testify/require"
)

// The signed answer of a tenant with nothing on any route, the ordinary case
// before enforcement, must read back.
func TestClaimsV20CDRouteAnswerPostgres(t *testing.T) {
	api, ctx, _ := historyPostgres(t, "dcclaimsrouteanswer")
	require.NoError(t, initializeCleanHistory(api.RDB.DB(ctx), historyKey(t, api, ctx)))
	const tenant = "acme"
	issuer := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	process, boot := cj.NewOwnerForTest(t, cj.OwnerBoot{Instance: "instance", Namespace: "instance", ServiceAccount: "owner",
		AccountUID: "account", PodName: "owner-0", PodUID: "pod", Area: cj.CommandDelivery, Release: "v2.0.0", ImageDigest: "sha256:test",
		ContainerID: "containerd://test", StartedAt: time.Now().UTC().Truncate(time.Microsecond)}, issuer)
	for _, verb := range []string{cj.RouteCheck, cj.RouteClose, cj.RouteOpen} {
		payload, err := cj.RouteControl{Verb: verb, Tenant: tenant, RequestID: "one", Actor: "operator",
			Reason: cj.RouteRequestReason + "one: test", Boot: boot, Deadline: time.Now().UTC().Add(5 * time.Second)}.Encode()
		require.NoError(t, err)
		request, err := cj.SignActivationEvidence(cj.PurposeRouteControl, issuer, payload)
		require.NoError(t, err)
		answer, err := api.AnswerRoutes(ctx, process, request)
		require.NoError(t, err, verb)
		routes, err := cj.OpenRouteControlAnswer(request, answer)
		require.NoError(t, err, verb)
		require.Len(t, routes, len(requestedCommandRoutes))
		for _, r := range routes {
			require.Empty(t, r.Users)
			require.Equal(t, verb == cj.RouteClose, r.State != RouteOpen, "%s %s", verb, r.Route)
		}
	}
}
