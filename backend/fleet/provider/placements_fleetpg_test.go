// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package provider

import (
	"crypto/sha256"
	"testing"
	"time"

	"github.com/devicechain-io/dc-fleet/internal/pgtest"
	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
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
	require.NoError(t, f.db.Exec("INSERT INTO provider_adoption_keys (project_id, key_hash) VALUES ('project-a', ?)", hash[:]).Error)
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
	link := func(maxAge time.Duration) linkState {
		t.Helper()
		seen, err := store.placementRecords(ctx, "project-a", page)
		require.NoError(t, err)
		return p.home("project-a", seen, time.Now(), maxAge).Link
	}
	require.Equal(t, linkAvailable, link(time.Minute))
	require.Equal(t, linkStale, link(0))
	require.NoError(t, f.Observe(ctx, "project-a", "cluster-1", time.Now(), verifiedEnrollment("enrollment-1"), &dcv1beta1.InstanceList{}))
	require.Equal(t, linkRemoved, link(time.Minute))
	rebuilt := f.list.DeepCopy()
	rebuilt.Items[0].UID = "uid-rebuilt"
	require.NoError(t, f.Observe(ctx, "project-a", "cluster-1", time.Now(), verifiedEnrollment("enrollment-1"), rebuilt))
	require.Equal(t, linkRebuilt, link(time.Minute))
	for _, column := range []string{"tenant_id", "retired_at", "retired_by", "confirmed_at", "confirmed_by"} {
		require.Equal(t, "42501", rdb.SQLState(db.Exec("INSERT INTO provider_placements ("+column+") VALUES (NULL)").Error), column)
	}
	require.Equal(t, "42501", rdb.SQLState(db.Exec("DELETE FROM provider_placements").Error))
	require.Equal(t, "42501", rdb.SQLState(db.Exec("UPDATE provider_placements SET token='x'").Error))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var n int64
		require.NoError(t, tx.Table("provider_placements").Count(&n).Error)
		require.Zero(t, n)
		return nil
	}))
	retired, err := store.retirePlacement(ctx, "project-a", f.actor, p.ID, false)
	require.NoError(t, err)
	got, err := store.placement(ctx, "project-a", p.ID)
	require.NoError(t, err)
	require.NotNil(t, got.RetiredAt)
	require.Equal(t, retired, got)
}

func TestFleetPGReservationSingleWinner(t *testing.T) {
	env := pgtest.OpenArea(t, "fleet")
	f := seedAdoptionFixture(t, env.Gorm)
	ctx := t.Context()
	r, p := readyCell(time.Now())
	const key = "placement-test"
	hash := sha256.Sum256([]byte(key))
	require.NoError(t, f.db.Exec("INSERT INTO provider_adoption_keys (project_id, key_hash) VALUES ('project-a', ?)", hash[:]).Error)
	require.NoError(t, f.db.Exec("INSERT INTO provider_project_grants VALUES ('project-a','issuer','actor','inc1.test',?)", PermissionPlace).Error)
	p.Pending, p.Name, p.Tier = true, "Acme", "silver"
	seed := f.list.DeepCopy()
	var cells [2]InventoryRecord
	for i, cluster := range []string{"cluster-1", "cluster-2"} {
		if i == 1 {
			require.NoError(t, f.db.Exec("INSERT INTO provider_clusters (id, project_id, registered_enrollment_uid) VALUES ('cluster-2','project-a','enrollment-1')").Error)
			f.list = seed
			f.list.Items[0].UID = "uid-2"
		}
		require.NoError(t, f.Observe(ctx, "project-a", cluster, time.Now(), verifiedEnrollment("enrollment-1"), f.list))
		var err error
		f.record, err = f.AdoptionTarget(ctx, "project-a", cluster, "test")
		require.NoError(t, err)
		require.NoError(t, f.AcceptPlan(ctx, "project-a", f.actor, f.plan(t), BuildCatalog("v1.14.0"), time.Minute))
		f.list.Items[0].Spec.Host, f.list.Items[0].Spec.TLS = r.Spec.Host, true
		f.list.Items[0].Spec.MQTTHost, f.list.Items[0].Spec.MQTTExposure = r.Spec.MQTTHost, "gateway"
		f.list.Items[0].Status.ObservedGeneration = r.Generation
		f.list.Items[0].Status.Conditions = r.Status.Conditions
		require.NoError(t, f.Observe(ctx, "project-a", cluster, time.Now(), verifiedEnrollment("enrollment-1"), f.list))
		cells[i] = f.record
	}
	_, db, _ := chartLogin(t, env)
	store := NewPostgresStore(db).WithAdoptionKeys(map[string]string{"project-a": key})
	start, results := make(chan struct{}), make(chan error, 2)
	for _, cell := range cells {
		q := p
		q.Binding, q.InstanceID, q.RequestID = cell.Binding, cell.ID, cell.Binding.ClusterID
		go func() {
			<-start
			results <- store.registerPlacement(ctx, "project-a", f.actor, cell.ID, q, time.Minute)
		}()
	}
	close(start)
	require.ElementsMatch(t, []error{nil, ErrPlacementConflict}, []error{<-results, <-results})
	winner, err := store.placement(ctx, "project-a", p.ID)
	require.NoError(t, err)
	require.True(t, winner.Pending)
	winner.Pending, winner.HTTPS, winner.MQTT = false, p.HTTPS, p.MQTT
	require.NoError(t, store.registerPlacement(ctx, "project-a", f.actor, winner.InstanceID, winner, time.Minute))
	_, err = store.retirePlacement(ctx, "project-a", f.actor, winner.ID, true)
	require.ErrorIs(t, err, ErrNotFound)
}
