// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestProviderRestoreRequiresPairedBackups(t *testing.T) {
	realm := validProviderPlan().binding()
	prefix := "dcctl-backup-v1:" + realm + ":"
	first, second := strings.Repeat("a", 32), strings.Repeat("b", 32)
	for _, tc := range []struct{ name, um, fleet, previous string }{
		{"identity missing", "", prefix + first, ""},
		{"fleet missing", prefix + first, "", ""},
		{"both missing", "", "", ""},
		{"different moments", prefix + first, prefix + second, ""},
		{"different pair on retry", prefix + second, prefix + second, first},
		{"wrong realm", first, first, ""},
		{"invalid", prefix + "zz", prefix + "zz", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := backupPair(realm, tc.um, tc.fleet, tc.previous)
			require.ErrorIs(t, err, errBackupPair)
		})
	}
	for _, previous := range []string{"", first} {
		got, err := backupPair(realm, prefix+first, prefix+first, previous)
		require.NoError(t, err)
		require.Equal(t, first, got)
	}
}

func TestProviderRestoreOneRequest(t *testing.T) {
	s := providerReceipt{ReservationUID: "reservation", EscrowFingerprint: "fp", BackupPair: strings.Repeat("a", 32), Operation: providerOperation{Kind: "restore", Target: "target", Request: "restore-1", Phase: completedPhase}}
	install := providerOperation{Kind: "install", Target: "target", Request: "different", Phase: "preparing"}
	require.False(t, s.advance(install))
	install.Request = "restore-1"
	require.True(t, s.advance(install))
	require.Equal(t, "restore-1", s.origin())
	require.True(t, s.restoredInstall())
	require.False(t, s.advance(install))

	// Every install in a restored lineage rechecks its databases against
	// the original restore, reattachments included: a Fleet database
	// reverted between an uninstall and the next install would otherwise
	// bring the quarantined grants back.
	s.Operation.Phase = completedPhase
	require.True(t, s.advance(providerOperation{Kind: "uninstall", Target: "target", Request: "remove-1"}))
	require.False(t, s.restoredInstall())
	s.Operation.Phase = completedPhase
	require.True(t, s.advance(providerOperation{Kind: "install", Target: "target", Request: "attach-1"}))
	require.True(t, s.restoredInstall())
	require.Equal(t, "restore-1", s.Origin)
	require.False(t, (providerReceipt{Operation: providerOperation{Kind: "install", Request: "initial-1"}}).restoredInstall())
}

// A completed request never starts another transition, however many
// uninstalls and reattachments have happened since it ran.
func TestProviderLifecycleRefusesSpentRequests(t *testing.T) {
	s := providerReceipt{ReservationUID: "reservation", EscrowFingerprint: "fp", Operation: providerOperation{Kind: "install", Target: "target", Request: "initial-1", Phase: completedPhase}}
	step := func(kind, request string) bool {
		t.Helper()
		before := s
		if !s.advance(providerOperation{Kind: kind, Target: "target", Request: request, Phase: "preparing"}) {
			require.Equal(t, before.Operation, s.Operation)
			return false
		}
		s.Operation.Phase = completedPhase
		return true
	}
	require.True(t, step("uninstall", "remove-1"))
	require.True(t, step("install", "attach-1"))
	// A stale retry of the first uninstall would withdraw the new console.
	require.False(t, step("uninstall", "remove-1"))
	require.False(t, step("uninstall", "initial-1"))
	require.True(t, step("uninstall", "remove-2"))
	require.False(t, step("install", "attach-1"))
	require.False(t, step("install", "remove-1"))
	require.False(t, step("install", "initial-1"))
	require.True(t, step("install", "attach-2"))
	require.Equal(t, "initial-1", s.origin())
	require.ElementsMatch(t, []string{"remove-1", "attach-1", "remove-2"}, s.Retired)

	// A restore hands its own request to the install that publishes it,
	// and that request is then spent like any other.
	s = providerReceipt{ReservationUID: "reservation", EscrowFingerprint: "fp", BackupPair: strings.Repeat("a", 32), Operation: providerOperation{Kind: "restore", Target: "target", Request: "restore-1", Phase: completedPhase}}
	require.True(t, step("install", "restore-1"))
	require.False(t, step("uninstall", "restore-1"))
	require.True(t, step("uninstall", "remove-1"))
	require.False(t, step("install", "restore-1"))
	require.True(t, step("install", "attach-1"))
	require.False(t, step("uninstall", "remove-1"))
	require.True(t, s.validRetired())

	// A receipt whose record of spent requests was tampered with is refused.
	for _, bad := range []providerReceipt{
		{Retired: []string{"remove-1"}},
		{Origin: "initial-1", Retired: []string{"initial-1"}},
		{Origin: "initial-1", Operation: providerOperation{Request: "remove-1"}, Retired: []string{"remove-1"}},
		{Origin: "initial-1", Retired: []string{"remove-1", "remove-1"}},
		{Origin: "initial-1", Retired: []string{"Not A Request"}},
	} {
		require.False(t, bad.validRetired(), "%+v", bad.Retired)
	}
}

func TestProviderGoneRejectsUnlabelledAndTerminatingPods(t *testing.T) {
	for _, name := range []string{"old", brokerService + "-0"} {
		now := metav1.Now()
		pod := &v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "fleet", DeletionTimestamp: &now, Finalizers: []string{"hold"}}, Status: v1.PodStatus{Phase: v1.PodRunning}}
		require.ErrorIs(t, providerGone(t.Context(), fake.NewClientset(pod), "fleet"), errOldProvider)
	}
}
