// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import "testing"

// The Preview's queues take the platform streams' clamped replica count. An instance configured
// for three replicas against a single-server broker creates every platform stream at R1; a Preview
// queue asked for at R3 would be refused by the same broker, so enabling the Preview there would
// fail its hook.
func TestMQTT5PreviewLimitsTakeTheClampedReplicaCount(t *testing.T) {
	nmgr, cleanup := newTestManager(t)
	defer cleanup()
	nmgr.Microservice.InstanceConfiguration.Infrastructure.Nats.StreamReplicas = 3

	got := nmgr.mqtt5PreviewLimits(MQTT5QueueLimits{})
	if got.Replicas != 1 {
		t.Errorf("Preview replicas = %d against the unclustered embedded broker, want the clamped 1", got.Replicas)
	}
	if got.MaxBytes != MQTT5DefaultQueueMaxBytes || got.MaxMsgs != MQTT5DefaultQueueMaxMsgs {
		t.Errorf("Preview limits = %+v, want the per-lane defaults", got)
	}
	if explicit := nmgr.mqtt5PreviewLimits(MQTT5QueueLimits{Replicas: 2}); explicit.Replicas != 2 {
		t.Errorf("an explicit replica count became %d, want it kept", explicit.Replicas)
	}
}
