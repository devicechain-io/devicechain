// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"slices"
	"testing"

	"github.com/devicechain-io/dc-fleet/schema"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func grantFixture(t *testing.T) GrantOperator {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	for _, sql := range []string{
		"CREATE TABLE provider_projects(id text PRIMARY KEY)",
		"CREATE TABLE provider_adoption_keys(project_id text,key_hash blob PRIMARY KEY)",
		"CREATE TABLE provider_project_grants(project_id text,issuer text,subject text,incarnation text,permission text,PRIMARY KEY(project_id,issuer,subject,incarnation,permission))",
	} {
		require.NoError(t, db.Exec(sql).Error)
	}
	for _, m := range schema.Migrations {
		if m.ID == "20270406000001" {
			require.NoError(t, m.Migrate(db))
			require.NoError(t, m.Migrate(db))
		}
	}
	g := GrantOperator{DB: db, Project: "first", Operator: "operator", Binding: "plan", Issuer: "https://um.example.org", ExternalIssuer: "https://external.example.org", ExternalClient: "console"}
	require.NoError(t, g.Prepare(t.Context(), make([]byte, 32), false))
	require.NoError(t, g.Prepare(t.Context(), make([]byte, 32), true))
	return g
}

func TestFirstAdministratorGetsExactlyFourPermissions(t *testing.T) {
	all := grantable
	t.Cleanup(func() { grantable = all })
	grantable = append(slices.Clone(all), "operations:approve")
	g := grantFixture(t)
	require.NoError(t, g.Finalize(t.Context(), "admin@example.org", "inc1.original"))
	var got []string
	require.NoError(t, g.DB.Table("provider_project_grants").Pluck("permission", &got).Error)
	require.ElementsMatch(t, []string{"inventory:read", "adoption:plan", "adoption:accept", "usage:read"}, got)
}

func TestProviderReceiptAndRecreation(t *testing.T) {
	ctx := t.Context()
	g := grantFixture(t)
	a := Actor{Issuer: g.Issuer, Subject: "admin@example.org", Incarnation: auth.IdentityIncarnation("original")}
	store := NewPostgresStore(g.DB)
	authorized := func(a Actor, permission string, want bool) {
		ok, err := store.Authorized(ctx, g.Project, a, permission)
		require.NoError(t, err)
		require.Equal(t, want, ok)
	}
	require.NoError(t, g.DB.Exec("CREATE TRIGGER interrupt BEFORE INSERT ON provider_bootstraps BEGIN SELECT RAISE(ABORT,'interrupted'); END").Error)
	require.Error(t, g.Finalize(ctx, a.Subject, a.Incarnation))
	authorized(a, PermissionRead, false)
	require.NoError(t, g.DB.Exec("DROP TRIGGER interrupt").Error)
	require.NoError(t, g.Finalize(ctx, a.Subject, a.Incarnation))
	authorized(a, PermissionRead, true)
	recreated := a
	recreated.Incarnation = auth.IdentityIncarnation("recreated")
	authorized(recreated, PermissionRead, false)
	require.NoError(t, g.Change(ctx, "r1", "revoke", a.Issuer, a.Subject, a.Incarnation, PermissionRead))
	require.NoError(t, g.Finalize(ctx, a.Subject, a.Incarnation))
	authorized(a, PermissionRead, false)
	authorized(a, PermissionPlan, true)
	authorized(a, PermissionAccept, true)
	require.Error(t, g.Change(ctx, "r2", "grant", a.Issuer, a.Subject, a.Incarnation, "*"))
	external := Actor{Issuer: g.ExternalIssuer, Subject: a.Subject, Incarnation: "oidc1.console"}
	authorized(external, PermissionPlan, false)
	require.NoError(t, g.Change(ctx, "r3", "grant", external.Issuer, a.Subject, "", PermissionPlan))
	authorized(external, PermissionPlan, true)
	authorized(external, PermissionAccept, false)
	require.NoError(t, g.Change(ctx, "r4", "revoke", external.Issuer, a.Subject, "", PermissionPlan))
	require.Error(t, g.Change(ctx, "r3", "grant", external.Issuer, a.Subject, "", PermissionPlan))
	authorized(external, PermissionPlan, false)
}

func TestRestoreRequiresPreparedProjectAndVerifier(t *testing.T) {
	g := grantFixture(t)
	ctx := t.Context()
	key := make([]byte, 32)
	restore := func() error { return g.Restore(ctx, "recovery", "new-cluster", key) }
	key[0] = 1
	require.Error(t, restore())
	key[0] = 0
	g.Project = "other"
	require.Error(t, restore())
	g.Project = "first"
	require.NoError(t, restore(), "prepared, no finalization receipt")
	require.NoError(t, restore())
	require.NoError(t, g.Finalize(ctx, "first@example.org", "fresh"))
	g.Binding = "foreign"
	require.Error(t, restore())
	g.Binding = "plan"
	key[0] = 1
	require.Error(t, restore(), "even on replay")
	key[0] = 0
	require.NoError(t, g.DB.Exec("DELETE FROM provider_adoption_keys").Error)
	require.Error(t, restore())
	require.NoError(t, g.DB.Exec("DELETE FROM provider_projects").Error)
	require.Error(t, restore(), "never prepare an empty backup")
}

func TestRestoreExternalReview(t *testing.T) {
	ctx := t.Context()
	g := grantFixture(t)
	require.NoError(t, g.Finalize(ctx, "admin", "inc1.original"))
	a := Actor{Issuer: g.ExternalIssuer, Subject: "person", Incarnation: "oidc1.console"}
	change := func(req, op, perm string) error {
		return g.Change(ctx, req, op, a.Issuer, a.Subject, "", perm)
	}
	check := func(perm string, expected bool) {
		ok, err := NewPostgresStore(g.DB).Authorized(ctx, g.Project, a, perm)
		require.NoError(t, err)
		require.Equal(t, expected, ok)
	}
	require.NoError(t, change("read", "grant", PermissionRead))
	require.NoError(t, change("plan", "grant", PermissionPlan))
	check(PermissionRead, true)
	restore := func() error { return g.Restore(ctx, "restore", "fresh", make([]byte, 32)) }
	require.NoError(t, restore())
	check(PermissionRead, false)
	check(PermissionPlan, false)
	require.Error(t, change("bypass", "grant", PermissionRead))
	require.Error(t, change("wrong", "regrant", PermissionAccept))
	require.Error(t, change("read", "regrant", PermissionRead))
	check(PermissionRead, false)
	require.NoError(t, change("review", "regrant", PermissionRead))
	var action providerGrantAction
	require.NoError(t, g.DB.Where("request = ?", "review").Take(&action).Error)
	require.Equal(t, "regrant", action.Operation)
	require.Equal(t, g.Operator, action.Operator)
	require.Equal(t, a.Incarnation, action.Incarnation)
	require.Equal(t, a.Subject, action.Subject)
	require.Equal(t, PermissionRead, action.Permission)
	require.NoError(t, restore())
	check(PermissionRead, true)
	check(PermissionPlan, false)
	require.Error(t, g.Restore(ctx, "restore", "another", make([]byte, 32)))
	require.NoError(t, change("remove", "revoke", PermissionRead))
	require.Error(t, change("again", "regrant", PermissionRead))
	check(PermissionRead, false)
}

func TestPlacementInsertGrants(t *testing.T) {
	for _, g := range RuntimeGrants() {
		if g.Table == "provider_placements" {
			require.Equal(t, []rdb.Priv{rdb.PrivSelect}, g.Privs)
			require.ElementsMatch(t, []string{
				"project_id", "id", "token", "pending", "request_id", "instance_id", "name", "tier",
				"pinned_https", "pinned_mqtt", "cluster_id", "enrollment_uid", "instance_name", "instance_uid",
				"https", "mqtt", "registered_at", "registered_by",
			}, g.Columns[rdb.PrivInsert])
			return
		}
	}
	t.Fatal("missing placement grants")
}

func TestProviderRuntimeCannotGrant(t *testing.T) {
	grants := RuntimeGrants()
	require.NoError(t, rdb.ValidateManifest("fleet", grants))
	for _, g := range grants {
		require.NotContains(t, []string{"provider_bootstraps", "provider_grant_actions", "provider_quarantines"}, g.Table)
		if g.Table == "provider_project_grants" {
			require.Equal(t, []rdb.Priv{rdb.PrivSelect}, g.Privs)
			require.Equal(t, map[rdb.Priv][]string{rdb.PrivUpdate: {"adoption_lock"}}, g.Columns)
		}
	}
}

func TestProviderRestoreLeaseRollback(t *testing.T) {
	g := grantFixture(t)
	g.BeforeCommit = func(context.Context) error { return context.Canceled }
	restore := func() error { return g.Restore(t.Context(), "restore", "fresh", make([]byte, 32)) }
	require.ErrorIs(t, restore(), context.Canceled)
	var count int64
	require.NoError(t, g.DB.Model(&providerGrantAction{}).Where("request = ?", "restore").Count(&count).Error)
	require.Zero(t, count)
	g.BeforeCommit = nil
	require.NoError(t, restore())
}

func TestProviderPrepareLeaseRollback(t *testing.T) {
	g := grantFixture(t)
	require.NoError(t, g.DB.Exec("DELETE FROM provider_adoption_keys").Error)
	require.NoError(t, g.DB.Exec("DELETE FROM provider_projects").Error)
	g.BeforePrepareCommit = func(context.Context) error { return context.Canceled }
	require.ErrorIs(t, g.Prepare(t.Context(), make([]byte, 32), false), context.Canceled)
	g.BeforePrepareCommit = nil
	require.NoError(t, g.Prepare(t.Context(), make([]byte, 32), false))
}

// A database reverted to a snapshot from before the restore has the right
// project, verifier and receipt, but not the restore that quarantined its
// external grants. Publication must see the difference.
func TestRestoredRequiresTheMatchingRestoreAction(t *testing.T) {
	ctx := t.Context()
	g := grantFixture(t)
	// A restore may run before the original install was finalized.
	require.NoError(t, g.Restore(ctx, "early", "fresh", make([]byte, 32)))
	require.NoError(t, g.Restored(ctx, "early", "fresh"))
	g = grantFixture(t)
	require.NoError(t, g.Finalize(ctx, "admin", "inc1.original"))
	require.ErrorIs(t, g.Restored(ctx, "restore", "fresh"), errGrant)
	require.NoError(t, g.Restore(ctx, "restore", "fresh", make([]byte, 32)))
	require.NoError(t, g.Restored(ctx, "restore", "fresh"))
	require.ErrorIs(t, g.Restored(ctx, "restore", "another"), errGrant)
	require.ErrorIs(t, g.Restored(ctx, "other", "fresh"), errGrant)
	require.ErrorIs(t, (GrantOperator{DB: g.DB, Project: "second", Binding: g.Binding}).Restored(ctx, "restore", "fresh"), errGrant)
	require.ErrorIs(t, (GrantOperator{DB: g.DB, Project: g.Project, Binding: "other"}).Restored(ctx, "restore", "fresh"), errGrant)
	require.NoError(t, g.DB.Exec("DELETE FROM provider_grant_actions WHERE request = ?", "restore").Error)
	require.ErrorIs(t, g.Restored(ctx, "restore", "fresh"), errGrant)
}
