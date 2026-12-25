// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/devicechain-io/dc-microservice/partition"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func TestControlJournalMigrationReplaysAndPurgesOnPostgres(t *testing.T) {
	// This replay drops the journal and its triggers. Keep the shared owner fixture intact.
	mgr := postgresRdbManagerWithMigrations(t, "dcdmjournalreplay", schema.Migrations)
	ctx := core.WithSystemContext(context.Background())
	db := mgr.DB(ctx)
	migration := schema.NewControlJournalSchema()
	require.NoError(t, db.Exec(`DROP TABLE IF EXISTS "device-management".control_admission_journal`).Error)
	require.NoError(t, migration.Migrate(db))
	require.NoError(t, migration.Migrate(db))
	require.NoError(t, schema.NewControlJournalRetentionSchema().Migrate(db))
	require.NoError(t, schema.NewControlJournalRetentionSchema().Migrate(db))
	require.NoError(t, schema.NewControlFloorSchema().Migrate(db))
	require.NoError(t, schema.NewControlFloorSchema().Migrate(db))
	for _, tenant := range []string{"purge-journal", "keep-journal"} {
		tenantDB := mgr.DB(core.WithTenant(context.Background(), tenant))
		require.NoError(t, tenantDB.Clauses(clause.OnConflict{DoNothing: true}).Create(&controljournal.Policy{
			TenantId: tenant, Requested: control.ModeInherit, Effective: control.ModeShadow,
		}).Error)
		require.NoError(t, tenantDB.Create(&controljournal.Row{
			TenantId: tenant, Stage: controljournal.StageAttributeObservation, EffectID: "attribute-observation",
			Point: "setpoint", Decision: control.DecisionFromVerdict(control.Verdict{Outcome: control.OutcomeAdmitted}),
			Mode: control.ModeShadow, Action: control.ActionContinue, Baseline: controljournal.BaselineCommitted,
		}).Error)
	}
	plan, err := tenantpurge.Classify(ctx, db)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(ctx, db, plan, "purge-journal", time.Now().UTC(), nil)
	require.NoError(t, err)
	var observations []controljournal.Row
	require.NoError(t, db.Where("tenant_id IN ?", []string{"purge-journal", "keep-journal"}).Find(&observations).Error)
	require.Len(t, observations, 1)
	require.Equal(t, "keep-journal", observations[0].TenantId)
	var policies []controljournal.Policy
	require.NoError(t, db.Where("tenant_id IN ?", []string{"purge-journal", "keep-journal"}).Find(&policies).Error)
	require.Len(t, policies, 1)
	require.Equal(t, "keep-journal", policies[0].TenantId)
}

// controlPG is the control-claim fixture on a real server, through the real migration chain: a
// fresh tenant with two devices and the group "arid" (climate == "arid", published at v1,
// referenced by nothing). d-arid is a member, d-humid is not. The clock is the database's.
func controlPG(t *testing.T) (*Api, context.Context, string) {
	t.Helper()
	return controlPGOn(t, newPostgresRdbManager(t))
}

func controlPGOn(t *testing.T, mgr *rdb.RdbManager) (*Api, context.Context, string) {
	t.Helper()
	api := NewApi(mgr)
	tenant := fmt.Sprintf("ctl%d", time.Now().UnixNano())
	ctx, cancel := context.WithTimeout(attributeTestTenant(tenant), 120*time.Second)
	t.Cleanup(cancel)
	_, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "sensor"})
	require.NoError(t, err)
	seedDevice(t, api, ctx, "d-arid")
	seedDevice(t, api, ctx, "d-humid")
	setSharedClimate(t, api, ctx, "d-arid", "arid")
	setSharedClimate(t, api, ctx, "d-humid", "humid")
	publishAridGroup(t, api, ctx, "arid")
	return api, ctx, tenant
}

func pgDeviceHold(token string) *ControlHoldPlaceRequest {
	return &ControlHoldPlaceRequest{Scope: ControlScope{Kind: ControlScopeDevice, Token: token},
		Points: []control.Point{{Kind: control.PointAll}}, Reason: "pump service", ExpiresAt: time.Now().Add(time.Hour)}
}

func TestAttributeJournalLockedCoverageLeavesPostgresWriteIntact(t *testing.T) {
	api, ctx, _ := controlPG(t)
	liveClaimReads := countAttributeClaimReads(t, api.RDB.Database)
	lock := api.RDB.DB(core.WithSystemContext(context.Background())).Begin()
	defer lock.Rollback()
	require.NoError(t, lock.Exec(`LOCK TABLE "device-management".control_claim_heads IN ACCESS EXCLUSIVE MODE`).Error)
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageAttributeObservation, nil)
	t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
	writeCtx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
	defer cancel()
	value := "new-value"
	got, err := api.SetEntityAttribute(writeCtx, &EntityAttributeSetRequest{EntityType: "device",
		Entity: "d-humid", Scope: "SHARED", AttrKey: "climate", ValueType: "STRING", Value: &value})
	require.NoError(t, err)
	require.Equal(t, value, got.Value.String)
	require.NoError(t, api.FlushControlObservations(ctx))
	closeCtx, end := context.WithTimeout(ctx, 5*time.Second)
	defer end()
	require.NoError(t, api.ControlJournal.Close(closeCtx))
	require.Zero(t, liveClaimReads.Load(), "the attribute write must not query claim coverage on its live connection")
	var row controljournal.Row
	require.NoError(t, api.RDB.DB(ctx).Where("point = ?", "climate").Take(&row).Error)
	require.Equal(t, control.OutcomeUnknown, row.Decision.Result)
	require.Contains(t, []control.Reason{control.ReasonWriteBoundaryUnverified, control.ReasonTimeout}, row.Decision.Reason)
	require.Equal(t, controljournal.BaselineCommitted, row.Baseline)
}

func pgGroupHold(token string, version int32) *ControlHoldPlaceRequest {
	return &ControlHoldPlaceRequest{Scope: ControlScope{Kind: ControlScopeGroupVersion, Token: token, Version: version},
		Points: []control.Point{{Kind: control.PointKey, Name: "setpoint"}}, Reason: "site work", ExpiresAt: time.Now().Add(time.Hour)}
}

// advisoryLocks counts the transaction-level advisory locks on key across every backend.
func advisoryLocks(t *testing.T, db *gorm.DB, key int64, granted bool) int64 {
	t.Helper()
	var n int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND objsubid = 1
		AND classid::bigint = ((?::bigint >> 32) & 4294967295) AND objid::bigint = (?::bigint & 4294967295) AND granted = ?`,
		key, key, granted).Scan(&n).Error)
	return n
}

func deviceFamilyKey(tenant string) int64 {
	return rdb.AdvisoryLockKey(tenant + "\x00" + string(entity.TypeDevice))
}

// holdAdvisory takes key in its own transaction and returns the function that lets it go.
func holdAdvisory(t *testing.T, api *Api, key int64) func() {
	t.Helper()
	tx := api.RDB.Database.WithContext(core.WithSystemContext(context.Background())).Begin()
	require.NoError(t, tx.Error)
	require.NoError(t, tx.Exec("SELECT pg_advisory_xact_lock(?)", key).Error)
	var once sync.Once
	release := func() { once.Do(func() { _ = tx.Rollback().Error }) }
	t.Cleanup(release)
	return release
}

// TestControlClaimTablesOnPostgres runs the appended migration through the real chain and
// asserts what SQLite cannot: the column types, the partial index, that nothing but tables and
// indexes was created, and that a second pass over the built schema changes nothing.
func TestControlClaimTablesOnPostgres(t *testing.T) {
	api := NewApi(newPostgresRdbManager(t))
	sys := api.RDB.Database.WithContext(core.WithSystemContext(context.Background()))
	type column struct {
		ColumnName, UdtName, IsNullable string
		CharacterMaximumLength          *int
		ColumnDefault                   *string
	}
	shape := func() map[string]string {
		var cols []column
		require.NoError(t, sys.Raw(`SELECT table_name || '.' || column_name AS column_name, udt_name, is_nullable, character_maximum_length, column_default
			FROM information_schema.columns WHERE table_schema = 'device-management' AND table_name LIKE 'control\_claim%'`).Scan(&cols).Error)
		out := map[string]string{}
		for _, c := range cols {
			desc := c.UdtName
			if c.CharacterMaximumLength != nil {
				desc += fmt.Sprintf("(%d)", *c.CharacterMaximumLength)
			}
			if c.IsNullable == "NO" {
				desc += " not null"
			}
			if c.ColumnDefault != nil && !strings.HasPrefix(*c.ColumnDefault, "nextval(") {
				desc += " default " + *c.ColumnDefault
			}
			out[c.ColumnName] = desc
		}
		return out
	}
	want := map[string]string{
		"control_claims.id": "int8 not null", "control_claims.tenant_id": "varchar(128) not null", "control_claims.token": "varchar(128) not null",
		"control_claims.holder_kind": "varchar(16) not null", "control_claims.holder_ref": "varchar(512) not null",
		"control_claims.purpose": "varchar(16) not null", "control_claims.class": "varchar(16) not null",
		"control_claims.scope_kind": "varchar(16) not null", "control_claims.scope_ref": "varchar(160) not null",
		"control_claims.points": "jsonb not null", "control_claims.reason": "text not null",
		"control_claims.acquired_at": "timestamptz not null", "control_claims.lease_until": "timestamptz not null",
		"control_claims.max_until": "timestamptz not null", "control_claims.acquired_generation": "int8 not null",
		"control_claims.released_at": "timestamptz", "control_claims.released_by": "varchar(320)",
		"control_claims.release_reason": "varchar(16)", "control_claims.released_generation": "int8",
		"control_claims.scope_anchors": "_text", "control_claims.created_by": "varchar(320) not null",
		"control_claim_heads.tenant_id": "varchar(128) not null", "control_claim_heads.generation": "int8 not null",
		"control_claim_heads.required_protocol": "int4 not null", "control_claim_heads.updated_at": "timestamptz",
		"control_claim_events.id": "int8 not null", "control_claim_events.tenant_id": "varchar(128) not null",
		"control_claim_events.claim_token": "varchar(128) not null default ''::character varying",
		"control_claim_events.path":        "varchar(32) not null", "control_claim_events.class": "varchar(16) not null",
		"control_claim_events.outcome": "varchar(24) not null", "control_claim_events.bucket_hour": "timestamptz not null",
		"control_claim_events.effects": "int8 not null", "control_claim_events.updated_at": "timestamptz",

		"control_claim_heads.coverage_epoch":           "int8 not null default 0",
		"control_claim_heads.published_generation":     "int8 not null default 0",
		"control_claim_heads.published_coverage_epoch": "int8 not null default 0",
	}
	require.Equal(t, want, shape())

	// The live models declare exactly those columns, type for type. SQLite stores every width
	// alike, so only here does a model whose size or nullability drifted from the migration show.
	base := map[string]string{"bigint": "int8", "bigserial": "int8", "integer": "int4", "text": "text", "jsonb": "jsonb",
		"text[]": "_text", "timestamptz": "timestamptz"}
	var modelColumns int
	for _, m := range controlClaimModels {
		stmt := &gorm.Statement{DB: sys}
		require.NoError(t, stmt.Parse(m))
		for _, f := range stmt.Schema.Fields {
			if f.DBName == "" {
				continue
			}
			modelColumns++
			name := m.(interface{ TableName() string }).TableName() + "." + f.DBName
			declared := strings.ToLower(strings.Fields(string(sys.Migrator().FullDataTypeOf(f).SQL))[0])
			if mapped, ok := base[declared]; ok {
				declared = mapped
			}
			require.True(t, strings.HasPrefix(declared, "varchar(") || base[declared] != "" || declared == "int8" || declared == "int4" || declared == "_text",
				"%s declares a type this comparison does not know: %s", name, declared)
			if f.NotNull || f.PrimaryKey {
				declared += " not null"
			}
			built, _, _ := strings.Cut(want[name], " default ")
			require.Equal(t, built, declared, "%s: the model and the migration disagree", name)
		}
	}
	require.Equal(t, len(want), modelColumns)

	indexes := func() map[string]string {
		type index struct{ Indexname, Indexdef string }
		var rows []index
		require.NoError(t, sys.Raw(`SELECT indexname, indexdef FROM pg_indexes WHERE schemaname = 'device-management' AND tablename LIKE 'control\_claim%'`).Scan(&rows).Error)
		out := map[string]string{}
		for _, r := range rows {
			out[r.Indexname] = r.Indexdef[strings.Index(r.Indexdef, " USING "):]
		}
		return out
	}
	wantIndexes := map[string]string{
		"control_claims_pkey":             " USING btree (id)",
		"uix_control_claims_tenant_token": " USING btree (tenant_id, token)",
		"idx_control_claims_live_scope":   " USING btree (tenant_id, scope_kind, scope_ref) WHERE (released_at IS NULL)",
		"control_claim_heads_pkey":        " USING btree (tenant_id)",
		"idx_control_claim_heads_pending": " USING btree (tenant_id) WHERE ((published_generation < generation) OR (published_coverage_epoch < coverage_epoch))",
		"control_claim_events_pkey":       " USING btree (id)",
		"uix_control_claim_events_bucket": " USING btree (tenant_id, claim_token, path, class, outcome, bucket_hour)",
	}
	require.Equal(t, wantIndexes, indexes())

	// Only the verified statement guard on each claim table is allowed.
	// There are still no row triggers, foreign keys or CHECK constraints.
	require.NoError(t, schema.CheckControlWriterAdmission(sys))
	var triggers, constraints int64
	require.NoError(t, sys.Raw(`SELECT count(*) FROM pg_trigger g JOIN pg_class c ON c.oid = g.tgrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'device-management' AND c.relname LIKE 'control\_claim%'`).Scan(&triggers).Error)
	require.EqualValues(t, 3, triggers)
	require.NoError(t, sys.Raw(`SELECT count(*) FROM pg_constraint k JOIN pg_class c ON c.oid = k.conrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'device-management' AND c.relname LIKE 'control\_claim%' AND k.contype NOT IN ('p', 'u', 'n')`).Scan(&constraints).Error)
	require.Zero(t, constraints)

	// A replay over the built schema, with rows in it, changes nothing and loses nothing.
	tenant := fmt.Sprintf("ctlreplay%d", time.Now().UnixNano())
	ctx := core.WithTenant(context.Background(), tenant)
	require.NoError(t, api.RDB.DB(ctx).Create(&ControlClaimHead{Generation: 7, RequiredProtocol: 1}).Error)
	m := schema.NewControlClaimsSchema()
	require.NoError(t, m.Migrate(sys))
	require.NoError(t, m.Migrate(sys))
	require.Equal(t, want, shape())
	require.Equal(t, wantIndexes, indexes())
	g, err := api.ControlClaimGeneration(ctx)
	require.NoError(t, err)
	require.Equal(t, int64(7), g)
}

func TestControlHoldRoundTripOnPostgres(t *testing.T) {
	api, ctx, _ := controlPG(t)
	before := time.Now().Add(-5 * time.Second)
	claim, err := api.PlaceControlHold(ctx, pgDeviceHold("d-arid"))
	require.NoError(t, err)
	stored, err := api.ControlClaimByToken(ctx, claim.Token)
	require.NoError(t, err)
	require.True(t, stored.AcquiredAt.After(before) && stored.AcquiredAt.Before(time.Now().Add(5*time.Second)), "acquired on the database's clock")
	require.True(t, stored.MaxUntil.Equal(stored.AcquiredAt.Add(MaxControlHoldDuration)))
	require.True(t, stored.LeaseUntil.Equal(claim.LeaseUntil), "the stored lease is the returned one, to the microsecond")
	require.JSONEq(t, `[{"kind":"ALL"}]`, string(stored.Points))
	require.Equal(t, rdb.Anchors{}, stored.ScopeAnchors, "a device nobody owns is stamped with an empty set, never NULL")
	require.Equal(t, int64(1), stored.AcquiredGeneration)

	group, err := api.PlaceControlHold(ctx, pgGroupHold("arid", 1))
	require.NoError(t, err)
	members, enrolled := groupMaterialized(t, api, ctx, "arid", 1)
	require.Equal(t, int64(1), members)
	require.True(t, enrolled)

	renewed, err := api.RenewControlHold(ctx, group.Token, time.Now().Add(2*time.Hour))
	require.NoError(t, err)
	require.True(t, renewed.LeaseUntil.After(group.LeaseUntil))
	_, err = api.RenewControlHold(ctx, group.Token, stored.MaxUntil.Add(time.Hour))
	require.ErrorIs(t, err, ErrInvalidControlHold)
	released, err := api.ReleaseControlHold(ctx, group.Token)
	require.NoError(t, err)
	require.Equal(t, int64(4), released.ReleasedGeneration.Int64)
	members, enrolled = groupMaterialized(t, api, ctx, "arid", 1)
	require.Zero(t, members)
	require.False(t, enrolled)

	live, err := api.ControlClaims(ctx, ControlClaimSearchCriteria{LiveOnly: true})
	require.NoError(t, err)
	require.Len(t, live.Results, 1)
	require.Equal(t, claim.Token, live.Results[0].Token)
	g, err := api.ControlClaimGeneration(ctx)
	require.NoError(t, err)
	require.Equal(t, int64(4), g)
}

// A member whose access is limited to part of the tenant places, sees, renews and releases the
// claims of its own scope and no others. The anchor predicate is PostgreSQL's, so this cannot
// run on SQLite.
func TestScopedMemberHoldsOnlyInsideItsScopeOnPostgres(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	createDynamicGroup(t, api, ctx, "humid", `attr["climate"] == "humid"`)
	_, err := api.PublishEntityGroup(ctx, "humid", nil, nil, "tester")
	require.NoError(t, err)
	member := auth.WithClaims(core.WithTenant(ctx, tenant), &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: tenant,
		Username: "member", ScopeAnchors: []string{"group:arid"}})

	mine, err := api.PlaceControlHold(member, pgGroupHold("arid", 1))
	require.NoError(t, err, "a group in the member's scope")
	require.Equal(t, "principal:member", mine.HolderRef)
	members, enrolled := groupMaterialized(t, api, ctx, "arid", 1)
	require.Equal(t, int64(1), members, "the membership is built for the member's hold although the member cannot write it")
	require.True(t, enrolled)
	generation, err := api.ControlClaimGeneration(ctx)
	require.NoError(t, err)
	require.Equal(t, int64(1), generation)

	_, err = api.PlaceControlHold(member, pgGroupHold("humid", 1))
	require.Error(t, err, "a group outside the member's scope")
	_, err = api.PlaceControlHold(member, pgDeviceHold("d-humid"))
	require.ErrorIs(t, err, ErrControlScopeUnresolved, "a device the member cannot see does not resolve for it")
	generation, err = api.ControlClaimGeneration(ctx)
	require.NoError(t, err)
	require.Equal(t, int64(1), generation, "a refused placement rolls its generation back with it")
	_, enrolled = groupMaterialized(t, api, ctx, "humid", 1)
	require.False(t, enrolled, "and materializes nothing")

	theirs, err := api.PlaceControlHold(ctx, pgDeviceHold("d-humid"))
	require.NoError(t, err)
	other, err := api.PlaceControlHold(ctx, pgGroupHold("humid", 1))
	require.NoError(t, err)

	for _, liveOnly := range []bool{false, true} {
		seen, err := api.ControlClaims(member, ControlClaimSearchCriteria{LiveOnly: liveOnly})
		require.NoError(t, err)
		require.Len(t, seen.Results, 1)
		require.Equal(t, mine.Token, seen.Results[0].Token)
	}
	inScope, err := api.ControlClaims(member, ControlClaimSearchCriteria{Scope: &ControlScope{Kind: ControlScopeGroupVersion, Token: "humid", Version: 1}})
	require.NoError(t, err)
	require.Empty(t, inScope.Results, "naming a scope outside its own shows the member nothing")
	for _, token := range []string{theirs.Token, other.Token} {
		_, err = api.ControlClaimByToken(member, token)
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		_, err = api.RenewControlHold(member, token, time.Now().Add(2*time.Hour))
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		_, err = api.ReleaseControlHold(member, token)
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	}
	all, err := api.ControlClaims(ctx, ControlClaimSearchCriteria{LiveOnly: true})
	require.NoError(t, err)
	require.Len(t, all.Results, 3, "the member changed nothing outside its scope")

	_, err = api.RenewControlHold(member, mine.Token, time.Now().Add(2*time.Hour))
	require.NoError(t, err)
	released, err := api.ReleaseControlHold(member, mine.Token)
	require.NoError(t, err)
	require.Equal(t, "member", released.ReleasedBy.String)
	_, enrolled = groupMaterialized(t, api, ctx, "arid", 1)
	require.False(t, enrolled)

	// Another tenant sees none of it.
	elsewhere := attributeTestTenant(tenant + "x")
	found, err := api.ControlClaims(elsewhere, ControlClaimSearchCriteria{})
	require.NoError(t, err)
	require.Empty(t, found.Results)
	_, err = api.ReleaseControlHold(elsewhere, theirs.Token)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

// The binding lock order, observed in pg_locks: a group-scoped change waits for the device
// family holding NOTHING of the claims lock, and holds the family while it waits for the
// claims. A device-scoped change takes no family at all.
func TestGroupPlacementTakesTheFamilyBeforeTheClaimsOnPostgres(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	// Long enough that a slow machine cannot turn an observed wait into a busy refusal.
	old := controlClaimLockTimeout
	controlClaimLockTimeout = "60s"
	t.Cleanup(func() { controlClaimLockTimeout = old })
	db := api.RDB.Database.WithContext(core.WithSystemContext(context.Background()))
	family, claims := deviceFamilyKey(tenant), controlClaimsKey(tenant)
	place := func(req *ControlHoldPlaceRequest) <-chan error {
		done := make(chan error, 1)
		go func() {
			_, err := api.PlaceControlHold(ctx, req)
			done <- err
		}()
		return done
	}

	// Someone holds the family: the group placement queues on it with no claims lock at all.
	releaseFamily := holdAdvisory(t, api, family)
	group := place(pgGroupHold("arid", 1))
	attributePoll(t, func() (bool, error) { return advisoryLocks(t, db, family, false) == 1, nil })
	require.Zero(t, advisoryLocks(t, db, claims, true), "the claims lock is not taken before the family")
	require.Zero(t, advisoryLocks(t, db, claims, false))
	// A device-scoped placement needs no family, so the held family does not delay it.
	select {
	case err := <-place(pgDeviceHold("d-arid")):
		require.NoError(t, err)
	case <-time.After(20 * time.Second):
		t.Fatal("a device-scoped placement waited on the membership family")
	}
	releaseFamily()
	require.NoError(t, <-group)

	// Someone holds the claims: the group placement holds the family while it waits.
	releaseClaims := holdAdvisory(t, api, claims)
	group = place(pgGroupHold("arid", 1))
	attributePoll(t, func() (bool, error) { return advisoryLocks(t, db, claims, false) == 1, nil })
	require.Equal(t, int64(1), advisoryLocks(t, db, family, true), "it took the family first")
	require.Zero(t, advisoryLocks(t, db, family, false))
	releaseClaims()
	require.NoError(t, <-group)

	g, err := api.ControlClaimGeneration(ctx)
	require.NoError(t, err)
	require.Equal(t, int64(3), g)
}

// A claim change that cannot take its locks fails as busy, having written nothing; it never
// waits without bound behind another claim change or a membership rebuild.
func TestControlClaimChangeIsBusyNotStuckOnPostgres(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	claim, err := api.PlaceControlHold(ctx, pgDeviceHold("d-arid"))
	require.NoError(t, err)

	release := holdAdvisory(t, api, controlClaimsKey(tenant))
	started := time.Now()
	_, err = api.PlaceControlHold(ctx, pgDeviceHold("d-humid"))
	require.ErrorIs(t, err, ErrControlClaimsBusy)
	require.Less(t, time.Since(started), 10*time.Second)
	_, err = api.ReleaseControlHold(ctx, claim.Token)
	require.ErrorIs(t, err, ErrControlClaimsBusy)
	release()

	g, err := api.ControlClaimGeneration(ctx)
	require.NoError(t, err)
	require.Equal(t, int64(1), g, "a busy change moved nothing")
	require.Equal(t, int64(1), countOf(t, api, ctx, &ControlClaim{}))
	stored, err := api.ControlClaimByToken(ctx, claim.Token)
	require.NoError(t, err)
	require.False(t, stored.ReleasedAt.Valid)

	releaseFamily := holdAdvisory(t, api, deviceFamilyKey(tenant))
	_, err = api.PlaceControlHold(ctx, pgGroupHold("arid", 1))
	require.ErrorIs(t, err, ErrControlClaimsBusy)
	releaseFamily()
	_, err = api.PlaceControlHold(ctx, pgGroupHold("arid", 1))
	require.NoError(t, err)
}

// Concurrent placements serialize on the claims lock: each gets its own generation, and the
// per-tenant bound admits exactly as many as it has room for.
func TestConcurrentPlacementsAreSerializedOnPostgres(t *testing.T) {
	api, ctx, _ := controlPG(t)
	const writers = 12
	run := func() []error {
		errs := make([]error, writers)
		var wg sync.WaitGroup
		for i := 0; i < writers; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				_, errs[i] = api.PlaceControlHold(ctx, pgDeviceHold("d-arid"))
			}(i)
		}
		wg.Wait()
		return errs
	}
	for _, err := range run() {
		require.NoError(t, err)
	}
	var generations []int64
	require.NoError(t, api.RDB.DB(ctx).Model(&ControlClaim{}).Order("acquired_generation").Pluck("acquired_generation", &generations).Error)
	want := make([]int64, writers)
	for i := range want {
		want[i] = int64(i + 1)
	}
	require.Equal(t, want, generations, "one generation per placement, none shared and none skipped")

	// Leave room for exactly three more.
	now, err := fleetDBNow(api.RDB.DB(ctx))
	require.NoError(t, err)
	seed := make([]ControlClaim, 0, MaxLiveControlClaims)
	for i := 0; i < MaxLiveControlClaims-writers-3; i++ {
		seed = append(seed, ControlClaim{Token: fmt.Sprintf("seed-%d", i), HolderKind: ControlHolderPrincipal, HolderRef: "principal:tester",
			Purpose: string(control.PurposeHold), Class: string(control.ClassManual), ScopeKind: string(ControlScopeDevice), ScopeRef: "0",
			Points: []byte(`[{"kind":"ALL"}]`), Reason: "seed", AcquiredAt: now, LeaseUntil: now.Add(time.Hour),
			MaxUntil: now.Add(MaxControlHoldDuration), AcquiredGeneration: 1, ScopeAnchors: rdb.Anchors{}, CreatedBy: "tester"})
	}
	require.NoError(t, api.RDB.DB(ctx).CreateInBatches(seed, 200).Error)
	admitted, refused := 0, 0
	for _, err := range run() {
		var over *limit.Error
		switch {
		case err == nil:
			admitted++
		case errors.As(err, &over):
			refused++
		default:
			t.Fatalf("unexpected placement error: %v", err)
		}
	}
	require.Equal(t, 3, admitted, "the bound admits exactly the room it has, however many race for it")
	require.Equal(t, writers-3, refused)
	live, err := api.ControlClaims(ctx, ControlClaimSearchCriteria{LiveOnly: true})
	require.NoError(t, err)
	require.Equal(t, int32(MaxLiveControlClaims), live.Pagination.TotalRecords)
}

// Expiry on the database's own clock: a lapsed hold stops being live with no write, and the
// sweep marks it and lets its group version go.
func TestControlHoldLapsesOnTheDatabaseClockOnPostgres(t *testing.T) {
	api, ctx, _ := controlPG(t)
	req := pgGroupHold("arid", 1)
	req.ExpiresAt = time.Now().Add(1500 * time.Millisecond)
	claim, err := api.PlaceControlHold(ctx, req)
	require.NoError(t, err)
	n, err := api.SweepExpiredControlClaims(ctx)
	require.NoError(t, err)
	require.Zero(t, n, "a live hold is not swept")

	attributePoll(t, func() (bool, error) {
		live, err := api.ControlClaims(ctx, ControlClaimSearchCriteria{LiveOnly: true})
		return err == nil && len(live.Results) == 0, err
	})
	stored, err := api.ControlClaimByToken(ctx, claim.Token)
	require.NoError(t, err)
	require.False(t, stored.ReleasedAt.Valid)
	_, enrolled := groupMaterialized(t, api, ctx, "arid", 1)
	require.True(t, enrolled)
	_, err = api.RenewControlHold(ctx, claim.Token, time.Now().Add(time.Hour))
	require.ErrorIs(t, err, ErrControlHoldNotLive)

	n, err = api.SweepExpiredControlClaims(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	stored, err = api.ControlClaimByToken(ctx, claim.Token)
	require.NoError(t, err)
	require.Equal(t, ControlReleaseExpired, stored.ReleaseReason.String)
	require.Equal(t, int64(2), stored.ReleasedGeneration.Int64)
	members, enrolled := groupMaterialized(t, api, ctx, "arid", 1)
	require.Zero(t, members)
	require.False(t, enrolled)
}

func TestControlFloorOutboxCoalescesAndRepairsHeldCoverageOnPostgres(t *testing.T) {
	api, ctx, _ := controlPG(t)
	checkControlFloorOutbox(t, api, ctx, pgGroupHold("arid", 1))
}

func TestControlFloorAcknowledgesLogicalGenerationOnPostgres(t *testing.T) {
	api, ctx, _ := controlPG(t)
	t.Cleanup(func() { require.NoError(t, api.CloseCommandEvidence()) })
	ctx = signedFloorContext(t, ctx, enableLogicalFloors(t))
	placement := api.RDB.EvidencePlacementOf(ctx)
	require.Zero(t, placement.Generation)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Create(&ControlClaimHead{Generation: 3, RequiredProtocol: 1, CoverageEpoch: 2}).Error)
	floor, err := api.ReadControlFloor(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 7, floor.Placement)

	// Other tenants share this database. Exercise the relay's exact store
	// and lock without using this tenant's statement for their pending rows.
	store, err := api.commandEvidence.store(placement.Group, api.RDB.Database)
	require.NoError(t, err)
	ack := func() error { return api.acknowledgeControlFloor(ctx, store, placement, floor) }
	require.NoError(t, db.Transaction(func(locked *gorm.DB) error {
		require.NoError(t, locked.Clauses(clause.Locking{Strength: "UPDATE"}).First(&ControlClaimHead{}).Error)
		return ack()
	}))
	var head ControlClaimHead
	require.NoError(t, db.First(&head).Error)
	require.Zero(t, head.PublishedGeneration)
	require.Zero(t, head.PublishedCoverageEpoch)
	require.NoError(t, ack())
	require.NoError(t, db.First(&head).Error)
	require.Equal(t, floor.Generation, head.PublishedGeneration)
	require.Equal(t, floor.CoverageEpoch, head.PublishedCoverageEpoch)
}

// The floor is read from the store of the captured placement, not from wherever the tenant
// is routed by the time of the read.
func TestControlFloorReadsTheCapturedStoreOnPostgres(t *testing.T) {
	api, ctx, _ := controlPG(t)
	t.Cleanup(func() { require.NoError(t, api.CloseCommandEvidence()) })
	require.NoError(t, api.RDB.DB(ctx).Create(&ControlClaimHead{Generation: 3, RequiredProtocol: 1, CoverageEpoch: 2}).Error)
	captured := api.RDB.EvidencePlacementOf(ctx)
	moved := partition.NewTable(1)
	moved.Groups[0], moved.Generation = 1, 1
	router := partition.NewRouter("i")
	require.NoError(t, router.Update(moved))
	require.NoError(t, api.RDB.EnableSharding(router, map[int]*gorm.DB{1: sqlitetest.OpenMemory(t, nil)}))
	require.Equal(t, 1, api.RDB.EvidencePlacementOf(ctx).Group)

	floor, err := api.readControlFloor(ctx, captured)
	require.ErrorContains(t, err, "placement or version is unavailable", "the moved route refuses the floor afterwards")
	require.Equal(t, control.FloorPresent, floor.Presence)
	require.EqualValues(t, 3, floor.Generation)
	require.Equal(t, captured.Group, floor.Group)
}

// floorAckPG publishes one floor at a logical generation and returns its acknowledgement.
type floorAckPG struct {
	api    *Api
	ctx    context.Context
	db     *gorm.DB
	store  *gorm.DB
	tenant string
	floor  control.ClaimFloor
	table  *partition.Table
	// replaced withdraws the owner's key, as another boot does.
	replaced *bool
	ack      func() error
}

func newFloorAckPG(t *testing.T, erasure time.Time) floorAckPG {
	t.Helper()
	api, ctx, tenant := controlPG(t)
	t.Cleanup(func() { require.NoError(t, api.CloseCommandEvidence()) })
	f := floorAckPG{api: api, tenant: tenant, table: enableLogicalFloors(t), replaced: new(bool)}
	var epoch int64
	if !erasure.IsZero() {
		epoch = erasure.UnixMicro()
		plantFloorPurge(t, api, tenant, erasure, &erasure)
	}
	f.ctx = signedFloorContextFor(t, ctx, f.table, epoch, f.replaced)
	f.db = api.RDB.DB(f.ctx)
	require.NoError(t, f.db.Create(&ControlClaimHead{Generation: 3, RequiredProtocol: 1, CoverageEpoch: 2}).Error)
	placement := api.RDB.EvidencePlacementOf(f.ctx)
	var err error
	f.floor, err = api.ReadControlFloor(f.ctx)
	require.NoError(t, err)
	require.EqualValues(t, 7, f.floor.Placement)
	require.Equal(t, epoch, f.floor.Incarnation)
	f.store, err = api.commandEvidence.store(placement.Group, api.RDB.Database)
	require.NoError(t, err)
	f.ack = func() error { return api.acknowledgeControlFloor(f.ctx, f.store, placement, f.floor) }
	return f
}

func plantFloorPurge(t *testing.T, api *Api, tenant string, at time.Time, completed *time.Time) {
	t.Helper()
	db := api.RDB.DB(core.WithSystemContext(context.Background()))
	require.NoError(t, db.Create(&rdb.PurgedTenant{Token: tenant, Epoch: at, PlantedAt: at, CompletedAt: completed}).Error)
	t.Cleanup(func() { _ = db.Where("token = ?", tenant).Delete(&rdb.PurgedTenant{}).Error })
}

func (f floorAckPG) published(t *testing.T) (generation, coverage int64) {
	t.Helper()
	var head ControlClaimHead
	require.NoError(t, f.db.First(&head).Error)
	return head.PublishedGeneration, head.PublishedCoverageEpoch
}

func (f floorAckPG) requirePending(t *testing.T) {
	t.Helper()
	generation, coverage := f.published(t)
	require.Zero(t, generation)
	require.Zero(t, coverage)
}

func TestControlFloorAcknowledgesASuccessorTenantOnPostgres(t *testing.T) {
	f := newFloorAckPG(t, time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond))
	require.NoError(t, f.ack())
	generation, coverage := f.published(t)
	require.EqualValues(t, 3, generation)
	require.EqualValues(t, 2, coverage)
}

// A purged tenant's successor can reach the same generation and coverage.
func TestControlFloorAcknowledgementRefusesARecreatedHeadOnPostgres(t *testing.T) {
	f := newFloorAckPG(t, time.Time{})
	require.NoError(t, f.db.Where("generation = 3").Delete(&ControlClaimHead{}).Error)
	now, err := fleetDBNow(f.db)
	require.NoError(t, err)
	plantFloorPurge(t, f.api, f.tenant, now, &now)
	require.NoError(t, f.db.Create(&ControlClaimHead{Generation: 3, RequiredProtocol: 1, CoverageEpoch: 2}).Error)
	require.ErrorIs(t, f.ack(), rdb.ErrTenantPurged)
	f.requirePending(t)
}

// A purge and an acknowledgement exclude each other, and neither waits for long: the
// acknowledgement gives way, and a purge that comes second waits for its commit.
func TestControlFloorAcknowledgementExcludesPurgePlantingOnPostgres(t *testing.T) {
	const plant = `INSERT INTO "device-management".purged_tenants (token, epoch, planted_at) VALUES (?, now(), now())`
	f := newFloorAckPG(t, time.Time{})
	purge := f.api.RDB.DB(core.WithSystemContext(context.Background())).Begin()
	require.NoError(t, purge.Error)
	defer purge.Rollback()
	require.NoError(t, purge.Exec(plant, f.tenant).Error)
	require.ErrorContains(t, f.ack(), "55P03")
	f.requirePending(t)
	require.NoError(t, purge.Rollback().Error)

	updates := onFloorUpdate(t, f.store, func() {
		late := f.api.RDB.DB(core.WithSystemContext(context.Background())).Begin()
		defer late.Rollback()
		assert.NoError(t, late.Exec("SET LOCAL lock_timeout = '50ms'").Error)
		assert.ErrorContains(t, late.Exec(plant, f.tenant).Error, "55P03", "a purge planted its fence under the acknowledgement")
	})
	require.NoError(t, f.ack())
	require.Equal(t, 1, *updates)
	generation, _ := f.published(t)
	require.EqualValues(t, 3, generation)
}

func TestControlFloorAcknowledgementRefusesAReplacedBootOnPostgres(t *testing.T) {
	t.Run("before", func(t *testing.T) {
		f := newFloorAckPG(t, time.Time{})
		*f.replaced = true
		require.ErrorIs(t, f.ack(), controljournal.ErrOwnerProof)
		f.requirePending(t)
	})
	for _, change := range []string{"boot", "mirror"} {
		t.Run("under the update/"+change, func(t *testing.T) {
			f := newFloorAckPG(t, time.Time{})
			updates := onFloorUpdate(t, f.store, func() {
				if change == "boot" {
					*f.replaced = true
				} else {
					f.table.Generation++
				}
			})
			require.ErrorIs(t, f.ack(), controljournal.ErrOwnerProof)
			require.Equal(t, 1, *updates)
			f.requirePending(t)
		})
	}
}

// Claim changes run beside everything else that takes the membership family: attribute writes
// that move devices in and out of the held groups, single and bulk device creation, access
// scope registration and teardown, and the sweep. None may deadlock.
//
// 🔴 THE MEMBERSHIP IS JUDGED AS THE WORKERS LEFT IT. One hold on each group stands for the
// whole run, so the versions stay materialized and nothing rebuilds them; the read-model is
// captured the moment the workers finish, before any reconcile, and compared with the frozen
// selector evaluated directly against the devices. A placement or a registration before the
// capture would rebuild the rows and hide exactly the maintenance this is here to judge.
// "arid" is joined by attribute writes; "fresh" (no "retired" attribute) by creation.
func TestControlClaimChangesDoNotDeadlockWithMembershipWritersOnPostgres(t *testing.T) {
	api, ctx, _ := controlPG(t)
	// Exercise lock ordering independently of the busy-refusal policy. PostgreSQL
	// still detects deadlocks, but ordinary contention must let every change finish.
	old := controlClaimLockTimeout
	controlClaimLockTimeout = "0"
	t.Cleanup(func() { controlClaimLockTimeout = old })

	createDynamicGroup(t, api, ctx, "fresh", `!("retired" in attr)`)
	_, err := api.PublishEntityGroup(ctx, "fresh", nil, nil, "tester")
	require.NoError(t, err)
	keepArid, err := api.PlaceControlHold(ctx, pgGroupHold("arid", 1))
	require.NoError(t, err)
	keepFresh, err := api.PlaceControlHold(ctx, pgGroupHold("fresh", 1))
	require.NoError(t, err)

	// Reserve a connection before the workers can tie up the pool. Take the
	// snapshot before cancellation clears their waits.
	db, err := api.RDB.Database.DB()
	require.NoError(t, err)
	observer, err := db.Conn(ctx)
	require.NoError(t, err)
	defer observer.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// runDeviceAttributeTx counts 40P01 before retrying a set, even if it succeeds.
	deadlocks := deviceAttributeWriteDeadlocks.WithLabelValues("set")
	before := testutil.ToFloat64(deadlocks)

	const rounds = 40
	var mu sync.Mutex
	var failures []string
	record := func(what string, err error) {
		if err == nil {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		failures = append(failures, what+": "+err.Error())
	}
	set := func(device, key, value string) error {
		// A row-busy refusal commits nothing. Retry this same transition under
		// the watchdog instead of advancing to the next round without it.
		for ctx.Err() == nil {
			_, err := api.SetEntityAttribute(ctx, &EntityAttributeSetRequest{EntityType: entity.TypeDevice.String(), Entity: device,
				Scope: string(AttributeScopeShared), AttrKey: key, ValueType: string(AttributeValueString), Value: &value})
			var busy *AttributeWriteBusyError
			if !errors.As(err, &busy) {
				return err
			}
		}
		return ctx.Err()
	}
	var wg sync.WaitGroup
	worker := func(fn func(i int)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < rounds && ctx.Err() == nil; i++ {
				fn(i)
			}
		}()
	}
	worker(func(int) {
		claim, err := api.PlaceControlHold(ctx, pgGroupHold("arid", 1))
		record("group place", err)
		if err == nil {
			_, err = api.RenewControlHold(ctx, claim.Token, time.Now().Add(2*time.Hour))
			record("group renew", err)
			_, err = api.ReleaseControlHold(ctx, claim.Token)
			record("group release", err)
		}
	})
	worker(func(int) {
		claim, err := api.PlaceControlHold(ctx, pgDeviceHold("d-humid"))
		record("device place", err)
		if err == nil {
			_, err = api.ReleaseControlHold(ctx, claim.Token)
			record("device release", err)
		}
	})
	// d-humid ends in "arid" (it started outside it); d-arid leaves "fresh".
	worker(func(i int) {
		record("attribute write", set("d-humid", "climate", []string{"humid", "arid"}[i%2]))
		record("attribute write", set("d-arid", "retired", "yes"))
	})
	// Created devices match "fresh" by creation alone; every other one then joins "arid" by a write.
	worker(func(i int) {
		token := fmt.Sprintf("single-%d", i)
		_, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: token, DeviceTypeToken: "sensor"})
		record("device create", err)
		if err == nil && i%2 == 0 {
			record("attribute write", set(token, "climate", "arid"))
		}
	})
	worker(func(i int) {
		batch := make([]*DeviceCreateRequest, 0, 3)
		for j := 0; j < 3; j++ {
			batch = append(batch, &DeviceCreateRequest{Token: fmt.Sprintf("bulk-%d-%d", i, j), DeviceTypeToken: "sensor"})
		}
		_, err := api.CreateDevices(ctx, batch)
		record("bulk device create", err)
	})
	worker(func(i int) {
		_, err := api.SetEntityGroupAccessScope(ctx, "arid", i%2 == 0)
		record("access scope", err)
	})
	worker(func(int) {
		_, err := api.SweepExpiredControlClaims(ctx)
		record("sweep", err)
	})
	const watchdog = 90 * time.Second
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(watchdog):
		dumpCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		var dump string
		err := observer.QueryRowContext(dumpCtx, `
			WITH activity AS (
				SELECT pid, state, wait_event, xact_start, query, pg_blocking_pids(pid) AS blockers
				FROM pg_stat_activity
				WHERE datname = current_database() AND pid <> pg_backend_pid() AND state <> 'idle'
			)
			SELECT json_build_object(
				'activity', (SELECT json_agg(a) FROM activity a),
				'locks', (SELECT json_agg(json_strip_nulls(row_to_json(l)) ORDER BY granted, pid)
				          FROM pg_locks l WHERE pid IN (SELECT pid FROM activity))
			)::text`).Scan(&dump)
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("workers did not stop after cancellation")
		}
		t.Fatalf("claim workers hung for %s, pg_stat_activity and pg_locks (error %v): %s", watchdog, err, dump)
	}
	require.NoError(t, ctx.Err())
	require.Equal(t, before, testutil.ToFloat64(deadlocks), "attribute transaction encountered a deadlock (40P01)")

	// Captured before anything else runs: what the writers maintained, and nothing a reconcile built.
	maintained := func(group string) []uint {
		ids := []uint{}
		require.NoError(t, api.RDB.DB(ctx).Model(&EntityGroupMembership{}).Where("group_token = ? AND selector_version = ?", group, 1).
			Order("entity_id").Pluck("entity_id", &ids).Error)
		return ids
	}
	gotArid, gotFresh := maintained("arid"), maintained("fresh")
	sort.Strings(failures)
	require.Empty(t, failures)

	// The independent answer: the frozen selector evaluated against the devices themselves.
	selected := func(group string) []uint {
		_, frozen, _, err := api.loadGroupVersionForScoping(ctx, api.RDB.DB(ctx), group, 1)
		require.NoError(t, err)
		members, err := api.membersMatchingFrozenOnTx(ctx, api.RDB.DB(ctx), frozen)
		require.NoError(t, err)
		ids := []uint{}
		for _, m := range members {
			ids = append(ids, m.Id)
		}
		return ids
	}
	wantArid, wantFresh := selected("arid"), selected("fresh")
	require.Equal(t, wantArid, gotArid, "attribute writes kept the held version's membership exact")
	require.Equal(t, wantFresh, gotFresh, "creation and attribute writes kept the held version's membership exact")
	// The comparison is not vacuous: devices joined both ways, and one left.
	id := func(token string) uint {
		var d Device
		require.NoError(t, api.RDB.DB(ctx).Where("token = ?", token).First(&d).Error)
		return d.ID
	}
	require.GreaterOrEqual(t, len(wantArid), 3, "d-arid, and devices that joined by an attribute write")
	require.Contains(t, wantArid, id("single-0"), "a created device joined by its attribute")
	require.GreaterOrEqual(t, len(wantFresh), rounds*4, "every created device matches by creation alone")
	require.Contains(t, wantFresh, id("bulk-0-0"))
	require.Contains(t, wantFresh, id("single-1"))
	require.NotContains(t, wantFresh, id("d-arid"), "a device left the group by an attribute write")

	// With the last references gone, neither version stays materialized.
	_, err = api.SetEntityGroupAccessScope(ctx, "arid", false)
	require.NoError(t, err)
	for _, token := range []string{keepArid.Token, keepFresh.Token} {
		_, err = api.ReleaseControlHold(ctx, token)
		require.NoError(t, err)
	}
	live, err := api.ControlClaims(ctx, ControlClaimSearchCriteria{LiveOnly: true})
	require.NoError(t, err)
	require.Empty(t, live.Results)
	for _, group := range []string{"arid", "fresh"} {
		members, enrolled := groupMaterialized(t, api, ctx, group, 1)
		require.Zero(t, members, "with the last reference released %s is not materialized", group)
		require.False(t, enrolled)
	}
}

// A held version an older pod tore down, or left with only the creation marker, is rebuilt in
// full on PostgreSQL by both repairers: the startup enrollment repair (under its session lock)
// and the claims sweep. Each restores the reverse index for every selector key, so the
// restored membership keeps following its members' attributes.
func TestHeldVersionsAreRestoredInFullOnPostgres(t *testing.T) {
	for _, repairer := range []string{"startup", "sweep"} {
		for _, withMarker := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/marker=%v", repairer, withMarker), func(t *testing.T) {
				api, ctx, _ := controlPG(t)
				createDynamicGroup(t, api, ctx, "fresh", `!("retired" in attr)`)
				_, err := api.PublishEntityGroup(ctx, "fresh", nil, nil, "tester")
				require.NoError(t, err)
				for _, group := range []string{"arid", "fresh"} {
					_, err := api.PlaceControlHold(ctx, pgGroupHold(group, 1))
					require.NoError(t, err)
				}
				requireHeldPairAsPlaced(t, api, ctx)
				tearDownHeldVersion(t, api, ctx, "arid", withMarker)
				tearDownHeldVersion(t, api, ctx, "fresh", withMarker)

				generation := controlGeneration(t, api, ctx)
				if repairer == "startup" {
					require.NoError(t, api.ReconcileMembershipEnrollment(context.Background()))
				} else {
					n, err := api.SweepExpiredControlClaims(ctx)
					require.NoError(t, err)
					require.Zero(t, n)
				}
				requireHeldPairAsPlaced(t, api, ctx)
				want := generation // the startup repair changes no claim
				if repairer == "sweep" {
					want = generation + 1 // a sweep that restores coverage moves the claim head
				}
				require.Equal(t, want, controlGeneration(t, api, ctx))
				requireHeldPairFollowsAttributes(t, api, ctx)
			})
		}
	}
}
