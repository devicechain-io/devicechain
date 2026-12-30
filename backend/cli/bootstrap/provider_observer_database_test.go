// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"crypto/rand"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestObserverFirstUse(t *testing.T) {
	inputs := providerTestInputs()
	p := validProviderPlan()
	um, fleet, err := p.connections(inputs)
	require.NoError(t, err)
	r := providerRun{um: um, fleet: fleet, inputs: inputs}
	for _, bad := range []string{"", "short", um.ownerPass, um.runtimePass, fleet.ownerPass, fleet.runtimePass} {
		inputs["fleet-observer"] = []byte(bad)
		_, err := r.observerConnection()
		require.ErrorIs(t, err, errCustody)
		require.NotContains(t, err.Error(), "password=")
	}
	inputs["fleet-observer"] = []byte(rand.Text())
	r.s.inspect = true
	dsn, err := r.provisionObserver(t.Context())
	require.ErrorIs(t, err, errCustody)
	require.Empty(t, dsn)
}

func TestObserverRejectsOwnerDSN(t *testing.T) {
	inputs := providerTestInputs()
	p := validProviderPlan()
	um, fleet, err := p.connections(inputs)
	require.NoError(t, err)
	console := fleet.dsn(true)
	inputs["fleet-observer"] = []byte(rand.Text() + "@:/?#")
	r := providerRun{um: um, fleet: fleet, inputs: inputs}
	d, err := r.observerConnection()
	require.NoError(t, err)
	u, err := url.Parse(d.dsn(true))
	require.NoError(t, err)
	require.Equal(t, "inventory_fleet_observer", u.User.Username())
	require.NotEqual(t, fleet.owner, u.User.Username())
	password, ok := u.User.Password()
	require.True(t, ok && password == string(inputs["fleet-observer"]))
	require.Equal(t, "fleet", u.Query().Get("search_path"))
	require.Equal(t, "verify-full", u.Query().Get("sslmode"))
	require.Equal(t, console, fleet.dsn(true))
}
