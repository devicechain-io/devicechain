// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// SCIM tokens against the writers they race, on a REAL PostgreSQL: SQLite drops the row locks
// that hold the limit of two live tokens and that make a revocation final.
//
//	DC_IT_PGHOST=127.0.0.1 DC_IT_PGPORT=$PORT go test -tags "integration claims_dormant" -count=1 -run ScimPg ./iam/ -v
package iam

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func (f *samlPg) directory(t *testing.T, c *IdpConnection) *ScimDirectory {
	t.Helper()
	if c.Protocol == IdpProtocolSaml {
		allowScimSaml(t, f.s, c.ID, "acme")
	}
	d, err := f.s.CreateScimDirectory(context.Background(), c.ID)
	require.NoError(t, err)
	return d
}

func (f *samlPg) issue(d *ScimDirectory) (uint, string, error) {
	return f.s.IssueScimToken(context.Background(), f.sec, d.ID, time.Hour, "op")
}

// hold runs fn in a transaction that stays open until the returned function is called.
func (f *samlPg) hold(t *testing.T, fn func(tx *Store) error) (commit func() error) {
	t.Helper()
	held, release := make(chan struct{}), make(chan struct{})
	done := async(func() error {
		return f.s.InTransaction(context.Background(), func(tx *Store) error {
			err := fn(tx)
			close(held)
			<-release
			return err
		})
	})
	<-held
	return func() error { close(release); return receive(t, done) }
}

// The first tokens of two directories also race to create the one key all digests use.
func TestScimPgIssuersTogetherLeaveTwoLiveTokens(t *testing.T) {
	f := newSamlPg(t)
	other := f.connection("other-saml")
	require.NoError(t, f.create(context.Background(), other))
	type issued struct {
		raw string
		err error
	}
	directories := []*ScimDirectory{f.directory(t, f.conn), f.directory(t, other)}
	start, results := make(chan struct{}), make([]chan issued, len(directories))
	const issuers = 3
	for i, d := range directories {
		results[i] = make(chan issued, issuers)
		for range issuers {
			go func() {
				<-start
				_, raw, err := f.issue(d)
				results[i] <- issued{raw, err}
			}()
		}
	}
	close(start)
	for i, d := range directories {
		live := 0
		for range issuers {
			got := <-results[i]
			if got.err != nil {
				require.ErrorIs(t, got.err, ErrScimDenied)
				continue
			}
			live++
			admitted, err := f.s.AuthenticateScim(context.Background(), f.sec, got.raw)
			require.NoError(t, err, "a token that was handed out does not work")
			require.Equal(t, d.ID, admitted.ID)
		}
		require.Equal(t, 2, live)
	}
	require.EqualValues(t, 4, count(t, f.s, &ScimToken{}))
	// A directory no database could hold is refused like any other that is not there.
	_, err := f.s.AuthenticateScim(context.Background(), f.sec, "18446744073709551615."+strings.Repeat("A", 43))
	require.ErrorIs(t, err, ErrScimDenied)
}

// The same where the database's default is repeatable read: an issuer that waited must not count
// what was there before it waited.
func TestScimPgIssuersTogetherUnderRepeatableRead(t *testing.T) {
	ctx := context.Background()
	f := newSamlPg(t)
	d := f.directory(t, f.conn)
	_, _, err := f.issue(d)
	require.NoError(t, err)
	require.NoError(t, f.db.Exec(`DO $$ BEGIN EXECUTE format('ALTER DATABASE %I SET default_transaction_isolation = %L', current_database(), 'repeatable read'); END $$`).Error)
	pool, err := f.db.DB()
	require.NoError(t, err)
	pool.SetMaxIdleConns(0) // the default reaches new sessions only
	var level string
	require.NoError(t, f.db.Raw("SHOW transaction_isolation").Scan(&level).Error)
	require.Equal(t, "repeatable read", level)

	commit := f.hold(t, func(tx *Store) error { _, err := tx.lockScimDirectory(ctx, d.ID, "UPDATE"); return err })
	issue := func() error { _, _, err := f.issue(d); return err }
	first, second := async(issue), async(issue)
	requireWaiting(t, first, "the first issuer")
	requireWaiting(t, second, "the second issuer")
	require.NoError(t, commit())
	one, two := receive(t, first), receive(t, second)
	if one != nil {
		one, two = two, one
	}
	require.NoError(t, one)
	require.ErrorIs(t, two, ErrScimTokenLimit)
	require.EqualValues(t, 2, count(t, f.s, &ScimToken{}))
}

// A revocation that has returned is final: a write admitted before it has committed, and one
// that comes after it is refused.
func TestScimPgRevokeAgainstAnAdmittedWrite(t *testing.T) {
	ctx := context.Background()
	setup := func(t *testing.T) (f *samlPg, d *ScimDirectory, id uint, raw string) {
		t.Helper()
		f = newSamlPg(t)
		d = f.directory(t, f.conn)
		id, raw, err := f.issue(d)
		require.NoError(t, err)
		return f, d, id, raw
	}
	admit := func(f *samlPg, raw string) func(tx *Store) error {
		return func(tx *Store) error { _, err := tx.LockScim(ctx, f.sec, raw); return err }
	}
	t.Run("write first", func(t *testing.T) {
		f, d, id, raw := setup(t)
		commit := f.hold(t, admit(f, raw))
		revoked := async(func() error { return f.s.RevokeScimToken(ctx, d.ID, id) })
		requireWaiting(t, revoked, "the revocation")
		require.NoError(t, commit())
		require.NoError(t, receive(t, revoked))
		_, err := f.s.AuthenticateScim(ctx, f.sec, raw)
		require.ErrorIs(t, err, ErrScimDenied)
	})
	t.Run("revoke first", func(t *testing.T) {
		f, d, id, raw := setup(t)
		commit := f.hold(t, func(tx *Store) error { return tx.RevokeScimToken(ctx, d.ID, id) })
		written := async(func() error { return f.s.InTransaction(ctx, admit(f, raw)) })
		requireWaiting(t, written, "the write")
		require.NoError(t, commit())
		require.ErrorIs(t, receive(t, written), ErrScimDenied)
	})
	t.Run("purge first", func(t *testing.T) {
		f, _, _, raw := setup(t)
		require.ErrorIs(t, f.cutFirst(t, func(ctx context.Context) error { return f.s.InTransaction(ctx, admit(f, raw)) }), ErrScimDenied)
		f.erase(t)
		require.Zero(t, count(t, f.s, &ScimToken{}))
		require.Zero(t, count(t, f.s, &ScimDirectory{}))
	})
}

// provisioning is a directory that may create people at example.com.
func (f *samlPg) provisioning(t *testing.T) (raw string, in ScimUserInput) {
	t.Helper()
	_, err := f.s.AddIdpDomain(context.Background(), f.conn.ID, "example.com", "op")
	require.NoError(t, err)
	_, raw, err = f.issue(f.directory(t, f.conn))
	require.NoError(t, err)
	return raw, ScimUserInput{ExternalID: "person-1", UserName: "ada@example.com", DisplayName: "Ada", Active: true}
}

func TestScimPgCreationsTogetherMakeOneUser(t *testing.T) {
	f := newSamlPg(t)
	raw, in := f.provisioning(t)
	type made struct {
		u       *ScimUser
		created bool
		err     error
	}
	const creations = 5
	start, results := make(chan struct{}), make(chan made, creations)
	for range creations {
		go func() {
			<-start
			u, created, err := f.s.CreateScimUser(context.Background(), f.sec, raw, in)
			results <- made{u, created, err}
		}()
	}
	close(start)
	created := 0
	ids := map[string]bool{}
	for range creations {
		got := <-results
		require.NoError(t, got.err)
		if got.created {
			created++
		}
		ids[got.u.ID] = true
	}
	require.Equal(t, 1, created)
	require.Len(t, ids, 1)
	require.EqualValues(t, 1, count(t, f.s, &ScimUser{}))
	require.EqualValues(t, 1, count(t, f.s, &IdentityLink{}))
	require.EqualValues(t, 1, count(t, f.s, &Identity{}))
}

// A domain that has been taken away lets nobody in who was not already there.
func TestScimPgCreateAgainstRemovingTheDomain(t *testing.T) {
	ctx := context.Background()
	remove := func(s *Store, f *samlPg) error {
		_, err := s.RemoveIdpDomain(ctx, f.conn.ID, "example.com")
		return err
	}
	create := func(s *Store, f *samlPg, raw string, in ScimUserInput) error {
		_, _, err := s.CreateScimUser(ctx, f.sec, raw, in)
		return err
	}
	t.Run("create first", func(t *testing.T) {
		f := newSamlPg(t)
		raw, in := f.provisioning(t)
		commit := f.hold(t, func(tx *Store) error { return create(tx, f, raw, in) })
		removed := async(func() error { return remove(f.s, f) })
		requireWaiting(t, removed, "the removal")
		require.NoError(t, commit())
		require.NoError(t, receive(t, removed))
		require.EqualValues(t, 1, count(t, f.s, &ScimUser{}))
	})
	t.Run("remove first", func(t *testing.T) {
		f := newSamlPg(t)
		raw, in := f.provisioning(t)
		commit := f.hold(t, func(tx *Store) error { return remove(tx, f) })
		created := async(func() error { return create(f.s, f, raw, in) })
		requireWaiting(t, created, "the creation")
		require.NoError(t, commit())
		require.ErrorIs(t, receive(t, created), ErrScimDomain)
		require.Zero(t, count(t, f.s, &Identity{}))
	})
}

// grouped is count users, each a member of both of two groups.
func (f *samlPg) grouped(t *testing.T, count int) (raw string, users []*ScimUser, groups []*ScimGroup) {
	t.Helper()
	ctx := context.Background()
	raw, in := f.provisioning(t)
	var ids []string
	for i := range count {
		in.ExternalID, in.UserName = fmt.Sprint("person-", i), fmt.Sprintf("p%d@example.com", i)
		u, _, err := f.s.CreateScimUser(ctx, f.sec, raw, in)
		require.NoError(t, err)
		users, ids = append(users, u), append(ids, u.ID)
	}
	for _, name := range []string{"Ops", "Field"} {
		g, _, err := f.s.CreateScimGroup(ctx, f.sec, raw, ScimGroupInput{ExternalID: name, DisplayName: name}, ids)
		require.NoError(t, err)
		groups = append(groups, g)
	}
	return raw, users, groups
}

func (f *samlPg) members(t *testing.T, g *ScimGroup) (version int64, ids []string) {
	t.Helper()
	var now ScimGroup
	require.NoError(t, f.db.Take(&now, "id = ?", g.ID).Error)
	require.NoError(t, f.db.Model(&scimGroupMember{}).Where("group_id = ?", g.ID).Order("user_id").Pluck("user_id", &ids).Error)
	return now.Version, ids
}

// Deleting an identity holds the person and then the groups; a change of
// the members holds the group first. Whichever PostgreSQL ends runs again: the deletion always
// succeeds, and the change succeeds or finds the group at another version.
func TestScimPgMemberChangeAgainstDeletingTheUser(t *testing.T) {
	for name, grants := range map[string]bool{"groups only": false, "groups give roles": true} {
		t.Run(name, func(t *testing.T) { memberChangeAgainstDeletingTheUser(t, grants) })
	}
}

func memberChangeAgainstDeletingTheUser(t *testing.T, grants bool) {
	ctx := context.Background()
	type fixture struct {
		*samlPg
		raw   string
		users []*ScimUser
		g     *ScimGroup
	}
	setup := func(t *testing.T) *fixture {
		f := newSamlPg(t)
		raw, users, groups := f.grouped(t, 2)
		if grants {
			require.NoError(t, f.s.SetScimGrants(ctx, groups[0].DirectoryID, true))
		}
		return &fixture{f, raw, users, groups[0]}
	}
	drop := func(f *fixture, s *Store) error {
		id, err := s.IdentityByID(ctx, f.users[0].IdentityID)
		if err != nil {
			return err
		}
		return s.DeleteIdentity(ctx, f.sec, id)
	}
	remove := func(f *fixture, s *Store) error {
		_, err := s.ChangeScimGroupMembers(ctx, f.sec, f.raw, f.g.ID, f.g.Version, ScimMemberChanges{Remove: []string{f.users[0].ID}})
		return err
	}
	t.Run("change first", func(t *testing.T) {
		f := setup(t)
		commit := f.hold(t, func(tx *Store) error { return remove(f, tx) })
		dropped := async(func() error { return drop(f, f.s) })
		requireWaiting(t, dropped, "the deletion")
		require.NoError(t, commit())
		require.NoError(t, receive(t, dropped))
		version, ids := f.members(t, f.g)
		require.Equal(t, []string{f.users[1].ID}, ids)
		require.Equal(t, f.g.Version+1, version)
	})
	// The deletion counts a membership that was still being written when it began.
	t.Run("addition first", func(t *testing.T) {
		f := setup(t)
		require.NoError(t, remove(f, f.s))
		commit := f.hold(t, func(tx *Store) error {
			_, err := tx.ChangeScimGroupMembers(ctx, f.sec, f.raw, f.g.ID, f.g.Version+1, ScimMemberChanges{Add: []string{f.users[0].ID}})
			return err
		})
		dropped := async(func() error { return drop(f, f.s) })
		requireWaiting(t, dropped, "the deletion")
		require.NoError(t, commit())
		require.NoError(t, receive(t, dropped))
		version, ids := f.members(t, f.g)
		require.Equal(t, []string{f.users[1].ID}, ids)
		require.Equal(t, f.g.Version+3, version)
	})
	t.Run("deletion first", func(t *testing.T) {
		f := setup(t)
		commit := f.hold(t, func(tx *Store) error { return drop(f, tx) })
		changed := async(func() error { return remove(f, f.s) })
		requireWaiting(t, changed, "the change")
		require.NoError(t, commit())
		require.ErrorIs(t, receive(t, changed), ErrScimVersion)
		version, ids := f.members(t, f.g)
		require.Equal(t, []string{f.users[1].ID}, ids)
		require.Equal(t, f.g.Version+1, version, "the group did not notice that a member went")
	})
	// Both wait for the group, the change first: it gets the group and then needs the person the
	// deletion holds. PostgreSQL ends one of them.
	t.Run("change half way", func(t *testing.T) {
		f := setup(t)
		blocker := f.db.Begin()
		require.NoError(t, blocker.Error)
		defer blocker.Rollback()
		require.NoError(t, blocker.Exec(`SELECT 1 FROM "user-management".iam_scim_groups WHERE id = ? FOR UPDATE`, f.g.ID).Error)
		changed := async(func() error { return remove(f, f.s) })
		requireWaiting(t, changed, "the change")
		dropped := async(func() error { return drop(f, f.s) })
		requireWaiting(t, dropped, "the deletion")
		require.NoError(t, blocker.Commit().Error)
		if err := receive(t, changed); err != nil {
			require.ErrorIs(t, err, ErrScimVersion)
		}
		require.NoError(t, receive(t, dropped))
		_, ids := f.members(t, f.g)
		require.Equal(t, []string{f.users[1].ID}, ids)
		_, err := f.s.IdentityByID(ctx, f.users[0].IdentityID)
		require.ErrorIs(t, err, ErrScimNotFound)
	})
	// The deletion holds the user and is stopped before it reaches the group.
	t.Run("deletion half way", func(t *testing.T) {
		f := setup(t)
		blocker := f.db.Begin()
		require.NoError(t, blocker.Error)
		defer blocker.Rollback()
		require.NoError(t, blocker.Exec(`SELECT 1 FROM "user-management".iam_scim_groups WHERE id = ? FOR UPDATE`, f.g.ID).Error)
		dropped := async(func() error { return drop(f, f.s) })
		requireWaiting(t, dropped, "the deletion")
		changed := async(func() error { return remove(f, f.s) })
		requireWaiting(t, changed, "the change")
		require.NoError(t, blocker.Commit().Error)
		require.NoError(t, receive(t, dropped))
		require.ErrorIs(t, receive(t, changed), ErrScimVersion)
	})
}

// A replacement takes the people who go before those who come, so it can meet another tenant's
// change of the same two people in the opposite order. It is ended and runs again.
func TestScimPgReplacementAgainstAnotherTenantsRoleChange(t *testing.T) {
	g := newGranting(t)
	ctx := context.Background()
	require.NoError(t, g.leave(g.s))
	low, high := g.users[0], g.users[1]
	require.Less(t, low.IdentityID, high.IdentityID)
	other := g.db.Begin()
	require.NoError(t, other.Error)
	defer other.Rollback()
	lock := func(u *ScimUser) error {
		return other.Exec(`SELECT 1 FROM "user-management".iam_identities WHERE id = ? FOR UPDATE`, u.IdentityID).Error
	}
	require.NoError(t, lock(low))
	replaced := async(func() error {
		_, err := g.s.ChangeScimGroupMembers(ctx, g.sec, g.raw, g.ops.ID, g.ops.Version+1, ScimMemberChanges{Replace: true, Add: []string{low.ID}})
		return err
	})
	requireWaiting(t, replaced, "the replacement")
	require.NoError(t, lock(high))
	require.NoError(t, other.Commit().Error)
	require.NoError(t, receive(t, replaced))
	require.Equal(t, []string{"crew"}, g.roles(t))
	_, ids := g.members(t, g.ops)
	require.Equal(t, []string{low.ID}, ids)
}

// Users of the same groups that are deleted at once, however often, never deadlock.
func TestScimPgUsersOfTheSameGroupsDeletedTogether(t *testing.T) {
	f := newSamlPg(t)
	const people = 12
	_, users, groups := f.grouped(t, people)
	start, results := make(chan struct{}), make(chan error, people)
	for _, u := range users {
		go func() {
			var id Identity
			id.ID = u.IdentityID
			<-start
			results <- f.s.deleteIdentity(context.Background(), f.sec, &id)
		}()
	}
	close(start)
	for range people {
		require.NoError(t, <-results)
	}
	for _, g := range groups {
		version, ids := f.members(t, g)
		require.Empty(t, ids)
		require.Equal(t, g.Version+people, version)
	}
}

// granting is a directory whose group Ops gives its two members the role crew, on a connection a
// person can sign in through.
type granting struct {
	*samlPg
	raw   string
	d     *ScimDirectory
	users []*ScimUser
	ops   *ScimGroup
	crew  *Role
}

func newGranting(t *testing.T) *granting {
	t.Helper()
	ctx := context.Background()
	f := newSamlPg(t)
	c := &IdpConnection{Token: "oidc", Name: "oidc", Kind: IdpKindTenant, Protocol: IdpProtocolOidc, Issuer: "https://idp.example", ClientID: "dc"}
	require.NoError(t, f.s.CreateIdpConnection(ctx, c))
	require.NoError(t, f.s.ReplaceConnectionTenants(ctx, c, []string{"acme"}))
	require.NoError(t, f.db.Model(c).Updates(map[string]any{"enabled": true, "discovery_approved_at": time.Now()}).Error)
	f.conn = c
	g := &granting{samlPg: f, crew: &Role{Token: "crew", Scope: ScopeTenant, Authorities: []string{"device:read"}}}
	require.NoError(t, f.s.CreateRole(ctx, g.crew))
	raw, users, groups := f.grouped(t, 2)
	g.raw, g.users, g.ops = raw, users, groups[0]
	var err error
	g.d, err = f.s.readDirectory(ctx, g.ops.DirectoryID)
	require.NoError(t, err)
	require.NoError(t, g.mapCrew(f.s))
	require.NoError(t, f.s.SetScimGrants(ctx, g.d.ID, true))
	require.Equal(t, []string{"crew"}, g.roles(t))
	return g
}

func (s *Store) readDirectory(ctx context.Context, id uint) (*ScimDirectory, error) {
	var d ScimDirectory
	return &d, s.sys(ctx).Take(&d, id).Error
}

func (g *granting) mapCrew(s *Store) error {
	return s.ReplaceIdpRoleMappings(context.Background(), g.conn.ID, "acme", []IdpRoleMapping{{GroupValue: "Ops", RoleID: g.crew.ID}})
}

func (g *granting) unmap(s *Store) error {
	return s.ReplaceIdpRoleMappings(context.Background(), g.conn.ID, "acme", nil)
}

// roles is what the first user holds in the tenant, nothing if the membership is not enabled.
func (g *granting) roles(t *testing.T) (tokens []string) {
	t.Helper()
	m, err := g.s.MembershipByIdentityTenant(context.Background(), g.users[0].IdentityID, "acme")
	require.NoError(t, err)
	for _, r := range m.TenantRoles {
		if m.Enabled {
			tokens = append(tokens, r.Token)
		}
	}
	return tokens
}

func (g *granting) link(t *testing.T) *IdentityLink {
	t.Helper()
	l, err := g.s.LinkBySubject(context.Background(), g.conn.ID, g.users[0].ExternalID)
	require.NoError(t, err)
	return l
}

func (g *granting) leave(s *Store) error {
	_, err := s.ChangeScimGroupMembers(context.Background(), g.sec, g.raw, g.ops.ID, g.ops.Version, ScimMemberChanges{Remove: []string{g.users[0].ID}})
	return err
}

func (g *granting) deactivate(s *Store) error {
	in := g.users[0].ScimUserInput
	in.Active = false
	_, err := s.UpdateScimUser(context.Background(), g.sec, g.raw, g.users[0].ID, g.users[0].Version, in)
	return err
}

func (g *granting) delete(s *Store) error {
	return s.DeleteScimUser(context.Background(), g.sec, g.raw, g.users[0].ID, g.users[0].Version)
}

// A sign-in and whatever takes the person's roles away: in either order the second waits, and the
// sign-in brings nothing back.
func TestScimPgSignInAgainstLosingTheRole(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		take func(g *granting, s *Store) error
		// denied is that the sign-in after it is refused.
		denied bool
		// late is that the roles go only with the next sign-in or change.
		late bool
		// ended is what is left: an unlinked person keeps the membership and cannot sign in to it.
		ended []string
	}{
		"leaving the last group": {take: (*granting).leave},
		"replacing the mappings": {take: (*granting).unmap, late: true},
		"switching off":          {take: func(g *granting, s *Store) error { return s.SetScimGrants(ctx, g.d.ID, false) }, denied: true},
		"deactivating":           {take: (*granting).deactivate, denied: true},
		"deleting":               {take: (*granting).delete, denied: true},
		"unlinking": {take: func(g *granting, s *Store) error {
			_, err := s.DeleteIdentityLink(ctx, g.users[0].IdentityID, g.conn.ID)
			return err
		}, denied: true, ended: []string{"crew"}},
	} {
		login := func(g *granting, l *IdentityLink, s *Store) error { return s.SyncScimLogin(ctx, g.d.ID, l) }
		t.Run(name+"/sign-in first", func(t *testing.T) {
			g := newGranting(t)
			l := g.link(t)
			commit := g.hold(t, func(tx *Store) error { return login(g, l, tx) })
			taken := async(func() error { return c.take(g, g.s) })
			requireWaiting(t, taken, name)
			require.NoError(t, commit())
			require.NoError(t, receive(t, taken))
			if c.late {
				require.NoError(t, login(g, l, g.s))
			}
			require.Equal(t, c.ended, g.roles(t))
		})
		t.Run(name+"/sign-in second", func(t *testing.T) {
			g := newGranting(t)
			l := g.link(t)
			commit := g.hold(t, func(tx *Store) error { return c.take(g, tx) })
			signed := async(func() error { return login(g, l, g.s) })
			requireWaiting(t, signed, "the sign-in")
			require.NoError(t, commit())
			if err := receive(t, signed); c.denied {
				require.ErrorIs(t, err, ErrScimDenied)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, c.ended, g.roles(t))
		})
	}
}

// Everything that decides on the same people, side by side and many times, without a deadlock or
// any answer but a stale version, and with the roles the groups give at the end.
func TestScimPgGroupEditsSideBySide(t *testing.T) {
	g := newGranting(t)
	ctx := context.Background()
	l := g.link(t)
	const rounds = 15
	edit := func(changes ScimMemberChanges) func() error {
		return func() error {
			now, err := g.s.ScimGroupByID(ctx, g.d, g.ops.ID)
			if err != nil {
				return err
			}
			_, err = g.s.ChangeScimGroupMembers(ctx, g.sec, g.raw, now.ID, now.Version, changes)
			if errors.Is(err, ErrScimVersion) {
				return nil
			}
			return err
		}
	}
	both, first := []string{g.users[1].ID, g.users[0].ID}, []string{g.users[0].ID}
	var running []<-chan error
	for _, work := range []func() error{
		edit(ScimMemberChanges{Replace: true, Add: both}), edit(ScimMemberChanges{Replace: true}),
		edit(ScimMemberChanges{Remove: first}), edit(ScimMemberChanges{Add: first}),
		func() error { return g.mapCrew(g.s) },
		func() error { return g.s.SetScimGrants(ctx, g.d.ID, true) },
		func() error { return g.s.SyncScimLogin(ctx, g.d.ID, l) },
		func() error {
			other, _, err := g.s.CreateScimGroup(ctx, g.sec, g.raw, ScimGroupInput{DisplayName: uuid.NewString()}, both)
			if err != nil {
				return err
			}
			return g.s.DeleteScimGroup(ctx, g.sec, g.raw, other.ID, other.Version)
		},
	} {
		running = append(running, async(func() error {
			for range rounds {
				if err := work(); err != nil {
					return err
				}
			}
			return nil
		}))
	}
	for _, r := range running {
		require.NoError(t, receive(t, r))
	}
	require.NoError(t, edit(ScimMemberChanges{Replace: true, Add: both})())
	require.Equal(t, []string{"crew"}, g.roles(t))
	require.NoError(t, edit(ScimMemberChanges{Replace: true})())
	require.Empty(t, g.roles(t))
}

// The same where the assertion decides the roles: a sign-in already judged gives a leaver nothing.
func TestScimPgAssertionSignInAgainstLeaving(t *testing.T) {
	ctx := context.Background()
	for name, take := range map[string]func(*granting, *Store) error{"deactivating": (*granting).deactivate, "deleting": (*granting).delete} {
		setup := func(t *testing.T) (*granting, func(s *Store) error) {
			g := newGranting(t)
			require.NoError(t, g.s.SetScimGrants(ctx, g.d.ID, false))
			l := g.link(t)
			return g, func(s *Store) error {
				_, err := s.SyncManagedMembership(ctx, l.IdentityID, "acme", g.conn.ID, l.ID, []Role{*g.crew})
				return err
			}
		}
		t.Run(name+"/sign-in first", func(t *testing.T) {
			g, login := setup(t)
			commit := g.hold(t, login)
			left := async(func() error { return take(g, g.s) })
			requireWaiting(t, left, name)
			require.NoError(t, commit())
			require.NoError(t, receive(t, left))
			require.Empty(t, g.roles(t))
		})
		t.Run(name+"/sign-in second", func(t *testing.T) {
			g, login := setup(t)
			commit := g.hold(t, func(tx *Store) error { return take(g, tx) })
			signed := async(func() error { return login(g.s) })
			requireWaiting(t, signed, "the sign-in")
			require.NoError(t, commit())
			require.ErrorIs(t, receive(t, signed), ErrIdentityLinkGone)
			require.Empty(t, g.roles(t))
		})
	}
}

// Somebody who leaves while the members of their group change is in no group afterwards and has
// no role, whichever is first.
func TestScimPgLeavingAgainstAGroupChange(t *testing.T) {
	for name, take := range map[string]func(*granting, *Store) error{"deactivating": (*granting).deactivate, "deleting": (*granting).delete} {
		replace := func(g *granting, s *Store) error {
			_, err := s.ChangeScimGroupMembers(context.Background(), g.sec, g.raw, g.ops.ID, g.ops.Version,
				ScimMemberChanges{Replace: true, Add: []string{g.users[0].ID}})
			return err
		}
		after := func(t *testing.T, g *granting, others ...string) {
			_, ids := g.members(t, g.ops)
			require.Equal(t, others, ids)
			require.Empty(t, g.roles(t))
			var links int64
			require.NoError(t, g.db.Model(&IdentityLink{}).Where("identity_id = ?", g.users[0].IdentityID).Count(&links).Error)
			require.Zero(t, links)
		}
		t.Run(name+"/change first", func(t *testing.T) {
			g := newGranting(t)
			commit := g.hold(t, func(tx *Store) error { return replace(g, tx) })
			left := async(func() error { return take(g, g.s) })
			requireWaiting(t, left, name)
			require.NoError(t, commit())
			require.NoError(t, receive(t, left))
			after(t, g, []string{}...)
		})
		t.Run(name+"/change second", func(t *testing.T) {
			g := newGranting(t)
			commit := g.hold(t, func(tx *Store) error { return take(g, tx) })
			changed := async(func() error { return replace(g, g.s) })
			requireWaiting(t, changed, "the change")
			require.NoError(t, commit())
			require.ErrorIs(t, receive(t, changed), ErrScimVersion)
			after(t, g, g.users[1].ID)
		})
	}
}

// Somebody who leaves takes their groups in the order PostgreSQL finds them, which can be the
// opposite of another writer's. It is ended for one of the two orders, and runs again.
func TestScimPgLeavingAgainstAnotherOrderOfTheGroups(t *testing.T) {
	for i := range 2 {
		g := newGranting(t)
		var ids []string
		require.NoError(t, g.db.Model(&ScimGroup{}).Order("id").Pluck("id", &ids).Error)
		require.Len(t, ids, 2)
		other := g.db.Begin()
		require.NoError(t, other.Error)
		defer other.Rollback()
		lock := func(id string) error {
			return other.Exec(`SELECT 1 FROM "user-management".iam_scim_groups WHERE id = ? FOR UPDATE`, id).Error
		}
		require.NoError(t, lock(ids[i]))
		left := async(func() error { return g.delete(g.s) })
		requireWaiting(t, left, "leaving")
		require.NoError(t, lock(ids[1-i]))
		require.NoError(t, other.Commit().Error)
		require.NoError(t, receive(t, left))
		require.Empty(t, g.roles(t))
	}
}

// A connection that is switched off, or loses what it trusts, is off for its directory too: a
// write admitted before is finished first, and one that comes after is refused.
func TestScimPgAWriteAgainstLosingTheConnection(t *testing.T) {
	ctx := context.Background()
	oidc := func(column string, value any) func(*samlPg, *Store) error {
		return func(f *samlPg, s *Store) error {
			if err := s.LockIdpConnectionForUpdate(ctx, f.conn.ID); err != nil {
				return err
			}
			return s.sys(ctx).Model(f.conn).Update(column, value).Error
		}
	}
	for name, c := range map[string]struct {
		saml bool
		lose func(*samlPg, *Store) error
	}{
		"disabling":                {lose: oidc("enabled", false)},
		"withdrawing the approval": {lose: oidc("discovery_approved_at", nil)},
		"disabling saml": {saml: true, lose: func(f *samlPg, s *Store) error {
			_, _, err := s.DisableSaml(ctx, f.conn.ID)
			return err
		}},
		"retiring the certificates": {saml: true, lose: func(f *samlPg, s *Store) error {
			for print := range f.states(t) {
				if _, _, err := s.RetireSamlCertificate(ctx, f.conn.ID, print, "op"); err != nil {
					return err
				}
			}
			return nil
		}},
	} {
		setup := func(t *testing.T) (*samlPg, func(*Store) error, *ScimGroup) {
			var f *samlPg
			var raw string
			var g *ScimGroup
			var users []*ScimUser
			if c.saml {
				f = newSamlPg(t)
				var groups []*ScimGroup
				raw, users, groups = f.grouped(t, 2)
				g = groups[0]
			} else {
				made := newGranting(t)
				f, raw, users, g = made.samlPg, made.raw, made.users, made.ops
			}
			return f, func(s *Store) error {
				_, err := s.ChangeScimGroupMembers(ctx, f.sec, raw, g.ID, g.Version, ScimMemberChanges{Remove: []string{users[0].ID}})
				return err
			}, g
		}
		t.Run(name+"/write first", func(t *testing.T) {
			f, write, g := setup(t)
			commit := f.hold(t, write)
			lost := async(func() error { return f.s.InTransaction(ctx, func(tx *Store) error { return c.lose(f, tx) }) })
			requireWaiting(t, lost, name)
			require.NoError(t, commit())
			require.NoError(t, receive(t, lost))
			_, ids := f.members(t, g)
			require.Len(t, ids, 1)
			require.ErrorIs(t, write(f.s), ErrScimDenied)
		})
		t.Run(name+"/write second", func(t *testing.T) {
			f, write, g := setup(t)
			commit := f.hold(t, func(tx *Store) error { return c.lose(f, tx) })
			written := async(func() error { return write(f.s) })
			requireWaiting(t, written, "the write")
			require.NoError(t, commit())
			require.ErrorIs(t, receive(t, written), ErrScimDenied)
			version, ids := f.members(t, g)
			require.Equal(t, g.Version, version)
			require.Len(t, ids, 2)
			require.NoError(t, f.s.SetScimGrants(ctx, g.DirectoryID, false))
		})
	}
}

func TestScimPgGroupCreationsTogetherMakeOneGroup(t *testing.T) {
	g := newGranting(t)
	ids := []string{g.users[0].ID, g.users[1].ID}
	type made struct {
		id      string
		created bool
		err     error
	}
	const creations = 5
	start, results := make(chan struct{}), make(chan made, creations)
	for range creations {
		go func() {
			<-start
			g, created, err := g.s.CreateScimGroup(context.Background(), g.sec, g.raw, ScimGroupInput{ExternalID: "new", DisplayName: "new"}, ids)
			if err != nil {
				g = &ScimGroup{}
			}
			results <- made{g.ID, created, err}
		}()
	}
	close(start)
	created, seen := 0, map[string]bool{}
	for range creations {
		got := <-results
		require.NoError(t, got.err)
		seen[got.id] = true
		if got.created {
			created++
		}
	}
	require.Equal(t, 1, created)
	require.Len(t, seen, 1)
}

// Of several edits of what one reader saw, one is made.
func TestScimPgEditsOfOneVersionTogether(t *testing.T) {
	g := newGranting(t)
	const edits = 5
	start, results := make(chan struct{}), make(chan error, edits)
	for i := range edits {
		go func() {
			<-start
			name := fmt.Sprint("name ", i)
			_, err := g.s.ApplyScimGroupEdit(context.Background(), g.sec, g.raw, g.ops.ID, g.ops.Version, []ScimGroupOperation{
				{Rename: &name}, {Members: ScimMemberChanges{Remove: []string{g.users[i%2].ID}}},
			})
			results <- err
		}()
	}
	close(start)
	won := 0
	for range edits {
		if err := <-results; err == nil {
			won++
		} else {
			require.ErrorIs(t, err, ErrScimVersion)
		}
	}
	require.Equal(t, 1, won)
	version, ids := g.members(t, g.ops)
	require.Equal(t, g.ops.Version+1, version)
	require.Len(t, ids, 1)
}

// crowd puts more people into Ops.
func (g *granting) crowd(t *testing.T, people int) {
	t.Helper()
	ctx := context.Background()
	in := g.users[0].ScimUserInput
	var ids []string
	for i := range people {
		in.ExternalID, in.UserName = fmt.Sprint("crowd-", i), fmt.Sprintf("crowd%d@example.com", i)
		u, _, err := g.s.CreateScimUser(ctx, g.sec, g.raw, in)
		require.NoError(t, err)
		ids = append(ids, u.ID)
	}
	for ids := range slices.Chunk(ids, maxScimMembers) {
		now, err := g.s.ChangeScimGroupMembers(ctx, g.sec, g.raw, g.ops.ID, g.ops.Version, ScimMemberChanges{Add: ids})
		require.NoError(t, err)
		g.ops = now
	}
}

func (g *granting) enabled(t *testing.T) (n int64) {
	t.Helper()
	require.NoError(t, g.db.Model(&Membership{}).Where("tenant_id = ? AND enabled = ?", "acme", true).Count(&n).Error)
	return n
}

// A deletion that fails after its first page of members has taken those out with their roles, and
// the group stands. Deleting it again finishes.
func TestScimPgDeletingALargeGroupGoesOnWhereItStopped(t *testing.T) {
	g := newGranting(t)
	ctx := context.Background()
	g.crowd(t, maxScimMembers+20)
	const people = maxScimMembers + 22
	require.EqualValues(t, people, g.enabled(t))
	require.NoError(t, g.db.Exec(`CREATE FUNCTION "user-management".stop_scim() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'interrupted'; END $$`).Error)
	require.NoError(t, g.db.Exec(`CREATE TRIGGER stop_scim BEFORE DELETE ON "user-management".iam_scim_groups FOR EACH ROW EXECUTE FUNCTION "user-management".stop_scim()`).Error)
	require.ErrorContains(t, g.s.DeleteScimGroup(ctx, g.sec, g.raw, g.ops.ID, g.ops.Version), "interrupted")
	version, ids := g.members(t, g.ops)
	require.Equal(t, g.ops.Version+1, version)
	require.Len(t, ids, people-maxScimMembers)
	require.EqualValues(t, people-maxScimMembers, g.enabled(t))
	require.NoError(t, g.db.Exec(`DROP TRIGGER stop_scim ON "user-management".iam_scim_groups`).Error)
	require.ErrorIs(t, g.s.DeleteScimGroup(ctx, g.sec, g.raw, g.ops.ID, g.ops.Version), ErrScimVersion)
	require.NoError(t, g.s.DeleteScimGroup(ctx, g.sec, g.raw, g.ops.ID, version))
	require.Zero(t, g.enabled(t))
	_, err := g.s.ScimGroupByID(ctx, g.d, g.ops.ID)
	require.ErrorIs(t, err, ErrScimNotFound)
}

// A sign-in waits for the page of a deletion that is being taken out, not for the deletion.
func TestScimPgASignInWaitsForOnePageOfADeletion(t *testing.T) {
	g := newGranting(t)
	ctx := context.Background()
	g.crowd(t, 2*maxScimMembers)
	_, ids := g.members(t, g.ops)
	// The first of the first page and the first of the second are held, so the deletion stops in each.
	person := func(id string) *ScimUser {
		u, err := g.s.ScimUserByID(ctx, g.d, id)
		require.NoError(t, err)
		return u
	}
	hold := func(u *ScimUser) (release func()) {
		tx := g.db.Begin()
		require.NoError(t, tx.Error)
		t.Cleanup(func() { tx.Rollback() })
		require.NoError(t, tx.Exec(`SELECT 1 FROM "user-management".iam_identities WHERE id = ? FOR UPDATE`, u.IdentityID).Error)
		return func() { require.NoError(t, tx.Commit().Error) }
	}
	first, second := hold(person(ids[0])), hold(person(ids[maxScimMembers]))
	link, err := g.s.LinkBySubject(ctx, g.conn.ID, person(ids[1]).ExternalID)
	require.NoError(t, err)
	deleted := async(func() error { return g.s.DeleteScimGroup(ctx, g.sec, g.raw, g.ops.ID, g.ops.Version) })
	requireWaiting(t, deleted, "the deletion")
	signed := async(func() error { return g.s.SyncScimLogin(ctx, g.d.ID, link) })
	require.Eventually(t, func() bool {
		var waiting int64
		require.NoError(t, g.db.Raw(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()
			AND wait_event_type = 'Lock' AND query LIKE '%iam_idp_connection_tenants%FOR UPDATE%'`).Scan(&waiting).Error)
		return waiting == 1
	}, 10*time.Second, 20*time.Millisecond, "the sign-in does not wait for the page")
	first()
	require.NoError(t, receive(t, signed))
	requireWaiting(t, deleted, "the deletion")
	second()
	require.NoError(t, receive(t, deleted))
	require.Zero(t, g.enabled(t))
}

// A directory and a second tenant for its connection, whichever is first: never both.
func TestScimPgADirectoryAgainstASecondTenant(t *testing.T) {
	ctx := context.Background()
	setup := func(t *testing.T) (*samlPg, *IdpConnection) {
		f := newSamlPg(t)
		tier, err := f.s.TenantTierByToken(ctx, "silver")
		require.NoError(t, err)
		require.NoError(t, f.s.CreateTenant(ctx, &Tenant{Token: "other", Enabled: true, TierID: tier.ID, PurgeState: PurgeActive}))
		c := &IdpConnection{Token: "oidc", Name: "oidc", Kind: IdpKindTenant, Protocol: IdpProtocolOidc, Issuer: "https://idp.example", ClientID: "dc"}
		require.NoError(t, f.s.CreateIdpConnection(ctx, c))
		require.NoError(t, f.s.ReplaceConnectionTenants(ctx, c, []string{"acme"}))
		require.NoError(t, f.db.Model(c).Updates(map[string]any{"enabled": true, "discovery_approved_at": time.Now()}).Error)
		return f, c
	}
	attach := func(s *Store, c *IdpConnection) error { _, err := s.CreateScimDirectory(ctx, c.ID); return err }
	widen := func(s *Store, c *IdpConnection) error {
		return s.ReplaceConnectionTenants(ctx, c, []string{"acme", "other"})
	}
	t.Run("directory first", func(t *testing.T) {
		f, c := setup(t)
		commit := f.hold(t, func(tx *Store) error { return attach(tx, c) })
		widened := async(func() error { return widen(f.s, c) })
		requireWaiting(t, widened, "the second tenant")
		require.NoError(t, commit())
		require.ErrorIs(t, receive(t, widened), ErrScimOneTenant)
	})
	t.Run("tenant first", func(t *testing.T) {
		f, c := setup(t)
		commit := f.hold(t, func(tx *Store) error { return widen(tx, c) })
		attached := async(func() error { return attach(f.s, c) })
		requireWaiting(t, attached, "the directory")
		require.NoError(t, commit())
		require.ErrorIs(t, receive(t, attached), ErrScimDenied)
	})
}

// A write in flight ends before the directory goes and is disabled with it; one that comes later
// finds no directory. Nothing it gave outlives the deletion.
func TestScimPgDeletingADirectoryAgainstAWrite(t *testing.T) {
	ctx := context.Background()
	setup := func(t *testing.T) (*samlPg, *ScimDirectory, string) {
		f := newSamlPg(t)
		d := f.directory(t, f.conn)
		_, err := f.s.AddIdpDomain(ctx, f.conn.ID, "crew.example", "op")
		require.NoError(t, err)
		_, raw, err := f.issue(d)
		require.NoError(t, err)
		r := Role{Token: "crew", Scope: ScopeTenant}
		require.NoError(t, f.s.CreateRole(ctx, &r))
		_, _, err = f.s.CreateScimGroup(ctx, f.sec, raw, ScimGroupInput{ExternalID: "ops", DisplayName: "ops"}, nil)
		require.NoError(t, err)
		require.NoError(t, f.s.ReplaceIdpRoleMappings(ctx, f.conn.ID, "acme", []IdpRoleMapping{{GroupValue: "ops", RoleID: r.ID}}))
		require.NoError(t, f.s.SetScimGrants(ctx, d.ID, true))
		return f, d, raw
	}
	join := func(f *samlPg, s *Store, raw string) error {
		u, _, err := s.CreateScimUser(ctx, f.sec, raw, ScimUserInput{ExternalID: "nia", UserName: "nia@crew.example", Active: true})
		if err != nil {
			return err
		}
		_, _, err = s.CreateScimGroup(ctx, f.sec, raw, ScimGroupInput{ExternalID: "late", DisplayName: "late"}, []string{u.ID})
		return err
	}
	drop := func(s *Store, f *samlPg) error {
		var d ScimDirectory
		if err := s.sys(ctx).Where("connection_id = ?", f.conn.ID).Take(&d).Error; err != nil {
			return err
		}
		_, err := s.DeleteScimDirectory(ctx, f.conn.ID, d.ID)
		return err
	}
	given := func(t *testing.T, f *samlPg) (enabled int64) {
		require.NoError(t, f.s.sys(ctx).Model(&Membership{}).Where("managed_by = ? AND enabled", f.conn.ID).Count(&enabled).Error)
		return enabled
	}
	t.Run("write first", func(t *testing.T) {
		f, _, raw := setup(t)
		require.NoError(t, f.s.sys(ctx).Model(&IdpRoleMapping{}).Where("connection_id = ?", f.conn.ID).Update("group_value", "late").Error)
		commit := f.hold(t, func(tx *Store) error { return join(f, tx, raw) })
		dropped := async(func() error { return drop(f.s, f) })
		requireWaiting(t, dropped, "the deletion")
		require.NoError(t, commit())
		require.NoError(t, receive(t, dropped))
		require.EqualValues(t, 1, count(t, f.s, &Membership{}), "the write gave nothing, so this proves nothing")
		require.Zero(t, given(t, f))
		require.Zero(t, count(t, f.s, &ScimUser{}))
	})
	// Dropping the tenant holds the connection, then memberships, then the directory. The deletion
	// queues at the connection too, or the two would end each other.
	t.Run("the connection first", func(t *testing.T) {
		f, _, _ := setup(t)
		commit := f.hold(t, func(tx *Store) error { return tx.LockIdpConnectionForUpdate(ctx, f.conn.ID) })
		dropped := async(func() error { return drop(f.s, f) })
		requireWaiting(t, dropped, "the deletion")
		require.NoError(t, commit())
		require.NoError(t, receive(t, dropped))
	})
	t.Run("deletion first", func(t *testing.T) {
		f, _, raw := setup(t)
		commit := f.hold(t, func(tx *Store) error { return drop(tx, f) })
		written := async(func() error { return join(f, f.s, raw) })
		requireWaiting(t, written, "the write")
		require.NoError(t, commit())
		require.ErrorIs(t, receive(t, written), ErrScimDenied)
		require.Zero(t, count(t, f.s, &Membership{}))
	})
}

// Two people decided about what they read. Whoever waits for the first compares after it, so the
// second deletion does not take the directory the first person made meanwhile, and the second list
// of mappings does not undo the first.
func TestScimPgTheSecondOfTwoDecisionsIsStale(t *testing.T) {
	ctx := context.Background()
	t.Run("directory", func(t *testing.T) {
		f := newSamlPg(t)
		seen := f.directory(t, f.conn)
		var next *ScimDirectory
		commit := f.hold(t, func(tx *Store) error {
			if _, err := tx.DeleteScimDirectory(ctx, f.conn.ID, seen.ID); err != nil {
				return err
			}
			var err error
			next, err = tx.CreateScimDirectory(ctx, f.conn.ID)
			return err
		})
		second := async(func() error { _, err := f.s.DeleteScimDirectory(ctx, f.conn.ID, seen.ID); return err })
		requireWaiting(t, second, "the second deletion")
		require.NoError(t, commit())
		require.ErrorIs(t, receive(t, second), ErrScimStale)
		left, err := f.s.ScimDirectoryOf(ctx, f.conn.ID)
		require.NoError(t, err)
		require.Equal(t, next.ID, left.Directory.ID)
	})
	t.Run("mappings", func(t *testing.T) {
		f := newSamlPg(t)
		r := Role{Token: "crew", Scope: ScopeTenant}
		require.NoError(t, f.s.CreateRole(ctx, &r))
		set := func(s *Store, group string) error {
			return s.ReplaceIdpRoleMappingsSeen(ctx, f.conn.ID, "acme", map[RoleMappingKey]bool{}, []IdpRoleMapping{{GroupValue: group, RoleID: r.ID}})
		}
		commit := f.hold(t, func(tx *Store) error { return set(tx, "first") })
		second := async(func() error { return set(f.s, "second") })
		requireWaiting(t, second, "the second list")
		require.NoError(t, commit())
		require.ErrorIs(t, receive(t, second), ErrRoleMappingsStale)
		left, err := f.s.ListIdpRoleMappings(ctx, f.conn.ID)
		require.NoError(t, err)
		require.Len(t, left, 1)
		require.Equal(t, "first", left[0].Mapping.GroupValue)
	})
}
