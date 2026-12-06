// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// The purge COORDINATOR, driven over the drill's real schemas: the pass loop the
// user-management tenant-purge task runs, not the core calls it is built from.
//
//	DC_IT_PGHOST=127.0.0.1 DC_IT_PGPORT=$PORT go test -tags integration -count=1 . -run PurgeCoordinator -v
package main

import (
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/purge"
)

// userManagementConn opens the drill database the way user-management's own pool sees it:
// its schema first on the search path, so iam's unqualified tables resolve. Every purge
// statement qualifies its schema, so the same handle reaches every other area.
func userManagementConn(t *testing.T) *gorm.DB {
	t.Helper()
	port := 5432
	if raw := os.Getenv("DC_IT_PGPORT"); raw != "" {
		p, err := strconv.Atoi(raw)
		require.NoError(t, err)
		port = p
	}
	host := "localhost"
	if h := os.Getenv("DC_IT_PGHOST"); h != "" {
		host = h
	}
	dsn := fmt.Sprintf(`host=%s port=%d user=postgres password=postgres dbname=%s sslmode=disable `+
		`search_path='"user-management",public'`, host, port, drillDB)
	conn, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	t.Cleanup(func() { closeDatabase(conn) })
	return conn
}

// TestThePurgeCoordinatorCompletesAnAutomationPurgeAndThenLeavesItsFencesAlone answers the
// intent rig's observation that automation.purged_tenants was rewritten every ~40 s on an
// idle instance after a tenant purge.
//
// Two readings were possible. Either the purge was finalizing and failing — lifting the
// fences, then failing a later step, so every pass re-opened and re-lifted them — or the
// purge was simply still OPEN: the rig waits for the tenant's intent rows to go, not for
// completion, and completion waits for the settle window plus the token hold (12 h by
// default), during which every pass plants the fence again. This drives both phases
// through the coordinator's own pass on the real schemas and pins each:
//
//   - while the purge holds the token, passes write NO new version of the fence row (the
//     plant's state-change predicate);
//   - once the windows have elapsed, a single pass lifts every fence, removes the IAM
//     tenant row and records completion; and the passes after it touch nothing at all.
func TestThePurgeCoordinatorCompletesAnAutomationPurgeAndThenLeavesItsFencesAlone(t *testing.T) {
	db, ctx := drillConn(t)
	um := userManagementConn(t)
	ctx = core.WithSystemContext(ctx)

	tenant := fmt.Sprintf("coord-drill-%d", time.Now().UnixNano())
	t.Cleanup(func() {
		for _, a := range areas {
			_ = db.Exec(fmt.Sprintf(`DELETE FROM %q.%s WHERE token = ?`, a.name, rdb.FenceTable), tenant).Error
		}
		_ = um.Exec(`DELETE FROM iam_tenant_purge_stores WHERE tenant_purge_id IN
			(SELECT id FROM iam_tenant_purges WHERE token = ?)`, tenant).Error
		_ = um.Exec(`DELETE FROM iam_tenant_purges WHERE token = ?`, tenant).Error
		_ = um.Unscoped().Where("token = ?", tenant).Delete(&iam.Tenant{}).Error
	})

	// The tenant's automation rows, as an area-enabled instance holds them.
	base := int(time.Now().UnixNano()%1_000_000_000) + 1_000_000
	mustExec(t, db, `INSERT INTO "automation".intents (id, created_at, updated_at, tenant_id, token, name, owner, lifecycle, epoch, published_version) VALUES (?, now(), now(), ?, ?, 'drill', 'drill', 'DRAFT', 1, 0)`, base, tenant, tenant+"-intent")
	mustExec(t, db, `INSERT INTO "automation".intent_events (id, tenant_id, intent_id, at, kind, actor) VALUES (?, ?, ?, now(), 'CREATED', ?)`, base+1, tenant, base, tenant+"@example.test")

	store := iam.NewStore(&rdb.RdbManager{Database: um})
	var tier iam.TenantTier
	require.NoError(t, um.Order("id").First(&tier).Error, "the baseline seeds the tiers a tenant must name")
	require.NoError(t, store.CreateTenant(ctx, &iam.Tenant{Token: tenant, TierID: tier.ID}))
	row, err := store.TenantByToken(ctx, tenant)
	require.NoError(t, err)
	// The cut is far enough back that only the clean-since stamps decide the windows.
	epoch := time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Microsecond)
	require.NoError(t, store.BeginTenantPurge(ctx, row, epoch))

	ms := &core.Microservice{FunctionalArea: "user-management"}
	const settle, tokenHold = 5 * time.Minute, 12 * time.Hour
	coord := purge.NewCoordinator(ms, store, &rdb.RdbManager{Database: um},
		[]purge.Store{purge.NewRelational(purge.StoreRelational, drillDatabase{um}, purge.StillPurging)},
		time.Minute, settle, tokenHold, core.NewNoOpLifecycleCallbacks())

	type version struct {
		Area, Xmin, Ctid string
		CompletedAt      *time.Time
	}
	versions := func() map[string]version {
		out := map[string]version{}
		for _, a := range areas {
			var rows []version
			require.NoError(t, db.Raw(fmt.Sprintf(`SELECT ? AS area, xmin::text AS xmin, ctid::text AS ctid, completed_at
				FROM %q.%s WHERE token = ?`, a.name, rdb.FenceTable), a.name, tenant).Scan(&rows).Error)
			require.Lenf(t, rows, 1, "the fence row in %s", a.name)
			out[a.name] = rows[0]
		}
		return out
	}

	// Phase 1: the purge sweeps and then holds the token. The first pass plants; the passes
	// after it are the rig's idle instance.
	require.NoError(t, coord.RunOnce(ctx))
	var intents int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM "automation".intents WHERE tenant_id = ?`, tenant).Scan(&intents).Error)
	require.Zero(t, intents, "the pass did not sweep the tenant's intents")
	holding := versions()
	for name, v := range holding {
		require.Nilf(t, v.CompletedAt, "%s's fence is not standing while the purge holds the token", name)
	}
	for i := 0; i < 3; i++ {
		require.NoError(t, coord.RunOnce(ctx))
	}
	require.Equal(t, holding, versions(), "a pass over a purge holding its token rewrote a standing fence")
	_, err = store.TenantByToken(ctx, tenant)
	require.NoError(t, err, "the purge completed inside its token hold")

	// Phase 2: both windows have elapsed. The ledger's clean-since is the clock the windows
	// read, carried forward by every pass, so moving it back is the same as waiting.
	require.NoError(t, um.Exec(`UPDATE iam_tenant_purge_stores SET clean_since = ? WHERE tenant_purge_id IN
		(SELECT id FROM iam_tenant_purges WHERE token = ?)`, time.Now().UTC().Add(-tokenHold-settle-2*time.Hour), tenant).Error)
	require.NoError(t, coord.RunOnce(ctx))
	_, err = store.TenantByToken(ctx, tenant)
	require.Error(t, err, "the IAM tenant row outlived a purge whose windows had elapsed")
	var completed int64
	require.NoError(t, um.Raw(`SELECT count(*) FROM iam_tenant_purges WHERE token = ? AND completed_at IS NOT NULL`,
		tenant).Scan(&completed).Error)
	require.EqualValues(t, 1, completed, "the deletion record was not stamped complete")
	lifted := versions()
	for name, v := range lifted {
		require.NotNilf(t, v.CompletedAt, "%s's fence was not lifted at completion", name)
	}

	// Phase 3: nothing is left for a pass to do, so nothing is written: no re-plant, no
	// re-lift, in any area.
	for i := 0; i < 3; i++ {
		require.NoError(t, coord.RunOnce(ctx))
	}
	require.Equal(t, lifted, versions(), "a pass after completion touched a lifted fence")
}
