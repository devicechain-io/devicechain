// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type directVisibilityNudger struct {
	reader  *sql.DB
	calls   int
	visible int
	err     error
}

func (n *directVisibilityNudger) NudgeDevice(tenant, device string) {
	n.calls++
	n.err = n.reader.QueryRow("SELECT count(*) FROM commands WHERE tenant_id = ? AND device_token = ?", tenant, device).Scan(&n.visible)
}

// A file-backed database lets the worker use a different connection even
// when the enqueue transaction still owns the writer.
func TestDirectNudgeSeesCommittedCommand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "commands.db")
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	require.NoError(t, err)
	controlTables(t, db)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&Command{}, &CommandBatch{}, &DeviceGate{}, &DeviceGateSync{}))
	api := NewApi(&rdb.RdbManager{Database: db})
	reader, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	defer reader.Close()
	n := &directVisibilityNudger{reader: reader}
	api.Nudger = n
	checkDirectNudge(t, api, &n.calls)
	require.NoError(t, n.err)
	require.Equal(t, 1, n.visible, "worker must see the command at nudge time")
}

func checkDirectNudge(t *testing.T, api *Api, calls *int) {
	t.Helper()
	ctx := core.WithTenant(t.Context(), "acme")
	req := &CommandCreateRequest{Token: "direct", DeviceToken: "pump", Name: "reboot"}
	rollback := errors.New("reject staged command")
	refuse := true
	require.NoError(t, api.RDB.Database.Callback().Create().After("gorm:create").Register("test:rollback", func(tx *gorm.DB) {
		if refuse && tx.Statement.Table == "commands" && tx.RowsAffected == 1 {
			tx.AddError(rollback)
		}
	}))
	_, err := api.CreateCommand(ctx, req)
	require.ErrorIs(t, err, rollback)
	require.Zero(t, *calls)
	var count int64
	require.NoError(t, api.RDB.DB(ctx).Model(&Command{}).Where("token = ?", req.Token).Count(&count).Error)
	require.Zero(t, count)
	refuse = false
	first, err := api.CreateCommand(ctx, req)
	require.NoError(t, err)
	require.Equal(t, 1, *calls)
	again, err := api.CreateCommand(ctx, req)
	require.NoError(t, err)
	require.Equal(t, first.ID, again.ID)
	require.Equal(t, 1, *calls)
}
