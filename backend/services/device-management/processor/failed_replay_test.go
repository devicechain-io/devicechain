// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"testing"
	"time"

	esmodel "github.com/devicechain-io/dc-event-sources/model"
	esproto "github.com/devicechain-io/dc-event-sources/proto"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/stretchr/testify/require"
)

func TestReplayInputTakesAuthorityFromRecord(t *testing.T) {
	at := time.Now().UTC().Truncate(time.Microsecond)
	p := &resolvedevent.PFailureProvenance{Stage: resolvedevent.FailureStage_POST_AUTH_RESOLVE}
	p.BindTarget(resolvedevent.PrincipalKind_DEVICE_DIRECT, "target", "acme", "target", 4)
	input := esmodel.UnresolvedEvent{Device: "target", EventType: eventtype.Measurement, OccurredTime: at,
		ProcessedTime: at, AuthenticatedTransport: true, BrokerAsserted: true,
		Payload: &esmodel.UnresolvedMeasurementsPayload{}}
	req := resolvedevent.ReplayResolveRequest{Tenant: "acme", Provenance: p, Source: "inbound-events:1:2:0"}
	var err error
	req.Payload, err = esproto.MarshalUnresolvedEvent(&input)
	require.NoError(t, err)
	got, detail := prepareReplayInput(req)
	require.Empty(t, detail)
	require.Equal(t, "target", got.Device)
	require.False(t, got.AuthenticatedTransport)
	require.False(t, got.BrokerAsserted)
	require.True(t, got.ProcessedTime.Equal(at))
	require.True(t, got.OccurredTime.Equal(at))

	input.Device = ""
	req.Payload, err = esproto.MarshalUnresolvedEvent(&input)
	require.NoError(t, err)
	got, detail = prepareReplayInput(req)
	require.Empty(t, detail)
	require.Equal(t, "target", got.Device)

	input.Device = "injected"
	req.Payload, err = esproto.MarshalUnresolvedEvent(&input)
	require.NoError(t, err)
	got, detail = prepareReplayInput(req)
	require.Nil(t, got)
	require.Equal(t, "ARCHIVE_IDENTITY_MISMATCH", detail)
}

func TestReplayRefusesPresence(t *testing.T) {
	at := time.Now().UTC()
	event := esmodel.UnresolvedEvent{Device: "d", EventType: eventtype.StateChange, ProcessedTime: at, OccurredTime: at,
		Payload: &esmodel.UnresolvedStateChangePayload{}}
	wire, err := esproto.MarshalUnresolvedEvent(&event)
	require.NoError(t, err)
	for _, validateOnly := range []bool{true, false} {
		_, detail := prepareReplayInput(resolvedevent.ReplayResolveRequest{
			Provenance: &resolvedevent.PFailureProvenance{Stage: resolvedevent.FailureStage_POST_AUTH_RESOLVE, TargetDeviceToken: "d"},
			Payload:    wire, Source: "inbound-events:1:2:0", ValidateOnly: validateOnly,
		})
		require.Equal(t, resolvedevent.ReplayPresenceRefused, detail)
	}
}

func TestReplayUplinkRequiresTrustedRoute(t *testing.T) {
	at := time.Now().UTC()
	p := &resolvedevent.PFailureProvenance{Stage: resolvedevent.FailureStage_POST_AUTH_DECODE, TargetDeviceToken: "d"}
	event := esmodel.UnresolvedEvent{Device: "d", EventType: eventtype.IntegrationUplink,
		ProcessedTime: at, OccurredTime: at, Payload: frameUplink(1)}
	wire, err := esproto.MarshalUnresolvedEvent(&event)
	require.NoError(t, err)
	req := resolvedevent.ReplayResolveRequest{Provenance: p, Payload: wire, Source: "inbound-events:1:2:0"}
	_, detail := prepareReplayInput(req)
	require.Equal(t, "ARCHIVE_MISMATCH", detail)
	req.Source = "integration-uplinks:1:2:0"
	got, detail := prepareReplayInput(req)
	require.Empty(t, detail)
	require.Equal(t, eventtype.IntegrationUplink, got.EventType)
}

func TestReplayPreviewSkipsDecoderAndLiveReplayReportsIntentionalIgnore(t *testing.T) {
	rig := newDecodeRig(t)
	rig.publishDecoder(`{"kind":"CEL","envVersion":1,"input":"FRAME","sections":[{"name":"skip","ignore":true}]}`)
	devices, err := rig.api.DevicesByToken(rig.ctx, []string{"dev"})
	require.NoError(t, err)
	require.Len(t, devices, 1)
	now := time.Now().UTC()
	p := &resolvedevent.PFailureProvenance{Stage: resolvedevent.FailureStage_POST_AUTH_DECODE}
	p.BindTarget(resolvedevent.PrincipalKind_DEVICE_DIRECT, "dev", "acme", "dev", uint64(devices[0].ID))
	event := esmodel.UnresolvedEvent{Device: "dev", EventType: eventtype.IntegrationUplink,
		ProcessedTime: now, OccurredTime: now, Payload: frameUplink(1)}
	payload, err := esproto.MarshalUnresolvedEvent(&event)
	require.NoError(t, err)
	req := resolvedevent.ReplayResolveRequest{
		Tenant: "acme", Provenance: p, Source: "integration-uplinks:1:2:0", Payload: payload, ValidateOnly: true,
	}
	preview := rig.rez.replayFailed(context.Background(), req)
	require.Empty(t, preview.Detail)
	require.False(t, preview.Unavailable)
	require.Empty(t, rig.obs.all())
	req.ValidateOnly = false
	result := rig.rez.replayFailed(context.Background(), req)
	require.Equal(t, "DECODER_IGNORED", result.Detail)
	require.Empty(t, result.Resolved)
	require.Zero(t, result.NewReason)
}

func TestLiveResolvedEventOmitsRecoverySourceWithReplayOff(t *testing.T) {
	proc := &InboundEventsProcessor{Microservice: &core.Microservice{}, resolved: make(chan resolvedItem, 1)}
	direct := resolvedevent.PrincipalKind_DEVICE_DIRECT
	event := &resolvedevent.ResolvedEvent{SenderPrincipalKind: &direct, DeviceIncarnation: 7}
	proc.OnResolvedEvent(messaging.Message{StreamSeq: 2, StreamGeneration: time.Unix(1, 0)}, "acme", []EventResolutionResults{{Resolved: event}})
	require.Empty(t, (<-proc.resolved).event.RecoverySource)
}
