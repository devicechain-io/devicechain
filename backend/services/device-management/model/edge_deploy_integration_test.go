// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm/clause"
)

func TestEdgeDeploymentLockOrderPostgres(t *testing.T) {
	api := NewApi(newPostgresRdbManager(t))
	for _, change := range []string{"move", "publish", "rename"} {
		t.Run(change, func(t *testing.T) {
			ctx := edgeFixture(t, api, attributeTestTenant(fmt.Sprintf("edge%d", time.Now().UnixNano())))
			db := api.RDB.DB(ctx)
			gw, child := deviceOf(t, api, ctx, "dev"), deviceOf(t, api, ctx, "probe")
			holder, wait := holdDeviceRow(t, api, ctx, child.ID)
			done := make(chan error, 1)
			go func() { done <- api.DeployEdgeRules(ctx, "dev", edgeProbe) }()
			wait()
			// The gateway has the lower ID. A selection-order writer
			// waiting on the child would leave this row available.
			probe := db.Begin()
			err := probe.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).First(&Device{}, gw.ID).Error
			probe.Rollback()
			require.True(t, rdb.IsLockNotAvailable(err), "gateway lock: %v", err)
			switch change {
			case "move":
				require.NoError(t, holder.Model(child).Update("gateway_id", nil).Error)
			case "publish":
				_, err := api.PublishDeviceProfile(ctx, "prof", nil, nil, "tester")
				require.NoError(t, err)
			case "rename":
				// The database refuses an immediate reuse of the old token.
				// The unit test covers a later one.
				require.NoError(t, holder.Model(child).Update("token", "former").Error)
			}
			require.NoError(t, holder.Commit().Error)
			require.ErrorIs(t, <-done, errEdgeChanged)
			require.Zero(t, countRevisions(t, api, ctx))
		})
	}
}
