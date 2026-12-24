// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestNewAlarmRecordsConsistentOwnerAnchors(t *testing.T) {
	rig := newScopeAlarmRig(t)
	pool, err := rig.api.RDB.Database.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(2)

	ctx, cancel := context.WithTimeout(rig.operator, 20*time.Second)
	defer cancel()
	const device = "acme-pump"
	group := createDynamicGroup(t, rig.api, ctx, "b", `attr["climate"] == "humid"`)
	_, err = rig.api.PublishEntityGroup(ctx, group.Token, nil, nil, "tester")
	require.NoError(t, err)
	_, err = rig.api.SetEntityGroupAccessScope(ctx, group.Token, true)
	require.NoError(t, err)

	const hook = "test:edit-owners-after-relationship-read"
	queries := rig.api.RDB.Database.Callback().Query()
	editing, edited := false, false
	ownerReads := 0
	require.NoError(t, queries.After("gorm:query").Register(hook, func(tx *gorm.DB) {
		if editing || tx.DryRun {
			return
		}
		switch tx.Statement.Table {
		case "entity_relationships", "entity_relationship_types", "entity_groups", "entity_group_memberships":
			ownerReads++
		}
		if _, loaded := tx.Statement.Dest.(*[]EntityRelationship); !loaded || edited || tx.Error != nil {
			return
		}
		// Each edit commits independently while the alarm read is paused.
		// The committed anchor sets are {customer:acme}, {}, and {group:b}.
		editing = true
		removed, err := rig.api.RemoveEntityRelationship(ctx, "acme-pump-to-acme")
		require.NoError(t, err)
		require.True(t, removed)
		setSharedClimate(t, rig.api, ctx, device, "humid")
		editing, edited = false, true
	}))
	t.Cleanup(func() { require.NoError(t, queries.Remove(hook)) })

	now := time.Now()
	rig.raise(t, device, "overheat", now)
	require.True(t, edited, "both owner edits must commit between the reads")
	t.Logf("owner SELECTs for the new alarm: %d", ownerReads)
	require.Equal(t, rdb.Anchors{"customer:acme"}, rig.alarm(t, "overheat").ScopeAnchors)

	pool.SetMaxOpenConns(1)
	rig.raise(t, device, "another-alarm", now)
	require.Equal(t, rdb.Anchors{"group:b"}, rig.alarm(t, "another-alarm").ScopeAnchors)
	require.Equal(t, rdb.Anchors{"customer:acme"}, rig.alarm(t, "overheat").ScopeAnchors)
}
