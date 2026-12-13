// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"errors"
	"fmt"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setTestMembership(db *gorm.DB, token string, device uint, present bool) (staticMembershipChange, error) {
	var got staticMembershipChange
	err := db.Transaction(func(tx *gorm.DB) error {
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
	require.ErrorIs(t, db.Transaction(func(tx *gorm.DB) error {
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
		got, err := setTestMembership(db, g.Token, d, want.after)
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
	got, err := setTestMembership(db, g.Token, d, true)
	require.NoError(t, err)
	require.Equal(t, staticMembershipChange{false, true, 0, 1}, got)
	_, err = api.CreateEntityRelationship(ctx, &EntityRelationshipCreateRequest{Token: "duplicate",
		RelationshipType: "member", SourceType: "group", Source: g.Token, TargetType: "device", Target: "pump"})
	require.NoError(t, err)
	got, err = setTestMembership(db, g.Token, d, true)
	require.NoError(t, err)
	require.Equal(t, staticMembershipChange{true, true, 2, 2}, got)
	got, err = setTestMembership(db, g.Token, d, false)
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
			_, err := setTestMembership(db, g.Token, d, add)
			require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		}
	}
	far, err := api.CreateEntityGroup(other, &EntityGroupCreateRequest{Token: "north", MemberType: "device"})
	require.NoError(t, err)
	_, err = setTestMembership(db, "north", d, true)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	near, err := api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "north", MemberType: "device"})
	require.NoError(t, err)
	_, err = setTestMembership(db, "north", foreign, true)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = setTestMembership(api.RDB.DB(core.WithSystemContext(ctx)), "north", d, true)
	require.ErrorIs(t, err, core.ErrNoTenant)
	var n int64
	require.NoError(t, db.Model(&EntityRelationshipType{}).Count(&n).Error)
	require.Zero(t, n)
	for _, tc := range []struct {
		db *gorm.DB
		id uint
	}{{db, d}, {api.RDB.DB(other), foreign}} {
		got, err := setTestMembership(tc.db, "north", tc.id, true)
		require.NoError(t, err)
		require.Equal(t, staticMembershipChange{false, true, 0, 1}, got)
	}
	_, err = setTestMembership(db, "north", d, false)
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
	var keys, want []int64
	denied := errors.New("group fence unavailable")
	refuse, stale := false, false
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("test:group-lock", func(tx *gorm.DB) {
		require.Equal(t, "SELECT pg_advisory_xact_lock(?)", tx.Statement.SQL.String())
		keys = append(keys, tx.Statement.Vars[0].(int64))
		if refuse {
			tx.AddError(denied)
		}
		if stale {
			// Simulate the endpoint vanishing during the advisory wait.
			tx.AddError(tx.Session(&gorm.Session{NewDB: true}).Delete(&EntityGroup{}, g1.ID).Error)
		}
		tx.Statement.SQL.Reset()
		tx.Statement.SQL.WriteString("SELECT 1")
		tx.Statement.Vars = nil
	}))
	check := func(tx *gorm.DB) {
		if tx.Statement.Table == "static_membership_generations" || (refuse && tx.Statement.Table == "entity_relationships") {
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
	_, err = setTestMembership(api.RDB.DB(ctx), g1.Token, d, true)
	require.ErrorIs(t, err, denied)
	require.Equal(t, want, keys)
	refuse, stale = false, true
	keys = nil
	_, err = api.CreateEntityRelationship(ctx, member("single", g1.Token))
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.Equal(t, want, keys)
	keys = nil
	_, err = setTestMembership(api.RDB.DB(ctx), g1.Token, d, true)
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
}
