// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// Both services read the switch, so one that stayed behind refuses it whichever it is.
func TestAlarmOwnersNeedEveryPodAtV23(t *testing.T) {
	for name, tc := range map[string]struct {
		device, user string
		refused      bool
	}{
		"both new":              {"v2.3.0", "v2.3.0", false},
		"device-management old": {"v2.2.0", "v2.3.0", true},
		"user-management old":   {"v2.3.0", "v2.2.0", true},
	} {
		t.Run(name, func(t *testing.T) {
			typed := fake.NewSimpleClientset(
				skipAreaPod("device-management", "device-management", "device-management:"+tc.device, corev1.PodRunning),
				skipAreaPod("user-management", "user-management", "user-management:"+tc.user, corev1.PodRunning))
			st := &State{Instance: "i", ValuesOverlay: map[string]interface{}{"alarmOwnersPreview": map[string]interface{}{"enabled": true}}}
			err := precheckSwitchReleases(t.Context(), typed, st)
			if (err != nil) != tc.refused || (tc.refused && !strings.Contains(err.Error(), "alarmOwnersPreview.enabled needs every pod at v2.3.0")) {
				t.Errorf("got %v, want refused=%v", err, tc.refused)
			}
		})
	}
}
