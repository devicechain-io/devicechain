// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"testing"

	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage"
	"helm.sh/helm/v3/pkg/storage/driver"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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
			allowExecutorReviews(typed, func(*authorizationv1.SelfSubjectAccessReview) bool { return true })
			typed.Discovery().(*fakediscovery.FakeDiscovery).FakedServerVersion = &version.Info{Major: c.major, Minor: c.minor, GitVersion: "v" + c.major + "." + c.minor + ".1"}
			err := precheckPublisherCensusWith(t.Context(), typed, &State{Instance: "prod", ValuesOverlay: c.overlay})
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

// Pin ordering in all three verbs in addition to exercising the cluster reads below.
func TestPublisherCensusIsCheckedBeforeTheFirstWrite(t *testing.T) {
	calls, _ := overlayCalls(t, "upgrade.go", "Upgrade")
	require.Len(t, calls["precheckPublisherCensusWith"], 2)
	for _, write := range []string{"beginAreaRemoval", "planUpgradeInfra", "recordUpgradedVersion", "takeUpgradeClaim", "renewBrokerCertificate", "applyUpgradeInfra", "helmInstall"} {
		require.NotEmpty(t, calls[write], write)
		require.Less(t, calls["precheckPublisherCensusWith"][0], calls[write][0], write)
	}
	calls, _ = overlayCalls(t, "install_operator.go", "claimForInstall")
	require.Len(t, calls["precheckInstallReleases"], 1)
	require.Less(t, calls["precheckInstallReleases"][0], calls["ClaimCluster"][0])
	calls, _ = overlayCalls(t, "singletons.go", "stepCheckClusterSingletons")
	require.Len(t, calls["precheckPublisherCensus"], 2, "one for the rehearsal and one for the real run")
	require.NotEmpty(t, calls["precheckSharedStore"])
	require.Less(t, calls["precheckPublisherCensus"][1], calls["precheckSharedStore"][0])
}

// The switch is the operator's. The release catalogue stays dcctl's, alone or beside it.
func TestOnlyThePublisherCensusSwitchIsOperatorTunable(t *testing.T) {
	for _, value := range []string{"enabled: true", "enabled: false"} {
		file := writeOverlayFile(t, "census.yaml", "claimReadinessCensus:\n  "+value+"\n")
		_, err := LoadValuesOverlay([]string{file})
		require.NoError(t, err)
	}
	for _, value := range []string{"release: bogus", "enabled: true\n  release: bogus", "other: 1"} {
		file := writeOverlayFile(t, "census.yaml", "claimReadinessCensus:\n  "+value+"\n")
		_, err := LoadValuesOverlay([]string{file})
		require.ErrorContains(t, err, "claimReadinessCensus")
		require.ErrorContains(t, err, "not an operator-tunable value")
	}
}

func TestInstallChecksExistingPublisherCensus(t *testing.T) {
	for _, minor := range []string{"29+", "30"} {
		t.Run(minor, func(t *testing.T) {
			typed := fake.NewSimpleClientset()
			typed.Discovery().(*fakediscovery.FakeDiscovery).FakedServerVersion = &version.Info{Major: "1", Minor: minor}
			rel := deviceChainRelease("dc-other", "other")
			rel.Info = &release.Info{Status: release.StatusDeployed}
			rel.Config["claimReadinessCensus"] = map[string]any{"enabled": true, "release": "catalogue"}
			records := storage.Init(driver.NewSecrets(typed.CoreV1().Secrets(helmReleaseNamespace)))
			require.NoError(t, records.Create(rel))
			// The most recent attempt lacks a catalogue and failed. Its predecessor is still live.
			failed := deviceChainRelease("dc-other", "other")
			failed.Version, failed.Info.Status = 2, release.StatusFailed
			failed.Config["claimReadinessCensus"] = map[string]any{"enabled": true}
			require.NoError(t, records.Create(failed))
			err := precheckInstallReleases(t.Context(), typed, &State{})
			if minor == "29+" {
				require.ErrorContains(t, err, "1.30")
			} else {
				require.ErrorContains(t, err, "kube-node-lease")
			}
		})
	}
}

func TestPublisherLeaseChecksFollowOwnerEnrolment(t *testing.T) {
	on := map[string]any{"claimReadinessCensus": map[string]any{"enabled": true}}
	stamped := map[string]any{"claimReadinessCensus": map[string]any{"enabled": true, "release": "catalogue"}}
	for _, tc := range []struct {
		name           string
		previous, next map[string]any
		remove         bool
	}{
		{"enable without catalogue", nil, on, false},
		{"disable without catalogue", on, nil, false},
		{"lose catalogue", stamped, on, true},
		{"disable with previous catalogue", stamped, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			typed := fake.NewSimpleClientset()
			typed.Discovery().(*fakediscovery.FakeDiscovery).FakedServerVersion = &version.Info{Major: "1", Minor: "30"}
			var seen []string
			allowExecutorReviews(typed, func(q *authorizationv1.SelfSubjectAccessReview) bool {
				a := q.Spec.ResourceAttributes
				require.Equal(t, "kube-node-lease", a.Namespace)
				require.Equal(t, "dc-prod-owner-review-dci-prod", a.Name)
				seen = append(seen, a.Verb+" "+a.Resource)
				return true
			})
			st := &State{Instance: "prod", ValuesOverlay: tc.next, deployedReleaseValues: tc.previous}
			require.NoError(t, precheckPublisherCensusWith(t.Context(), typed, st))
			if tc.remove {
				require.ElementsMatch(t, []string{"get roles", "delete roles", "get rolebindings", "delete rolebindings"}, seen)
			} else {
				require.Empty(t, seen)
			}
		})
	}
}

func TestInstallCensusWithoutCatalogueNeedsNoLeaseRole(t *testing.T) {
	typed := fake.NewSimpleClientset()
	typed.Discovery().(*fakediscovery.FakeDiscovery).FakedServerVersion = &version.Info{Major: "1", Minor: "30"}
	rel := deviceChainRelease("dc-other", "other")
	rel.Info = &release.Info{Status: release.StatusDeployed}
	rel.Config["claimReadinessCensus"] = map[string]any{"enabled": true}
	records := storage.Init(driver.NewSecrets(typed.CoreV1().Secrets(helmReleaseNamespace)))
	require.NoError(t, records.Create(rel))
	require.NoError(t, precheckInstallReleases(t.Context(), typed, &State{}))
}

func TestPublisherLeasePermission(t *testing.T) {
	for _, deny := range []string{"create roles", "create rolebindings", "bind roles", "escalate roles"} {
		t.Run(deny, func(t *testing.T) {
			typed := fake.NewSimpleClientset()
			typed.Discovery().(*fakediscovery.FakeDiscovery).FakedServerVersion = &version.Info{Major: "1", Minor: "30"}
			allowExecutorReviews(typed, func(q *authorizationv1.SelfSubjectAccessReview) bool {
				a := q.Spec.ResourceAttributes
				require.Equal(t, "kube-node-lease", a.Namespace)
				return a.Verb+" "+a.Resource != deny && a.Resource != "leases"
			})
			st := &State{Instance: "prod", releaseCatalogue: "catalogue", ValuesOverlay: map[string]any{"claimReadinessCensus": map[string]any{"enabled": true}}}
			require.ErrorContains(t, precheckPublisherCensusWith(t.Context(), typed, st), "kube-node-lease")
		})
	}
}

func TestPublisherCensusCannotLeaveGrantsOnSkippedUpgrade(t *testing.T) {
	st := &State{Instance: "prod", SkipInfrastructure: true, ValuesOverlayRecorded: map[string]any{"claimReadinessCensus": map[string]any{"enabled": true}}}
	require.ErrorContains(t, precheckPublisherCensusWith(t.Context(), fake.NewSimpleClientset(), st), "--skip-infrastructure")
	st.ValuesOverlayRecorded = nil
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "dc-nats-0", Namespace: InstanceNamespace(st.Instance)}}
	require.ErrorContains(t, precheckPublisherCensusWith(t.Context(), fake.NewSimpleClientset(pod), st), "--skip-infrastructure")
	for _, marker := range []string{"dc_observer", "$SYS.REQ.SERVER.*.LEAFZ", "$SYS.REQ.SERVER.*.GATEWAYZ", "$SYS.REQ.SERVER.*.ROUTEZ"} {
		cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: natsStatefulSetName + "-config", Namespace: InstanceNamespace(st.Instance)},
			Data: map[string]string{"nats.conf": marker}}
		require.ErrorContains(t, precheckPublisherCensusWith(t.Context(), fake.NewSimpleClientset(cm), st), "--skip-infrastructure")
	}
}

func TestPublisherLeaseHolderCanDelegateWithoutBindOrEscalate(t *testing.T) {
	typed := fake.NewSimpleClientset()
	typed.Discovery().(*fakediscovery.FakeDiscovery).FakedServerVersion = &version.Info{Major: "1", Minor: "30"}
	allowExecutorReviews(typed, func(q *authorizationv1.SelfSubjectAccessReview) bool {
		a := q.Spec.ResourceAttributes
		require.Equal(t, "kube-node-lease", a.Namespace)
		if a.Resource == "leases" {
			return a.Group == "coordination.k8s.io" && a.Verb == "get" && a.Name == ""
		}
		require.Equal(t, "rbac.authorization.k8s.io", a.Group)
		if a.Verb == "create" {
			require.Empty(t, a.Name)
		} else {
			require.Equal(t, "dc-prod-owner-review-dci-prod", a.Name)
		}
		return a.Verb != "bind" && a.Verb != "escalate"
	})
	st := &State{Instance: "prod", releaseCatalogue: "catalogue", ValuesOverlay: map[string]any{"claimReadinessCensus": map[string]any{"enabled": true}}}
	require.NoError(t, precheckPublisherCensusWith(t.Context(), typed, st))
}
