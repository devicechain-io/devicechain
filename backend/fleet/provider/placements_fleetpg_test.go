// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package provider

import (
	"crypto/sha256"
	"testing"
	"time"

	"github.com/devicechain-io/dc-fleet/internal/pgtest"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestFleetPGPlacementLocksAndRole(t *testing.T) {
	env := pgtest.OpenArea(t, "fleet")
	f := seedAdoptionFixture(t, env.Gorm)
	_, db, _ := chartLogin(t, env)
	ctx := t.Context()
	const key = "placement-test"
	hash := sha256.Sum256([]byte(key))
	require.NoError(t, f.db.Exec("INSERT INTO provider_adoption_keys (key_hash, project_id) VALUES (?, 'project-a')", hash[:]).Error)
	require.NoError(t, f.db.Exec("INSERT INTO provider_project_grants VALUES ('project-a','issuer','actor','inc1.test',?)", PermissionPlace).Error)
	require.NoError(t, f.AcceptPlan(ctx, "project-a", f.actor, f.plan(t), BuildCatalog("v1.14.0"), time.Minute))
	r, p := readyCell(time.Now())
	f.list.Items[0].Spec.Host, f.list.Items[0].Spec.TLS = r.Spec.Host, true
	f.list.Items[0].Spec.MQTTHost, f.list.Items[0].Spec.MQTTExposure = r.Spec.MQTTHost, "gateway"
	f.list.Items[0].Status.ObservedGeneration = r.Generation
	f.list.Items[0].Status.Conditions = r.Status.Conditions
	require.NoError(t, f.Observe(ctx, "project-a", "cluster-1", time.Now(), verifiedEnrollment("enrollment-1"), f.list))
	tx := db.Begin()
	defer tx.Rollback()
	store := NewPostgresStore(tx).WithAdoptionKeys(map[string]string{"project-a": key})
	require.NoError(t, store.registerPlacement(ctx, "project-a", f.actor, f.record.ID, p, time.Minute))
	require.True(t, f.refusedByLock(t, "DELETE FROM provider_project_grants WHERE permission='placements:write'"))
	require.True(t, f.refusedByLock(t, "UPDATE provider_clusters SET connected=false"))
	require.True(t, f.refusedByLock(t, "UPDATE provider_instances SET deleting=true"))
	require.NoError(t, tx.Commit().Error)
	store = NewPostgresStore(db).WithAdoptionKeys(map[string]string{"project-a": key})
	require.ErrorIs(t, store.registerPlacement(ctx, "project-a", f.actor, f.record.ID, p, time.Minute), ErrPlacementConflict)
	page, err := store.listPlacements(ctx, "project-a", "", 1)
	require.NoError(t, err)
	require.Equal(t, []Placement{p}, page)
	require.Equal(t, "42501", rdb.SQLState(db.Exec("DELETE FROM provider_placements").Error))
	require.Equal(t, "42501", rdb.SQLState(db.Exec("UPDATE provider_placements SET token='x'").Error))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var n int64
		require.NoError(t, tx.Table("provider_placements").Count(&n).Error)
		require.Zero(t, n)
		return nil
	}))
	require.NoError(t, store.retirePlacement(ctx, "project-a", f.actor, p.ID))
	got, err := store.placement(ctx, "project-a", p.ID)
	require.NoError(t, err)
	require.NotNil(t, got.RetiredAt)
}
