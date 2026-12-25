// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/config"
	dmodel "github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-event-sources/adapter"
	esmodel "github.com/devicechain-io/dc-event-sources/model"
	esproto "github.com/devicechain-io/dc-event-sources/proto"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/presence"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func (suite *EventResolverTestSuite) TestPostAuthFailureUsesTheAuthenticatedDevice() {
	suite.API.Mock.On("AuthenticateDevice").Return(deviceWithToken("authenticated-device"), nil)
	rez := suite.resolver(config.AuthModeRequired)

	event := eventWithCredential(suite.T(), "")
	event.EventType = eventtype.NewRelationship
	event.Payload = &esmodel.UnresolvedNewRelationshipPayload{}
	suite.API.ProfileResolutionErr = errors.New("profile resolution unavailable")

	provenance := &resolvedevent.PFailureProvenance{Stage: resolvedevent.FailureStage_PRE_AUTH}
	_, reason, err := rez.resolveEvent(credCtx(), event, provenance)
	require.Error(suite.T(), err)
	require.Equal(suite.T(), uint(resolvedevent.FailureReason_ApiCallFailed), reason)
	require.Equal(suite.T(), resolvedevent.PrincipalKind_DEVICE_DIRECT, provenance.PrincipalKind)
	require.Equal(suite.T(), "authenticated-device", provenance.PrincipalId)
	require.EqualValues(suite.T(), 1, provenance.TargetDeviceIncarnation)
	eligible, reasonCode := resolvedevent.ReplayEligible(provenance, resolvedevent.ReplayDevice{Token: "authenticated-device", Incarnation: 2})
	require.False(suite.T(), eligible)
	require.Equal(suite.T(), resolvedevent.ReplayIncarnationMismatch, reasonCode)
	require.Equal(suite.T(), "authenticated-device", provenance.TargetDeviceToken, "the submitted device field was empty")
	require.Equal(suite.T(), "acme", provenance.TenantId)
	require.Equal(suite.T(), resolvedevent.FailureStage_POST_AUTH_RESOLVE, provenance.Stage)
}

func (suite *EventResolverTestSuite) TestAConflictingDeviceClaimHasNoAuthenticationProvenance() {
	suite.API.Mock.On("AuthenticateDevice").Return(deviceWithToken("authenticated-device"), nil)
	rez := suite.resolver(config.AuthModeRequired)
	event := eventWithCredential(suite.T(), "claimed-device")

	provenance := &resolvedevent.PFailureProvenance{Stage: resolvedevent.FailureStage_PRE_AUTH}
	_, reason, err := rez.resolveEvent(credCtx(), event, provenance)
	require.Error(suite.T(), err)
	require.Equal(suite.T(), uint(resolvedevent.FailureReason_Unauthenticated), reason)
	requirePreAuthFailure(suite.T(), provenance)
}

func (suite *EventResolverTestSuite) TestDeviceLookupFailurePrecedesAuthentication() {
	suite.API.Mock.On("DevicesByToken").Return([]*dmodel.Device(nil), errors.New("lookup failed"))
	rez := suite.resolver(config.AuthModeOptional)
	event := &esmodel.UnresolvedEvent{Device: "claimed-device", EventType: eventtype.Location}

	provenance := &resolvedevent.PFailureProvenance{Stage: resolvedevent.FailureStage_PRE_AUTH}
	_, reason, err := rez.resolveEvent(credCtx(), event, provenance)
	require.Error(suite.T(), err)
	require.Equal(suite.T(), uint(resolvedevent.FailureReason_ApiCallFailed), reason)
	requirePreAuthFailure(suite.T(), provenance)
}

func (suite *EventResolverTestSuite) TestPayloadValidationAfterTokenOnlyResolutionRemainsUnauthenticated() {
	suite.API.Mock.On("DevicesByToken").Return([]*dmodel.Device{deviceWithToken("claimed-device")}, nil)
	rez := suite.resolver(config.AuthModeOptional)
	event := &esmodel.UnresolvedEvent{Device: "claimed-device", EventType: eventtype.NewRelationship}

	provenance := &resolvedevent.PFailureProvenance{Stage: resolvedevent.FailureStage_PRE_AUTH}
	_, reason, err := rez.resolveEvent(credCtx(), event, provenance)
	require.Error(suite.T(), err)
	require.Equal(suite.T(), uint(resolvedevent.FailureReason_Invalid), reason)
	require.Equal(suite.T(), resolvedevent.PrincipalKind_UNKNOWN, provenance.PrincipalKind)
	require.Equal(suite.T(), resolvedevent.FailureStage_RESOLVE_WITHOUT_AUTH, provenance.Stage)
	require.Equal(suite.T(), "acme", provenance.TenantId)
	require.Equal(suite.T(), "claimed-device", provenance.TargetDeviceToken)
	require.EqualValues(suite.T(), 1, provenance.TargetDeviceIncarnation)
}

func (suite *EventResolverTestSuite) TestTransportFailureRecordsItsActualAuthority() {
	suite.API.Mock.On("DevicesByToken").Return([]*dmodel.Device{deviceWithToken("dev")}, nil)
	rez := suite.resolver(config.AuthModeRequired)
	for _, tc := range []struct {
		name        string
		state       presence.State
		eventReason string
		want        resolvedevent.PrincipalKind
		reason      resolvedevent.ReplayReason
	}{
		{"Sparkplug topic", presence.StateConnected, "", resolvedevent.PrincipalKind_BROKER_TOPIC_ASSERTED, resolvedevent.ReplayAllowed},
		{"device-state demotion preserving Sparkplug source", presence.StateDemoted, "", resolvedevent.PrincipalKind_PLATFORM, resolvedevent.ReplayPlatformAuthored},
		{"platform reconciliation", presence.StateDisconnected, "reconcile-timeout", resolvedevent.PrincipalKind_PLATFORM, resolvedevent.ReplayPlatformAuthored},
	} {
		suite.T().Run(tc.name, func(t *testing.T) {
			// Use the same wire builder as the Sparkplug host. The invalid session id
			// forces a resolver failure after the target has been looked up.
			emitter := adapter.NewEmitter(nil, time.Now, "sp", true)
			message, err := emitter.BuildPresence("acme", "sparkplug:plant-a", "dev", adapter.PresenceEvent{
				Connected: tc.state == presence.StateConnected, Reason: tc.eventReason,
				SessionId: math.MaxUint64, OccurredAt: time.Now(),
			})
			require.NoError(t, err)
			event, err := esproto.UnmarshalUnresolvedEvent(message.Value)
			require.NoError(t, err)
			// A device-state demotion retains the existing source on the wire.
			event.Payload.(*esmodel.UnresolvedStateChangePayload).State = tc.state
			p := &resolvedevent.PFailureProvenance{Stage: resolvedevent.FailureStage_PRE_AUTH}
			_, _, err = rez.resolveEvent(credCtx(), event, p)
			require.Error(t, err)
			require.Equal(t, tc.want, p.PrincipalKind)
			require.Equal(t, "dev", p.TargetDeviceToken)
			require.EqualValues(t, 1, p.TargetDeviceIncarnation)
			ok, reason := resolvedevent.ReplayEligible(p, resolvedevent.ReplayDevice{Token: "dev", Incarnation: 1})
			require.Equal(t, tc.reason == resolvedevent.ReplayAllowed, ok)
			require.Equal(t, tc.reason, reason)
		})
	}
}

func (suite *EventResolverTestSuite) TestBrokerAssertionCannotProveTheCapturedIncarnation() {
	device := deviceWithToken("reused")
	device.CreatedAt = time.Now()
	suite.API.Mock.On("DevicesByToken").Return([]*dmodel.Device{device}, nil)
	rez := suite.resolver(config.AuthModeRequired)
	event := &esmodel.UnresolvedEvent{Device: "reused", BrokerAsserted: true, EventType: eventtype.NewRelationship}
	p := &resolvedevent.PFailureProvenance{Stage: resolvedevent.FailureStage_PRE_AUTH}
	_, _, err := rez.resolveEvent(credCtx(), event, p)
	require.Error(suite.T(), err)
	require.Empty(suite.T(), p.PrincipalId, "a token lookup cannot establish a broker principal")
	// The lookup can have selected a successor of the device that sent it, so the record alone
	// does not decide: the message must be newer than the device (replayFailed).
	got := rez.replayFailed(credCtx(), resolvedevent.ReplayResolveRequest{
		Tenant: "acme", Provenance: p, Admitted: device.CreatedAt.Add(-time.Second)})
	require.Equal(suite.T(), string(resolvedevent.ReplayBeforeDevice), got.Detail)
}

func requirePreAuthFailure(t *testing.T, provenance *resolvedevent.PFailureProvenance) {
	t.Helper()
	require.NotNil(t, provenance)
	require.Equal(t, resolvedevent.PrincipalKind_UNKNOWN, provenance.PrincipalKind)
	require.Equal(t, resolvedevent.FailureStage_PRE_AUTH, provenance.Stage)
	require.Empty(t, provenance.TenantId)
	require.Empty(t, provenance.TargetDeviceToken)
	require.Zero(t, provenance.TargetDeviceIncarnation)
	require.Empty(t, provenance.PrincipalId)
}

func requireFailureProvenance(t *testing.T, data []byte, kind resolvedevent.PrincipalKind, stage, tenant, device string) {
	t.Helper()
	var event resolvedevent.PFailedEvent
	require.NoError(t, proto.Unmarshal(data, &event))
	p := event.GetProvenance()
	require.NotNil(t, p, "writer must record explicit provenance")
	require.Equal(t, kind, p.GetPrincipalKind())
	require.Equal(t, stage, p.GetStage().String())
	require.Equal(t, tenant, p.GetTenantId())
	require.Equal(t, device, p.GetTargetDeviceToken())
}
