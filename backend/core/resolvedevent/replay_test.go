// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package resolvedevent

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReplayEligible(t *testing.T) {
	current := ReplayDevice{Token: "device", Incarnation: 42}
	for _, tc := range []struct {
		name        string
		kind        PrincipalKind
		stage       FailureStage
		incarnation uint64
		want        ReplayReason
	}{
		{"direct decode", PrincipalKind_DEVICE_DIRECT, FailureStage_POST_AUTH_DECODE, 42, ReplayAllowed},
		{"direct persistence", PrincipalKind_DEVICE_DIRECT, FailureStage_PERSISTENCE, 42, ReplayAllowed},
		{"token reused", PrincipalKind_DEVICE_DIRECT, FailureStage_POST_AUTH_RESOLVE, 41, ReplayIncarnationMismatch},
		{"incarnation unknown", PrincipalKind_DEVICE_DIRECT, FailureStage_PERSISTENCE, 0, ReplayIncarnationMismatch},
		{"stage before auth", PrincipalKind_DEVICE_DIRECT, FailureStage_PRE_AUTH, 42, ReplayBeforeAuthentication},
		{"stage unknown", PrincipalKind_DEVICE_DIRECT, FailureStage_FAILURE_STAGE_UNSPECIFIED, 42, ReplayBeforeAuthentication},
		{"gateway", PrincipalKind_GATEWAY_DELEGATED, FailureStage_POST_AUTH_RESOLVE, 42, ReplayDelegatedNotRevalidated},
		{"integration", PrincipalKind_INTEGRATION_DELEGATED, FailureStage_POST_AUTH_DECODE, 42, ReplayDelegatedNotRevalidated},
		{"broker connection", PrincipalKind_BROKER_TOPIC_ASSERTED, FailureStage_POST_AUTH_RESOLVE, 42, ReplayAllowed},
		{"broker connection, token reused", PrincipalKind_BROKER_TOPIC_ASSERTED, FailureStage_POST_AUTH_RESOLVE, 41, ReplayIncarnationMismatch},
		{"demotion", PrincipalKind_PLATFORM, FailureStage_PERSISTENCE, 42, ReplayPlatformAuthored},
		{"unknown", PrincipalKind_UNKNOWN, FailureStage_PERSISTENCE, 42, ReplayUnknownProvenance},
	} {
		t.Run(tc.name, func(t *testing.T) {
			principal := "device"
			if tc.kind == PrincipalKind_BROKER_TOPIC_ASSERTED {
				principal = "" // the broker names a token, never a principal
			}
			p := &PFailureProvenance{PrincipalKind: tc.kind, PrincipalId: principal,
				TargetDeviceToken: "device", TargetDeviceIncarnation: tc.incarnation, Stage: tc.stage}
			eligible, reason := ReplayEligible(p, current)
			require.Equal(t, tc.want, reason)
			require.Equal(t, tc.want == ReplayAllowed, eligible)
		})
	}
	eligible, reason := ReplayEligible(nil, current)
	require.False(t, eligible)
	require.Equal(t, ReplayUnknownProvenance, reason)
}
