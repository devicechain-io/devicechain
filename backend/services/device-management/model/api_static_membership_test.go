// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// setTestMembership calls the primitive as its caller must: inside the device
// attribute runner, holding the device's lock.
func setTestMembership(api *Api, ctx context.Context, token string, device uint, present bool) (staticMembershipChange, error) {
	var got staticMembershipChange
	err := api.runDeviceAttributeTx(ctx, "test", func(tx *gorm.DB) error {
		if err := lockDeviceAttributes(tx.Statement.Context, tx, device); err != nil {
			return err
		}
		var err error
		got, err = setStaticDeviceMembershipOnTx(tx, token, device, present)
		return err
	})
	return got, err
}

func TestStaticDeviceMembershipTransitions(t *testing.T) {
	api, ctx := newGroupMemberTestApi(t)
	db := api.RDB.DB(ctx)
	d := seedDeviceWithClimate(t, api, ctx, "pump", "")
	g, err := api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "north", MemberType: "device"})
	require.NoError(t, err)
	_, err = setStaticDeviceMembershipOnTx(db, g.Token, d, true)
	require.Error(t, err, "a bare connection cannot hold a transaction lock")
	abort := errors.New("abort caller")
	require.ErrorIs(t, api.runDeviceAttributeTx(ctx, "test", func(tx *gorm.DB) error {
		if err := lockDeviceAttributes(ctx, tx, d); err != nil {
			return err
		}
		_, err := setStaticDeviceMembershipOnTx(tx, g.Token, d, true)
		if err != nil {
			return err
		}
		return abort
	}), abort)
	for _, model := range []any{&EntityRelationshipType{}, &EntityRelationship{}, &StaticMembershipGeneration{}} {
		var n int64
		require.NoError(t, db.Unscoped().Model(model).Count(&n).Error)
		require.Zero(t, n, "rollback must include %T", model)
	}

	var first string
	for _, want := range []staticMembershipChange{
		{false, true, 0, 1}, {true, true, 1, 1},
		{true, false, 1, 2}, {false, false, 2, 2}, {false, true, 2, 3},
	} {
		got, err := setTestMembership(api, ctx, g.Token, d, want.after)
		require.NoError(t, err)
		require.Equal(t, want, got)
		var head StaticMembershipGeneration
		require.NoError(t, db.Take(&head).Error)
		require.Equal(t, want.afterGeneration, head.Generation)
		var edges []EntityRelationship
		require.NoError(t, db.Unscoped().Preload("RelationshipType").Find(&edges).Error)
		if !want.after {
			require.Empty(t, edges)
			continue
		}
		require.Len(t, edges, 1)
		e := edges[0]
		require.Equal(t, MembershipRelationshipType, e.RelationshipType.Token)
		require.False(t, e.RelationshipType.Tracked)
		require.Equal(t, "group", e.SourceType)
		require.Equal(t, g.ID, e.SourceId)
		require.Equal(t, "device", e.TargetType)
		require.Equal(t, d, e.TargetId)
		require.Equal(t, "pump", e.TargetToken)
		require.True(t, e.MembershipGeneration.Valid)
		require.Equal(t, want.afterGeneration, e.MembershipGeneration.Int64)
		require.NoError(t, uuid.Validate(e.Token))
		switch {
		case first == "":
			first = e.Token
		case want.before:
			require.Equal(t, first, e.Token)
		default:
			require.NotEqual(t, first, e.Token)
		}
	}
}

func TestStaticDeviceMembershipExactMatch(t *testing.T) {
	api, ctx := newGroupMemberTestApi(t)
	db := api.RDB.DB(ctx)
	d := seedDeviceWithClimate(t, api, ctx, "pump", "")
	g, err := api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "north", MemberType: "device"})
	require.NoError(t, err)
	rt, err := api.EnsureMembershipType(ctx)
	require.NoError(t, err)
	other, err := api.EnsureAssignmentType(ctx)
	require.NoError(t, err)
	// Each decoy differs in just one component, including coincident IDs
	// in different families. None may establish presence or be removed.
	for _, edge := range []EntityRelationship{
		{SourceType: "group", SourceId: g.ID, TargetType: "device", TargetId: d, RelationshipTypeId: other.ID},
		{SourceType: "area", SourceId: g.ID, TargetType: "device", TargetId: d, RelationshipTypeId: rt.ID},
		{SourceType: "group", SourceId: g.ID + 1, TargetType: "device", TargetId: d, RelationshipTypeId: rt.ID},
		{SourceType: "group", SourceId: g.ID, TargetType: "area", TargetId: d, RelationshipTypeId: rt.ID},
		{SourceType: "group", SourceId: g.ID, TargetType: "device", TargetId: d + 1, RelationshipTypeId: rt.ID},
	} {
		edge.Token = uuid.NewString()
		require.NoError(t, db.Create(&edge).Error)
	}
	var original []uint
	require.NoError(t, db.Model(&EntityRelationship{}).Order("id").Pluck("id", &original).Error)
	got, err := setTestMembership(api, ctx, g.Token, d, true)
	require.NoError(t, err)
	require.Equal(t, staticMembershipChange{false, true, 0, 1}, got)
	_, err = api.CreateEntityRelationship(ctx, &EntityRelationshipCreateRequest{Token: "duplicate",
		RelationshipType: "member", SourceType: "group", Source: g.Token, TargetType: "device", Target: "pump"})
	require.NoError(t, err)
	got, err = setTestMembership(api, ctx, g.Token, d, true)
	require.NoError(t, err)
	require.Equal(t, staticMembershipChange{true, true, 2, 2}, got)
	got, err = setTestMembership(api, ctx, g.Token, d, false)
	require.NoError(t, err)
	require.Equal(t, staticMembershipChange{true, false, 2, 4}, got)
	var remaining []uint
	require.NoError(t, db.Unscoped().Model(&EntityRelationship{}).Order("id").Pluck("id", &remaining).Error)
	require.Equal(t, original, remaining)
	var head StaticMembershipGeneration
	require.NoError(t, db.Take(&head).Error)
	require.EqualValues(t, 4, head.Generation)
}

func TestStaticDeviceMembershipEligibilityAndTenancy(t *testing.T) {
	api, ctx := newGroupMemberTestApi(t)
	other := core.WithTenant(ctx, "other")
	_, err := api.CreateDeviceType(other, &DeviceTypeCreateRequest{Token: "sensor"})
	require.NoError(t, err)
	d := seedDeviceWithClimate(t, api, ctx, "pump", "")
	foreign := seedDeviceWithClimate(t, api, other, "pump", "")
	db := api.RDB.DB(ctx)
	for _, g := range []EntityGroup{
		{MemberType: "device", MembershipMode: "dynamic"},
		{MemberType: "area", MembershipMode: "static"},
		{MemberType: "device", MembershipMode: "static", AccessScopeAt: sql.NullTime{Valid: true}},
		{MemberType: "device", MembershipMode: "static", Model: gorm.Model{DeletedAt: gorm.DeletedAt{Valid: true}}},
	} {
		g.Token = uuid.NewString()
		require.NoError(t, db.Create(&g).Error)
		for _, add := range []bool{true, false} {
			_, err := setTestMembership(api, ctx, g.Token, d, add)
			require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		}
	}
	far, err := api.CreateEntityGroup(other, &EntityGroupCreateRequest{Token: "north", MemberType: "device"})
	require.NoError(t, err)
	_, err = setTestMembership(api, ctx, "north", d, true)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	near, err := api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "north", MemberType: "device"})
	require.NoError(t, err)
	_, err = setTestMembership(api, ctx, "north", foreign, true)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = setTestMembership(api, core.WithSystemContext(ctx), "north", d, true)
	require.ErrorIs(t, err, core.ErrNoTenant)
	var n int64
	require.NoError(t, db.Model(&EntityRelationshipType{}).Count(&n).Error)
	require.Zero(t, n)
	for _, tc := range []struct {
		ctx context.Context
		id  uint
	}{{ctx, d}, {other, foreign}} {
		got, err := setTestMembership(api, tc.ctx, "north", tc.id, true)
		require.NoError(t, err)
		require.Equal(t, staticMembershipChange{false, true, 0, 1}, got)
	}
	_, err = setTestMembership(api, ctx, "north", d, false)
	require.NoError(t, err)
	var edge EntityRelationship
	require.NoError(t, api.RDB.DB(other).Preload("RelationshipType").Take(&edge).Error)
	require.Equal(t, far.ID, edge.SourceId)
	require.Equal(t, foreign, edge.TargetId)
	require.Equal(t, "other", edge.RelationshipType.TenantId)
	require.NotEqual(t, near.ID, edge.SourceId)
	require.NoError(t, db.Model(&EntityRelationship{}).Count(&n).Error)
	require.Zero(t, n)
}

// Exercise the Postgres branch on SQLite. The tagged test checks real
// blocking. Here a refused lock must stop even an empty group's edge scan.
func TestStaticMembershipGroupFence(t *testing.T) {
	api, ctx := newScopingTestApi(t)
	d := seedDeviceWithClimate(t, api, ctx, "pump", "")
	g1, err := api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "north", MemberType: "device"})
	require.NoError(t, err)
	g2, err := api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "south", MemberType: "device"})
	require.NoError(t, err)
	_, err = api.EnsureMembershipType(ctx)
	require.NoError(t, err)
	groupKey := func(id uint) int64 {
		return rdb.AdvisoryLockKey(fmt.Sprintf("acme\x00static-membership\x00%d", id))
	}
	db := api.RDB.Database
	db.Dialector = membershipPostgresDialect{db.Dialector}
	// The primitive's caller holds the device lock; SQLite cannot run its functions.
	stubAttributeProtocolPostgresSQL(t, db)
	var keys, want []int64
	denied := errors.New("group fence unavailable")
	refuse, stale := false, false
	discovery := false         // removal reads the edge endpoints, unlocked, to learn which groups to fence
	var swap func(tx *gorm.DB) // runs while the group fence is being waited on
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("test:group-lock", func(tx *gorm.DB) {
		if tx.Statement.SQL.String() == "SELECT 1" {
			return // the device lock, already stubbed
		}
		require.Equal(t, "SELECT pg_advisory_xact_lock(?)", tx.Statement.SQL.String())
		keys = append(keys, tx.Statement.Vars[0].(int64))
		if refuse {
			tx.AddError(denied)
		}
		if stale {
			// Simulate the endpoint vanishing during the advisory wait.
			tx.AddError(tx.Session(&gorm.Session{NewDB: true}).Delete(&EntityGroup{}, g1.ID).Error)
		}
		if swap != nil {
			fn := swap
			swap = nil
			fn(tx.Session(&gorm.Session{NewDB: true}))
		}
		tx.Statement.SQL.Reset()
		tx.Statement.SQL.WriteString("SELECT 1")
		tx.Statement.Vars = nil
	}))
	check := func(tx *gorm.DB) {
		if discovery && tx.Statement.Table == "entity_relationships" {
			return
		}
		if tx.Statement.Table == "static_membership_generations" || (refuse && !discovery && tx.Statement.Table == "entity_relationships") {
			require.Equal(t, want, keys, "all group locks must precede the protected work")
			require.False(t, refuse, "continued after lock refusal")
		}
	}
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:group-read", check))
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:group-head", check))
	member := func(token, group string) *EntityRelationshipCreateRequest {
		return &EntityRelationshipCreateRequest{Token: token, SourceType: "group", Source: group,
			TargetType: "device", Target: "pump", RelationshipType: "member"}
	}
	want = []int64{groupKey(g1.ID)}
	refuse = true
	_, err = api.DeleteEntityGroup(ctx, g1.Token)
	require.ErrorIs(t, err, denied)
	require.Equal(t, want, keys)
	keys = nil
	_, err = setTestMembership(api, ctx, g1.Token, d, true)
	require.ErrorIs(t, err, denied)
	require.Equal(t, want, keys)
	refuse, stale = false, true
	keys = nil
	_, err = api.CreateEntityRelationship(ctx, member("single", g1.Token))
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.Equal(t, want, keys)
	keys = nil
	_, err = setTestMembership(api, ctx, g1.Token, d, true)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.Equal(t, want, keys)
	stale = false
	want = []int64{groupKey(g1.ID), groupKey(g2.ID)}
	keys = nil
	_, err = api.CreateEntityRelationships(ctx, []*EntityRelationshipCreateRequest{
		member("b", g2.Token), member("a", g1.Token), member("c", g2.Token),
	})
	require.NoError(t, err)
	require.Equal(t, want, keys)
	keys = nil
	ok, err := api.RemoveEntityRelationships(ctx, []string{"b", "a", "c"})
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, want, keys)

	// An edge may name the group at its TARGET end: a device-sourced create must
	// take the same fence and recheck the group, not only the group-sourced one.
	_, err = api.CreateEntityRelationshipType(ctx, &EntityRelationshipTypeCreateRequest{Token: "watches"})
	require.NoError(t, err)
	watch := func(token string) *EntityRelationshipCreateRequest {
		return &EntityRelationshipCreateRequest{Token: token, SourceType: "device", Source: "pump",
			TargetType: "group", Target: g1.Token, RelationshipType: "watches"}
	}
	want = []int64{groupKey(g1.ID)}
	keys = nil
	refuse, discovery = true, true // the create's own pre-fence reads are not the protected work
	_, err = api.CreateEntityRelationship(ctx, watch("dev-src"))
	require.ErrorIs(t, err, denied)
	require.Equal(t, want, keys)
	var n int64
	require.NoError(t, api.RDB.DB(ctx).Model(&EntityRelationship{}).Where("token = ?", "dev-src").Count(&n).Error)
	require.Zero(t, n, "a refused fence must leave no edge")
	refuse, discovery, stale = false, false, true
	keys = nil
	_, err = api.CreateEntityRelationship(ctx, watch("dev-src"))
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.Equal(t, want, keys)
	stale = false
	keys = nil
	_, err = api.CreateEntityRelationship(ctx, watch("dev-src"))
	require.NoError(t, err)
	require.Equal(t, want, keys)

	// The single-edge removal is the same fenced path, not a bare delete.
	keys = nil
	refuse, discovery = true, true
	_, err = api.RemoveEntityRelationship(ctx, "dev-src")
	require.ErrorIs(t, err, denied)
	require.Equal(t, want, keys)
	refuse, discovery = false, false
	keys = nil
	ok, err = api.RemoveEntityRelationship(ctx, "dev-src")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, want, keys)

	// A token freed and reused for an edge to another group while the removal waits
	// on the fence must not be removed: the removal is pinned to the edge it found.
	_, err = api.CreateEntityRelationship(ctx, watch("reused"))
	require.NoError(t, err)
	swap = func(tx *gorm.DB) {
		var old EntityRelationship
		require.NoError(t, tx.Unscoped().Where("token = ?", "reused").Take(&old).Error)
		require.NoError(t, tx.Unscoped().Delete(&EntityRelationship{}, old.ID).Error)
		repl := old
		repl.ID, repl.TargetId = 0, g2.ID
		require.NoError(t, tx.Create(&repl).Error)
	}
	keys = nil
	ok, err = api.RemoveEntityRelationship(ctx, "reused")
	require.NoError(t, err)
	require.False(t, ok, "the edge that was found is gone; nothing else is removed")
	var survivors []EntityRelationship
	require.NoError(t, api.RDB.DB(ctx).Where("token = ?", "reused").Find(&survivors).Error)
	require.Len(t, survivors, 1, "the reused token's new edge must survive")
	require.Equal(t, g2.ID, survivors[0].TargetId)
}

// The primitive verifies the device lock itself rather than trusting its caller:
// a plain transaction, or one holding another device's lock, is refused before
// anything is read or written.
func TestStaticDeviceMembershipRequiresDeviceLock(t *testing.T) {
	api, ctx := newGroupMemberTestApi(t)
	db := api.RDB.DB(ctx)
	d := seedDeviceWithClimate(t, api, ctx, "pump", "")
	other := seedDeviceWithClimate(t, api, ctx, "valve", "")
	g, err := api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "north", MemberType: "device"})
	require.NoError(t, err)
	err = db.Transaction(func(tx *gorm.DB) error {
		_, err := setStaticDeviceMembershipOnTx(tx, g.Token, d, true)
		return err
	})
	require.ErrorContains(t, err, "requires K_dev")
	err = api.runDeviceAttributeTx(ctx, "test", func(tx *gorm.DB) error {
		if err := lockDeviceAttributes(ctx, tx, other); err != nil {
			return err
		}
		_, err := setStaticDeviceMembershipOnTx(tx, g.Token, d, true)
		return err
	})
	require.ErrorContains(t, err, "requires K_dev")
	for _, model := range []any{&EntityRelationship{}, &StaticMembershipGeneration{}} {
		var n int64
		require.NoError(t, db.Unscoped().Model(model).Count(&n).Error)
		require.Zero(t, n, "a refused caller wrote %T", model)
	}
}

// An already-satisfied request writes nothing, so no write callback reads the
// erasure fence for it. The primitive reads it itself: a standing fence refuses
// the no-op exactly as it refuses the write.
func TestStaticDeviceMembershipFenceRefusesNoOp(t *testing.T) {
	api, ctx := newGroupMemberTestApi(t)
	require.NoError(t, api.RDB.Database.AutoMigrate(&rdb.PurgedTenant{}))
	require.NoError(t, rdb.RegisterTenantFence(api.RDB.Database))
	d := seedDeviceWithClimate(t, api, ctx, "pump", "")
	in, err := api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "in", MemberType: "device"})
	require.NoError(t, err)
	out, err := api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "out", MemberType: "device"})
	require.NoError(t, err)
	_, err = setTestMembership(api, ctx, in.Token, d, true)
	require.NoError(t, err)
	got, err := setTestMembership(api, ctx, in.Token, d, true)
	require.NoError(t, err, "counterweight: a clear fence lets the no-op through")
	require.Equal(t, staticMembershipChange{true, true, 1, 1}, got)

	tenant, _ := core.TenantFromContext(ctx)
	now := time.Now().UTC()
	require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).Create(&rdb.PurgedTenant{Token: tenant, Epoch: now, PlantedAt: now}).Error)
	for _, tc := range []struct {
		group   string
		present bool
	}{{in.Token, true}, {out.Token, false}} {
		_, err := setTestMembership(api, ctx, tc.group, d, tc.present)
		require.ErrorIs(t, err, rdb.ErrTenantPurged, "group %s present=%v", tc.group, tc.present)
	}
}

// Removing a member that is not one is already satisfied and writes nothing, so a
// tenant that has never used membership must not gain the reserved type from it.
func TestStaticDeviceMembershipAbsentRemovalWritesNothing(t *testing.T) {
	api, ctx := newGroupMemberTestApi(t)
	d := seedDeviceWithClimate(t, api, ctx, "pump", "")
	g, err := api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "north", MemberType: "device"})
	require.NoError(t, err)
	got, err := setTestMembership(api, ctx, g.Token, d, false)
	require.NoError(t, err)
	require.Equal(t, staticMembershipChange{}, got)
	for _, model := range []any{&EntityRelationshipType{}, &EntityRelationship{}, &StaticMembershipGeneration{}} {
		var n int64
		require.NoError(t, api.RDB.DB(ctx).Unscoped().Model(model).Count(&n).Error)
		require.Zero(t, n, "a no-op removal wrote %T", model)
	}
}
