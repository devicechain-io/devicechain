// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-event-sources/model"
	"github.com/devicechain-io/dc-event-sources/processor"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/governance"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/payloadredact"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/rs/zerolog/log"
)

var stopPreviewHandoff func(context.Context)

// The Preview's switches and queue caps come from the chart as environment variables, never from
// the strict instance configuration document.
//
// 🔴 THE OLD-POD RULE. During a roll, pods of the previous release start on the new chart's
// configuration. A new KEY in the instance configuration would stop every one of them at startup
// (it rejects unknown keys), while an environment variable it does not read is simply ignored.
const (
	envPreviewEnabled = "DC_MQTT5_PREVIEW_ENABLED"
	envPreviewDrain   = "DC_MQTT5_PREVIEW_DRAIN"
	envQueueMaxBytes  = "DC_MQTT5_QUEUE_MAX_BYTES"
	envQueueMaxMsgs   = "DC_MQTT5_QUEUE_MAX_MESSAGES"
)

// previewQueueLimits reads the per-lane caps, defaulting each one that is not set. A value that is
// set but is not a positive integer stops the service: an unbounded or mistyped cap is a
// configuration fault, not something to guess around.
func previewQueueLimits(getenv func(string) string, replicas int) (messaging.MQTT5QueueLimits, error) {
	limits := messaging.MQTT5QueueLimits{MaxBytes: messaging.MQTT5DefaultQueueMaxBytes,
		MaxMsgs: messaging.MQTT5DefaultQueueMaxMsgs, Replicas: replicas}
	for _, f := range []struct {
		env string
		to  *int64
	}{{envQueueMaxBytes, &limits.MaxBytes}, {envQueueMaxMsgs, &limits.MaxMsgs}} {
		raw := getenv(f.env)
		if raw == "" {
			continue
		}
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v <= 0 {
			return messaging.MQTT5QueueLimits{}, fmt.Errorf("%s must be a positive integer, got %q", f.env, raw)
		}
		*f.to = v
	}
	return limits, nil
}

func startPreviewHandoff(ctx context.Context) error {
	enabled, drain := os.Getenv(envPreviewEnabled) == "true", os.Getenv(envPreviewDrain) == "true"
	if enabled && drain {
		return fmt.Errorf("%s and %s are exclusive: drain the queues with the Preview turned off", envPreviewEnabled, envPreviewDrain)
	}
	if !enabled && !drain {
		return nil
	}
	if GatewaySource == nil {
		return errors.New("MQTT 5 handoff needs an event source on the platform broker")
	}
	tenantPeer, err := servicePeers.UserManagement(auth.TenantRead)
	if err != nil {
		return err
	}
	cfg := Microservice.InstanceConfiguration.Infrastructure.Nats
	if InboundEventsWriter == nil || FailedDecodeWriter == nil || IntegrationUplinksWriter == nil {
		return errors.New("MQTT 5 handoff needs the event, disposition and uplink writers")
	}
	responses, err := NatsManager.NewWriter(streams.CommandResponses)
	if err != nil {
		return err
	}
	reports, err := NatsManager.NewWriter(streams.DeviceReports)
	if err != nil {
		return err
	}
	js, err := NatsManager.Conn().JetStream()
	if err != nil {
		return err
	}
	limits := NatsManager.MQTT5HandoffLimits()
	decisions := processor.NewMQTT5Decisions(js, Microservice.InstanceId, limits.Replicas)
	var replayUplinks *processor.DeviceUplinkRoute
	if !cfg.MqttDeviceUplinks {
		// The listener closed this route to new publishes. A prior forward
		// decision can still need the decoder and integration-uplink writer.
		replayUplinks = newDeviceUplinkRoute(servicePeers)
	}
	events, err := GatewaySource.MQTT5EventForwarder(cfg.MqttDeviceUplinks, buildPreviewEvent, InboundEventsWriter,
		preparePreviewUplink, writePreviewDisposition, decisions, replayUplinks)
	if err != nil {
		return err
	}
	routes := processor.MQTT5HandoffRoutes{
		Event: events, Responses: responses, Reports: reports, Decisions: decisions,
		Terminal: func(ctx context.Context, tenant string, msg messaging.Message, reason error) error {
			target, ok := messaging.MQTT5QueueFor(Microservice.InstanceId, msg.Subject, true)
			if ok && target.Lane == messaging.MQTT5LaneEvents {
				return decisions.RecordTerminal(ctx, tenant, msg, reason, writePreviewDisposition)
			}
			return writePreviewDisposition(ctx, tenant, msg, reason)
		},
		TenantGone: TenantGone, TenantErased: TenantErased,
		TenantIncarnation: func(ctx context.Context, tenant string) (time.Time, error) {
			return governance.ReadTenantIncarnation(ctx, tenantPeer, tenant)
		},
		TenantLifecycle: func(ctx context.Context, tenant string) (time.Time, bool, error) {
			return governance.ReadTenantLifecycleIncarnation(ctx, tenantPeer, tenant)
		},
	}
	var workers *processor.MQTT5Handoff
	if drain {
		workers, err = processor.StartMQTT5HandoffDrain(context.WithoutCancel(ctx), NatsManager.Conn(), Microservice.InstanceId,
			cfg.MqttDeviceUplinks, routes, limits.Replicas)
	} else {
		limits, lerr := previewQueueLimits(os.Getenv, limits.Replicas)
		if lerr != nil {
			return lerr
		}
		workers, err = processor.StartMQTT5Handoff(context.WithoutCancel(ctx), NatsManager.Conn(), Microservice.InstanceId,
			cfg.MqttDeviceUplinks, limits, routes)
	}
	if err != nil {
		return err
	}
	stopReport := reportPreviewBacklog(workers, drain)
	stopPreviewHandoff = func(ctx context.Context) {
		stopReport()
		workers.Stop(ctx)
	}
	return nil
}

// reportPreviewBacklog publishes each lane's held records as the
// devicechain_..._mqtt5_preview_queue_backlog gauge (-1 while unknown), and, when draining, says
// once in the log that every queue is empty, which is the operator's cue that the Preview can be
// removed entirely.
func reportPreviewBacklog(workers *processor.MQTT5Handoff, drain bool) func() {
	done := make(chan struct{})
	go func() {
		announced := false
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			backlog := workers.Backlog()
			empty := true
			for _, lane := range messaging.MQTT5Lanes() {
				if PreviewBacklogGauge != nil {
					PreviewBacklogGauge.WithLabelValues(lane.String()).Set(float64(backlog[lane]))
				}
				empty = empty && backlog[lane] == 0
			}
			if drain && empty && !announced {
				log.Info().Msg("MQTT 5 Preview queues are drained: no accepted uplinks remain queued. " +
					"The drain setting can now be turned off.")
				announced = true
			}
			select {
			case <-done:
				return
			case <-ticker.C:
			}
		}
	}()
	return func() { close(done) }
}

func buildPreviewEvent(source, tenant string, event *model.UnresolvedEvent, payload interface{},
	id string) (context.Context, messaging.Message, bool) {
	return buildDeviceEventMessage(source, tenant, event, payload, id, false)
}

func preparePreviewUplink(ctx context.Context, tenant string, record messaging.Message, event *model.UnresolvedEvent,
	payload interface{}) (func() error, error) {
	event.Source = GatewaySource.Id
	processor.ClearIntegrationMark(event)
	_, msg, ok := buildMessage(event.Source, tenant, event, payload, record.DedupID, false)
	if !ok {
		return nil, processor.ErrEventNotBuilt
	}
	msg.Headers = record.Headers
	return func() error { return writeIntegrationUplink(ctx, event.Source, msg) }, nil
}

func writePreviewDisposition(ctx context.Context, tenant string, record messaging.Message, reason error) error {
	if TenantGone(tenant) {
		return errors.New("MQTT 5 handoff tenant is erased or its lifecycle is unverified")
	}
	source := GatewaySource.Id
	FailedDecodeCounter.WithLabelValues(source).Inc()
	headers := map[string]string{
		"Devicechain-Mqtt5-Disposition": processor.MQTT5DispositionReason(reason),
		messaging.MQTT5HeaderSubject:    record.Subject,
		messaging.MQTT5HeaderAppendTime: record.Headers[messaging.MQTT5HeaderAppendTime],
	}
	msg := messaging.Message{
		Key:     []byte(source),
		Value:   payloadredact.Redact(record.Value, failedDecodeMaxBytes),
		DedupID: record.DedupID,
		Headers: headers,
	}
	err := FailedDecodeWriter.WriteMessages(ctx, msg)
	FailedDecodeWriter.HandleResponse(err)
	return err
}
