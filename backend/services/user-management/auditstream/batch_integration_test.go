// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package auditstream

import (
	"net"
	"net/url"
	"os"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// One private session. The journal and its sequence disappear on close.
func TestPostgresPurgeBetweenAttemptsAndTokenReuse(t *testing.T) {
	port := os.Getenv("DC_IT_PGPORT")
	if port == "" {
		port = "5432"
	}
	u := url.URL{Scheme: "postgres", User: url.UserPassword("postgres", os.Getenv("DC_IT_PGPASSWORD")), Path: "/postgres",
		Host: net.JoinHostPort(os.Getenv("DC_IT_PGHOST"), port), RawQuery: "sslmode=disable&search_path=pg_temp"}
	db, err := gorm.Open(postgres.Open(u.String()))
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	pool.SetMaxOpenConns(1)
	ctx := core.WithSystemContext(t.Context())
	require.NoError(t, db.WithContext(ctx).Migrator().CreateTable(&rdb.AuditEvent{}))
	require.NoError(t, rdb.RegisterTenantScoping(db))
	mgr := &rdb.RdbManager{Database: db}
	require.NoError(t, mgr.RecordAuthEvent(ctx, rdb.AuditOpLogin, "before@example.invalid", "green"))
	checkRetry(t, mgr, "pg_temp")
}
