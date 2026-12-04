// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth/permtest"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

func TestPreviewOffDeviceDisableHonorsInFlightReplay(t *testing.T) {
	catalogBoot(t, "", false, func(t *testing.T, _ *permtest.Broker) {
		assertPreviewOffDeviceDisableHonorsInFlightReplay(t)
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

func assertPreviewOffDeviceDisableHonorsInFlightReplay(t *testing.T) {
	t.Helper()
	workerLock, err := NatsManager.NewReplayDeviceFence()
	require.NoError(t, err)
	api := Api
	ctx := core.WithTenant(context.Background(), "acme")
	_, err = api.CreateDeviceType(ctx, &model.DeviceTypeCreateRequest{Token: "sensor-type"})
	require.NoError(t, err)
	_, err = api.CreateDevice(ctx, &model.DeviceCreateRequest{Token: "sensor", DeviceTypeToken: "sensor-type"})
	require.NoError(t, err)

	lookupDone := make(chan bool, 1)
	resume := make(chan struct{})
	commit := make(chan error, 1)
	workerCtx, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	go func() {
		commit <- workerLock.WithLock(workerCtx, messaging.ReplayDeviceLock("acme", "sensor"), func(locked context.Context) error {
			rows, err := api.DevicesByToken(locked, []string{"sensor"})
			if err != nil {
				return err
			}
			lookupDone <- len(rows) == 1 && !rows[0].IsDisabled()
			select {
			case <-resume:
			case <-locked.Done():
			}
			return locked.Err()
		})
	}()
	select {
	case enabled := <-lookupDone:
		require.True(t, enabled)
	case err := <-commit:
		t.Fatalf("worker left the fence before checking the device: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not reach its final lookup")
	}
	disable := &model.DeviceUpdateRequest{Enabled: dcgraphql.OptionalBoolOf(false)}
	blocked, expire := context.WithTimeout(ctx, 250*time.Millisecond)
	defer expire()
	_, err = api.UpdateDevice(blocked, "sensor", disable)
	if errors.Is(err, context.DeadlineExceeded) {
		cancel()
	}
	close(resume)
	commitErr := <-commit
	require.ErrorIs(t, err, context.DeadlineExceeded, "disable must wait for the old worker's lock")
	require.ErrorIs(t, commitErr, context.Canceled, "the interrupted replay cannot commit")
	changed, err := api.UpdateDevice(ctx, "sensor", disable)
	require.NoError(t, err)
	require.True(t, changed.IsDisabled())
}

// Replay switched on without its capability key or replay login: device-management starts and
// serves every device API and the authorization callout, and only replay's resolver stays off,
// named on the gauge. It used to fail startup.
func TestReplayWithoutCredentialsKeepsDeviceManagementServing(t *testing.T) {
	catalogBootReplay = true
	t.Cleanup(func() { catalogBootReplay = false })
	t.Setenv(mscfg.EnvReplayCapabilityKey, "")
	catalogBoot(t, "", false, func(t *testing.T, _ *permtest.Broker) {
		require.Nil(t, replayBroker)
		require.Equal(t, 1.0, testutil.ToFloat64(replayUnavailable.WithLabelValues("capability_key_missing")))
		require.Equal(t, 0.0, testutil.ToFloat64(replayUnavailable.WithLabelValues("config_mismatch")))
	})
}

// The chart's statement and the mounted document disagree: replay stays off, the service serves.
func TestReplaySwitchDisagreementKeepsDeviceManagementServing(t *testing.T) {
	catalogBootReplay = true
	t.Cleanup(func() { catalogBootReplay = false })
	t.Setenv(mscfg.EnvFailedEventReplay, "false")
	catalogBoot(t, "", false, func(t *testing.T, _ *permtest.Broker) {
		require.Nil(t, replayBroker)
		require.Equal(t, 1.0, testutil.ToFloat64(replayUnavailable.WithLabelValues("config_mismatch")))
		require.Equal(t, 0.0, testutil.ToFloat64(replayUnavailable.WithLabelValues("capability_key_missing")))
	})
}
