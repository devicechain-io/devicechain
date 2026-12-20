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
	require.False(t, s.advance(install))
}

func TestProviderGoneRejectsUnlabelledAndTerminatingPods(t *testing.T) {
	for _, name := range []string{"old", brokerService + "-0"} {
		now := metav1.Now()
		pod := &v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "fleet", DeletionTimestamp: &now, Finalizers: []string{"hold"}}, Status: v1.PodStatus{Phase: v1.PodRunning}}
		require.ErrorIs(t, providerGone(t.Context(), fake.NewClientset(pod), "fleet"), errOldProvider)
	}
}
