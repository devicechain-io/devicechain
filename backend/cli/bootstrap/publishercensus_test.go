// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/version"
	fakediscovery "k8s.io/client-go/discovery/fake"
	"k8s.io/client-go/kubernetes/fake"
)

func TestPublisherCensusNeedsAClusterThatNamesTheNode(t *testing.T) {
	on := map[string]any{"claimReadinessCensus": map[string]any{"enabled": true}}
	off := map[string]any{"claimReadinessCensus": map[string]any{"enabled": false}}
	for name, c := range map[string]struct {
		overlay      map[string]any
		major, minor string
		refused      bool
	}{
		"floor":        {on, "1", "30", false},
		"newer":        {on, "1", "33+", false},
		"next major":   {on, "2", "0", false},
		"old":          {on, "1", "29", true},
		"old, managed": {on, "1", "29+", true},
		"unreadable":   {on, "", "", true},
		"off":          {off, "1", "29", false},
		"not set":      {nil, "1", "29", false},
	} {
		t.Run(name, func(t *testing.T) {
			typed := fake.NewSimpleClientset()
			typed.Discovery().(*fakediscovery.FakeDiscovery).FakedServerVersion = &version.Info{Major: c.major, Minor: c.minor, GitVersion: "v" + c.major + "." + c.minor + ".1"}
			err := precheckPublisherCensusWith(typed, &State{Instance: "prod", ValuesOverlay: c.overlay})
			if !c.refused {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, "claimReadinessCensus.enabled")
			require.ErrorContains(t, err, "1.30")
			require.ErrorContains(t, err, "nothing has been changed")
		})
	}
}

// Both verbs need a cluster to drive, so the calls are held by the source, as for the overlay.
func TestPublisherCensusIsCheckedBeforeTheFirstWrite(t *testing.T) {
	calls, _ := overlayCalls(t, "upgrade.go", "Upgrade")
	require.Len(t, calls["precheckPublisherCensus"], 1)
	for _, write := range []string{"planUpgradeInfra", "recordUpgradedVersion", "takeUpgradeClaim", "renewBrokerCertificate", "applyUpgradeInfra", "helmInstall"} {
		require.NotEmpty(t, calls[write], write)
		require.Less(t, calls["precheckPublisherCensus"][0], calls[write][0], write)
	}
	calls, _ = overlayCalls(t, "singletons.go", "stepCheckClusterSingletons")
	require.Len(t, calls["precheckPublisherCensus"], 2, "one for the rehearsal and one for the real run")
	require.NotEmpty(t, calls["precheckSharedStore"])
	require.Less(t, calls["precheckPublisherCensus"][1], calls["precheckSharedStore"][0])
}
