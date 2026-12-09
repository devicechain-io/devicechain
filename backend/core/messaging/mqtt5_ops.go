// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/nats-io/nats.go"

	"github.com/devicechain-io/dc-microservice/config"
)

// ReconcileMQTT5Preview creates or verifies the MQTT 5 Preview topology of one activation
// generation (ReconcileMQTT5Topology), over the broker-admin hook's own login in the MQTT5_OPS
// account. It is the administrator's second connection: the platform reconcile runs over the
// administrator's APP login, which cannot see the Preview account at all, and this login can reach
// nothing but the Preview's named management services.
//
// Missing limits default to the Preview's per-lane caps, and the replicas to the platform streams'.
func (nmgr *NatsManager) ReconcileMQTT5Preview(ctx context.Context, generation, user, password string,
	limits MQTT5QueueLimits) (*ReconcileReport, error) {
	report := &ReconcileReport{}
	if !nmgr.admin {
		return report, errors.New("messaging: only the broker administrator's manager reconciles the MQTT 5 Preview")
	}
	if err := CheckMQTT5Generation(generation); err != nil {
		return report, err
	}
	if !config.IsNatsLoginOf(user, MQTT5OpsPrincipal) || password == "" {
		return report, fmt.Errorf("the MQTT 5 Preview is enabled (generation %s) but the hook has no %s login", generation, MQTT5OpsPrincipal)
	}
	limits = nmgr.mqtt5PreviewLimits(limits)

	cfg := nmgr.Microservice.InstanceConfiguration.Infrastructure.Nats
	serverName := cfg.Hostname
	if strings.ContainsAny(serverName, "@,") {
		serverName = ""
	}
	tlsConfig, err := cfg.TLSConfig(serverName)
	if err != nil {
		return report, err
	}
	urls, err := withoutNatsUserinfo(nmgr.NatsUrl())
	if err != nil {
		return report, err
	}
	opts := []nats.Option{nats.UserInfo(user, password), nats.CustomInboxPrefix(InboxPrefix(MQTT5OpsPrincipal)),
		nats.Name("broker-admin-mqtt5-ops")}
	if tlsConfig != nil {
		opts = append(opts, nats.Secure(tlsConfig))
	}
	nc, err := nats.Connect(urls, opts...)
	if err != nil {
		return report, fmt.Errorf("connecting to the broker as the MQTT 5 Preview hook login: %w", redactNatsParseError(err))
	}
	defer nc.Close()
	js, err := nc.JetStream(nats.APIPrefix(MQTT5OpsAPIPrefix), nats.Context(ctx))
	if err != nil {
		return report, err
	}
	err = ReconcileMQTT5Topology(ctx, js, nmgr.Microservice.InstanceId, generation, limits, func(kind, name, action string) {
		report.Actions = append(report.Actions, ReconcileAction{Kind: kind, Name: name, Action: action})
	})
	return report, err
}

// mqtt5PreviewLimits fills the limits the caller left zero. The replicas are the platform streams'
// EFFECTIVE count, clamped to what the connected broker can satisfy, not the configured one: a
// single-server broker refuses a replicated stream, so the configured count would fail the
// Preview's creates on exactly the instances where every platform stream was created at R1.
func (nmgr *NatsManager) mqtt5PreviewLimits(limits MQTT5QueueLimits) MQTT5QueueLimits {
	if limits.MaxBytes == 0 {
		limits.MaxBytes = MQTT5DefaultQueueMaxBytes
	}
	if limits.MaxMsgs == 0 {
		limits.MaxMsgs = MQTT5DefaultQueueMaxMsgs
	}
	if limits.Replicas == 0 {
		limits.Replicas = nmgr.effectiveStreamReplicas()
	}
	return limits
}
