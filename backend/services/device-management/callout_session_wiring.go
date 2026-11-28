// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-device-management/config"
	"github.com/devicechain-io/dc-device-management/processor"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/prometheus/client_golang/prometheus"
)

// sessionStoreOpener is the part of the NATS manager wireCalloutSessionBounds needs.
type sessionStoreOpener interface {
	MqttSessionDiscriminatorStore(ctx context.Context) (jetstream.KeyValue, error)
}

// sessionStoreOpenTimeout bounds opening the bucket at start.
const sessionStoreOpenTimeout = 10 * time.Second

// wireCalloutSessionBounds attaches the per-device session bounds to the auth callout: the cap on
// suffixed MQTT client ids per device (recorded in the instance's session-discriminator bucket under
// a key derived from the instance root key, evicting the least recently used session past it), and
// the per-device connect rate. The bucket is created by the broker administrator before any pod of
// this release starts; one that cannot be opened stops the start, like every other bucket this area
// opens.
//
// It also starts sampling how full the bucket is (metrics may be nil), since a full bucket refuses
// every device's new client id instance-wide. Stop the sampler it returns on the stop path, before
// the broker connection closes; it is nil when an error is returned, and a nil one is a no-op.
func wireCalloutSessionBounds(resp *processor.CalloutResponder, nmgr sessionStoreOpener, evictor *messaging.MqttSessionEvictor,
	key *processor.SessionIndexKey, cfg *config.DeviceManagementConfiguration, metrics *processor.CalloutMetrics,
	interval time.Duration) (*processor.SessionIndexFillSampler, error) {
	if key == nil {
		return nil, errors.New("the auth callout's MQTT session index has no key: it is derived from the instance root key at start")
	}
	ctx, cancel := context.WithTimeout(context.Background(), sessionStoreOpenTimeout)
	defer cancel()
	store, err := nmgr.MqttSessionDiscriminatorStore(ctx)
	if err != nil {
		return nil, fmt.Errorf("opening the MQTT session-discriminator bucket for the auth callout: %w", err)
	}
	c := cfg.Callout
	resp.WithSessionBounds(store, key, evictor, c.MaxSessionsPerDevice, c.ConnectBurstPerDevice, c.ConnectsPerMinutePerDevice)
	var fill prometheus.Gauge
	var failures prometheus.Counter
	if metrics != nil {
		fill, failures = metrics.SessionIndexFill, metrics.SessionIndexSampleFailures
	}
	return processor.StartSessionIndexFillSampler(store, fill, failures, interval), nil
}
