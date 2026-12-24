// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

// Every way an owner's evidence can fall short leaves a named route open.
func TestOpenRoutesNeedEveryRouteOnce(t *testing.T) {
	for owner, required := range ownerRoutes {
		clear := ReadinessEvidence{}
		for _, route := range required {
			clear.Routes = append(clear.Routes, RouteEvidence{Route: route, Excluded: true})
		}
		require.Empty(t, clear.OpenRoutes(owner))
		for i, route := range required {
			for name, routes := range map[string][]RouteEvidence{
				"missing":  slices.Delete(slices.Clone(clear.Routes), i, i+1),
				"twice":    append(slices.Clone(clear.Routes), clear.Routes[i]),
				"open":     append(slices.Delete(slices.Clone(clear.Routes), i, i+1), RouteEvidence{Route: route}),
				"disputed": append(slices.Clone(clear.Routes), RouteEvidence{Route: route, Excluded: true, Subject: "devices: 1"}),
			} {
				require.Equal(t, []string{route}, ReadinessEvidence{Routes: routes}.OpenRoutes(owner), "%s %s", owner, name)
			}
		}
		// A route this list does not name is still a way to send.
		require.Equal(t, []string{"CARRIER_PIGEON"}, ReadinessEvidence{Routes: append(slices.Clone(clear.Routes), RouteEvidence{Route: "CARRIER_PIGEON"})}.OpenRoutes(owner))
		// Device-management only counts what an adapter could use. Command-delivery judges it.
		adapter := ReadinessEvidence{Routes: append(slices.Clone(clear.Routes), RouteEvidence{Route: "LWM2M", Subject: "definitions: 1"})}
		if owner == DeviceManagement {
			require.Empty(t, adapter.OpenRoutes(owner))
		} else {
			require.Equal(t, []string{"LWM2M"}, adapter.OpenRoutes(owner))
		}
	}
	require.NotEmpty(t, ReadinessEvidence{}.OpenRoutes(UserManagement))
	pull := ReadinessEvidence{Routes: []RouteEvidence{{Route: "HTTP_PULL", Subject: "CLOSED"}}}
	require.NotContains(t, pull.OpenRoutes(CommandDelivery), "HTTP_PULL")
	require.Contains(t, pull.OpenRoutes(DeviceManagement), "HTTP_PULL", "a note is not device-management's proof")
	pull.Routes[0].Subject = "CLOSING (0 outstanding attempts)"
	require.Contains(t, pull.OpenRoutes(CommandDelivery), "HTTP_PULL")
}

// The owner's own check runs for the release's tenant before anything is installed, and a refusal
// neither installs the release nor removes the one that is still running out.
func TestRenewalNeedsTheOwnersOwnCheck(t *testing.T) {
	f := newOperationFixture(t)
	tr, request := f.renewalFixture(t, 20*time.Second)
	tenant := core.WithTenant(t.Context(), f.op.TenantId)
	for _, refuse := range []error{ErrOwnerProof, ErrStoreUnavailable} {
		api := &wireAPI{refuse: refuse}
		tr.api = api
		_, err := tr.challenge(t.Context(), request, true)
		require.ErrorIs(t, err, refuse)
		require.Equal(t, []string{f.op.TenantId}, api.checked)
		_, err = tr.Released(tenant)
		require.Error(t, err, "a refused renewal was installed")
	}
	tr.api = nil
	_, err := tr.challenge(t.Context(), request, true)
	require.ErrorIs(t, err, ErrStoreUnavailable)

	tr.api = &wireAPI{}
	_, err = tr.challenge(t.Context(), request, true)
	require.NoError(t, err)
	tr.api = &wireAPI{refuse: errors.Join(ErrStoreUnavailable, errors.New("busy"))}
	_, err = tr.challenge(t.Context(), request, true)
	require.Error(t, err)
	_, err = tr.Released(tenant)
	require.NoError(t, err, "one unreadable check must not end a release early")
}
