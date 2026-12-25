// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package processor

import (
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-command-delivery/model"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Lock the target row before starting the actual broker dispatch UPDATE.
// PostgreSQL takes the row lock before calling the BEFORE ROW trigger.
// Commit the stage while the UPDATE still has its pre-stage snapshot.
func TestClaimsV20CDStageDuringDispatch(t *testing.T) {
	const database = "dcbootdispatch"
	env := func(name, fallback string) string {
		if s := os.Getenv(name); s != "" {
			return s
		}
		return fallback
	}
	port, err := strconv.Atoi(env("DC_IT_PGPORT", "5432"))
	require.NoError(t, err)
	host, user, pass := env("DC_IT_PGHOST", "127.0.0.1"), env("DC_IT_PGUSER", "postgres"), env("DC_IT_PGPASSWORD", "postgres")
	ctx := core.WithTenant(t.Context(), "acme")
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
	require.NoError(t, db.Exec("TRUNCATE commands, command_shadow_boots, control_activation_stages CASCADE").Error)
	boot := func() *model.Api {
		api := model.NewApi(mgr)
		require.NoError(t, api.RegisterShadowBoot(t.Context(), ms, controljournal.NewOwner(ms, controljournal.CommandDelivery)))
		return api
	}
	api := boot()
	makeCommand := func(token string) *model.Command {
		cmd, err := api.CreateCommand(ctx, &model.CommandCreateRequest{Token: token, DeviceToken: "device", Name: "reboot"})
		require.NoError(t, err)
		return cmd
	}
	cmd, late, legacy := makeCommand("race"), makeCommand("late"), makeCommand("legacy")
	// The bridge writer has no registry row and can still win in SHADOW.
	old := db.Exec("UPDATE commands SET status='SENT',dispatch_nonce='old' WHERE id=?", legacy.ID)
	require.NoError(t, old.Error)
	require.EqualValues(t, 1, old.RowsAffected)

	locked := db.Begin()
	require.NoError(t, locked.Error)
	defer locked.Rollback()
	require.NoError(t, locked.Exec("SELECT 1 FROM commands WHERE id=? FOR UPDATE", cmd.ID).Error)
	writer := &recordingWriter{}
	claimed := make(chan int64, 3)
	require.NoError(t, db.Callback().Update().After("gorm:update").Register("test:claims", func(tx *gorm.DB) {
		if tx.Statement.Table == "commands" {
			claimed <- tx.RowsAffected
		}
	}))
	// An enforcing build's claim takes the owner fence before it reaches the row, so a
	// PREPARE waits for it and no stage can commit under it. What the trigger still has
	// to stop there is a claim of the previous release, which takes no fence first.
	dispatch := func(a *model.Api, c *model.Command) error {
		if control.Enforced {
			return mgr.Database.WithContext(core.WithSystemContext(ctx)).Model(&model.Command{}).
				Where("id = ? AND status = 'QUEUED'", c.ID).
				Updates(map[string]any{"status": "SENT", "dispatch_nonce": "previous-release"}).Error
		}
		return procWith(a, writer).deliverCommand(ctx, c, pathSweep, routingOf(true, "mqtt1"))
	}
	done := make(chan error, 1)
	go func() { done <- dispatch(api, cmd) }()
	require.Eventually(t, func() bool {
		var waiting bool
		err := locked.Raw(`SELECT EXISTS (SELECT 1 FROM pg_locks WHERE NOT granted
			AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))`).Scan(&waiting).Error
		return err == nil && waiting
	}, 10*time.Second, 10*time.Millisecond)
	require.NoError(t, locked.Exec("SELECT pg_advisory_xact_lock(hashtextextended('acme',20270405000106))").Error)
	require.NoError(t, locked.Exec("INSERT INTO control_activation_stages VALUES ('acme',17,3)").Error)
	require.NoError(t, locked.Commit().Error)
	require.NoError(t, <-done)
	check := func() {
		t.Helper()
		// A claim that changed nothing looks once more after waiting for the row.
		require.NotEmpty(t, claimed, "dispatch never attempted the claim")
		for len(claimed) > 0 {
			require.Zero(t, <-claimed)
		}
		require.Zero(t, writer.count())
	}
	check()
	var registered []string
	require.NoError(t, db.Raw("SELECT boot_id FROM command_shadow_boots").Scan(&registered).Error)
	require.Len(t, registered, 1)
	later := boot()
	var total int64
	require.NoError(t, db.Raw("SELECT count(*) FROM command_shadow_boots").Scan(&total).Error)
	require.EqualValues(t, 2, total, "the later boot committed after the inventory was read")
	require.NoError(t, dispatch(later, late))
	check()
	var queued int64
	require.NoError(t, db.Model(&model.Command{}).Where("status='QUEUED' AND dispatch_nonce IS NULL").Count(&queued).Error)
	require.EqualValues(t, 2, queued)

	// Negative control on the identical late dispatch. Roll back the DDL
	// and claim together so the migrated fixture can be reused.
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, tx.Exec("DROP TRIGGER dc_enforce_dispatch_control_v2 ON commands").Error)
	mgr.Database = tx
	defer func() { mgr.Database = db }()
	require.NoError(t, dispatch(later, late))
	require.EqualValues(t, 1, <-claimed)
	if !control.Enforced {
		require.Equal(t, 1, writer.count(), "the dropped trigger must break the fence")
	} else {
		// The stand-in for the previous release claims and publishes nothing.
		require.Zero(t, writer.count())
	}
}
