// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth/permtest"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes"
)

func stubMajorPauseProbe(t *testing.T, err error) *int {
	t.Helper()
	old := probeMajorPause
	t.Cleanup(func() { probeMajorPause = old })
	calls := 0
	probeMajorPause = func(context.Context, kubernetes.Interface, *State) error {
		calls++
		return err
	}
	return &calls
}

func TestMajorPauseTriesNextReadyBroker(t *testing.T) {
	unready := bridgeTestPod("unready", "v1.18.1", "")
	unready.Status.Conditions = nil
	failed, healthy := bridgeTestPod("failed", "v1.18.1", ""), bridgeTestPod("healthy", "v1.18.1", "")
	var tried []string
	err := probeReadyBrokerPods(t.Context(), []corev1.Pod{*unready, *failed, *healthy}, func(_ context.Context, name string) error {
		tried = append(tried, name)
		if name != healthy.Name {
			return errors.New("broker unreachable")
		}
		return nil
	})
	require.Equal(t, []string{failed.Name, healthy.Name}, tried)
	require.NoError(t, err)
}

func TestMajorPauseVerdict(t *testing.T) {
	bounds := nats.StreamConfig{MaxBytes: 1 << 30, MaxMsgs: 100_000, MaxAge: time.Hour}
	var state nats.StreamState
	require.Empty(t, majorPauseVerdict(bounds, state, 0, 10, 400))
	require.Contains(t, majorPauseVerdict(bounds, state, 0, 0, 400), "cannot be estimated")
	require.Contains(t, majorPauseVerdict(bounds, state, 0, 10, 100_000), "byte limit")
	require.Contains(t, majorPauseVerdict(bounds, state, 0, 100, 400), "record limit")
	require.Contains(t, majorPauseVerdict(bounds, state, 40*time.Minute, 10, 400), "age limit")
	require.Contains(t, majorPauseVerdict(bounds, nats.StreamState{Bytes: 1 << 29}, 0, 10, 400), "half full")
}

func TestMajorPauseVerifiesTheCaptureDurable(t *testing.T) {
	const instance = "pauseplan"
	b := permtest.Start(t, instance)
	admin := adminConn(t, b)
	suffix := streams.DeviceEventsCapture
	name := messaging.StreamName(instance, suffix)
	var cfg config.NatsConfiguration
	durable := messaging.ReaderDurableName(instance, "event-sources", suffix)
	require.ErrorContains(t, sampleMajorPause(t.Context(), admin, instance, cfg, 0), "no verified capture durable "+durable)
	readers, err := b.Connect(t, "event-sources").JetStream()
	require.NoError(t, err)
	_, err = readers.AddConsumer(name, &nats.ConsumerConfig{Durable: durable, AckPolicy: nats.AckExplicitPolicy})
	require.NoError(t, err)
	require.NoError(t, sampleMajorPause(t.Context(), admin, instance, cfg, 0))
}
