// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	esmodel "github.com/devicechain-io/dc-event-sources/model"
	esproto "github.com/devicechain-io/dc-event-sources/proto"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/streams"
	nats "github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"
)

// ServeFailedReplay accepts capabilities only on the dedicated broker login's
// subject. The tenant, source and payload come from the stored broker record.
func ServeFailedReplay(conn *nats.Conn, instance string, resolver *EventResolver,
	read func(context.Context, uint64) (messaging.StoredMessage, error), key string) error {
	sub, err := messaging.QueueSubscribeSynced(conn, messaging.ReplayResolveSubject(instance), "failed-replay", func(msg *nats.Msg) {
		if !messaging.ReplayReply(msg.Reply) || len(msg.Data) != 0 {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if msg.Header.Get(messaging.HeaderReplayProbe) != "" {
			reply := nats.NewMsg(msg.Reply)
			reply.Header.Set(messaging.HeaderReplayProbe, "1")
			_ = conn.PublishMsg(reply)
			return
		}
		var capability messaging.ReplayCapability
		if json.Unmarshal([]byte(msg.Header.Get(messaging.HeaderReplayMeta)), &capability) != nil || capability.Ref.Sequence == 0 {
			return
		}
		archive, err := read(ctx, capability.Ref.Sequence)
		if err != nil {
			return
		}
		req, ok := archivedReplayRequest(instance, key, capability, archive, time.Now())
		if !ok {
			return
		}
		result := resolver.replayFailed(ctx, req)
		answer, err := json.Marshal(result)
		if err == nil {
			reply := nats.NewMsg(msg.Reply)
			reply.Header.Set(messaging.HeaderReplayMeta, string(answer))
			reply.Data = result.Resolved
			_ = conn.PublishMsg(reply)
		}
	})
	if err != nil {
		return err
	}
	return sub.SetPendingLimits(100, 8<<20)
}

func archivedReplayRequest(instance, key string, capability messaging.ReplayCapability, archive messaging.StoredMessage, now time.Time) (resolvedevent.ReplayResolveRequest, bool) {
	var req resolvedevent.ReplayResolveRequest
	tenant, ok := messaging.ParseTenantFromSubject(archive.Subject)
	if !ok || archive.Subject != messaging.ScopedSubject(instance, tenant, streams.FailedEvents) ||
		!capability.Valid(archive, tenant, key, now) {
		return req, false
	}
	var envelope resolvedevent.PFailedEvent
	if proto.Unmarshal(archive.Value, &envelope) != nil || envelope.Provenance.GetTenantId() != tenant {
		return req, false
	}
	req.Tenant, req.Provenance = tenant, envelope.Provenance
	req.Admitted = admittedAt(&envelope)
	switch capability.Ref.Mode {
	case "lookup":
		return req, envelope.Service == "event-management" || envelope.Service == "device-management"
	case "validate", "resolve":
		if envelope.Service != "device-management" || len(envelope.Payload) == 0 {
			return req, false
		}
		req.Source = archive.Headers[messaging.HeaderReplaySource]
		req.Payload = envelope.Payload
		req.ValidateOnly = capability.Ref.Mode == "validate"
		return req, true
	default:
		return req, false
	}
}

// admittedAt is the platform's receipt time of the message a failure record holds, or zero.
// device-management archives the message as it arrived, event-management as it was resolved.
func admittedAt(envelope *resolvedevent.PFailedEvent) time.Time {
	switch envelope.Service {
	case "device-management":
		if event, err := esproto.UnmarshalUnresolvedEvent(envelope.Payload); err == nil {
			return event.ProcessedTime
		}
	case "event-management":
		if event, err := resolvedevent.UnmarshalResolvedEvent(envelope.Payload); err == nil {
			return event.ProcessedTime
		}
	}
	return time.Time{}
}

// NewReplayResolver builds the resolver that answers replay requests. It reads through the
// uncached Api, so a deleted or replaced device row is seen at once.
func NewReplayResolver(api *model.Api, eventTime EventTimePolicy) *EventResolver {
	rez := NewEventResolver(0, api, "", eventTime, nil, nil, nil, nil, nil, nil)
	rez.deviceGeneration = func(ctx context.Context, device *model.Device, admitted time.Time) (bool, string, error) {
		current, err := api.EventInDeviceGeneration(ctx, device, admitted)
		return current, "", err
	}
	return rez
}

// heldByDevice reports whether the current device already held its token when the broker took
// the message. A device created later, or given the token later, did not send it.
func (rez *EventResolver) heldByDevice(ctx context.Context, device *model.Device, admitted time.Time) (bool, error) {
	if !admitted.After(device.CreatedAt) {
		return false, nil
	}
	if rez.deviceGeneration == nil {
		return false, errors.New("this resolver cannot read device token history")
	}
	current, _, err := rez.deviceGeneration(ctx, device, admitted)
	return current, err
}

func (rez *EventResolver) replayFailed(ctx context.Context, req resolvedevent.ReplayResolveRequest) resolvedevent.ReplayResolveResponse {
	p := req.Provenance
	out := resolvedevent.ReplayResolveResponse{}
	target := resolvedevent.ReplayDevice{Token: p.GetTargetDeviceToken(), Incarnation: p.GetTargetDeviceIncarnation()}
	if ok, reason := resolvedevent.ReplayEligible(p, target); !ok {
		out.Detail = string(reason)
		return out
	}
	if req.Tenant == "" || req.Tenant != p.GetTenantId() {
		out.Detail = "ARCHIVE_IDENTITY_MISMATCH"
		return out
	}
	ctx = core.WithTenant(ctx, req.Tenant)
	devices, err := rez.Api.DevicesByToken(ctx, []string{target.Token})
	if err != nil {
		out.Unavailable = true
		return out
	}
	if len(devices) != 1 {
		out.Detail = "DEVICE_NOT_FOUND"
		return out
	}
	device := devices[0]
	out.Device = resolvedevent.ReplayDevice{Token: device.Token, Incarnation: uint64(device.ID)}
	if ok, reason := resolvedevent.ReplayEligible(p, out.Device); !ok {
		out.Detail = string(reason)
		return out
	}
	if p.PrincipalKind == resolvedevent.PrincipalKind_BROKER_TOPIC_ASSERTED {
		held, err := rez.heldByDevice(ctx, device, req.Admitted)
		if err != nil {
			out.Unavailable = true
			return out
		}
		if !held {
			out.Detail = string(resolvedevent.ReplayBeforeDevice)
			return out
		}
	}
	if device.IsDisabled() {
		out.Detail = "DEVICE_DISABLED"
		return out
	}
	if len(req.Payload) == 0 {
		return out
	}
	event, detail := prepareReplayInput(req)
	if detail != "" || req.ValidateOnly {
		out.Detail = detail
		return out
	}
	if event.EventType == eventtype.IntegrationUplink {
		ctx = withUplinkStream(ctx)
	}
	results, reason, err := rez.HandleEvent(ctx, device, event)
	if err != nil {
		if reason == 0 {
			reason = uint(resolvedevent.FailureReason_ApiCallFailed)
		}
		out.NewReason = reason
		return out
	}
	if len(results) == 0 {
		out.Detail = "DECODER_IGNORED"
		return out
	}
	if len(results) != 1 || results[0].Resolved == nil {
		out.Detail = "UNSUPPORTED_EVENT_TYPE"
		return out
	}
	result := results[0].Resolved
	result.SourceDeviceToken, result.DeviceIncarnation = device.Token, uint64(device.ID)
	result.SenderPrincipalKind, result.SenderPrincipalId = &p.PrincipalKind, p.PrincipalId
	result.RecoverySource = req.Source
	out.Resolved, err = resolvedevent.MarshalResolvedEvent(result)
	if err != nil {
		out.NewReason = uint(resolvedevent.FailureReason_Invalid)
	}
	return out
}

func prepareReplayInput(req resolvedevent.ReplayResolveRequest) (*esmodel.UnresolvedEvent, string) {
	route, ok := messaging.ReplaySourceRoute(req.Source)
	if !ok {
		return nil, "SOURCE_ID_UNAVAILABLE"
	}
	event, err := esproto.UnmarshalUnresolvedEvent(req.Payload)
	if err != nil {
		return nil, "ARCHIVE_MISMATCH"
	}
	target := req.Provenance.GetTargetDeviceToken()
	if (event.Device != "" && event.Device != target) || event.Gateway != "" || event.Integration != "" || event.IntegrationIdentifier != "" {
		return nil, "ARCHIVE_IDENTITY_MISMATCH"
	}
	if event.ProcessedTime.IsZero() {
		return nil, "ARCHIVE_MISMATCH"
	}
	switch event.EventType {
	case eventtype.StateChange:
		return nil, resolvedevent.ReplayPresenceRefused
	case eventtype.Measurement, eventtype.Location, eventtype.Alert:
		if req.Provenance.Stage != resolvedevent.FailureStage_POST_AUTH_RESOLVE {
			return nil, "ARCHIVE_MISMATCH"
		}
	case eventtype.IntegrationUplink:
		if route != streams.IntegrationUplinks || (req.Provenance.Stage != resolvedevent.FailureStage_POST_AUTH_RESOLVE &&
			req.Provenance.Stage != resolvedevent.FailureStage_POST_AUTH_DECODE) {
			return nil, "ARCHIVE_MISMATCH"
		}
	default:
		return nil, "UNSUPPORTED_EVENT_TYPE"
	}
	clean := event.WithoutPresentedCredential()
	clean.Device = target
	clean.AuthenticatedTransport, clean.BrokerAsserted = false, false
	return &clean, ""
}

func (iproc *InboundEventsProcessor) recoverySource(msg messaging.Message) string {
	if iproc.Microservice == nil || !iproc.Microservice.InstanceConfiguration.Infrastructure.Messaging.FailedEventReplay {
		return ""
	}
	if fromUplinkStream(msg) {
		return messaging.ReplaySource(msg, streams.IntegrationUplinks)
	}
	return messaging.ReplaySource(msg, streams.InboundEvents)
}
