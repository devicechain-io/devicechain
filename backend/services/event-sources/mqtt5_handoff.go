// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"os"

	"github.com/devicechain-io/dc-event-sources/model"
	"github.com/devicechain-io/dc-event-sources/processor"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/payloadredact"
	"github.com/devicechain-io/dc-microservice/streams"
)

var stopPreviewHandoff func(context.Context)

func startPreviewHandoff(ctx context.Context) error {
	// The switch already belongs to the chart and rides outside strict instance configuration.
	if os.Getenv("DC_MQTT5_PREVIEW_ENABLED") != "true" {
		return nil
	}
	if GatewaySource == nil {
		return errors.New("MQTT 5 handoff needs an event source on the platform broker")
	}
	cfg := Microservice.InstanceConfiguration.Infrastructure.Nats
	if InboundEventsWriter == nil || FailedDecodeWriter == nil || (cfg.MqttDeviceUplinks && IntegrationUplinksWriter == nil) {
		return errors.New("MQTT 5 handoff needs the event, disposition and enabled uplink writers")
	}
	responses, err := NatsManager.NewWriter(streams.CommandResponses)
	if err != nil {
		return err
	}
	reports, err := NatsManager.NewWriter(streams.DeviceReports)
	if err != nil {
		return err
	}
	events, err := GatewaySource.MQTT5EventForwarder(cfg.MqttDeviceUplinks, buildPreviewEvent, InboundEventsWriter,
		writePreviewUplink, writePreviewDisposition)
	if err != nil {
		return err
	}
	workers, err := processor.StartMQTT5Handoff(context.WithoutCancel(ctx), NatsManager.Conn(), Microservice.InstanceId,
		cfg.MqttDeviceUplinks, NatsManager.MQTT5HandoffLimits(), processor.MQTT5HandoffRoutes{
			Event: events, Responses: responses, Reports: reports, Terminal: writePreviewDisposition, TenantGone: TenantGone,
		})
	if err != nil {
		return err
	}
	stopPreviewHandoff = workers.Stop
	return nil
}

func buildPreviewEvent(source, tenant string, event *model.UnresolvedEvent, payload interface{},
	id string) (context.Context, messaging.Message, bool) {
	return buildDeviceEventMessage(source, tenant, event, payload, id, false)
}

func writePreviewUplink(ctx context.Context, tenant string, record messaging.Message, event *model.UnresolvedEvent,
	payload interface{}) error {
	event.Source = GatewaySource.Id
	processor.ClearIntegrationMark(event)
	_, msg, ok := buildMessage(event.Source, tenant, event, payload, record.DedupID, false)
	if !ok {
		return processor.ErrEventNotBuilt
	}
	msg.Headers = record.Headers
	return writeIntegrationUplink(ctx, event.Source, msg)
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
