// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"encoding/json"
	"time"

	esmodel "github.com/devicechain-io/dc-event-sources/model"
	esproto "github.com/devicechain-io/dc-event-sources/proto"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/streams"
	nats "github.com/nats-io/nats.go"
)

// ServeFailedReplay serves the post-authentication stage on a broker subject whose publish
// grant belongs solely to event-management. This resolver uses the authoritative API.
func ServeFailedReplay(conn *nats.Conn, instance string, resolver *EventResolver) error {
	sub, err := messaging.QueueSubscribeSynced(conn, messaging.ReplayResolveSubject(instance), "failed-replay", func(msg *nats.Msg) {
		var req resolvedevent.ReplayResolveRequest
		if json.Unmarshal([]byte(msg.Header.Get(messaging.HeaderReplayMeta)), &req) != nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		req.Payload = msg.Data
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
	if event.Device != target || event.Gateway != "" || event.Integration != "" || event.IntegrationIdentifier != "" {
		return nil, "ARCHIVE_IDENTITY_MISMATCH"
	}
	if event.ProcessedTime.IsZero() {
		return nil, "ARCHIVE_MISMATCH"
	}
	switch event.EventType {
	case eventtype.Measurement, eventtype.Location, eventtype.Alert, eventtype.StateChange:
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

// EnableRecoverySources starts source tracking when the upgraded services are ready.
func (iproc *InboundEventsProcessor) EnableRecoverySources(ctx context.Context, nmgr *messaging.NatsManager, uplinks bool) error {
	generation, err := nmgr.StreamGeneration(ctx, streams.InboundEvents)
	if err != nil {
		return err
	}
	iproc.recoveryInbound = generation
	if uplinks {
		iproc.recoveryUplinks, err = nmgr.StreamGeneration(ctx, streams.IntegrationUplinks)
	}
	return err
}

func (iproc *InboundEventsProcessor) recoverySource(msg messaging.Message) string {
	if fromUplinkStream(msg) {
		return messaging.ReplaySource(msg, streams.IntegrationUplinks, iproc.recoveryUplinks)
	}
	return messaging.ReplaySource(msg, streams.InboundEvents, iproc.recoveryInbound)
}
