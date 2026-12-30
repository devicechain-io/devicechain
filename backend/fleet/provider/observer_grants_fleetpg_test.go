// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package provider

import (
	"crypto/rand"
	"net/url"
	"testing"
	"time"

	"github.com/devicechain-io/dc-fleet/schema"
	api "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func observerPools(t *testing.T) (owner, observer *gorm.DB) {
	t.Helper()
	f := newInstallFixture(t)
	f.prepare(t)
	name := f.Fleet.Database
	role := ObserverRole(name)
	pass := rand.Text()
	admin := f.fleet.Gorm
	require.NoError(t, admin.Exec("CREATE ROLE "+role+" LOGIN PASSWORD '"+pass+"'").Error)
	t.Cleanup(func() {
		require.NoError(t, admin.Exec("DROP OWNED BY "+role).Error)
		require.NoError(t, admin.Exec("DROP ROLE "+role).Error)
	})
	require.NoError(t, admin.Exec("GRANT CONNECT ON DATABASE "+name+" TO "+role).Error)
	login := func(user, password string) *gorm.DB {
		u, err := url.Parse(f.fleet.DSN)
		require.NoError(t, err)
		u.User = url.UserPassword(user, password)
		q := u.Query()
		q.Set("search_path", "fleet")
		u.RawQuery = q.Encode()
		db, err := gorm.Open(postgres.Open(u.String()), &gorm.Config{Logger: logger.Discard})
		require.NoError(t, err)
		pool, err := db.DB()
		require.NoError(t, err)
		t.Cleanup(func() { pool.Close() })
		return db
	}
	ctx := t.Context()
	owner = login(name, f.Fleet.OwnerPassword)
	observer = login(role, pass)
	for range 2 {
		require.NoError(t, ApplyObserverGrants(ctx, owner, name))
		require.NoError(t, VerifyObserverDatabase(ctx, observer))
	}
	console := login(rdb.AreaRoleName(name, "fleet"), f.Fleet.RuntimePassword)
	require.True(t, ExactRelease(ctx, console, "fleet", schema.Migrations, RuntimeGrants()))
	require.Error(t, VerifyObserverDatabase(ctx, console))
	return owner, observer
}

func TestFleetPGObserverInventory(t *testing.T) {
	owner, observer := observerPools(t)
	require.NoError(t, owner.Exec(`INSERT INTO provider_clusters
		(id, project_id, registered_enrollment_uid, registration_generation, registration_state)
		VALUES ('east','a','uid','gen','active')`).Error)
	store := NewPostgresStore(observer)
	now := time.Now()
	poll := func(list *api.InstanceList) {
		now = now.Add(time.Second)
		require.NoError(t, store.ObserveInventory(t.Context(), "a", "east", "gen", "uid", now, verifiedEnrollment("uid"), list))
	}
	list := &api.InstanceList{Items: []api.Instance{{
		ObjectMeta: metav1.ObjectMeta{Name: "one", UID: "one-uid", Generation: 2},
	}}}
	poll(list)
	list.Items[0].Status.ObservedGeneration = 2
	poll(list)
	var updated, deleting, connected bool
	require.NoError(t, owner.Raw("SELECT status->>'observedGeneration' = '2', deleting FROM provider_instances").Row().Scan(&updated, &deleting))
	require.True(t, updated)
	require.False(t, deleting)
	poll(&api.InstanceList{})
	require.NoError(t, owner.Raw("SELECT deleting FROM provider_instances").Row().Scan(&deleting))
	require.True(t, deleting)
	poll(nil)
	require.NoError(t, owner.Raw("SELECT connected FROM provider_clusters").Row().Scan(&connected))
	require.False(t, connected)
	poll(&api.InstanceList{})
	require.NoError(t, store.EndInventory(t.Context(), "a", "east", "gen", "uid", now.Add(-time.Minute)))
	require.NoError(t, owner.Raw("SELECT connected FROM provider_clusters").Row().Scan(&connected))
	require.False(t, connected, "the ended credential left the cluster connected")
	require.Error(t, observer.Exec("UPDATE provider_instances SET adopted = true").Error)
}

func TestFleetPGObserverServingPool(t *testing.T) {
	owner, observer := observerPools(t)
	ctx := t.Context()
	require.Error(t, VerifyObserverDatabase(ctx, owner))
	var name string
	require.NoError(t, owner.Raw("SELECT current_database()").Row().Scan(&name))
	role := rdb.QuoteIdentifier(ObserverRole(name))
	require.NoError(t, owner.Exec("GRANT UPDATE (adopted) ON provider_instances TO "+role).Error)
	require.Error(t, VerifyObserverDatabase(ctx, observer))
	require.NoError(t, owner.Exec("REVOKE UPDATE (adopted) ON provider_instances FROM "+role).Error)
	require.NoError(t, VerifyObserverDatabase(ctx, observer))
	require.NoError(t, owner.Exec("REVOKE UPDATE (status) ON provider_instances FROM "+role).Error)
	require.Error(t, VerifyObserverDatabase(ctx, observer))
	require.NoError(t, ApplyObserverGrants(ctx, owner, name))
	require.NoError(t, owner.Exec("DELETE FROM "+rdb.QuoteIdentifier(rdb.MigrationTableName("fleet"))+" WHERE id = ?", schema.Migrations[0].ID).Error)
	require.Error(t, VerifyObserverDatabase(ctx, observer))
}
