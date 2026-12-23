// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package processor

import (
	"cmp"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-command-delivery/model"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/stretchr/testify/require"
)

// TestLostResponseWritebackOnPostgres runs the lost-response scenarios, from the response
// consumer through the dead-letter sink to the write-back, on the migrated schema.
func TestLostResponseWritebackOnPostgres(t *testing.T) {
	const database = "dclostresponse"
	port, err := strconv.Atoi(cmp.Or(os.Getenv("DC_IT_PGPORT"), "5432"))
	require.NoError(t, err)
	host := cmp.Or(os.Getenv("DC_IT_PGHOST"), "127.0.0.1")
	user, pass := cmp.Or(os.Getenv("DC_IT_PGUSER"), "postgres"), cmp.Or(os.Getenv("DC_IT_PGPASSWORD"), "postgres")
	require.NoError(t, rdbtest.EnsureDatabase(t.Context(), host, port, user, pass, database, ""))
	ms := &core.Microservice{InstanceId: database, FunctionalArea: controljournal.CommandDelivery, StartTime: time.Now()}
	mgr := &rdb.RdbManager{Microservice: ms, Migrations: model.Migrations, InstanceConfig: config.DatastoreConfiguration{
		Type: "postgres95", Configuration: map[string]any{"hostname": host, "port": port, "username": user, "password": pass},
	}}
	require.NoError(t, mgr.ExecuteInitialize(t.Context()))
	db := mgr.Database.WithContext(core.WithSystemContext(t.Context()))
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()

	// Every call is an empty store, as it is for the in-memory one.
	newRealApi = func(t testing.TB) *model.Api {
		require.NoError(t, db.Exec("TRUNCATE commands, command_shadow_boots, control_activation_stages CASCADE").Error)
		api := model.NewApi(mgr)
		require.NoError(t, api.RegisterShadowBoot(t.Context(), ms, controljournal.NewOwner(ms, controljournal.CommandDelivery)))
		return api
	}
	defer func() { newRealApi = sqliteApi }()

	t.Run("recovery", TestStrandedRoute)
	t.Run("replacement command", TestLostResponseBeforeReplacementDispatch)
	t.Run("original response", TestWritebackRequiresOriginalResponse)
	t.Run("truncated", TestWritebackTruncatedResponse)
	t.Run("no nonce", TestWritebackWithoutNonce)
	t.Run("exhausted", TestTheWritebackStillSettlesAnExhaustedLetter)
}
