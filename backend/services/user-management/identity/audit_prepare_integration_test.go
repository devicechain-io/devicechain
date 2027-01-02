// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package identity

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/devicechain-io/dc-user-management/auditstream"
	"github.com/stretchr/testify/require"
)

func TestAuditPreparePostgresOverlap(t *testing.T) {
	ctx := core.WithSystemContext(t.Context())
	mgr := newIdentityPgDB(t)
	db := mgr.DB(ctx)
	t.Setenv("DC_AUDIT_STREAM_PREVIEW", "false")
	require.NoError(t, auditstream.Prepare(ctx, mgr))
	require.Zero(t, streamCount(t, db, `SELECT count(*) WHERE to_regclass('audit_stream_pending') IS NOT NULL
		OR to_regclass('audit_stream_state') IS NOT NULL`))

	// A transaction that already wrote the journal must not block preparation.
	old := db.Begin()
	require.NoError(t, old.Error)
	defer old.Rollback()
	insert := `INSERT INTO audit_events (occurred_time, category, operation)
		VALUES (clock_timestamp(), 'auth', 'login')`
	require.NoError(t, old.Exec(insert).Error)
	t.Setenv("DC_AUDIT_STREAM_PREVIEW", "true")
	// Refuse the second CREATE. Even the first table must roll back.
	require.NoError(t, db.Exec("CREATE VIEW audit_stream_state AS SELECT true AS singleton").Error)
	require.Error(t, auditstream.Prepare(ctx, mgr))
	require.Zero(t, streamCount(t, db, "SELECT count(*) WHERE to_regclass('audit_stream_pending') IS NOT NULL"))
	require.NoError(t, db.Exec("DROP VIEW audit_stream_state").Error)
	require.NoError(t, auditstream.Prepare(ctx, mgr))
	require.NoError(t, old.Commit().Error)
	require.NoError(t, mgr.RecordAuthEvent(ctx, rdb.AuditOpLogin, "probe", ""))
	require.Zero(t, streamCount(t, db, "SELECT count(*) FROM audit_stream_pending"))
	require.Zero(t, streamCount(t, db, "SELECT count(*) FROM pg_trigger WHERE tgname = 'audit_stream_capture'"))

	prepareReceiver(t, db)
	require.NoError(t, auditstream.Start(ctx, db, 1))
	require.NoError(t, db.Exec(insert).Error)
	require.NoError(t, auditstream.Prepare(ctx, mgr))
	require.NoError(t, db.Exec(`INSERT INTO audit_stream_coverage (generation, started_at, stopped_at, reason)
		VALUES (0, now(), now(), 'pause')`).Error)
	plan, err := tenantpurge.Classify(ctx, db)
	require.NoError(t, err)
	found := 0
	for _, e := range plan.Entries {
		switch e.Table.String() {
		case "user-management.audit_stream_pending", "user-management.audit_stream_state", "user-management.audit_stream_coverage":
			require.Equal(t, tenantpurge.ClassDirect, e.Class)
			require.Equal(t, "tenant_id", e.Column)
			found++
		}
	}
	require.Equal(t, 3, found)
	epoch := time.Now().UTC()
	_, err = tenantpurge.PlantFence(ctx, db, plan, "green", epoch, epoch, nil)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(ctx, db, plan, "green", epoch, nil)
	require.NoError(t, err)
	require.EqualValues(t, 1, streamCount(t, db, "SELECT count(*) FROM audit_stream_pending WHERE tenant_id IS NULL"))
	require.EqualValues(t, 1, streamCount(t, db, "SELECT generation FROM audit_stream_state WHERE tenant_id IS NULL"))
	require.EqualValues(t, 1, streamCount(t, db, "SELECT count(*) FROM audit_stream_coverage WHERE tenant_id IS NULL"))
}
