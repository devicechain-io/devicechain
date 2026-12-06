// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// A re-plant of a fence that is already standing, against a real PostgreSQL server, where
// a row's version is observable (xmin, ctid) and an UPDATE that changes nothing still
// writes a new one.
//
//	DC_IT_PGHOST=127.0.0.1 DC_IT_PGPORT=$PORT go test -tags integration -count=1 ./tenantpurge/ -run Replant -v
package tenantpurge_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// fenceVersion is one fence row's physical identity and state: xmin and ctid move on any
// write to the row, an UPDATE that sets a column to the value it already holds included.
type fenceVersion struct {
	Xmin        string
	Ctid        string
	CompletedAt *time.Time
}

func readFenceVersion(t *testing.T, db *gorm.DB, schema, token string) fenceVersion {
	t.Helper()
	var rows []fenceVersion
	require.NoError(t, db.Raw(fmt.Sprintf(
		`SELECT xmin::text AS xmin, ctid::text AS ctid, completed_at FROM %q.%s WHERE token = ?`,
		schema, rdb.FenceTable), token).Scan(&rows).Error)
	require.Len(t, rows, 1, "exactly one fence row for %q in %s", token, schema)
	return rows[0]
}

// TestReplantingAStandingFenceWritesNothing pins the state-change predicate on the
// plant's conflict arm.
//
// 🔴 EVERY PASS OF AN OPEN PURGE PLANTS, AND AN OPEN PURGE IS OPEN FOR HOURS. The token
// hold defaults to the broker credential's lifetime (12 h), and the coordinator ticks once a
// minute per replica, so an upsert that rewrote a row whose completed_at was already NULL
// wrote a new tuple version, and its WAL, into every area schema on every pass of every
// open purge — on an otherwise idle instance. The intent rig saw exactly that as an
// automation.purged_tenants row whose xmin moved every ~40 s after its tenant purge.
//
// The other half is the reason the re-plant exists at all and must survive the predicate:
// a LIFTED fence (completed_at stamped, then the completion failed) IS re-opened.
func TestReplantingAStandingFenceWritesNothing(t *testing.T) {
	mgr := newMemoArea(t)
	sys := core.WithSystemContext(context.Background())
	tenant := fmt.Sprintf("replant%d", time.Now().UnixNano())
	plan, err := tenantpurge.Classify(sys, mgr.Database)
	require.NoError(t, err)
	const schema = "fence-memo"
	t.Cleanup(func() {
		_ = mgr.Database.Exec(fmt.Sprintf(`DELETE FROM %q.%s WHERE token = ?`, schema, rdb.FenceTable), tenant).Error
	})

	epoch := time.Now().UTC().Add(-time.Hour)
	_, err = tenantpurge.PlantFence(sys, mgr.Database, plan, tenant, epoch, time.Now().UTC(), nil)
	require.NoError(t, err)
	planted := readFenceVersion(t, mgr.Database, schema, tenant)
	require.Nil(t, planted.CompletedAt, "a planted fence stands")

	// A second pass of the same purge, in a transaction of its own as the coordinator's is.
	_, err = tenantpurge.PlantFence(sys, mgr.Database, plan, tenant, epoch, time.Now().UTC(), nil)
	require.NoError(t, err)
	again := readFenceVersion(t, mgr.Database, schema, tenant)
	require.Nil(t, again.CompletedAt)
	require.Equal(t, planted.Xmin, again.Xmin, "re-planting a standing fence wrote a new row version")
	require.Equal(t, planted.Ctid, again.Ctid, "re-planting a standing fence wrote a new row version")

	// Crash recovery: a lifted fence on a purge that did not complete is re-opened.
	require.NoError(t, tenantpurge.LiftFence(sys, mgr.Database, plan, tenant, time.Now().UTC(), nil))
	lifted := readFenceVersion(t, mgr.Database, schema, tenant)
	require.NotNil(t, lifted.CompletedAt)
	_, err = tenantpurge.PlantFence(sys, mgr.Database, plan, tenant, epoch, time.Now().UTC(), nil)
	require.NoError(t, err)
	reopened := readFenceVersion(t, mgr.Database, schema, tenant)
	require.Nil(t, reopened.CompletedAt, "a lifted fence was not re-opened by the next plant")
	require.NotEqual(t, lifted.Ctid, reopened.Ctid)
}
