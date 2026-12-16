// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package admin

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// manyHolders is one holder more than one statement can bind: a single IN over the holders'
// ids is refused by PostgreSQL's driver at rdb.MaxBindParameters, and by SQLite well before.
const manyHolders = rdb.MaxBindParameters + 1

// cloneEachRow inserts n copies of the row of table selected by where, one per sequence
// number seq.n in 1..n, with the given columns set to SQL expressions over seq.n and every other
// column copied. Rows are written past the service on purpose: what is under test is the role
// edit, not tens of thousands of invitations.
func cloneEachRow(t *testing.T, db *gorm.DB, table, where string, n int, set map[string]string) {
	t.Helper()
	cols, err := db.WithContext(core.WithSystemContext(context.Background())).Migrator().ColumnTypes(table)
	require.NoError(t, err)
	var names, values []string
	for _, c := range cols {
		names = append(names, `"`+c.Name()+`"`)
		if expr, ok := set[c.Name()]; ok {
			values = append(values, expr)
		} else {
			values = append(values, `t."`+c.Name()+`"`)
		}
	}
	sqlDB, err := db.DB()
	require.NoError(t, err)
	seq := fmt.Sprintf("(WITH RECURSIVE s(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM s WHERE n < %d) SELECT n FROM s) seq", n)
	if db.Dialector.Name() == "postgres" {
		seq = fmt.Sprintf("(SELECT generate_series(1, %d) AS n) seq", n)
	}
	_, err = sqlDB.Exec(fmt.Sprintf(`INSERT INTO "%s" (%s) SELECT %s FROM "%s" t, %s WHERE %s`,
		table, strings.Join(names, ", "), strings.Join(values, ", "), table, seq, where))
	require.NoError(t, err)
}

// manyRoleHolders gives role token of tenant to holders identities, the first through the
// service and the rest as copies of it, and returns the first holder's email.
func (e *planeEnv) manyRoleHolders(t *testing.T, tenant, token string, holders int) string {
	t.Helper()
	ctx := context.Background()
	email := "holder-0@acme.example"
	e.member(t, email, tenant, []string{token})
	id, err := e.s.iam.IdentityByEmail(ctx, email)
	require.NoError(t, err)
	var mem iam.Membership
	require.NoError(t, e.db.WithContext(core.WithSystemContext(ctx)).Where("identity_id = ? AND tenant_id = ?", id.ID, tenant).Take(&mem).Error)
	maxOf := func(table string) (n uint) {
		sqlDB, err := e.db.DB()
		require.NoError(t, err)
		require.NoError(t, sqlDB.QueryRow(`SELECT COALESCE(MAX(id), 0) FROM "`+table+`"`).Scan(&n))
		return n
	}
	identities, memberships := maxOf("iam_identities"), maxOf("iam_memberships")
	n := holders - 1
	cloneEachRow(t, e.db, "iam_identities", fmt.Sprintf("t.id = %d", id.ID), n, map[string]string{
		"id":    fmt.Sprintf("%d + seq.n", identities),
		"email": "'holder-' || seq.n || '@acme.example'",
	})
	cloneEachRow(t, e.db, "iam_memberships", fmt.Sprintf("t.id = %d", mem.ID), n, map[string]string{
		"id":          fmt.Sprintf("%d + seq.n", memberships),
		"identity_id": fmt.Sprintf("%d + seq.n", identities),
	})
	cloneEachRow(t, e.db, "iam_membership_tenant_roles", fmt.Sprintf("t.membership_id = %d", mem.ID), n, map[string]string{
		"membership_id": fmt.Sprintf("%d + seq.n", memberships),
	})
	return email
}

// TestEditingTheAuthoritiesOfARoleWithMoreHoldersThanOneStatementCanBind: an edit that changes
// what a role grants locks every holder's identity, and a narrowing re-reads the holders and every
// membership of the tenant with their roles. Each was one IN over the whole set (the lock's own,
// and the one gorm builds to preload the roles), so past the driver's limit the edit failed.
func TestEditingTheAuthoritiesOfARoleWithMoreHoldersThanOneStatementCanBind(t *testing.T) {
	e := newPlaneEnv(t)
	e.member(t, "boss@acme.example", "acme", []string{iam.TenantAdminRoleToken})
	me := as("boss@acme.example", "acme", "*")
	_, err := e.s.CreateTenantRole(me, TenantRoleInput{Token: "tech", Authorities: []string{"command:write", "alarm:write"}})
	require.NoError(t, err)
	e.manyRoleHolders(t, "acme", "tech", manyHolders)

	holders, err := e.s.iam.MembershipsHoldingRole(context.Background(), mustRoleID(t, e, "tech"))
	require.NoError(t, err)
	require.Len(t, holders, manyHolders)
	require.Len(t, holders[len(holders)-1].TenantRoles, 1, "the last batch's holders carry their roles")

	// Narrowing: holders locked, re-read, and the whole tenant read for the last-admin rule.
	_, err = e.s.UpdateTenantRole(me, "tech", &RoleUpdateRequest{Authorities: graphql.OptionalStringListOf([]string{"command:write"})})
	require.NoError(t, err)
	// Widening: holders locked.
	_, err = e.s.UpdateTenantRole(me, "tech", &RoleUpdateRequest{Authorities: graphql.OptionalStringListOf([]string{"command:write", "alarm:write"})})
	require.NoError(t, err)
	r, err := e.s.iam.TenantOwnedRole(context.Background(), "acme", "tech")
	require.NoError(t, err)
	require.Equal(t, []string{"command:write", "alarm:write"}, r.Authorities)
}

// TestTheLastAdministratorRuleStillSeesEveryMembershipOfALargeTenant: the tenant's memberships
// are read in key batches now, and the rule must still be decided over all of them. ann is the
// tenant's only administrator, through a tenant role, among more viewers than one statement can
// bind: narrowing her role is refused. Once another administrator joins, in the last batch, the
// same narrowing goes through, which it would not if that batch were dropped.
func TestTheLastAdministratorRuleStillSeesEveryMembershipOfALargeTenant(t *testing.T) {
	e := newPlaneEnv(t)
	e.member(t, "boss@acme.example", "acme", []string{iam.TenantAdminRoleToken})
	boss := as("boss@acme.example", "acme", "*")
	_, err := e.s.CreateTenantRole(boss, TenantRoleInput{Token: "admins", Authorities: []string{"member:write", "member:read", "role:write"}})
	require.NoError(t, err)
	e.member(t, "ann@acme.example", "acme", []string{"admins"})
	_, err = e.s.SetMembershipRoles(context.Background(), "boss@acme.example", "acme", []string{iam.ViewerRoleToken})
	require.NoError(t, err)
	e.manyRoleHolders(t, "acme", iam.ViewerRoleToken, manyHolders)

	ann := as("ann@acme.example", "acme", "member:write", "member:read", "role:write")
	narrow := &RoleUpdateRequest{Authorities: graphql.OptionalStringListOf([]string{"member:read", "role:write"})}
	_, err = e.s.UpdateTenantRole(ann, "admins", narrow)
	require.Equal(t, CodeLastAdmin, refusalCode(err), "the only administrator's role was narrowed away: %v", err)

	e.member(t, "zed@acme.example", "acme", []string{iam.TenantAdminRoleToken})
	_, err = e.s.UpdateTenantRole(ann, "admins", narrow)
	require.NoError(t, err, "an administrator in the last batch was not seen")
}

func mustRoleID(t *testing.T, e *planeEnv, token string) uint {
	t.Helper()
	r, err := e.s.iam.TenantOwnedRole(context.Background(), "acme", token)
	require.NoError(t, err)
	return r.ID
}

func TestNarrowingRefusesAHolderAddedAfterTheIdentityLocks(t *testing.T) {
	e := newPlaneEnv(t)
	e.member(t, "boss@acme.example", "acme", []string{iam.TenantAdminRoleToken})
	boss := as("boss@acme.example", "acme", "*")
	r, err := e.s.CreateTenantRole(boss, TenantRoleInput{Token: "admins", Authorities: []string{"member:write", "member:read"}})
	require.NoError(t, err)
	e.member(t, "ann@acme.example", "acme", []string{"admins"})
	e.member(t, "new@acme.example", "acme", nil)
	ctx := context.Background()
	id, err := e.s.iam.IdentityByEmail(ctx, "new@acme.example")
	require.NoError(t, err)
	mem, err := e.s.iam.MembershipByIdentityTenant(ctx, id.ID, "acme")
	require.NoError(t, err)

	// Simulate an operator's grant becoming visible at the tenant-wide read.
	// SQLite runs the injection on the same connection, so it rolls back too.
	injected := false
	const hook = "test:grant-before-tenant-read"
	require.NoError(t, e.db.Callback().Query().Before("gorm:query").Register(hook, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*[]iam.Membership); !ok || injected ||
			len(tx.Statement.Selects) != 1 || tx.Statement.Selects[0] != "id" {
			return
		}
		injected = true
		_, err := tx.Statement.ConnPool.ExecContext(tx.Statement.Context,
			"INSERT INTO iam_membership_tenant_roles (membership_id, role_id) VALUES (?, ?)", mem.ID, r.ID)
		tx.AddError(err)
	}))
	narrow := &RoleUpdateRequest{Authorities: graphql.OptionalStringListOf([]string{"member:read"})}
	_, err = e.s.UpdateTenantRole(boss, "admins", narrow)
	require.NoError(t, e.db.Callback().Query().Remove(hook))
	require.True(t, injected)
	require.ErrorIs(t, err, iam.ErrRoleConflict)
	stored, err := e.s.iam.TenantOwnedRole(ctx, "acme", "admins")
	require.NoError(t, err)
	require.Equal(t, r.Authorities, stored.Authorities)

	// On retry both holders are locked and boss remains an independent admin.
	_, err = e.s.SetMembershipRoles(ctx, id.Email, "acme", []string{"admins"})
	require.NoError(t, err)
	updated, err := e.s.UpdateTenantRole(boss, "admins", narrow)
	require.NoError(t, err)
	require.Equal(t, []string{"member:read"}, updated.Authorities)
}
