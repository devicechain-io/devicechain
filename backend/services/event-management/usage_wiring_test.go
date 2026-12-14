// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/devicechain-io/dc-microservice/usagefeed"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestUsageSchemaImportsSealedPeerDaysOnFirstRead(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var count int64
		switch r.URL.Path {
		case usagefeed.InventoryPath:
			count = 17
		case usagefeed.CommandsPath:
			count = 9
		default:
			_ = json.NewEncoder(w).Encode(auth.ServiceTokenResponse{Token: "fixture", ExpiresAt: time.Now().Add(time.Hour).Unix()})
			return
		}
		report := usagefeed.Report{Tenant: r.Header.Get(auth.ServiceTenantHeader), Epoch: new(time.Time),
			Days: []usagefeed.Day{{Day: "2024-01-01", Count: &count}}}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"dailyUsage": report}})
	}))
	defer peer.Close()
	port := uint32(peer.Listener.Addr().(*net.TCPAddr).Port)
	var infra config.InfrastructureConfiguration
	infra.ServiceAuth.Secret = "fixture"
	infra.UserManagement = config.UserManagementConfiguration{Hostname: "127.0.0.1", Port: port, InternalPort: port}
	infra.DeviceManagement = config.DeviceManagementConfiguration{Hostname: "127.0.0.1", Port: port}
	infra.CommandDelivery = config.CommandDeliveryConfiguration{Hostname: "127.0.0.1", Port: port}

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	for _, ddl := range []string{
		`ATTACH DATABASE ':memory:' AS "event-management"`,
		`CREATE TABLE purged_tenants (token text, epoch datetime, completed_at datetime)`,
		`CREATE TABLE tenant_usage_daily (tenant_id text, day date)`,
		`CREATE TABLE "event-management".tenant_usage_ledger (day date, hours integer)`,
		`CREATE TABLE tenant_usage_dimensions (tenant_id text, day date, kind text, epoch datetime, count integer, PRIMARY KEY (tenant_id, day, kind))`,
	} {
		require.NoError(t, db.Exec(ddl).Error)
	}
	// One SQLite connection serializes the imports. Translate only the two
	// PostgreSQL-specific statements and let the real writes feed the read.
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("test:lock", func(tx *gorm.DB) {
		if tx.Statement.SQL.String() == `LOCK TABLE "event-management".purged_tenants IN SHARE MODE` {
			tx.Statement.SQL.Reset()
			tx.Statement.SQL.WriteString("SELECT 1")
		}
	}))
	require.NoError(t, db.Callback().Row().Before("gorm:row").Register("test:dates", func(tx *gorm.DB) {
		q := strings.ReplaceAll(tx.Statement.SQL.String(), "::date", "")
		tx.Statement.SQL.Reset()
		tx.Statement.SQL.WriteString(q)
	}))
	require.NoError(t, rdb.RegisterTenantScoping(db))
	api := model.NewApi(&rdb.RdbManager{Database: db})
	schema := usageSchema(api, svcclient.NewPeers(infra, "event-management"), infra)
	ctx := auth.WithClaims(t.Context(), &auth.Claims{TokenType: auth.TokenTypeIdentity, Authorities: []string{"usage:read"}})
	ctx = context.WithValue(ctx, gqlcore.ContextApiKey, api)
	res := schema.Exec(ctx, `{ tenantEventUsage(tenant: "acme", from: "2024-01-01", to: "2024-01-02") {
		registeredDevices commandsAccepted } }`, "", nil)
	require.Empty(t, res.Errors)
	require.JSONEq(t, `{"tenantEventUsage":[{"registeredDevices":17,"commandsAccepted":9},
		{"registeredDevices":null,"commandsAccepted":null}]}`, string(res.Data))
}
