// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rolloutfence"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

// canSet reports whether the provisioner may SET ROLE to role.
func canSet(t *testing.T, p *pgx.Conn, role string) bool {
	t.Helper()
	var ok bool
	require.NoError(t, p.QueryRow(context.Background(), "SELECT pg_has_role($1, 'SET')", role).Scan(&ok))
	return ok
}

// newFenceOwner makes the instance's rollout fence owner as the provisioner does, a NOLOGIN role,
// and removes it at the end if the test did not. The tests' area list is the catalog's own, so the
// owner is named there by production code alone: a destroy that forgot it must leave it behind.
func newFenceOwner(t *testing.T, p *pgx.Conn, instance string) string {
	t.Helper()
	owner := areaRoleName(instance, rolloutfence.OwnerRoleKey)
	_, err := p.Exec(t.Context(), "CREATE ROLE "+pgx.Identifier{owner}.Sanitize()+" NOLOGIN")
	require.NoError(t, err)
	su, _ := superuserConn(t)
	t.Cleanup(func() { _, _ = su.Exec(context.Background(), "DROP ROLE IF EXISTS "+pgx.Identifier{owner}.Sanitize()) })
	return owner
}

// 🔴 DESTROY DROPS THE ROLLOUT FENCE OWNER, A NOLOGIN ROLE WITH NO SESSIONS, AND NEVER ENABLES
// SET ON IT TO DO SO. Negative control: skip the owner in the area-login names and it survives.
func TestInstanceDatabaseDestroyDropsFenceOwner(t *testing.T) {
	ctx := t.Context()
	p, _ := withProvisionerAndAreaLogins(t, map[string][]string{"fo-a": nil})
	q := pgxSession{p}
	require.NoError(t, ensureInstanceDatabase(ctx, q, "fo-a", "pw", testAdmission))
	owner := newFenceOwner(t, p, "fo-a")
	require.NoError(t, endAreaLoginSessions(ctx, q, "fo-a"))
	require.False(t, canSet(t, p, owner), "ending sessions enabled SET on the private owner")
	require.NoError(t, dropInstanceDatabase(ctx, q, "fo-a"))
	require.False(t, roleExists(t, q, owner))
}

// 🔴 A DESTROY RESUMED AFTER THE DATABASE WENT STILL DROPS THE FENCE OWNER, THE AREA LOGIN AND THE
// INSTANCE'S LOGIN. Negative control: return once the store reads absent and all three remain.
func TestInstanceDatabaseDestroyFinishesWhenTheDatabaseIsAlreadyGone(t *testing.T) {
	ctx := t.Context()
	p, _ := withProvisionerAndAreaLogins(t, map[string][]string{"fg-a": {"x"}})
	q := pgxSession{p}
	require.NoError(t, ensureInstanceDatabaseAndAreaLogins(ctx, q, "fg-a", "pw", testAdmission, []areaLogin{{Area: "x", Password: "pw-x", Limit: 5}}))
	owner := newFenceOwner(t, p, "fg-a")
	su, _ := superuserConn(t)
	_, err := su.Exec(ctx, `DROP DATABASE "fg-a" WITH (FORCE)`)
	require.NoError(t, err)
	require.NoError(t, dropInstanceDatabase(ctx, q, "fg-a"))
	for _, r := range []string{"fg-a", areaRoleName("fg-a", "x"), owner} {
		require.False(t, roleExists(t, q, r), "the resumed destroy left role %q", r)
	}
}

// 🔴 A SESSION STILL STARTING UP IS NOT LISTED IN pg_stat_activity, SO NO CLEAN-UP CAN END IT. The
// drop must wait, not report success; leave the database and every role alone with no SET on
// the owner; and once the session is up it must finish the clean-up (or a retry must).
// The login is held by the catalog read an unusual client encoding makes before it is listed.
// Negative control: let the drop return nil without dropping and the early-return check fails.
func TestInstanceDatabaseDestroyWaitsForASessionStillStarting(t *testing.T) {
	ctx := t.Context()
	p, base := withProvisionerAndAreaLogins(t, map[string][]string{"fs-a": {"x"}})
	q := pgxSession{p}
	su, _ := superuserConn(t)
	require.NoError(t, ensureInstanceDatabaseAndAreaLogins(ctx, q, "fs-a", "pw", testAdmission, []areaLogin{{Area: "x", Password: "pw-x", Limit: 5}}))
	owner := newFenceOwner(t, p, "fs-a")

	// The lock is taken inside the instance's database: the starting login reads that catalog.
	u := *base
	u.Path = "/fs-a"
	holder, err := pgx.Connect(ctx, u.String())
	require.NoError(t, err)
	t.Cleanup(func() { holder.Close(context.Background()) })
	tx, err := holder.Begin(ctx)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, "LOCK TABLE pg_catalog.pg_conversion IN ACCESS EXCLUSIVE MODE")
	require.NoError(t, err)
	cfg := holder.Config().Copy()
	cfg.User, cfg.Password = areaRoleName("fs-a", "x"), "pw-x"
	cfg.RuntimeParams["client_encoding"] = "LATIN1"
	up := make(chan bool, 1)
	go func() {
		c, err := pgx.ConnectConfig(ctx, cfg)
		if err == nil {
			c.Close(context.Background())
		}
		// The waiting drop may end the session the moment it is listed (admin shutdown): that is still a login that came up.
		up <- err == nil || rdb.IsServerUnavailable(err)
	}()
	require.Eventually(t, func() bool {
		var waiting bool
		return p.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_locks WHERE relation = 'pg_conversion'::regclass
			AND NOT granted AND pid NOT IN (SELECT pid FROM pg_stat_activity))`).Scan(&waiting) == nil && waiting
	}, 10*time.Second, 20*time.Millisecond, "no login is held starting up, so this case proves nothing")

	// The drop waits for the starting session, and nothing may call that done while it does.
	done := make(chan error, 1)
	go func() { done <- dropInstanceDatabase(ctx, q, "fs-a") }()
	select {
	case err := <-done:
		t.Fatalf("the drop returned (%v) while a session was still starting", err)
	case <-time.After(2 * time.Second):
	}
	var left, setOK bool
	require.NoError(t, su.QueryRow(ctx, `select exists(select 1 from pg_database where datname = 'fs-a')
		and exists(select 1 from pg_roles where rolname = $1)`, owner).Scan(&left))
	require.True(t, left, "a drop that has not finished removed the database or the owner")
	require.NoError(t, su.QueryRow(ctx, `select exists(select 1 from pg_auth_members m join pg_roles r on r.oid = m.roleid
		where r.rolname = $1 and m.set_option)`, owner).Scan(&setOK))
	require.False(t, setOK, "the waiting drop enabled SET on the private owner")

	require.NoError(t, tx.Rollback(ctx))
	require.NoError(t, holder.Close(ctx))
	require.True(t, <-up, "the held login never came up")
	// Released, the waiting drop ends the session and finishes; if it gave up instead, a retry must.
	select {
	case err := <-done:
		if err != nil {
			require.NoError(t, dropInstanceDatabase(ctx, q, "fs-a"), "the retry after %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the drop never finished after the session started")
	}
	for _, r := range []string{"fs-a", areaRoleName("fs-a", "x"), owner} {
		require.False(t, roleExists(t, q, r), "the retry left role %q", r)
	}
}
