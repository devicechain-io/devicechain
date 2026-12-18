// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Each control uses the deployed migrations and tenant callbacks in a private database.
func newF6SPostgres(t *testing.T) (*Api, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(attributeTestTenant("f6s"), fleetTestStepBudget)
	t.Cleanup(cancel)
	return openF6SPostgres(t, ctx), ctx
}

func openF6SPostgres(t *testing.T, ctx context.Context) *Api {
	t.Helper()
	var mgr *rdb.RdbManager
	fleetTestStep(t, ctx, "create PostgreSQL fixture database", func(ctx context.Context) {
		mgr = createF6SPostgres(t, ctx)
	})
	fleetTestStep(t, ctx, "migrate PostgreSQL fixture database", func(ctx context.Context) {
		require.NoError(t, mgr.ExecuteInitialize(ctx))
		pool, err := mgr.Database.DB()
		require.NoError(t, err)
		t.Cleanup(func() {
			checkFleetTestDispatching(t, mgr.Database)
			require.NoError(t, pool.Close())
		})
	})
	return NewApi(mgr)
}

func createF6SPostgres(t *testing.T, ctx context.Context) *rdb.RdbManager {
	t.Helper()
	dsn := os.Getenv("DC_FLEET_PG_DSN")
	require.NotEmpty(t, dsn, "DC_FLEET_PG_DSN is required with -tags fleetpg")
	u, err := url.Parse(dsn)
	require.True(t, err == nil && u != nil && (u.Scheme == "postgres" || u.Scheme == "postgresql"),
		"DC_FLEET_PG_DSN must be a PostgreSQL URL")
	pg, err := pgx.ParseConfig(dsn)
	require.True(t, err == nil, "invalid DC_FLEET_PG_DSN")
	admin, err := pgx.ConnectConfig(ctx, pg)
	require.NoError(t, err, "connect to DC_FLEET_PG_DSN")
	t.Cleanup(func() { require.NoError(t, admin.Close(context.Background())) })
	var version int
	require.NoError(t, admin.QueryRow(ctx, "SELECT current_setting('server_version_num')::int").Scan(&version))
	t.Logf("F6S server_version_num=%d", version)

	name := "f6s_" + uuid.NewString()
	safeName := pgx.Identifier{name}.Sanitize()
	_, err = admin.Exec(ctx, "CREATE DATABASE "+safeName)
	require.NoError(t, err)
	t.Cleanup(func() {
		dropCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_, err := admin.Exec(dropCtx, "DROP DATABASE "+safeName+" WITH (FORCE)")
		require.NoError(t, err)
	})
	return &rdb.RdbManager{
		Microservice: &core.Microservice{InstanceId: name, FunctionalArea: "device-management"},
		Migrations:   schema.Migrations,
		InstanceConfig: config.DatastoreConfiguration{
			Type: "postgres",
			Configuration: map[string]any{
				"hostname": pg.Host, "port": int(pg.Port), "username": pg.User,
				"password": pg.Password, "sslMode": u.Query().Get("sslmode"),
			},
		},
	}
}

// The mutation runner requires this observation and the named test result from both runs.
// Setup failures, missing tests, and timeouts cannot stand in for an assertion failure.
func f6sResult(t *testing.T, assertion string, expected, observed any) {
	t.Helper()
	data, err := json.Marshal(struct {
		Assertion string `json:"assertion"`
		Expected  any    `json:"expected"`
		Observed  any    `json:"observed"`
	}{assertion, expected, observed})
	require.NoError(t, err)
	t.Logf("F6S evidence %s", data)
	if !reflect.DeepEqual(expected, observed) {
		t.Errorf("F6S assertion %s", assertion)
	}
}

func f6sGroup(t *testing.T, api *Api, ctx context.Context, group string, tokens ...string) *EntityGroup {
	t.Helper()
	g, err := api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: group, MemberType: "device"})
	require.NoError(t, err)
	_, err = api.EnsureMembershipType(ctx)
	require.NoError(t, err)
	for i, token := range tokens {
		_, err := api.CreateEntityRelationships(ctx, []*EntityRelationshipCreateRequest{{
			Token: fmt.Sprintf("%s-%d", group, i), RelationshipType: MembershipRelationshipType,
			SourceType: string(entity.TypeGroup), Source: group, TargetType: string(entity.TypeDevice), Target: token,
		}})
		require.NoError(t, err)
	}
	return g
}

func TestFleetPGBulkChangeGroupPage(t *testing.T) {
	api, ctx := newF6SPostgres(t)
	seedConfiguredDevice(t, api, ctx, nil)
	for _, token := range []string{"second", "outsider", "last"} {
		_, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: token, DeviceTypeToken: "sensor"})
		require.NoError(t, err)
	}
	f6sGroup(t, api, ctx, "fleet", "last", "dev", "second")
	f6sGroup(t, api, ctx, "other", "outsider")
	// A page of three looks up IDs 1, 2 and 4: the outsider (3) lies between them, so only the
	// membership filter itself, not the ID range, keeps it out.
	type result struct{ Pairs, Triple []string }
	want := []string{"dev", "second", "last"}
	f6sResult(t, "group target pages", result{want, want}, result{walkAll(t, api, ctx, "fleet", 2), walkAll(t, api, ctx, "fleet", 3)})
}

func TestFleetPGBulkChangeGroupLock(t *testing.T) {
	api, ctx := newF6SPostgres(t)
	seedConfiguredDevice(t, api, ctx, nil)
	group := f6sGroup(t, api, ctx, "fleet", "dev")
	db := api.RDB.DB(ctx)
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	_, err := api.fleetSnapshotPage(ctx, tx, &FleetTargetSnapshot{GroupId: int64(group.ID)}, fleetSnapshotLimits{chunk: 10})
	require.NoError(t, err)

	// A different session tries the same row lock as delete, while the chunk still owns tx.
	var got EntityGroup
	err = db.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).First(&got, group.ID).Error
	state := rdb.SQLState(err)
	if !rdb.IsLockNotAvailable(err) {
		require.NoError(t, err)
	}
	f6sResult(t, "snapshot conflicts with group deletion", "55P03", state)
}

func TestFleetPGBulkChangeOrphanOwners(t *testing.T) {
	api, ctx := newF6SPostgres(t)
	dev := seedConfiguredDevice(t, api, ctx, nil)
	other := core.WithTenant(ctx, "other")
	foreign := seedConfiguredDevice(t, api, other, nil)
	db := api.RDB.DB(ctx)
	head := AttributeGeneration{DeviceId: dev.ID, Scope: "SERVER", AttrKey: "live", Generation: 1}
	require.NoError(t, db.Create(&head).Error)
	found, err := api.HasOrphanedDeviceAttributes(ctx)
	require.NoError(t, err)
	require.False(t, found)

	// A tombstone alone, for an ID that exists only in another tenant, must trip the probe: it
	// is the half an old pod leaves behind, and nothing else here may answer first.
	tombstone := EntityAttribute{EntityType: "device", EntityId: foreign.ID, Scope: "SERVER",
		AttrKey: "deleted-true", ValueType: "STRING", LastUpdated: time.Now()}
	tombstone.DeletedAt = gorm.DeletedAt{Time: time.Now(), Valid: true}
	require.NoError(t, db.Create(&tombstone).Error)
	tombstoneOnly, err := api.HasOrphanedDeviceAttributes(ctx)
	require.NoError(t, err)

	// One ID exists only in another tenant. Cover both physical attribute halves.
	var keep []uint
	for _, id := range []uint{dev.ID, foreign.ID} {
		for _, deleted := range []bool{false, true} {
			if id == foreign.ID && deleted {
				continue // created above
			}
			row := EntityAttribute{EntityType: "device", EntityId: id, Scope: "SERVER",
				AttrKey: fmt.Sprintf("deleted-%t", deleted), ValueType: "STRING", LastUpdated: time.Now()}
			row.DeletedAt = gorm.DeletedAt{Time: time.Now(), Valid: deleted}
			require.NoError(t, db.Create(&row).Error)
			if id == dev.ID {
				keep = append(keep, row.ID)
			}
		}
	}
	found, err = api.HasOrphanedDeviceAttributes(ctx)
	require.NoError(t, err)
	count, err := api.CountOrphanedDeviceAttributes(ctx)
	require.NoError(t, err)
	require.NoError(t, api.SweepDeviceAttributeOrphans(ctx))
	var survivors []uint
	require.NoError(t, db.Unscoped().Model(&EntityAttribute{}).Order("id").Pluck("id", &survivors).Error)
	type result struct {
		TombstoneOnly bool
		Found         bool
		Count         int64
		Survivors     []uint
	}
	f6sResult(t, "orphan owners and physical attribute halves", result{true, true, 2, keep}, result{tombstoneOnly, found, count, survivors})
}

func TestFleetPGBulkChangeOrphanHeads(t *testing.T) {
	api, ctx := newF6SPostgres(t)
	dev := seedConfiguredDevice(t, api, ctx, nil)
	headOnly := core.WithTenant(ctx, "head-only")
	db := api.RDB.DB(headOnly)
	// Even with this ID in devices, a tenant that holds only this head has an orphan.
	require.NoError(t, db.Create(&AttributeGeneration{DeviceId: dev.ID, Scope: "SERVER", AttrKey: "old", Generation: 1}).Error)
	found, err := api.HasOrphanedDeviceAttributes(headOnly)
	require.NoError(t, err)
	count, err := api.CountOrphanedDeviceAttributes(headOnly)
	require.NoError(t, err)
	require.NoError(t, api.SweepAllDeviceAttributeOrphans(ctx))
	var remaining int64
	require.NoError(t, db.Model(&AttributeGeneration{}).Count(&remaining).Error)
	f6sResult(t, "head-only tenant probe and sweep", "true/1/0", fmt.Sprintf("%t/%d/%d", found, count, remaining))
}

func f6sOperation(t *testing.T, api *Api, ctx context.Context, token string, devices []string) (*FleetOperation, []FleetOperationLine) {
	t.Helper()
	value := "v1"
	op, err := api.CreateFleetOperation(ctx, &FleetOperationCreateRequest{
		Token: token, Name: token, Kind: FleetKindConfigSet, DeviceTokens: devices,
		ConfigSet: &FleetConfigSetIntent{Key: "k", ValueType: "STRING", Value: &value},
	}, "creator")
	require.NoError(t, err)
	var lines []FleetOperationLine
	require.NoError(t, api.RDB.DB(ctx).Where("operation_id = ?", op.ID).Order("ordinal").Find(&lines).Error)
	require.Len(t, lines, len(devices))
	return op, lines
}

func f6sPostingFixture(t *testing.T) (*Api, context.Context, *FleetOperation, []FleetOperationLine, FleetLease) {
	t.Helper()
	api, ctx := newF6SPostgres(t)
	openTheEngine(t)
	seedConfiguredDevice(t, api, ctx, []ConfigurationKey{{Key: "k", ValueType: "STRING"}})
	for _, token := range []string{"dev2", "dev3"} {
		_, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: token, DeviceTypeToken: "sensor"})
		require.NoError(t, err)
	}
	op, lines := f6sOperation(t, api, ctx, "bulk-change", []string{"dev", "dev2", "dev3"})
	cleanupFleetTestOperation(t, api, ctx, op.Token)
	op, err := api.StartFleetOperation(ctx, op.Token, op.ContractDigest, alice)
	require.NoError(t, err)
	return api, ctx, op, lines, FleetLease{Epoch: op.ExecutionEpoch, Grantee: alice.Name, Deadline: time.Now().Add(time.Minute)}
}

func TestFleetPGBulkChangePostingSelection(t *testing.T) {
	api, ctx, op, lines, _ := f6sPostingFixture(t)
	db := api.RDB.DB(ctx)
	now := time.Now()
	require.NoError(t, db.Model(&lines[0]).Updates(map[string]any{
		"next_attempt_at": now.Add(time.Hour), "attempts": 1, "last_error_code": "LOCK_TIMEOUT",
	}).Error)
	require.NoError(t, db.Model(&lines[1]).Update("next_attempt_at", now.Add(-time.Hour)).Error)
	due, err := fleetDueLines(db, op, 2)
	require.NoError(t, err)
	var dependencies []uint
	require.NoError(t, fleetDependencyLines(db, op).Pluck("id", &dependencies).Error)
	unposted, err := fleetUnpostedLines(db)
	require.NoError(t, err)
	admission, err := fleetEvidenceOpenCount(db, op)
	require.NoError(t, err)
	remaining, err := fleetPlannedRemains(db, op.ID)
	require.NoError(t, err)
	got := make([]uint, 0, len(due)+len(dependencies))
	for _, line := range due {
		got = append(got, line.ID)
	}
	type result struct {
		Due          []uint
		Dependencies []uint
		Unposted     int64
		Admission    int64
		Remaining    bool
	}
	f6sResult(t, "posting due order, dependencies and admission count",
		result{[]uint{lines[1].ID, lines[2].ID}, []uint{lines[0].ID}, 3, 3, true},
		result{got, dependencies, unposted, admission, remaining})
}

func TestFleetPGBulkChangePostingFence(t *testing.T) {
	api, ctx, op, lines, lease := f6sPostingFixture(t)
	db := api.RDB.DB(ctx)
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	// Hold the exclusive fence a pause takes. The poster must exit before writing.
	require.NoError(t, tx.Exec("SELECT pg_advisory_xact_lock(?)", fleetOpKey(op.TenantId, op.ID)).Error)
	post, err := api.PostFleetLine(ctx, op.ID, lines[0].ID, lease)
	require.NoError(t, err)
	require.Contains(t, []FleetPostOutcome{FleetPostFenceBusy, FleetPosted}, post.Outcome)
	var line FleetOperationLine
	require.NoError(t, db.First(&line, lines[0].ID).Error)
	f6sResult(t, "exclusive operation fence excludes posts", "FENCE_BUSY/PLANNED", fmt.Sprintf("%s/%s", post.Outcome, line.Posting))
}

// releaseWhenBlocked commits the peer once another backend is waiting on a lock the peer
// holds, running then first, and reports whether that wait was seen. It commits anyway once
// the bound passes, so a planted defect that never waits still reaches the test's evidence;
// the clean run then requires the wait, so it cannot pass without its interleaving.
func releaseWhenBlocked(t *testing.T, api *Api, ctx context.Context, peer *gorm.DB, then func() error) <-chan peerRelease {
	t.Helper()
	var pid int64
	require.NoError(t, peer.Raw("SELECT pg_backend_pid()").Scan(&pid).Error)
	done := make(chan peerRelease, 1)
	go func() {
		watch := api.RDB.DB(context.WithoutCancel(ctx))
		var r peerRelease
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			var blocked int64
			if r.err = watch.Raw("SELECT count(*) FROM pg_stat_activity WHERE pid <> ? AND ? = ANY(pg_blocking_pids(pid))", pid, pid).
				Scan(&blocked).Error; r.err != nil {
				done <- r
				return
			}
			if r.observed = blocked > 0; r.observed {
				break
			}
		}
		if then != nil {
			if r.err = then(); r.err != nil {
				done <- r
				return
			}
		}
		r.err = peer.Commit().Error
		done <- r
	}()
	return done
}

type peerRelease struct {
	observed bool
	err      error
}

// holdTestFixture is a running operation whose first line is a failing dependency, with the
// hold write's lock bound raised so the interleaving, not a timeout, decides the test.
func holdTestFixture(t *testing.T) (*Api, context.Context, *FleetOperation, []FleetOperationLine) {
	t.Helper()
	api, ctx, op, lines, _ := f6sPostingFixture(t)
	require.NoError(t, api.RDB.DB(ctx).Model(&lines[0]).Updates(map[string]any{"attempts": 1,
		"last_error_code": FleetHoldPostError, "next_attempt_at": time.Now().Add(time.Hour)}).Error)
	prev := fleetHoldFenceWait
	fleetHoldFenceWait = "30s"
	t.Cleanup(func() { fleetHoldFenceWait = prev })
	return api, ctx, op, lines
}

func readHoldCode(t *testing.T, api *Api, ctx context.Context, op *FleetOperation) string {
	t.Helper()
	var rt FleetOperationRuntime
	require.NoError(t, api.RDB.DB(ctx).Where("operation_id = ?", op.ID).First(&rt).Error)
	return rt.HoldCode
}

// A peer's control transition that commits while a pass waits to store its hold wins: the
// pass reads the operation under the fence after the transition, never from a snapshot
// taken before it, and the operation keeps the peer's cleared hold.
func TestFleetPGBulkChangeHoldAfterATransition(t *testing.T) {
	api, ctx, op, _ := holdTestFixture(t)
	peer := api.RDB.DB(ctx).Begin()
	require.NoError(t, peer.Error)
	defer peer.Rollback()
	// The peer pauses the operation under the exclusive fence, as an operator's pause does,
	// without touching the runtime row, and commits once the hold write waits on it.
	require.NoError(t, peer.Exec("SELECT pg_advisory_xact_lock(?)", fleetOpKey(op.TenantId, op.ID)).Error)
	require.NoError(t, peer.Model(&FleetOperation{}).Where("id = ?", op.ID).
		Updates(map[string]any{"dispatch": FleetDispatchPaused, "execution_epoch": op.ExecutionEpoch + 1}).Error)
	committed := releaseWhenBlocked(t, api, ctx, peer, nil)
	stored := api.storeFleetHold(api.RDB.DB(ctx), op, FleetHoldPostError)
	released := <-committed // joined before any assertion, so teardown never races the peer
	require.NoError(t, stored, "the hold transaction completes")
	require.NoError(t, released.err)
	f6sResult(t, "a hold decided before a committed transition is not stored", "", readHoldCode(t, api, ctx, op))
	if t.Failed() {
		return // a planted run fails on its evidence alone
	}
	require.True(t, released.observed, "the hold write must have waited on the peer")
}

// A dependency recovered while the hold write waits for the runtime row (scale pacing holds
// it in its own transaction) is seen: the hold is judged after the row is locked, never from
// a snapshot taken before the wait, so a recovered dependency's POST_ERROR is not stored.
func TestFleetPGBulkChangeHoldAfterARecovery(t *testing.T) {
	api, ctx, op, lines := holdTestFixture(t)
	db := api.RDB.DB(ctx)
	peer := db.Begin()
	require.NoError(t, peer.Error)
	defer peer.Rollback()
	var rt FleetOperationRuntime
	require.NoError(t, peer.Clauses(clause.Locking{Strength: "UPDATE"}).Where("operation_id = ?", op.ID).First(&rt).Error)
	committed := releaseWhenBlocked(t, api, ctx, peer, func() error {
		return api.RDB.DB(context.WithoutCancel(ctx)).Model(&FleetOperationLine{}).Where("id = ?", lines[0].ID).
			Updates(map[string]any{"attempts": 0, "last_error_code": ""}).Error
	})
	stored := api.storeFleetHold(db, op, FleetHoldPostError)
	released := <-committed // joined before any assertion, so teardown never races the peer
	require.NoError(t, stored, "the hold transaction completes")
	require.NoError(t, released.err)
	f6sResult(t, "a recovered dependency's hold is not stored", "", readHoldCode(t, api, ctx, op))
	if t.Failed() {
		return // a planted run fails on its evidence alone
	}
	require.True(t, released.observed, "the hold write must have waited on the peer")
}

func TestFleetPGBulkChangePlannedLineLock(t *testing.T) {
	api, ctx, op, lines, _ := f6sPostingFixture(t)
	db := api.RDB.DB(ctx)
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	ids, err := fleetLockPlannedLines(tx, op.ID)
	require.NoError(t, err)
	require.Equal(t, []uint{lines[0].ID, lines[1].ID, lines[2].ID}, ids)
	var line FleetOperationLine
	err = db.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).First(&line, lines[0].ID).Error
	state := rdb.SQLState(err)
	if !rdb.IsLockNotAvailable(err) {
		require.NoError(t, err)
	}
	f6sResult(t, "planned line selection holds its row locks", "55P03", state)
}

func TestFleetPGBulkChangePostingReversals(t *testing.T) {
	api, ctx, _, lines, _ := f6sPostingFixture(t)
	db := api.RDB.DB(ctx)
	original, posted, planned := lines[0].ID, lines[1].ID, lines[2].ID
	require.NoError(t, db.Model(&lines[1]).Updates(map[string]any{
		"reverses_line_id": original, "posting": FleetPostingPosted,
	}).Error)
	require.NoError(t, db.Model(&lines[2]).Update("reverses_line_id", original).Error)

	reversed, err := fleetReversedLines(db, lines[:1])
	require.NoError(t, err)
	contra, err := fleetReversingLine(db, original)
	require.NoError(t, err)
	var reversingID uint
	if contra != nil {
		reversingID = contra.ID
	}
	// An original whose only reversal is still PLANNED has not been reversed.
	_, pair := f6sOperation(t, api, ctx, "plan-only", []string{"dev", "dev2"})
	require.NoError(t, db.Model(&pair[1]).Update("reverses_line_id", pair[0].ID).Error)
	unapplied, err := fleetReversedLines(db, pair[:1])
	require.NoError(t, err)
	unappliedContra, err := fleetReversingLine(db, pair[0].ID)
	require.NoError(t, err)
	winner, err := fleetCompetingReversal(db, original, planned)
	require.NoError(t, err)
	self, err := fleetCompetingReversal(db, original, posted)
	require.NoError(t, err)
	var winnerID uint
	if len(winner) == 1 {
		winnerID = winner[0].ID
	}
	type result struct {
		Reversed          bool
		ReversingID       uint
		WinnerID          uint
		SelfCount         int
		PlannedOnlyDone   bool
		PlannedOnlyContra bool
	}
	f6sResult(t, "only a different posted reversal wins", result{true, posted, posted, 0, false, false},
		result{reversed[original], reversingID, winnerID, len(self), unapplied[pair[0].ID], unappliedContra != nil})
}

func TestFleetPGBulkChangeSettlementPage(t *testing.T) {
	api, ctx, op, lines, lease := f6sPostingFixture(t)
	db := api.RDB.DB(ctx)
	for _, line := range lines {
		got, err := api.PostFleetLine(ctx, op.ID, line.ID, lease)
		require.NoError(t, err)
		require.Equal(t, FleetPosted, got.Outcome)
	}
	require.NoError(t, db.Model(&lines[1]).Update("redacted_at", time.Now()).Error)
	future, futureLines := f6sOperation(t, api, ctx, "future", []string{"dev"})
	// A ceiling of 2 would admit this explicit list even with claims disabled.
	// Insert under a protocol-2 header from the start so the trigger counts the line.
	protocol2 := insertProtocol2OperationForTest(t, db, *future)
	line := futureLines[0]
	line.ID, line.OperationId, line.Posting = 0, int64(protocol2.ID), FleetPostingPosted
	require.NoError(t, db.Create(&line).Error)

	// Keep a separate line above the supported ceiling.
	require.NoError(t, db.Model(future).Update("driver_protocol", int(ledger.SupportedDriverProtocol)+2).Error)
	require.NoError(t, db.Model(&futureLines[0]).Update("posting", FleetPostingPosted).Error)

	var ids []uint
	for _, after := range []uint{0, lines[0].ID, lines[2].ID} {
		rows, err := fleetSettlementRead(db, op.TenantId, after, 1, false, false)
		require.NoError(t, err)
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
	}
	f6sResult(t, "settlement keyset excludes redacted and incompatible protocol lines",
		[]uint{lines[0].ID, lines[2].ID}, ids)
}

func TestFleetPGBulkChangeSettlementReport(t *testing.T) {
	api, ctx, op, lines, lease := f6sPostingFixture(t)
	db := api.RDB.DB(ctx)
	line := &lines[0]
	post, err := api.PostFleetLine(ctx, op.ID, line.ID, lease)
	require.NoError(t, err)
	require.Equal(t, FleetPosted, post.Outcome)
	require.NoError(t, db.First(line, line.ID).Error)
	var rev DeviceConfigurationRevision
	require.NoError(t, db.Where("device_id = ? AND revision = ?", line.TargetId.Int64, line.PostedRevision.Int64).First(&rev).Error)
	require.NoError(t, api.ApplyDeviceConfigurationReport(ctx, "dev", rev.Revision, rev.Digest, ConfigurationApplied, nil))
	require.NoError(t, api.ApplyDeviceConfigurationReport(ctx, "dev", rev.Revision, rev.Digest, ConfigurationRejected, nil))
	setConfigAttr(t, api, ctx, AttributeScopeShared, "k", AttributeValueString, "v2")
	later := readConfig(t, api, ctx).Desired
	require.NoError(t, api.ApplyDeviceConfigurationReport(ctx, "dev", later.Revision, later.Digest, ConfigurationApplied, nil))
	_, err = api.ReconcileFleetLines(ctx, true)
	require.NoError(t, err)
	require.NoError(t, db.First(line, line.ID).Error)
	f6sResult(t, "first deciding report at the posted revision",
		fmt.Sprintf("CONFIRMED/REPORT_LOG/%d", rev.Revision),
		fmt.Sprintf("%s/%s/%d", line.Settlement.String, line.EvidenceBasis.String, line.EvidenceRevision.Int64))
}

func TestFleetPGBulkChangeSettlementDeadline(t *testing.T) {
	api, ctx, op, lines, lease := f6sPostingFixture(t)
	db := api.RDB.DB(ctx)
	now := time.Now().UTC().Truncate(time.Second)
	for i, line := range lines[:2] {
		post, err := api.PostFleetLine(ctx, op.ID, line.ID, lease)
		require.NoError(t, err)
		require.Equal(t, FleetPosted, post.Outcome)
		require.NoError(t, db.Model(&line).Update("settle_by", now.Add(time.Duration(2*i-1)*time.Hour)).Error)
	}
	overdue, err := fleetOverdueSettleBy(db, now)
	require.NoError(t, err)
	system := api.RDB.DB(core.WithSystemContext(ctx))
	dueTenants, err := fleetDueTenants(system, "", "", 10)
	require.NoError(t, err)
	_, err = api.DeadlineFleetLines(ctx)
	require.NoError(t, err)
	stillDue, err := fleetDueTenants(system, "", "", 10)
	require.NoError(t, err)
	var dispositions []sql.NullString
	require.NoError(t, db.Model(&FleetOperationLine{}).Where("operation_id = ?", op.ID).Order("ordinal").Pluck("settlement", &dispositions).Error)
	var seconds []int64
	for _, deadline := range overdue {
		seconds = append(seconds, deadline.Unix()-now.Unix()) // relative: evidence must match across runs
	}
	type result struct {
		Overdue     []int64
		Settlements []sql.NullString
		DueTenants  []string
		StillDue    int
	}
	f6sResult(t, "only elapsed posted lines enter the deadline path",
		result{[]int64{-3600}, []sql.NullString{{String: "AMBIGUOUS", Valid: true}, {}, {}}, []string{op.TenantId}, 0},
		result{seconds, dispositions, dueTenants, len(stillDue)})
}

func TestFleetPGBulkChangeEvidenceClose(t *testing.T) {
	api, ctx := newF6SPostgres(t)
	openTheEngine(t)
	seedConfiguredDevice(t, api, ctx, []ConfigurationKey{{Key: "k", ValueType: "STRING"}})
	db := api.RDB.DB(ctx)
	for _, tc := range []struct {
		token, code string
		settlement  any
		visible     bool // not redacted, so the settlement scan reads the line and the operation is touched
	}{
		{"resolved", "", "CONFIRMED", false},
		{"erased", "TARGET_ERASED", "AMBIGUOUS", false},
		{"ambiguous", "NO_EVIDENCE", "AMBIGUOUS", false},
		{"unsettled", "TARGET_ERASED", nil, false},
		{"scanned-unsettled", "", nil, true},
	} {
		var redacted any = time.Now()
		if tc.visible {
			redacted = nil
		}
		op, lines := f6sOperation(t, api, ctx, tc.token, []string{"dev"})
		require.NoError(t, db.Model(op).Update("dispatch", "DISPATCHED").Error)
		require.NoError(t, db.Model(&lines[0]).Updates(map[string]any{
			"posting": FleetPostingPosted, "settlement": tc.settlement, "code": tc.code, "redacted_at": redacted,
		}).Error)
	}
	_, err := api.ReconcileFleetLines(ctx, false)
	require.NoError(t, err)
	var closed []string
	require.NoError(t, db.Model(&FleetOperation{}).Where("evidence = 'CLOSED'").Pluck("token", &closed).Error)
	slices.Sort(closed)
	f6sResult(t, "evidence closes only when every posted line permits it", []string{"erased", "resolved"}, closed)
}

// facets.set is the first drivable protocol-2 kind, so its lines are the first the storage
// trigger counts outside tests. Drive one through the real create, start and post path and
// check the operation totals the trigger kept against the lines themselves.
func TestFleetPGBulkChangeFacetsSetCounters(t *testing.T) {
	api, ctx := newF6SPostgres(t)
	openTheEngine(t)
	seedConfiguredDevice(t, api, ctx, []ConfigurationKey{{Key: "k", ValueType: "STRING"}})
	_, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "dev2", DeviceTypeToken: "sensor"})
	require.NoError(t, err)
	_, err = api.SetFacetKey(ctx, &FacetKeySetRequest{MemberType: "device", Key: "score", ValueType: "LONG"})
	require.NoError(t, err)
	op, err := api.CreateFleetOperation(ctx, &FleetOperationCreateRequest{Token: "facets", Name: "facets",
		Kind: FleetKindFacetsSet, DeviceTokens: []string{"dev", "dev2"},
		FacetsSet: &FleetFacetsSetIntent{Key: "score", ValueType: "LONG", Value: "3"}}, "creator")
	require.NoError(t, err)
	cleanupFleetTestOperation(t, api, ctx, op.Token)
	require.EqualValues(t, 2, op.DriverProtocol)
	db := api.RDB.DB(ctx)
	counter := func() FleetOperationCounter {
		var c FleetOperationCounter
		require.NoError(t, db.Where("operation_id = ?", op.ID).Take(&c).Error)
		return c
	}
	require.EqualValues(t, 2, counter().Planned)

	op, err = api.StartFleetOperation(ctx, op.Token, op.ContractDigest, alice)
	require.NoError(t, err)
	lease := FleetLease{Epoch: op.ExecutionEpoch, Grantee: alice.Name, Deadline: time.Now().Add(time.Minute)}
	var lines []FleetOperationLine
	require.NoError(t, db.Where("operation_id = ?", op.ID).Order("ordinal").Find(&lines).Error)
	for _, line := range lines {
		got, err := api.PostFleetLine(ctx, op.ID, line.ID, lease)
		require.NoError(t, err)
		require.Equal(t, FleetPosted, got.Outcome)
	}
	require.NoError(t, db.Where("operation_id = ?", op.ID).Order("ordinal").Find(&lines).Error)
	var want FleetOperationCountBuckets
	for _, line := range lines {
		require.Equal(t, FleetPostingPosted, line.Posting)
		want.Posted++
		if !line.Settlement.Valid {
			want.AwaitingEvidence++
		}
	}
	f6sResult(t, "facets.set totals follow its lines", want, counter().FleetOperationCountBuckets)
}
