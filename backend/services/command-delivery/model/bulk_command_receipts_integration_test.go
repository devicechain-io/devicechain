// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/core"
)

// constantValidator is safe to share between goroutines.
type constantValidator struct{}

func (constantValidator) ValidateEnqueue(context.Context, string, string, []byte) ([]string, uint64, error) {
	return nil, 17, nil
}

// Replicas of device-management may hand the same line over at once: a lost reply on one, a retry
// on another. PostgreSQL's row locks decide it, so SQLite cannot stand in.
func TestBulkCommandSimultaneousHandoffsMakeOneCommandPostgres(t *testing.T) {
	api := newPostgresApi(t)
	if api.RDB.Microservice == nil {
		api.RDB.Microservice = &core.Microservice{}
	}
	api.RDB.Microservice.InstanceId = "inst"
	api.EnqueueValidator = constantValidator{}
	ctx := gateCtx("bulk-race")
	req := BulkCommandRequest{BulkCommandOperation: BulkCommandOperation{SourceInstance: "inst", OperationID: 4}, LineID: 9,
		ChangeToken: "night-dim", Approver: "ana@example.com", DeviceToken: "lamp-1", DeviceIncarnation: 17,
		Command: "dim", TTL: time.Hour, ValidUntil: time.Now().Add(time.Minute)}
	const callers = 6
	got, errs := make([]*BulkCommandDecision, callers), make([]error, callers)
	var wg sync.WaitGroup
	for i := range callers {
		wg.Go(func() { got[i], errs[i] = api.DecideBulkCommand(ctx, req, BulkCommandSend) })
	}
	wg.Wait()
	for i := range callers {
		require.NoError(t, errs[i])
		require.Equal(t, got[0], got[i])
	}
	require.NotEmpty(t, got[0].CommandToken)
	require.EqualValues(t, 1, countCommands(t, api, ctx))
}
