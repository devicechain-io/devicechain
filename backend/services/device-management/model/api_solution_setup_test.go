// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb"
	putest "github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const solutionBundle = `{"version":1,"profile":{"token":"cold","name":"Cold room"},"deviceType":{"token":"cold","name":"Cold room"},` +
	`"metrics":[{"token":"cold-temp","key":"temperature","name":"Temperature","dataType":"DOUBLE","unit":"°C"}],` +
	`"rules":[{"token":"cold-warm","name":"Too warm","definition":{"name":"Too warm","type":"threshold","severity":"major",` +
	`"when":{"metric":"temperature","op":"gt","threshold":5},"actions":[{"type":"raiseAlarm","raiseAlarm":{"alarmKey":"warm"}}]}}]}`

func newSolutionTestApi(t *testing.T) (*Api, context.Context) {
	t.Helper()
	tables := append([]any{}, deviceProfileTables...)
	api := newPartialUpdateApi(t, append(tables, &MetricDefinition{}, &DetectionRule{}, &DeviceType{}, &SolutionReceipt{})...)
	for _, model := range []any{&DeviceProfile{}, &MetricDefinition{}, &DetectionRule{}, &DeviceType{}} {
		require.NoError(t, rdb.CreateTenantTokenIndex(api.RDB.Database, model))
	}
	require.NoError(t, api.RDB.Database.Exec(
		"CREATE UNIQUE INDEX uix_solution_receipts_request ON solution_receipts (tenant_id, request_id)").Error)
	return api, partialUpdateCtx()
}

func solutionRowCounts(t *testing.T, api *Api) map[string]int64 {
	t.Helper()
	counts := map[string]int64{}
	for name, model := range map[string]any{"profile": &DeviceProfile{}, "metric": &MetricDefinition{},
		"rule": &DetectionRule{}, "type": &DeviceType{}, "receipt": &SolutionReceipt{}} {
		var n int64
		require.NoError(t, api.RDB.DB(partialUpdateCtx()).Model(model).Count(&n).Error)
		counts[name] = n
	}
	return counts
}

func TestStageSolutionDevicesCreatesOnceAndReplays(t *testing.T) {
	api, ctx := newSolutionTestApi(t)
	receipt, replayed, err := api.StageSolutionDevices(ctx, "r1", solutionBundle)
	require.NoError(t, err)
	require.False(t, replayed)
	require.Equal(t, "cold", receipt.ProfileToken)
	want := map[string]int64{"profile": 1, "metric": 1, "rule": 1, "type": 1, "receipt": 1}
	require.Equal(t, want, solutionRowCounts(t, api))
	types, err := api.DeviceTypesByToken(ctx, []string{"cold"})
	require.NoError(t, err)
	require.NotNil(t, types[0].ProfileId, "the type adopts the profile")

	again, replayed, err := api.StageSolutionDevices(ctx, "r1", solutionBundle)
	require.NoError(t, err)
	require.True(t, replayed)
	require.Equal(t, receipt.ProfileToken, again.ProfileToken)
	require.Equal(t, want, solutionRowCounts(t, api))

	_, _, err = api.StageSolutionDevices(ctx, "r1", strings.ReplaceAll(solutionBundle, `"threshold":5`, `"threshold":6`))
	require.ErrorIs(t, err, ErrSolutionRequestChanged)

	// Another tenant's receipt is not this tenant's.
	other, replayed, err := api.StageSolutionDevices(putest.TenantContext("globex")(), "r1", solutionBundle)
	require.NoError(t, err)
	require.False(t, replayed)
	require.Equal(t, "cold", other.ProfileToken)

	require.NoError(t, api.RDB.DB(ctx).Where("token = ?", "cold").Delete(&DeviceType{}).Error)
	_, _, err = api.StageSolutionDevices(ctx, "r1", solutionBundle)
	require.ErrorIs(t, err, ErrSolutionRemoved)
}

// What a retry is told was created must still be what the first send created.
func TestStageSolutionDevicesRefusesAReplayOverReplacedParts(t *testing.T) {
	for name, change := range map[string]func(*testing.T, *Api, context.Context){
		"type recreated without the profile": func(t *testing.T, api *Api, ctx context.Context) {
			require.NoError(t, api.RDB.DB(ctx).Where("token = ?", "cold").Delete(&DeviceType{}).Error)
			_, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "cold"})
			require.NoError(t, err)
		},
		"rule deleted": func(t *testing.T, api *Api, ctx context.Context) {
			require.NoError(t, api.RDB.DB(ctx).Where("token = ?", "cold-warm").Delete(&DetectionRule{}).Error)
		},
		"rule recreated on another profile": func(t *testing.T, api *Api, ctx context.Context) {
			other, err := api.CreateDeviceProfile(ctx, &DeviceProfileCreateRequest{Token: "other"})
			require.NoError(t, err)
			require.NoError(t, api.RDB.DB(ctx).Model(&DetectionRule{}).Where("token = ?", "cold-warm").
				Update("device_profile_id", other.ID).Error)
		},
	} {
		t.Run(name, func(t *testing.T) {
			api, ctx := newSolutionTestApi(t)
			_, _, err := api.StageSolutionDevices(ctx, "r1", solutionBundle)
			require.NoError(t, err)
			change(t, api, ctx)
			_, _, err = api.StageSolutionDevices(ctx, "r1", solutionBundle)
			require.ErrorIs(t, err, ErrSolutionRemoved)
		})
	}
}

// A token already in use leaves nothing behind: not the receipt, not the profile created before it.
func TestStageSolutionDevicesIsAllOrNothing(t *testing.T) {
	api, ctx := newSolutionTestApi(t)
	_, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "cold"})
	require.NoError(t, err)
	_, _, err = api.StageSolutionDevices(ctx, "r1", solutionBundle)
	require.Error(t, err)
	require.Equal(t, map[string]int64{"profile": 0, "metric": 0, "rule": 0, "type": 1, "receipt": 0}, solutionRowCounts(t, api))

	_, _, err = api.StageSolutionDevices(ctx, " ", solutionBundle)
	require.Error(t, err)
}

// Losing the race to another send of the same request answers with what that send created.
func TestStageSolutionDevicesLosingARaceReplays(t *testing.T) {
	api, ctx := newSolutionTestApi(t)
	fired := false
	require.NoError(t, api.RDB.Database.Callback().Query().After("gorm:query").Register("test:racing_setup", func(tx *gorm.DB) {
		if fired || tx.Statement.Table != "solution_receipts" {
			return
		}
		fired = true
		_, _, err := api.StageSolutionDevices(ctx, "r1", solutionBundle)
		require.NoError(t, err)
	}))
	receipt, replayed, err := api.StageSolutionDevices(ctx, "r1", solutionBundle)
	require.NoError(t, err)
	require.True(t, fired)
	require.True(t, replayed)
	require.Equal(t, "cold", receipt.ProfileToken)
}
