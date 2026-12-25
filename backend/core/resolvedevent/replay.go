// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package resolvedevent

// ReplayDevice identifies the current device record in the failure's tenant.
type ReplayDevice struct {
	Token       string
	Incarnation uint64
}

// ReplayReason explains why the recorded provenance does or does not permit replay.
type ReplayReason string

const (
	ReplayAllowed                 ReplayReason = "ELIGIBLE"
	ReplayUnknownProvenance       ReplayReason = "UNKNOWN_PROVENANCE"
	ReplayDelegatedNotRevalidated ReplayReason = "DELEGATED_NOT_REVALIDATED"
	ReplayBeforeDevice            ReplayReason = "MESSAGE_OLDER_THAN_DEVICE"
	ReplayPlatformAuthored        ReplayReason = "PLATFORM_AUTHORED"
	ReplayIncarnationMismatch     ReplayReason = "INCARNATION_MISMATCH"
	ReplayTargetMismatch          ReplayReason = "TARGET_MISMATCH"
	ReplayBeforeAuthentication    ReplayReason = "STAGE_NOT_AFTER_AUTHENTICATION"
)

// ReplayPresenceRefused is the detail code for a connect or disconnect event. Presence is
// repaired from the live connection; replaying an old transition would record it out of order.
const ReplayPresenceRefused = "PRESENCE_NOT_REPLAYABLE"

// ReplayEligible checks recorded authority against the current device in the failure's
// tenant. The caller supplies that device from the tenant-scoped registry. A broker-asserted
// event names a token, not the device that held it, so the registry's owner must also check
// that the message was received while the current device held the token (ReplayBeforeDevice).
func ReplayEligible(provenance *PFailureProvenance, currentDevice ReplayDevice) (bool, ReplayReason) {
	switch provenance.GetPrincipalKind() {
	case PrincipalKind_DEVICE_DIRECT, PrincipalKind_BROKER_TOPIC_ASSERTED:
	case PrincipalKind_GATEWAY_DELEGATED, PrincipalKind_INTEGRATION_DELEGATED:
		return false, ReplayDelegatedNotRevalidated
	case PrincipalKind_PLATFORM:
		return false, ReplayPlatformAuthored
	default:
		return false, ReplayUnknownProvenance
	}
	switch provenance.Stage {
	case FailureStage_POST_AUTH_DECODE, FailureStage_POST_AUTH_RESOLVE, FailureStage_PERSISTENCE:
	default:
		return false, ReplayBeforeAuthentication
	}
	if provenance.TargetDeviceIncarnation == 0 || provenance.TargetDeviceIncarnation != currentDevice.Incarnation {
		return false, ReplayIncarnationMismatch
	}
	if provenance.TargetDeviceToken == "" || provenance.TargetDeviceToken != currentDevice.Token ||
		(provenance.PrincipalKind == PrincipalKind_DEVICE_DIRECT && provenance.PrincipalId != provenance.TargetDeviceToken) {
		return false, ReplayTargetMismatch
	}
	return true, ReplayAllowed
}

// BindTarget records the resolved target and the source's authority for it. Without a
// target incarnation, the provenance carries UNKNOWN authority.
func (p *PFailureProvenance) BindTarget(kind PrincipalKind, principalId, tenant, target string, incarnation uint64) {
	if target == "" || incarnation == 0 {
		kind, principalId = PrincipalKind_UNKNOWN, ""
	}
	p.PrincipalKind = kind
	p.PrincipalId = principalId
	p.TenantId = tenant
	p.TargetDeviceToken = target
	p.TargetDeviceIncarnation = incarnation
}

// SelfAuthored reports whether the platform knows the device itself sent the event: it presented
// its own credential, or its connection was authenticated for its own topic or endpoint.
func (k PrincipalKind) SelfAuthored() bool {
	return k == PrincipalKind_DEVICE_DIRECT || k == PrincipalKind_BROKER_TOPIC_ASSERTED
}
