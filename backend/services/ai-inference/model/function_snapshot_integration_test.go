// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestResolveModelNeverCombinesRevokedGrantWithLaterAssignmentPG(t *testing.T) {
	checkResolutionSnapshot(t, newPostgresTestApi(t))
}

func TestConcurrentGrantAndRevokeAreIdempotentPG(t *testing.T) {
	checkConcurrentGrantAndRevoke(t, newPostgresTestApi)
}

func newPostgresTestApi(t *testing.T) *Api {
	t.Helper()
	host := os.Getenv("DC_IT_PGHOST")
	if host == "" {
		host = "127.0.0.1"
	}
	env := func(key, fallback string) string {
		if value := os.Getenv(key); value != "" {
			return value
		}
		return fallback
	}
	dsn := fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=postgres sslmode=disable connect_timeout=5",
		host, env("DC_IT_PGPORT", "5432"), env("DC_IT_PGUSER", "postgres"), env("DC_IT_PGPASSWORD", "postgres"))
	open := func(dsn string) *gorm.DB {
		db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
		require.NoError(t, err)
		pool, err := db.DB()
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, pool.Close()) })
		return db
	}
	admin := open(dsn)
	schema := fmt.Sprintf("ai_resolution_%d", time.Now().UnixNano())
	require.NoError(t, admin.Exec("CREATE SCHEMA "+schema).Error)
	t.Cleanup(func() { require.NoError(t, admin.Exec("DROP SCHEMA "+schema+" CASCADE").Error) })
	return newTestApiOn(t, open(dsn+" search_path="+schema))
}
