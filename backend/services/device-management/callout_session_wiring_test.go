// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/config"
	"github.com/devicechain-io/dc-device-management/processor"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeSessionStoreOpener struct{ err error }

func (f fakeSessionStoreOpener) MqttSessionDiscriminatorStore(context.Context) (jetstream.KeyValue, error) {
	if f.err != nil {
		return nil, f.err
	}
	return fakeSessionKV{}, nil
}

// fakeSessionKV is a bucket that only reports its status: a quarter full.
type fakeSessionKV struct{ jetstream.KeyValue }

func (fakeSessionKV) Status(context.Context) (jetstream.KeyValueStatus, error) {
	return fakeSessionKVStatus{}, nil
}

type fakeSessionKVStatus struct{ jetstream.KeyValueStatus }

func (fakeSessionKVStatus) Bytes() uint64 { return 32 << 20 }
func (fakeSessionKVStatus) Config() jetstream.KeyValueConfig {
	return jetstream.KeyValueConfig{MaxBytes: 128 << 20}
}

func newWiringCalloutMetrics() *processor.CalloutMetrics {
	return &processor.CalloutMetrics{
		SessionIndexFill:           prometheus.NewGauge(prometheus.GaugeOpts{Name: "fill"}),
		SessionIndexSampleFailures: prometheus.NewCounter(prometheus.CounterOpts{Name: "failures"}),
	}
}

func TestSessionBoundDefaultsAgree(t *testing.T) {
	assert.Equal(t, processor.DefaultMaxSessionsPerDevice, config.DefaultCalloutMaxSessionsPerDevice)
	assert.Equal(t, processor.DefaultConnectBurstPerDevice, config.DefaultCalloutConnectBurstPerDevice)
	assert.Equal(t, processor.DefaultConnectsPerMinutePerDevice, config.DefaultCalloutConnectsPerMinutePerDevice)
}

// The wired responder runs with the bounds the fixed configuration names, and a bucket that
// cannot be opened, or a root key the index cannot be keyed by, stops the start rather than
// leaving the callout unbounded.
func TestWireCalloutSessionBounds(t *testing.T) {
	cfg := &config.DeviceManagementConfiguration{}
	require.NoError(t, core.LoadConfiguration([]byte(`{"callout":{"maxSessionsPerDevice":5,"connectBurstPerDevice":7,"connectsPerMinutePerDevice":9}}`), cfg))
	key, err := processor.NewSessionIndexKey(bytes.Repeat([]byte{1}, 32))
	require.NoError(t, err)

	r := &processor.CalloutResponder{}
	metrics := newWiringCalloutMetrics()
	sampler, err := wireCalloutSessionBounds(r, fakeSessionStoreOpener{}, nil, key, cfg, metrics, time.Hour)
	require.NoError(t, err)
	m, b, p := r.SessionBounds()
	assert.Equal(t, []int{5, 7, 9}, []int{m, b, p})
	// The bucket's fill is sampled from the start, on the callout's own series.
	require.NotNil(t, sampler)
	require.Eventually(t, func() bool { return testutil.ToFloat64(metrics.SessionIndexFill) == 0.25 },
		5*time.Second, time.Millisecond)
	sampler.Stop()
	assert.Zero(t, testutil.ToFloat64(metrics.SessionIndexSampleFailures))

	r2 := &processor.CalloutResponder{}
	sampler, err = wireCalloutSessionBounds(r2, fakeSessionStoreOpener{err: errors.New("bucket missing")}, nil, key, cfg, nil, time.Hour)
	require.Error(t, err)
	assert.Nil(t, sampler)
	assert.Contains(t, err.Error(), "session-discriminator bucket")
	m, b, p = r2.SessionBounds()
	assert.Equal(t, []int{0, 0, 0}, []int{m, b, p}, "a failed open must not leave half the bounds attached")

	r3 := &processor.CalloutResponder{}
	sampler, err = wireCalloutSessionBounds(r3, fakeSessionStoreOpener{}, nil, nil, cfg, nil, time.Hour)
	require.Error(t, err)
	assert.Nil(t, sampler)
}
