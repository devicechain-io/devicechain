// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package auditstream

import (
	"context"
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
	ctx, m, d := setupReceiver(t, receiverDB(t))
	compete(t, ctx, m, d)
}

func receiverDB(t *testing.T) *gorm.DB {
	t.Helper()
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
	return db
}

// The lower ID and its queue entry become visible after the first reply.
// A pool of two leaves just one session while that writer is uncommitted.
func TestPostgresLateCommitAndReplica(t *testing.T) {
	db := receiverDB(t)
	ctx, m, d := setupReceiver(t, db)
	w := delivery(t, ctx, m, d)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(2)
	tx := db.WithContext(ctx).Begin()
	defer tx.Rollback()
	admit(t, tx, 1)
	admit(t, db.WithContext(ctx), 2)
	replica := w
	replica.send = func(context.Context, Destination, []string, string, []byte) error {
		t.Fatal("second sender during active attempt")
		return ErrStale
	}
	var sent []string
	w.send = func(ctx context.Context, _ Destination, _ []string, id string, body []byte) error {
		if len(sent) == 0 {
			require.Equal(t, 1, pool.Stats().InUse)
		}
		require.NoError(t, replica.Pass(ctx))
		sent = append(sent, id)
		if len(sent) == 1 {
			require.Contains(t, string(body), `"id":"2"`)
			require.NoError(t, tx.Commit().Error)
		} else {
			require.Contains(t, string(body), `"id":"1"`)
		}
		return nil
	}
	require.NoError(t, w.Pass(ctx))
	pending(t, db.WithContext(ctx), 1, 1)
	require.NoError(t, w.Pass(ctx))
	require.Equal(t, []string{"fixture-0", "fixture-1"}, sent)
	pending(t, db.WithContext(ctx), 2)
}
