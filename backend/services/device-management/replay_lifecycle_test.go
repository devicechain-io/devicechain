// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/stretchr/testify/require"
)

func TestPreviewOffDeviceDisableHonorsInFlightReplay(t *testing.T) {
	catalogBoot(t, "", false, assertPreviewOffDeviceDisableHonorsInFlightReplay)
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
		commit <- workerLock.WithLock(workerCtx, messaging.ReplayDeviceLock("sensor"), func(locked context.Context) error {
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
