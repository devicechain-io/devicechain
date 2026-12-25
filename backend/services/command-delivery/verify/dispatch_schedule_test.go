// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package verify

import (
	"github.com/devicechain-io/dc-microservice/controljournal/controltest"
	"testing"

	"github.com/devicechain-io/dc-command-delivery/model"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestDispatchScheduleMustBeCompleteBeforeEnqueue(t *testing.T) {
	for _, tc := range []struct {
		name, schedule string
		admit          bool
	}{
		{"missing holds", `{"refusals":[]}`, false},
		{"null holds", `{"holds":null,"refusals":[]}`, false},
		{"missing refusals", `{"holds":[]}`, false},
		{"null refusals", `{"holds":[],"refusals":null}`, false},
		{"bad opening", `{"holds":[{"deviceToken":"pump","dispatchAfter":"bad","dispatchUntil":"2030-01-01T05:00:00Z"}],"refusals":[]}`, false},
		{"bad close", `{"holds":[{"deviceToken":"pump","dispatchAfter":"2030-01-01T01:00:00Z","dispatchUntil":"bad"}],"refusals":[]}`, false},
		{"ungated", `{"holds":[],"refusals":[]}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
			require.NoError(t, err)
			controltest.Tables(t, db)
			pool, err := db.DB()
			require.NoError(t, err)
			defer pool.Close()
			require.NoError(t, rdb.RegisterTenantScoping(db))
			require.NoError(t, db.AutoMigrate(&model.Command{}, &model.CommandBatch{}, &model.DeviceGate{}, &model.DeviceGateSync{}))
			api := model.NewApi(&rdb.RdbManager{Database: db})
			api.DispatchScheduler = newWindowSchedulerAgainst(t, `{"data":{"commandDispatchSchedule":`+tc.schedule+`}}`)
			ctx := batchCtx()
			cmd, singleErr := api.CreateCommand(ctx, &model.CommandCreateRequest{Token: "one", Name: "reboot", DeviceToken: "pump"})
			devices := []string{"pump"}
			batch, batchErr := api.CreateCommandBatch(ctx, &model.CommandBatchCreateRequest{Token: "fleet", Name: "reboot", DeviceTokens: &devices})
			var commands, batches int64
			require.NoError(t, db.WithContext(ctx).Model(&model.Command{}).Count(&commands).Error)
			require.NoError(t, db.WithContext(ctx).Model(&model.CommandBatch{}).Count(&batches).Error)
			if tc.admit {
				require.NoError(t, singleErr)
				require.NoError(t, batchErr)
				require.EqualValues(t, 2, commands)
				require.EqualValues(t, 1, batches)
				return
			}
			require.ErrorContains(t, singleErr, "validation is unavailable")
			require.ErrorContains(t, batchErr, "validation is unavailable")
			require.Nil(t, cmd)
			require.Nil(t, batch)
			require.Zero(t, commands)
			require.Zero(t, batches)
		})
	}
}
