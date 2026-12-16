// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"net"
	"net/url"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// The lock must hit the same pgx statement cache after the upgrade attempt.
// All tables are temporary and private to the pinned connection.
func TestPostgresUpgradePreservesNotificationBookkeepingAcrossDDL(t *testing.T) {
	env := func(key, fallback string) string {
		if v := os.Getenv(key); v != "" {
			return v
		}
		return fallback
	}
	dsn := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(env("DC_IT_PGUSER", "postgres"), env("DC_IT_PGPASSWORD", "postgres")),
		Host:     net.JoinHostPort(env("DC_IT_PGHOST", "127.0.0.1"), env("DC_IT_PGPORT", "5432")),
		Path:     "/postgres",
		RawQuery: "sslmode=disable&connect_timeout=5&search_path=pg_temp",
	}
	db, err := gorm.Open(postgres.Open(dsn.String()), &gorm.Config{})
	require.NoError(t, err)
	checkNotificationUpgrade(t, db)
}
