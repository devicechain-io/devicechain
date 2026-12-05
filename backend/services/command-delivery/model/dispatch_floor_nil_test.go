// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/stretchr/testify/require"
)

func TestNilDispatchFloorHasNoAuthorization(t *testing.T) {
	var floor *dispatchFloor
	key := dispatchFloorKey{}
	floor.publishHead(key.tenant, commandControlFloor{})
	floor.publishVerdict(key, commandControlVerdict{})
	decision, _ := floor.observe(key, &Command{}, "", sql.NullString{}, dispatchCapture{}, time.Now())
	require.Equal(t, control.OutcomeWouldDefer, decision.Result)
	require.Equal(t, control.ReasonFloorUninitialized, decision.Reason)
}

func TestApiCopiesShareDispatchFloor(t *testing.T) {
	api := NewApi(nil)
	caller := *api
	caller.dispatchFloor.publishHead(dispatchTenantEpoch{tenant: "held"}, commandControlFloor{})
	require.EqualValues(t, 1, api.dispatchFloor.version())
}
