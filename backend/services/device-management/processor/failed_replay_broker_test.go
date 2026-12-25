// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"crypto/sha256"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	esproto "github.com/devicechain-io/dc-event-sources/proto"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

// An ordinary MQTT reading names only a device token, which the broker checked when it arrived.
// Its replay may reach nobody but the device that held the token then.
func TestReplayOfABrokerAuthenticatedReadingReachesOnlyItsSender(t *testing.T) {
	const eligible = ""
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, rig *resolveRig, device *model.Device, admitted time.Time)
		want   string
	}{
		{"the same device", func(*testing.T, *resolveRig, *model.Device, time.Time) {}, eligible},
		{"another device took the token", func(t *testing.T, rig *resolveRig, device *model.Device, _ time.Time) {
			require.NoError(t, rig.db.WithContext(rig.ctx).Unscoped().Delete(&model.Device{}, device.ID).Error)
			next := &model.Device{DeviceTypeId: device.DeviceTypeId}
			next.ID, next.Token = device.ID+1, device.Token
			mustCreate(t, rig.db.WithContext(rig.ctx), next, "successor")
		}, string(resolvedevent.ReplayIncarnationMismatch)},
		{"the device is gone", func(t *testing.T, rig *resolveRig, device *model.Device, _ time.Time) {
			require.NoError(t, rig.db.WithContext(rig.ctx).Unscoped().Delete(&model.Device{}, device.ID).Error)
		}, "DEVICE_NOT_FOUND"},
		{"the message is older than the device", func(t *testing.T, rig *resolveRig, device *model.Device, admitted time.Time) {
			require.NoError(t, rig.db.WithContext(rig.ctx).Model(device).UpdateColumn("created_at", admitted.Add(time.Second)).Error)
		}, string(resolvedevent.ReplayBeforeDevice)},
		{"the device got the token after the message", func(t *testing.T, rig *resolveRig, device *model.Device, admitted time.Time) {
			opened := admitted.Add(time.Second)
			require.NoError(t, rig.db.WithContext(rig.ctx).Create(&model.DeviceTokenIncarnation{TenantId: "acme", Token: device.Token,
				Generation: 2, DeviceId: &device.ID, OpenedAt: &opened}).Error)
		}, string(resolvedevent.ReplayBeforeDevice)},
		{"the device is disabled", func(t *testing.T, rig *resolveRig, device *model.Device, _ time.Time) {
			require.NoError(t, rig.db.WithContext(rig.ctx).Model(device).UpdateColumn("disabled_at", time.Now()).Error)
		}, "DEVICE_DISABLED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig := newCountingResolveRig(t, false, nil)
			devices, err := rig.api.DevicesByToken(rig.ctx, []string{"dev"})
			require.NoError(t, err)
			require.Len(t, devices, 1)
			admitted := devices[0].CreatedAt.Add(time.Minute)
			event := tempEvent("21")
			event.ProcessedTime, event.OccurredTime, event.BrokerAsserted = admitted, admitted, true
			payload, err := esproto.MarshalUnresolvedEvent(event)
			require.NoError(t, err)
			p := &resolvedevent.PFailureProvenance{Stage: resolvedevent.FailureStage_POST_AUTH_RESOLVE}
			p.BindTarget(resolvedevent.PrincipalKind_BROKER_TOPIC_ASSERTED, "", "acme", "dev", uint64(devices[0].ID))
			tc.change(t, rig, devices[0], admitted)

			req := resolvedevent.ReplayResolveRequest{Tenant: "acme", Provenance: p, Admitted: admittedAt(
				&resolvedevent.PFailedEvent{Service: "device-management", Payload: payload})}
			rez := NewReplayResolver(rig.api, EventTimePolicy{})
			require.Equal(t, tc.want, rez.replayFailed(t.Context(), req).Detail, "looked up before the write")
			req.Source, req.Payload = "inbound-events:1:2:0", payload
			got := rez.replayFailed(t.Context(), req)
			require.Equal(t, tc.want, got.Detail)
			require.Equal(t, tc.want == eligible, len(got.Resolved) > 0)
			if tc.want == eligible {
				resolved, err := resolvedevent.UnmarshalResolvedEvent(got.Resolved)
				require.NoError(t, err)
				require.Equal(t, "dev", resolved.SourceDeviceToken)
				require.EqualValues(t, devices[0].ID, resolved.DeviceIncarnation)
				require.True(t, resolved.ProcessedTime.Equal(admitted))
			}
		})
	}
}

// The replay lookup reads the receipt time from the archived record, never from the request.
func TestReplayRequestTakesItsAdmissionFromTheArchive(t *testing.T) {
	at := time.Unix(1000, 5000).UTC()
	event := tempEvent("21")
	event.ProcessedTime, event.OccurredTime = at, at
	unresolved, err := esproto.MarshalUnresolvedEvent(event)
	require.NoError(t, err)
	resolved, err := resolvedevent.MarshalResolvedEvent(&resolvedevent.ResolvedEvent{SourceDeviceToken: "dev",
		OccurredTime: at, ProcessedTime: at, EventType: event.EventType, Payload: &resolvedevent.ResolvedMeasurementsPayload{}})
	require.NoError(t, err)
	for service, payload := range map[string][]byte{"device-management": unresolved, "event-management": resolved, "other": resolved} {
		wire, err := proto.Marshal(&resolvedevent.PFailedEvent{Service: service, Payload: payload,
			Provenance: &resolvedevent.PFailureProvenance{TenantId: "acme"}})
		require.NoError(t, err)
		archive := messaging.StoredMessage{Subject: messaging.ScopedSubject("i", "acme", streams.FailedEvents),
			Sequence: 3, Time: at, Value: wire}
		ref := messaging.ReplayArchiveRef{Sequence: 3, TimeNanos: at.UnixNano(), Digest: sha256.Sum256(wire),
			Mode: "lookup", ExpiresNanos: at.Add(time.Second).UnixNano()}
		req, ok := archivedReplayRequest("i", "key", messaging.SignReplayCapability(ref, "acme", "key"), archive, at)
		require.Equal(t, service != "other", ok)
		require.Equal(t, service != "other", req.Admitted.Equal(at))
	}
}
