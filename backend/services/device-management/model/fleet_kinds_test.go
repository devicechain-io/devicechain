// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"os"
	"os/exec"
	"testing"

	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/stretchr/testify/require"
)

// ledger.Register is irreversible. Run just the requesting test in a fresh
// process so it exercises real startup wiring without enabling other tests.
func inFleetMembershipPreview(t *testing.T) bool {
	t.Helper()
	const marker = "DC_TEST_FLEET_MEMBERSHIP_PREVIEW"
	if os.Getenv(marker) == t.Name() {
		registerFleetMembershipPreview()
		return true
	}
	binary, err := os.Executable()
	require.NoError(t, err)
	cmd := exec.CommandContext(t.Context(), binary, "-test.run=^"+t.Name()+"$", "-test.v")
	cmd.Env = append(os.Environ(), marker+"="+t.Name())
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)
	// A pattern that matched nothing would also exit 0.
	require.Contains(t, string(output), "--- PASS: "+t.Name()+" ", "the Preview child never ran the test")
	return false
}

// The registry, not a test override, makes config.set executable: create accepts it on a served build.
func TestConfigSetIsRegisteredByThisArea(t *testing.T) {
	require.True(t, ledger.Served)
	require.True(t, ledger.Executable(FleetKindConfigSet))
	require.True(t, fleetKindExecutable(FleetKindConfigSet))
	require.False(t, fleetKindExecutable("custody.transfer"))
	require.Error(t, ledger.Register(fleetKind(FleetKindConfigSet)), "a second registration is refused")
}

func TestFleetKnownKinds(t *testing.T) {
	require.Equal(t, []string{"config.set", "devices.setEnabled", "facets.set", "groups.membership", "ota.assign", "commands.send"}, fleetKnownKinds[:])
}

func TestFleetKindAvailabilityRequiresAnImplementedDriver(t *testing.T) {
	require.False(t, ledger.Executable(FleetKindGroupsMembership))
	// A list from a newer build cannot confer a driver on this one.
	executable := []string{FleetKindConfigSet, FleetKindDevicesSetEnabled, FleetKindFacetsSet, FleetKindGroupsMembership}
	require.Equal(t, []FleetKindAvailability{
		{FleetKindConfigSet, 1, true},
		{FleetKindDevicesSetEnabled, 2, true},
		{FleetKindFacetsSet, 2, true},
		{FleetKindGroupsMembership, 2, false},
		{FleetKindOTAAssign, 4, false},
		{FleetKindCommandsSend, 5, false},
	}, FleetOperationKindAvailability(executable, nil))
	require.Contains(t, FleetOperationKindAvailability(nil, nil), FleetKindAvailability{FleetKindDevicesSetEnabled, 2, false})
}
