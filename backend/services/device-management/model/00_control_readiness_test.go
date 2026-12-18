// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestControlReadinessFloorContention(t *testing.T) {
	for _, tc := range []struct {
		name     string
		deadline time.Duration
		release  bool
		wantErr  error
		class    string
	}{
		{"transient", 900 * time.Millisecond, true, nil, ""},
		{"persistent", 900 * time.Millisecond, false, errCommandEvidenceBusy, "command_evidence_busy"},
		{"short deadline", 15 * time.Millisecond, false, context.DeadlineExceeded, "deadline_exceeded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				db := sqlitetest.OpenMemory(t, nil)
				require.NoError(t, db.AutoMigrate(&rdb.PurgedTenant{}, &ControlClaimHead{}))
				api := NewApi(&rdb.RdbManager{Database: db})
				ctx, cancel := context.WithTimeout(core.WithTenant(t.Context(), "acme"), tc.deadline)
				defer cancel()
				// The journal has already seen the planted defect. Only floor admission can retry.
				out := controljournal.ReadinessProbe("acme")
				out.Guard = controljournal.GuardIncorrect
				for range commandFloorSlots - 1 {
					require.True(t, api.commandFloors.trySlot())
					defer api.commandFloors.releaseSlot()
				}
				require.True(t, api.commandFloors.trySlot())
				if tc.release {
					time.AfterFunc(15*time.Millisecond, api.commandFloors.releaseSlot)
				} else {
					defer api.commandFloors.releaseSlot()
				}
				logs := logSink.Capture(t)
				start := time.Now()
				got, err := api.finishControlReadiness(ctx, out, api.RDB.EvidencePlacementOf(ctx), rdb.TenantIncarnation{Known: true})
				if tc.release {
					require.NoError(t, err)
					require.Equal(t, "ABSENT/0/0/0/0/0", got.Floor)
					require.Equal(t, controljournal.GuardIncorrect, got.Guard)
					require.NotContains(t, logs.String(), "readiness_error")
					return
				}
				require.ErrorIs(t, err, tc.wantErr)
				require.Empty(t, got.Floor)
				require.Equal(t, min(tc.deadline, 100*time.Millisecond), time.Since(start))
				require.Contains(t, logs.String(), `"readiness_error":"`+tc.class+`"`)
			})
		})
	}
}

func TestControlReadinessDoesNotRetryOtherFloorErrors(t *testing.T) {
	api, ctx, _ := controlFixture(t)
	tenant, _ := core.TenantFromContext(ctx)
	// Even an identical message is not the pool's admission refusal.
	failure := errors.New(errCommandEvidenceBusy.Error())
	reads := 0
	require.NoError(t, api.RDB.Database.Callback().Query().Before("gorm:query").Register("test:fail", func(tx *gorm.DB) {
		reads++
		tx.AddError(failure)
	}))
	out := controljournal.ReadinessProbe(tenant)
	got, err := api.finishControlReadiness(ctx, out, api.RDB.EvidencePlacementOf(ctx), rdb.TenantIncarnation{Known: true})
	require.ErrorIs(t, err, failure)
	require.Empty(t, got.Floor)
	require.Equal(t, 1, reads)
}
