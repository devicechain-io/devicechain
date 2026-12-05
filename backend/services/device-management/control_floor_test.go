// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/rdb"
	putest "github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/devicechain-io/dc-microservice/test/msgtest"
)

func TestControlFloorRelayRejectsNilAPI(t *testing.T) {
	// Even a canceled relay must refuse to start without its API.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	stop, err := startControlFloorRelay(ctx, nil, &msgtest.MockMessageWriter{})
	require.ErrorContains(t, err, "control-floor relay requires a device-management API")
	require.Nil(t, stop)
}

func TestControlFloorRelayUsesTheSuppliedAPI(t *testing.T) {
	db := putest.NewSQLiteDB(t, &model.ControlClaimHead{})
	tenantCtx := putest.TenantContext("acme")()
	require.NoError(t, db.WithContext(tenantCtx).Create(&model.ControlClaimHead{Generation: 1, RequiredProtocol: 1}).Error)
	api := model.NewApi(&rdb.RdbManager{Database: db})

	prevAPI := Api
	Api = nil
	t.Cleanup(func() { Api = prevAPI })

	published := make(chan struct{}, 1)
	writer := &msgtest.MockMessageWriter{}
	writer.On("WriteMessages").Run(func(mock.Arguments) {
		select {
		case published <- struct{}{}:
		default:
		}
	}).Return(nil)
	stop, err := startControlFloorRelay(t.Context(), api, writer)
	require.NoError(t, err)
	t.Cleanup(stop)

	select {
	case <-published:
	case <-time.After(5 * time.Second):
		t.Fatal("the relay did not publish the supplied API's pending control floor")
	}
}
