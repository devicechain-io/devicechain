// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package grouphistory

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/test/handoffqual"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestIntegrationGroupHistoryReplicas(t *testing.T) {
	holder, grid := historyReplica(t, historyManager(t))
	peer, _ := historyReplica(t, historyManager(t))
	other := viewer(t)
	claims, _ := auth.ClaimsFromContext(other)
	claims.Tenant = "other"
	other = core.WithTenant(other, claims.Tenant)
	for _, interrupt := range []string{"cancel", "terminate"} {
		t.Run(interrupt, func(t *testing.T) {
			// Stop inside the first tenant query on the actual snapshot backend.
			pause := handoffqual.ArmCheckpoint(handoffqual.AfterBegin)
			var pid int
			query := holder.Database.Database.Callback().Query()
			const hook = "test:history-snapshot"
			require.NoError(t, query.Before("gorm:query").Register(hook, func(tx *gorm.DB) {
				if _, ok := tx.Statement.Model.(*rdb.PurgedTenant); !ok {
					return
				}
				ctx := tx.Statement.Context
				if err := tx.Statement.ConnPool.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
					tx.AddError(err)
					return
				}
				tx.AddError(pause.Hit(ctx, handoffqual.Mark{Point: handoffqual.AfterBegin}))
			}))
			defer query.Remove(hook)
			ctx, cancel := context.WithCancel(viewer(t))
			done := make(chan error, 1)
			go func() {
				defer close(done)
				_, err := holder.Series(ctx, "room", grid)
				done <- err
			}()
			defer func() {
				cancel()
				<-done
			}()
			wait, stop := context.WithTimeout(t.Context(), budget)
			defer stop()
			require.NoError(t, pause.Wait(wait))

			got, err := peer.Series(viewer(t), "room", grid)
			require.Nil(t, got)
			require.ErrorIs(t, err, fleetBusy{})
			_, err = peer.Series(other, "room", grid)
			require.NoError(t, err)

			if interrupt == "cancel" {
				cancel()
			} else {
				var killed bool
				observer := peer.Database.Database.WithContext(core.WithSystemContext(t.Context()))
				require.NoError(t, observer.Raw("SELECT pg_terminate_backend(?, 5000)", pid).Scan(&killed).Error)
				require.True(t, killed)
				// The old request is still paused. The dead session has lost its slot.
				_, err = peer.Series(viewer(t), "room", grid)
				require.NoError(t, err)
				require.NoError(t, pause.Release())
			}
			require.ErrorIs(t, <-done, ErrUnverified)
			_, err = peer.Series(viewer(t), "room", grid)
			require.NoError(t, err)
		})
	}
}
