// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-fleet/schema"
	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
)

func registrationStep(t *testing.T) *gormigrate.Migration {
	t.Helper()
	for _, step := range schema.Migrations {
		if step.ID == "20270701000002" {
			return step
		}
	}
	t.Fatal("missing registration migration")
	return nil
}

func registrationFixture(t *testing.T) (GrantOperator, RegistrationRequest) {
	t.Helper()
	g := grantFixture(t)
	require.NoError(t, g.DB.Exec(`CREATE TABLE provider_clusters(id text PRIMARY KEY, project_id text,
		registered_enrollment_uid text, connected bool DEFAULT false, enrollment_verified bool DEFAULT false,
		current_enrollment_uid text DEFAULT '', checked_at datetime, executor text)`).Error)
	require.NoError(t, g.DB.Exec("INSERT INTO provider_clusters(id,project_id,registered_enrollment_uid,connected) VALUES ('east','first','uid',true)").Error)
	step := registrationStep(t)
	require.NoError(t, step.Migrate(g.DB))
	require.NoError(t, step.Migrate(g.DB))
	return g, RegistrationRequest{Request: "register-1", ClusterID: "east", EnrollmentUID: "uid", Operation: "claim"}
}

func TestRegistrationExactClaim(t *testing.T) {
	g, q := registrationFixture(t)
	ctx := t.Context()
	_, err := g.RegisterCluster(ctx, q)
	require.Error(t, err)
	require.NoError(t, g.Finalize(ctx, "admin", "inc1.original"))
	for _, field := range []*string{&q.EnrollmentUID, &q.Operation, &g.Binding} {
		old := *field
		*field = "other"
		_, err := g.RegisterCluster(ctx, q)
		require.Error(t, err)
		*field = old
	}
	q.Operation = "add"
	_, err = g.RegisterCluster(ctx, q)
	require.Error(t, err)
	q.Operation = "claim"
	g.BeforeCommit = func(context.Context) error { return context.Canceled }
	_, err = g.RegisterCluster(ctx, q)
	require.ErrorIs(t, err, context.Canceled)
	g.BeforeCommit = nil
	var connected bool
	require.NoError(t, g.DB.Raw("SELECT connected FROM provider_clusters").Scan(&connected).Error)
	require.True(t, connected)
	r, err := g.RegisterCluster(ctx, q)
	require.NoError(t, err)
	require.Equal(t, "preparing", r.State)
	require.NotEmpty(t, r.Generation)
	for _, field := range []*string{&q.EnrollmentUID, &q.ClusterID, &q.Operation, &g.Operator} {
		old := *field
		*field = "changed"
		_, err = g.RegisterCluster(ctx, q)
		require.Error(t, err)
		*field = old
	}
}

func TestRegistrationRefusesBlindUpsert(t *testing.T) {
	g, q := registrationFixture(t)
	ctx := t.Context()
	require.NoError(t, g.Finalize(ctx, "admin", "inc1.original"))
	require.NoError(t, g.DB.Exec("UPDATE provider_clusters SET project_id = 'other'").Error)
	_, err := g.RegisterCluster(ctx, q)
	require.Error(t, err)
	q.Operation = "add"
	_, err = g.RegisterCluster(ctx, q)
	require.Error(t, err)
	var project string
	require.NoError(t, g.DB.Raw("SELECT project_id FROM provider_clusters").Scan(&project).Error)
	require.Equal(t, "other", project)
}

func TestRegistrationAddRequiresClaim(t *testing.T) {
	g, q := registrationFixture(t)
	ctx := t.Context()
	require.NoError(t, g.Finalize(ctx, "admin", "inc1.original"))
	require.NoError(t, g.DB.Exec("UPDATE provider_clusters SET project_id = 'other'").Error)
	q.Operation, q.ClusterID = "add", "west"
	_, err := g.RegisterCluster(ctx, q)
	require.ErrorIs(t, err, ErrRegistration)

	// A refused request can retry once the legacy owner claims and removes.
	require.NoError(t, g.DB.Exec("UPDATE provider_clusters SET project_id = 'first'").Error)
	r, err := g.RegisterCluster(ctx, RegistrationRequest{"claim-01", "east", "uid", "claim", ""})
	require.NoError(t, err)
	_, err = g.RegisterCluster(ctx, RegistrationRequest{"remove-1", "east", "uid", "remove", r.Generation})
	require.NoError(t, err)
	_, err = g.RegisterCluster(ctx, q)
	require.NoError(t, err)
}

func TestRegistrationReAddRequiresClaim(t *testing.T) {
	g, q := registrationFixture(t)
	ctx := t.Context()
	require.NoError(t, g.Finalize(ctx, "admin", "inc1.original"))
	require.NoError(t, g.DB.Exec(`INSERT INTO provider_clusters(id,project_id,registered_enrollment_uid,registration_state,registration_generation)
		VALUES ('west','first','uid','removed','old')`).Error)
	q.Operation, q.ClusterID = "add", "west"
	_, err := g.RegisterCluster(ctx, q)
	require.ErrorIs(t, err, ErrRegistration)
}

func TestRegistrationReplayAfterRemoval(t *testing.T) {
	g, q := registrationFixture(t)
	ctx := t.Context()
	require.NoError(t, g.Finalize(ctx, "admin", "inc1.original"))
	r, err := g.RegisterCluster(ctx, q)
	require.NoError(t, err)
	require.NoError(t, g.ActivateCluster(ctx, q, r.Generation))
	active, err := g.RegisterCluster(ctx, q)
	require.NoError(t, err)
	require.Equal(t, "active", active.State)
	remove := RegistrationRequest{"remove-1", "east", "uid", "remove", r.Generation}
	removed, err := g.RegisterCluster(ctx, remove)
	require.NoError(t, err)
	require.NotEqual(t, r.Generation, removed.Generation)
	again, err := g.RegisterCluster(ctx, q)
	require.NoError(t, err)
	require.Equal(t, active, again)
	require.Error(t, g.ActivateCluster(ctx, q, r.Generation))
	replay, err := g.RegisterCluster(ctx, remove)
	require.NoError(t, err)
	require.Equal(t, removed, replay)
	var state string
	require.NoError(t, g.DB.Raw("SELECT registration_state FROM provider_clusters").Scan(&state).Error)
	require.Equal(t, "removed", state)
}

func TestRegistrationRenewalFencesRemoval(t *testing.T) {
	g, q := registrationFixture(t)
	ctx := t.Context()
	require.NoError(t, g.Finalize(ctx, "admin", "inc1.original"))
	r, err := g.RegisterCluster(ctx, q)
	require.NoError(t, err)
	require.NoError(t, g.ActivateCluster(ctx, q, r.Generation))
	q.Request, q.Operation = "register-2", "add"
	same, err := g.RegisterCluster(ctx, q)
	require.NoError(t, err)
	require.Equal(t, r.Generation, same.Generation)
	q.Request, q.Operation, q.ExpectedGeneration = "renew-01", "renew", r.Generation
	next, err := g.RegisterCluster(ctx, q)
	require.NoError(t, err)
	require.NotEqual(t, r.Generation, next.Generation)
	require.NoError(t, g.ActivateCluster(ctx, q, next.Generation))
	q.Request, q.Operation = "remove-1", "remove"
	_, err = g.RegisterCluster(ctx, q)
	require.ErrorIs(t, err, ErrRegistration)
}

func TestRegistrationLateObservation(t *testing.T) {
	g, q := registrationFixture(t)
	ctx := t.Context()
	require.NoError(t, g.Finalize(ctx, "admin", "inc1.original"))
	s := NewPostgresStore(g.DB)
	now := time.Now().UTC()
	poll := func(generation string) {
		now = now.Add(time.Second)
		require.NoError(t, s.ObserveInventory(ctx, g.Project, q.ClusterID, generation, "uid", now, nil, &dcv1beta1.InstanceList{}))
	}
	check := func(want bool) {
		var connected bool
		require.NoError(t, g.DB.Raw("SELECT connected FROM provider_clusters").Scan(&connected).Error)
		require.Equal(t, want, connected)
	}
	require.NoError(t, s.Observe(ctx, g.Project, q.ClusterID, now, nil, nil))
	check(false)
	r, err := g.RegisterCluster(ctx, q)
	require.NoError(t, err)
	poll(r.Generation)
	check(false)
	require.NoError(t, g.ActivateCluster(ctx, q, r.Generation))
	poll(r.Generation)
	check(true)
	remove := RegistrationRequest{"remove-1", "east", "uid", "remove", r.Generation}
	_, err = g.RegisterCluster(ctx, remove)
	require.NoError(t, err)
	poll(r.Generation)
	check(false)
	q.Operation, q.Request = "add", "register-2"
	next, err := g.RegisterCluster(ctx, q)
	require.NoError(t, err)
	require.NoError(t, g.ActivateCluster(ctx, q, next.Generation))
	require.NoError(t, s.Observe(ctx, g.Project, q.ClusterID, now, nil, &dcv1beta1.InstanceList{}))
	poll(r.Generation)
	check(false)
	poll(next.Generation)
	check(true)
}

func TestInventoryFencesLateWorker(t *testing.T) {
	g, q := registrationFixture(t)
	ctx := t.Context()
	require.NoError(t, g.Finalize(ctx, "admin", "inc1.original"))
	old, err := g.RegisterCluster(ctx, q)
	require.NoError(t, err)
	require.NoError(t, g.ActivateCluster(ctx, q, old.Generation))
	q.Request, q.Operation, q.ExpectedGeneration = "renew-01", "renew", old.Generation
	next, err := g.RegisterCluster(ctx, q)
	require.NoError(t, err)
	require.NoError(t, g.ActivateCluster(ctx, q, next.Generation))
	s := NewPostgresStore(g.DB)
	now := time.Now()
	require.NoError(t, s.ObserveInventory(ctx, g.Project, q.ClusterID, next.Generation, "uid", now, nil, &dcv1beta1.InstanceList{}))
	require.NoError(t, s.ObserveInventory(ctx, g.Project, q.ClusterID, old.Generation, "uid", now.Add(time.Hour), nil, nil))
	var connected bool
	require.NoError(t, g.DB.Raw("SELECT connected FROM provider_clusters").Scan(&connected).Error)
	require.True(t, connected)
}
