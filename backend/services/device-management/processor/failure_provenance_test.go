// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"errors"
	"testing"

	"github.com/devicechain-io/dc-device-management/config"
	dmodel "github.com/devicechain-io/dc-device-management/model"
	esmodel "github.com/devicechain-io/dc-event-sources/model"
	"github.com/devicechain-io/dc-microservice/eventtype"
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
	require.True(suite.T(), provenance.Authenticated)
	require.Equal(suite.T(), "authenticated-device", provenance.DeviceToken, "the submitted device field was empty")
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
	require.False(suite.T(), provenance.Authenticated)
	require.Equal(suite.T(), resolvedevent.FailureStage_RESOLVE_WITHOUT_AUTH, provenance.Stage)
	require.Empty(suite.T(), provenance.TenantId)
	require.Empty(suite.T(), provenance.DeviceToken)
}

func requirePreAuthFailure(t *testing.T, provenance *resolvedevent.PFailureProvenance) {
	t.Helper()
	require.NotNil(t, provenance)
	require.False(t, provenance.Authenticated)
	require.Equal(t, resolvedevent.FailureStage_PRE_AUTH, provenance.Stage)
	require.Empty(t, provenance.TenantId)
	require.Empty(t, provenance.DeviceToken)
}

func requireFailureProvenance(t *testing.T, data []byte, authenticated bool, stage, tenant, device string) {
	t.Helper()
	var event resolvedevent.PFailedEvent
	require.NoError(t, proto.Unmarshal(data, &event))
	msg := event.ProtoReflect()
	f := msg.Descriptor().Fields().ByName("provenance")
	require.NotNil(t, f, "failed-event wire schema must carry provenance")
	require.True(t, msg.Has(f), "writer must record explicit provenance")
	p := msg.Get(f).Message()
	fields := p.Descriptor().Fields()
	require.Equal(t, authenticated, p.Get(fields.ByName("authenticated")).Bool())
	stageField := fields.ByName("stage")
	require.Equal(t, stage, string(stageField.Enum().Values().ByNumber(p.Get(stageField).Enum()).Name()))
	require.Equal(t, tenant, p.Get(fields.ByName("tenant_id")).String())
	require.Equal(t, device, p.Get(fields.ByName("device_token")).String())
}
