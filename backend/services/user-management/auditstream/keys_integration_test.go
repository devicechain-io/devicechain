// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package auditstream

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// Exercise the revision check across independent PostgreSQL sessions.
func TestPostgresCompetingRotations(t *testing.T) {
	port := os.Getenv("DC_IT_PGPORT")
	if port == "" {
		port = "5432"
	}
	name := fmt.Sprintf("audit_receiver_%d", time.Now().UnixNano())
	u := url.URL{Scheme: "postgres", Path: "/postgres", RawQuery: "sslmode=disable&search_path=" + name,
		Host: net.JoinHostPort(os.Getenv("DC_IT_PGHOST"), port),
		User: url.UserPassword(os.Getenv("DC_IT_PGUSER"), os.Getenv("DC_IT_PGPASSWORD"))}
	db, err := gorm.Open(postgres.Open(u.String()))
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	require.NoError(t, db.Exec("CREATE SCHEMA "+name).Error)
	t.Cleanup(func() { require.NoError(t, db.Exec("DROP SCHEMA "+name+" CASCADE").Error) })
	ctx, m, d := setupReceiver(t, db)
	compete(t, ctx, m, d)
}
