// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth/permtest"
	"github.com/stretchr/testify/require"
)

func TestReplayLockedOffDeviceDisableSkipsReplayFence(t *testing.T) {
	catalogBoot(t, "", false, func(t *testing.T, _ *permtest.Broker) {
		workerLock, err := NatsManager.NewReplayDeviceFence()
		require.NoError(t, err)
		ctx := core.WithTenant(t.Context(), "acme")
		_, err = Api.CreateDeviceType(ctx, &model.DeviceTypeCreateRequest{Token: "sensor-type"})
		require.NoError(t, err)
		_, err = Api.CreateDevice(ctx, &model.DeviceCreateRequest{Token: "sensor", DeviceTypeToken: "sensor-type"})
		require.NoError(t, err)

		disable := &model.DeviceUpdateRequest{Enabled: dcgraphql.OptionalBoolOf(false)}
		require.NoError(t, workerLock.WithLock(ctx, messaging.ReplayDeviceLock("acme", "sensor"), func(locked context.Context) error {
			bounded, cancel := context.WithTimeout(locked, time.Second)
			defer cancel()
			changed, err := Api.UpdateDevice(bounded, "sensor", disable)
			if err != nil {
				return err
			}
			require.True(t, changed.IsDisabled())
			return nil
		}), "disable must proceed while the replay lock is held")
	})
}

func TestReplayLifecycleFenceRecoversAfterBucketOpenFailure(t *testing.T) {
	catalogBoot(t, "", false, func(t *testing.T, broker *permtest.Broker) {
		js, err := broker.ConnectOpen(t).JetStream()
		require.NoError(t, err)
		stream := messaging.KvStreamName(messaging.LockBucketName(Microservice.InstanceId))
		info, err := js.StreamInfo(stream)
		require.NoError(t, err)
		require.NoError(t, js.DeleteStream(stream))
		_, err = installReplayLifecycleFence(Api, NatsManager.OpenReplayDeviceLifecycleLock)
		require.Error(t, err, "the broker cannot open the missing bucket")
		ctx := core.WithTenant(t.Context(), "acme")
		_, err = Api.CreateDeviceType(ctx, &model.DeviceTypeCreateRequest{Token: "sensor-type"})
		require.NoError(t, err)
		_, err = Api.CreateDevice(ctx, &model.DeviceCreateRequest{Token: "sensor", DeviceTypeToken: "sensor-type"})
		require.NoError(t, err)
		disable := &model.DeviceUpdateRequest{Enabled: dcgraphql.OptionalBoolOf(false)}
		_, err = Api.UpdateDevice(ctx, "sensor", disable)
		require.ErrorContains(t, err, "lifecycle fence unavailable")
		_, err = js.AddStream(&info.Config)
		require.NoError(t, err)
		changed, err := Api.UpdateDevice(ctx, "sensor", disable)
		require.NoError(t, err)
		require.True(t, changed.IsDisabled())
	})
}

func TestReplayLifecycleLocksAllowSameTokenInTwoTenants(t *testing.T) {
	catalogBoot(t, "", false, func(t *testing.T, _ *permtest.Broker) {
		_, err := installReplayLifecycleFence(Api, NatsManager.OpenReplayDeviceLifecycleLock)
		require.NoError(t, err)
		workerLock, err := NatsManager.NewReplayDeviceFence()
		require.NoError(t, err)
		other := core.WithTenant(t.Context(), "other")
		_, err = Api.CreateDeviceType(other, &model.DeviceTypeCreateRequest{Token: "sensor-type"})
		require.NoError(t, err)
		_, err = Api.CreateDevice(other, &model.DeviceCreateRequest{Token: "sensor", DeviceTypeToken: "sensor-type"})
		require.NoError(t, err)
		ctx := core.WithTenant(t.Context(), "acme")
		require.NoError(t, workerLock.WithLock(ctx, messaging.ReplayDeviceLock("acme", "sensor"), func(context.Context) error {
			bounded, cancel := context.WithTimeout(other, 250*time.Millisecond)
			defer cancel()
			changed, err := Api.UpdateDevice(bounded, "sensor", &model.DeviceUpdateRequest{Enabled: dcgraphql.OptionalBoolOf(false)})
			if err != nil {
				return err
			}
			require.True(t, changed.IsDisabled())
			return nil
		}))
	})
}
