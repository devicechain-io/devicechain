// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package provider

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-fleet/internal/pgtest"
	"github.com/devicechain-io/dc-fleet/schema"
	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestFleetPGRegistrationRace(t *testing.T) {
	db := pgtest.OpenArea(t, "fleet").Gorm
	for _, m := range schema.Migrations {
		if m.ID == "20270701000002" {
			break
		}
		require.NoError(t, m.Migrate(db))
	}
	ctx := t.Context()
	g := GrantOperator{DB: db, Project: "first", Operator: "operator", Binding: "plan", Issuer: "issuer"}
	require.NoError(t, g.Prepare(ctx, make([]byte, 32), false))
	require.NoError(t, g.Finalize(ctx, "admin", "inc1.original"))
	require.NoError(t, db.Exec("INSERT INTO provider_clusters(id,project_id,registered_enrollment_uid) VALUES ('east','first','uid')").Error)
	step := registrationStep(t)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return step.Migrate(tx) }))
	require.NoError(t, step.Migrate(db))
	results := make(chan error, 2)
	for _, q := range []RegistrationRequest{{"request-1", "east", "uid", "claim", ""}, {"request-2", "west", "uid", "add", ""}} {
		go func() {
			_, err := g.RegisterCluster(ctx, q)
			results <- err
		}()
	}
	first, second := <-results, <-results
	require.NotEqual(t, first == nil, second == nil)
	var r providerRegistration
	require.NoError(t, db.Take(&r).Error)
	require.NoError(t, g.ActivateCluster(ctx, r.RegistrationRequest, r.Generation))
	store := NewPostgresStore(db)
	poll := func(at time.Time) {
		require.NoError(t, store.ObserveInventory(ctx, g.Project, r.ClusterID, r.Generation, "uid", at, verifiedEnrollment("uid"), &dcv1beta1.InstanceList{}))
	}
	now := time.Now()
	poll(now)
	var connected bool
	require.NoError(t, db.Raw("SELECT connected FROM provider_clusters WHERE id = ?", r.ClusterID).Scan(&connected).Error)
	require.True(t, connected)
	_, err := g.RegisterCluster(ctx, RegistrationRequest{"remove-1", r.ClusterID, "uid", "remove", r.Generation})
	require.NoError(t, err)
	poll(now.Add(time.Hour))
	require.NoError(t, db.Raw("SELECT connected FROM provider_clusters WHERE id = ?", r.ClusterID).Scan(&connected).Error)
	require.False(t, connected)
}
