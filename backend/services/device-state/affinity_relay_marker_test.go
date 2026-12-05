// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-state/affinity"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth/permtest"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func TestAffinityBootstrapProvisionsFeedsWithInstalledLogins(t *testing.T) {
	const instance = "relaytest"
	b := permtest.Start(t, instance, permtest.WithProjectionFeeds(nil))
	topology := affinity.NewRelayTopology(instance, nil)
	var adminCfg mscfg.InstanceConfiguration
	adminCfg.Infrastructure.Nats = b.AdminNatsConfiguration()
	adminCfg.Infrastructure.Nats.StreamMaxBytes = mscfg.DefaultStreamMaxBytes
	plan := &bootstrapPlan{instance: instance, broker: adminCfg}
	broker := affinityTestBrokerManager(t, instance, b.NatsConfiguration("device-state"))
	gate := &affinityGate{instance: instance, topology: &topology}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	require.ErrorIs(t, gate.verifyBrokerFeeds(ctx, broker), nats.ErrStreamNotFound)

	marker, err := plan.provisionFeeds(ctx)
	require.NoError(t, err)
	require.NoError(t, gate.verifyBrokerFeeds(ctx, broker))
	require.Equal(t, instance, marker.Instance)
	var positions map[string]struct {
		Created   time.Time
		Committed uint64
	}
	require.NoError(t, json.Unmarshal(marker.SourcePositions, &positions))
	source, bucket := topology.Sources[0], topology.Buckets[0]
	require.NotZero(t, positions[source.Stream].Created)
	require.Zero(t, positions[source.Stream].Committed)

	writer, err := b.Connect(t, "device-management").JetStream()
	require.NoError(t, err)
	_, err = writer.Publish(strings.Replace(source.Filter, ".*.", ".victim.", 1), []byte("event"), nats.Context(ctx))
	require.NoError(t, err)
	js, err := broker.Conn().JetStream()
	require.NoError(t, err)
	bucketInfo, err := js.StreamInfo(bucket.Stream, nats.Context(ctx))
	require.NoError(t, err)
	require.EqualValues(t, mscfg.DefaultStreamMaxBytes/affinity.BucketCount, bucketInfo.Config.MaxBytes)
	sub, err := js.PullSubscribe(source.Filter, source.Durable, nats.Bind(source.Stream, source.Durable))
	require.NoError(t, err)
	t.Cleanup(func() { _ = sub.Unsubscribe() })
	msgs, err := sub.Fetch(1, nats.Context(ctx))
	require.NoError(t, err)
	require.NoError(t, msgs[0].AckSync(nats.Context(ctx)))
	subject := strings.Replace(bucket.Filter, ".*.", ".victim.", 1)
	_, err = js.Publish(subject, msgs[0].Data, nats.Context(ctx))
	require.NoError(t, err)
	stored, err := js.GetLastMsg(bucket.Stream, subject, nats.Context(ctx))
	require.NoError(t, err)
	require.Equal(t, msgs[0].Data, stored.Data)

	t.Setenv(messaging.EnvProjectionFeeds, "true")
	result, err := messaging.PurgeTenant(ctx, b.Connect(t, "user-management"), instance, "victim", nil)
	require.NoError(t, err)
	require.EqualValues(t, 1, result.PerStream[source.Stream])
	require.EqualValues(t, 1, result.PerStream[bucket.Stream])
	proven, err := messaging.ProjectionSourcePurged(ctx, js, source, positions[source.Stream].Created, 1)
	require.NoError(t, err)
	require.True(t, proven)
	b.RequireNoViolations(t)
}

func affinityTestBrokerManager(t *testing.T, instance string, cfg mscfg.NatsConfiguration) *messaging.NatsManager {
	t.Helper()
	var icfg mscfg.InstanceConfiguration
	icfg.Infrastructure.Nats = cfg
	ms := &core.Microservice{InstanceId: instance, FunctionalArea: affinity.Schema, InstanceConfiguration: icfg}
	broker := messaging.NewNatsManager(ms, core.NewNoOpLifecycleCallbacks(), nil)
	require.NoError(t, broker.ExecuteInitialize(t.Context()))
	t.Cleanup(broker.Close)
	return broker
}
