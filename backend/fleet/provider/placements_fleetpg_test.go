// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package provider

import (
	"crypto/sha256"
	"testing"
	"time"

	"github.com/devicechain-io/dc-fleet/internal/pgtest"
	"github.com/devicechain-io/dc-fleet/schema"
	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// placementCell is an adopted, ready instance and the store of a provider with the documented grants.
func placementCell(t *testing.T) (*pgtest.Env, adoptionFixture, *gorm.DB, *PostgresStore, Placement) {
	t.Helper()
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
	return env, f, db, NewPostgresStore(db).WithAdoptionKeys(map[string]string{"project-a": key}), p
}

// An entry that ended while its instance was away must never be shown as active on the instance that returned.
func TestFleetPGPlacementReadIsOneSnapshot(t *testing.T) {
	_, f, _, store, p := placementCell(t)
	ctx := t.Context()
	require.NoError(t, store.registerPlacement(ctx, "project-a", f.actor, f.record.ID, p, time.Minute))
	require.NoError(t, f.db.Exec("UPDATE provider_clusters SET connected = false").Error)
	page, seen, err := store.readPlacements(ctx, "project-a", func(d placements) ([]Placement, error) {
		read, err := d.get(p.ID)
		require.NoError(t, err)
		_, err = store.retirePlacement(ctx, "project-a", f.actor, p.ID, false)
		require.NoError(t, err)
		require.NoError(t, f.db.Exec("UPDATE provider_clusters SET connected = true").Error)
		return []Placement{read}, nil
	})
	require.NoError(t, err)
	require.Equal(t, linkDisconnected, page[0].home("project-a", seen, time.Now(), time.Minute).Link)
}

// The observation can expire while the insert waits for another entry to release the tenant ID.
func TestFleetPGPlacementExpiresWhileItWaits(t *testing.T) {
	_, f, db, store, p := placementCell(t)
	ctx := t.Context()
	require.NoError(t, store.registerPlacement(ctx, "project-a", f.actor, f.record.ID, p, time.Minute))
	next := p
	next.ID = "global-b"
	const maxAge = 5 * time.Second
	require.NoError(t, f.Observe(ctx, "project-a", "cluster-1", time.Now(), verifiedEnrollment("enrollment-1"), f.list))
	ending := db.Begin()
	defer ending.Rollback()
	_, err := NewPostgresStore(ending).WithAdoptionKeys(store.adoptionKeys).retirePlacement(ctx, "project-a", f.actor, p.ID, false)
	require.NoError(t, err)
	result := make(chan error, 1)
	go func() { result <- store.registerPlacement(ctx, "project-a", f.actor, f.record.ID, next, maxAge) }()
	holds := func(query string) func() bool {
		return func() bool {
			var yes bool
			require.NoError(t, f.db.Raw(query).Scan(&yes).Error)
			return yes
		}
	}
	require.Eventually(t, holds("SELECT EXISTS (SELECT FROM pg_stat_activity WHERE datname = current_database() AND cardinality(pg_blocking_pids(pid)) > 0)"),
		maxAge, 10*time.Millisecond, "the registration never waited")
	require.Eventually(t, holds("SELECT max(observed_at) < clock_timestamp() - interval '5 seconds' FROM provider_instances"), 2*maxAge, 50*time.Millisecond)
	require.NoError(t, ending.Commit().Error)
	require.ErrorIs(t, <-result, ErrStaleBinding)
	_, err = store.placement(ctx, "project-a", next.ID)
	require.ErrorIs(t, err, ErrNotFound)
}

// The journal row and the change commit together or not at all.
func TestFleetPGPlacementAudit(t *testing.T) {
	env, f, db, store, p := placementCell(t)
	ctx := t.Context()
	register := func(p Placement) error {
		return store.registerPlacement(ctx, "project-a", f.actor, f.record.ID, p, time.Minute)
	}
	journal := func() []string {
		var got []string
		require.NoError(t, f.db.Raw(`SELECT concat_ws(' ', operation, table_name, entity_pk, entity_label, actor, session_id)
			FROM audit_events ORDER BY id`).Scan(&got).Error)
		return got
	}
	by := " project-a " + f.actor.Subject + " " + f.actor.Sid
	require.NoError(t, register(p))
	require.ErrorIs(t, register(p), ErrPlacementConflict)
	_, err := store.retirePlacement(ctx, "project-a", f.actor, p.ID, true)
	require.ErrorIs(t, err, ErrNotFound)
	want := []string{"placement.registered provider_placements global-a" + by}
	require.Equal(t, want, journal())
	for range 2 { // The second is a replay.
		_, err := store.retirePlacement(ctx, "project-a", f.actor, p.ID, false)
		require.NoError(t, err)
	}
	want = append(want, "placement.retired provider_placements global-a"+by)
	require.Equal(t, want, journal())

	var role string
	require.NoError(t, db.Raw("SELECT current_user").Scan(&role).Error)
	require.NoError(t, env.Gorm.Exec("REVOKE INSERT ON fleet.audit_events FROM "+role).Error)
	p.ID = "global-b"
	require.Equal(t, "42501", rdb.SQLState(register(p)))
	_, err = store.placement(ctx, "project-a", p.ID)
	require.ErrorIs(t, err, ErrNotFound)
	require.Equal(t, want, journal())
}

func TestFleetPGPlacementLocksAndRole(t *testing.T) {
	env, f, db, store, p := placementCell(t)
	ctx := t.Context()
	const key = "placement-test"
	tx := db.Begin()
	defer tx.Rollback()
	require.NoError(t, NewPostgresStore(tx).WithAdoptionKeys(map[string]string{"project-a": key}).registerPlacement(ctx, "project-a", f.actor, f.record.ID, p, time.Minute))
	require.True(t, f.refusedByLock(t, "DELETE FROM provider_project_grants WHERE permission='placements:write'"))
	require.True(t, f.refusedByLock(t, "UPDATE provider_clusters SET connected=false"))
	require.True(t, f.refusedByLock(t, "UPDATE provider_instances SET deleting=true"))
	require.NoError(t, tx.Commit().Error)
	require.ErrorIs(t, store.registerPlacement(ctx, "project-a", f.actor, f.record.ID, p, time.Minute), ErrPlacementConflict)
	all := func(d placements) ([]Placement, error) { return d.list("", 3) }
	page, _, err := store.readPlacements(ctx, "project-a", all)
	require.NoError(t, err)
	require.Equal(t, []Placement{p}, page)
	link := func(maxAge time.Duration) linkState {
		t.Helper()
		_, seen, err := store.readPlacements(ctx, "project-a", all)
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
	require.NoError(t, f.Observe(ctx, "project-a", "cluster-1", time.Now(), verifiedEnrollment("enrollment-1"), f.list))
	require.Equal(t, linkAvailable, link(time.Minute))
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

	// Race distinct directory IDs for the same newly available local token.
	start, results := make(chan struct{}), make(chan error, 2)
	for _, id := range []string{"global-b", "global-c"} {
		q := p
		q.ID = id
		go func() {
			<-start
			results <- store.registerPlacement(ctx, "project-a", f.actor, f.record.ID, q, time.Minute)
		}()
	}
	close(start)
	require.ElementsMatch(t, []error{nil, ErrPlacementConflict}, []error{<-results, <-results})

	// Replay on a populated database with both historical and current rows.
	// The first pass must rebuild the missing index, the second must preserve it.
	require.NoError(t, env.Gorm.Exec("DROP INDEX ux_placement_local").Error)
	replayed := false
	for _, m := range schema.Migrations {
		if m.ID == "20270701000001" {
			require.NoError(t, m.Migrate(env.Gorm))
			require.NoError(t, m.Migrate(env.Gorm))
			replayed = true
		}
	}
	require.True(t, replayed)
	page, _, err = store.readPlacements(ctx, "project-a", all)
	require.NoError(t, err)
	require.Len(t, page, 2)
	require.Equal(t, retired, page[0])
	require.Nil(t, page[1].RetiredAt)
	require.Equal(t, p.Token, page[1].Token)
	p.ID = "global-d"
	require.ErrorIs(t, store.registerPlacement(ctx, "project-a", f.actor, f.record.ID, p, time.Minute), ErrPlacementConflict)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var count int64
		require.NoError(t, tx.Table("provider_placements").Count(&count).Error)
		require.Zero(t, count, "an unbound reader must see neither entry")
		return nil
	}))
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

	_, err = store.retirePlacement(ctx, "project-a", f.actor, winner.ID, false)
	require.NoError(t, err)
	next := p
	next.Binding, next.InstanceID, next.ID = winner.Binding, winner.InstanceID, "replacement"
	next.RequestID = winner.RequestID
	require.ErrorIs(t, store.registerPlacement(ctx, "project-a", f.actor, next.InstanceID, next, time.Minute), ErrPlacementConflict)
	next.RequestID = "next-request"
	require.NoError(t, store.registerPlacement(ctx, "project-a", f.actor, next.InstanceID, next, time.Minute))
	active := Placement{ID: "other-id", Token: next.Token, Binding: next.Binding, HTTPS: p.HTTPS, MQTT: p.MQTT}
	require.ErrorIs(t, store.registerPlacement(ctx, "project-a", f.actor, next.InstanceID, active, time.Minute), ErrPlacementConflict)
	abandoned, err := store.retirePlacement(ctx, "project-a", f.actor, next.ID, true)
	require.NoError(t, err)
	require.NoError(t, store.registerPlacement(ctx, "project-a", f.actor, next.InstanceID, active, time.Minute))
	got, err := store.placement(ctx, "project-a", next.ID)
	require.NoError(t, err)
	require.Equal(t, abandoned, got)
}
