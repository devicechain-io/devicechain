// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package identity

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-user-management/admin"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// raceAtWrite starts the second operation immediately before the first writes.
// Use the first transaction's own connection to observe its waiter. With wait,
// only a real dependency releases the write; without it, the second operation
// must finish while the first is parked, and waiting on it fails the test. The
// deadline just bounds a broken test.
func raceAtWrite(t *testing.T, db *gorm.DB, table string, wait bool, first, second func() error) error {
	t.Helper()
	firstErr, secondErr := raceAtWriteBoth(t, db, table, wait, first, second)
	require.NoError(t, firstErr, "second operation returned %v", secondErr)
	return secondErr
}

// raceAtWriteBoth is raceAtWrite for a first operation that may fail: it returns both
// errors. A table named "<table>:create" or "<table>:update" parks before that table's
// insert or update.
func raceAtWriteBoth(t *testing.T, db *gorm.DB, table string, wait bool, first, second func() error) (error, error) {
	t.Helper()
	return raceAtWriteWithExpectation(t, db, table, &wait, first, second)
}

// A nil expectation lets both schedules commit so the test can judge the stored state.
func raceAtWriteWithExpectation(t *testing.T, db *gorm.DB, table string, wait *bool, first, second func() error) (error, error) {
	t.Helper()
	hookTable, create := strings.CutSuffix(table, ":create")
	hookTable, update := strings.CutSuffix(hookTable, ":update")
	var started atomic.Bool
	done := make(chan error, 1)
	park := func(tx *gorm.DB) {
		if tx.Statement.Table != hookTable || !started.CompareAndSwap(false, true) {
			return
		}
		go func() { done <- second() }()
		for {
			if len(done) != 0 {
				if wait != nil && *wait {
					tx.AddError(errors.New("second operation returned without waiting for the first"))
				}
				return
			}
			var blocked bool
			err := tx.Statement.ConnPool.QueryRowContext(tx.Statement.Context, `SELECT EXISTS (
				SELECT 1 FROM pg_locks WHERE NOT granted
				AND pg_backend_pid() = ANY(pg_blocking_pids(pid))
			)`).Scan(&blocked)
			if err != nil {
				tx.AddError(err)
				return
			}
			if blocked {
				if wait != nil && !*wait {
					tx.AddError(errors.New("second operation waited for the first"))
				}
				return
			}
		}
	}
	const hook = "test:race-at-write"
	switch {
	case update:
		require.NoError(t, db.Callback().Update().Before("gorm:update").Register(hook, park))
		defer db.Callback().Update().Remove(hook)
	case create:
		require.NoError(t, db.Callback().Create().Before("gorm:create").Register(hook, park))
		defer db.Callback().Create().Remove(hook)
	case table == "iam_identities":
		require.NoError(t, db.Callback().Update().Before("gorm:update").Register(hook, park))
		defer db.Callback().Update().Remove(hook)
	case table == "iam_identity_links" || table == "iam_roles":
		require.NoError(t, db.Callback().Delete().Before("gorm:delete").Register(hook, park))
		defer db.Callback().Delete().Remove(hook)
	case table == "iam_invitations":
		require.NoError(t, db.Callback().Create().Before("gorm:create").Register(hook, park))
		defer db.Callback().Create().Remove(hook)
	}
	err := first()
	if !started.Load() {
		t.Fatalf("first operation missed the write to %s: %v", table, err)
	}
	return err, <-done
}

func TestPostgresDefaultRoleRacingDeletion(t *testing.T) {
	for _, first := range []string{"assign", "delete"} {
		t.Run(first+"-first", func(t *testing.T) {
			db := newIdentityPgDB(t)
			store := iam.NewStore(db)
			m := &Manager{iam: store, db: db}
			s := admin.NewService(store, 0, 0, nil)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			const role, connection = "sso-viewer", "example-idp"
			require.NoError(t, store.EnsureRole(ctx, iam.ScopeTenant, role, role, []string{"device:read"}))
			require.NoError(t, store.CreateIdpConnection(ctx, &iam.IdpConnection{Token: connection, Kind: iam.IdpKindTenant}))

			assign := func() error {
				_, err := m.SetIdpJit(ctx, connection, true, []string{role}, false)
				return err
			}
			var deleted bool
			remove := func() error {
				var err error
				deleted, err = s.DeleteRole(ctx, "tenant", role)
				return err
			}
			var assignErr, removeErr error
			if first == "assign" {
				assignErr, removeErr = raceAtWriteWithExpectation(t, db.Database, "iam_idp_connections:update", nil, assign, remove)
			} else {
				removeErr, assignErr = raceAtWriteWithExpectation(t, db.Database, "iam_roles", nil, remove, assign)
			}
			conn, err := store.IdpConnectionByToken(ctx, connection)
			require.NoError(t, err)
			require.NoError(t, m.syncSsoMemberships(ctx, conn, nil, nil, nil, nil), "sign-in must resolve the stored defaults")
			if first == "assign" {
				require.NoError(t, assignErr)
				require.ErrorIs(t, removeErr, admin.ErrRoleInUseByMapping)
				require.False(t, deleted)
				require.Equal(t, []string{role}, conn.DefaultTenantRoles)
				require.True(t, conn.JitEnabled)
			} else {
				require.NoError(t, removeErr)
				require.True(t, deleted)
				require.ErrorIs(t, assignErr, ErrIdpInvalid)
				require.Empty(t, conn.DefaultTenantRoles)
				require.False(t, conn.JitEnabled)
			}
		})
	}
}

func TestPostgresClearPasswordRacingUnlink(t *testing.T) {
	for _, first := range []string{"clear", "unlink"} {
		t.Run(first, func(t *testing.T) {
			e := newMfaPgEnv(t)
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			const email = "pat@example.com"
			e.member(t, email, "password")
			id, err := e.store.IdentityByEmail(ctx, email)
			require.NoError(t, err)
			now := time.Now()
			conn := &iam.IdpConnection{
				Token: "ops", Name: "ops", Kind: iam.IdpKindInstance, Enabled: true,
				Issuer: "https://idp.example.com", ClientID: "ops", ClientSecretRef: "ref",
				DiscoverySnapshot: &iam.DiscoverySnapshot{Issuer: "https://idp.example.com"}, DiscoveryApprovedAt: &now,
			}
			require.NoError(t, e.store.CreateIdpConnection(ctx, conn))
			require.NoError(t, e.m.LinkIdentity(ctx, email, conn.Token, "pat"))
			clear := func() error {
				_, err := e.m.ClearPassword(ctx, email)
				return err
			}
			unlink := func() error {
				removed, err := e.m.UnlinkIdentity(ctx, email, conn.Token)
				if err == nil && !removed {
					return errors.New("unlink missed the only link")
				}
				return err
			}
			if first == "clear" {
				// The alternate route has been checked, but the password is still present.
				require.NoError(t, raceAtWrite(t, e.db, "iam_identities", true, clear, unlink))
			} else {
				require.ErrorIs(t, raceAtWrite(t, e.db, "iam_identity_links", true, unlink, clear), ErrClearPasswordNoOtherWayIn)
			}
			links, err := e.store.LinksForIdentity(ctx, id.ID)
			require.NoError(t, err)
			require.Empty(t, links)
			after, err := e.store.IdentityByID(ctx, id.ID)
			require.NoError(t, err)
			if first == "clear" {
				require.Empty(t, after.PasswordHash)
				require.NotEqual(t, id.SessionEpoch, after.SessionEpoch)
			} else {
				require.Equal(t, id.PasswordHash, after.PasswordHash)
				require.Equal(t, id.SessionEpoch, after.SessionEpoch)
			}
		})
	}
}

func TestPostgresAcceptanceRacingMembershipRemoval(t *testing.T) {
	e := newMfaPgEnv(t)
	const email = "new@example.com"
	s, code, _ := inviteTwoTenants(t, e, email)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	// Acceptance holds the invitation but has yet to write the membership.
	// A delete that reaches the cascade now will deadlock with that write.
	err := raceAtWrite(t, e.db, "iam_identities", true, func() error {
		_, err := e.m.AcceptInvitation(ctx, code, ptr("password"), nil)
		return err
	}, func() error {
		_, err := s.RemoveMembership(ctx, email, "acme")
		return err
	})
	require.NoError(t, err)
	id, err := e.store.IdentityByEmail(ctx, email)
	require.NoError(t, err)
	require.True(t, id.PasswordFromInvitation)
	_, err = e.store.MembershipByIdentityTenant(ctx, id.ID, "acme")
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = e.store.InvitationByDigest(ctx, admin.InvitationDigest(code))
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestPostgresMutualInvitations(t *testing.T) {
	e := newMfaPgEnv(t)
	s, _, _ := inviteTwoTenants(t, e, "new@example.com")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	invite := func(tenant, other string) func() error {
		return func() error {
			boss := auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: tenant,
				Username: "boss-" + tenant + "@example.com", Authorities: []string{"*"}})
			_, _, err := s.InviteMember(boss, admin.InviteInput{Email: "boss-" + other + "@example.com"})
			return err
		}
	}
	// Parked before its InvitedBy check, the first invitation holds its invitee. The reverse
	// invitation's own InvitedBy check needs that identity FOR KEY SHARE, which a FOR NO KEY
	// UPDATE does not block: it finishes, where a FOR UPDATE on the invitee made each wait on
	// the other.
	require.NoError(t, raceAtWrite(t, e.db, "iam_invitations", false, invite("acme", "globex"), invite("globex", "acme")))
	for tenant, other := range map[string]string{"acme": "globex", "globex": "acme"} {
		inviter, err := e.store.IdentityByEmail(ctx, "boss-"+tenant+"@example.com")
		require.NoError(t, err)
		target, err := e.store.IdentityByEmail(ctx, "boss-"+other+"@example.com")
		require.NoError(t, err)
		mem, err := e.store.MembershipByIdentityTenant(ctx, target.ID, tenant)
		require.NoError(t, err)
		require.False(t, mem.Enabled)
		invs, err := e.store.InvitationsForMemberships(ctx, []uint{mem.ID})
		require.NoError(t, err)
		require.Len(t, invs[mem.ID], 1)
		require.Equal(t, &inviter.ID, invs[mem.ID][0].InvitedBy)
	}
}

// A pod that predates the identity lock inserts a link the way v1.15 did: the link's unique
// entries first, then FOR KEY SHARE on the identity for the foreign key. An upgraded
// explicit link parked after its identity lock must not block that key check (a FOR UPDATE
// did, and the upgraded insert then waited on the old pod's unique entry: a deadlock). The
// old pod's insert lands; the upgraded one meets its unique entry and fails as a duplicate.
func TestPostgresExplicitLinkRacingAnOlderPodsInsert(t *testing.T) {
	e := newMfaPgEnv(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	const email = "pat@example.com"
	e.member(t, email, "password")
	id, err := e.store.IdentityByEmail(ctx, email)
	require.NoError(t, err)
	now := time.Now()
	conn := &iam.IdpConnection{
		Token: "ops", Name: "ops", Kind: iam.IdpKindInstance, Enabled: true,
		Issuer: "https://idp.example.com", ClientID: "ops", ClientSecretRef: "ref",
		DiscoverySnapshot: &iam.DiscoverySnapshot{Issuer: "https://idp.example.com"}, DiscoveryApprovedAt: &now,
	}
	require.NoError(t, e.store.CreateIdpConnection(ctx, conn))
	upgraded := func() error {
		return e.store.CreateIdentityLink(ctx, &iam.IdentityLink{IdentityID: id.ID, ConnectionID: conn.ID, Subject: "pat", CreatedBy: "upgraded"})
	}
	older := func() error { // v1.15's CreateIdentityLink: no identity lock before the insert
		return e.db.WithContext(core.WithSystemContext(ctx)).Transaction(func(tx *gorm.DB) error {
			return tx.Create(&iam.IdentityLink{IdentityID: id.ID, ConnectionID: conn.ID, Subject: "pat", CreatedBy: "older"}).Error
		})
	}
	upgradedErr, olderErr := raceAtWriteBoth(t, e.db, "iam_identity_links:create", false, upgraded, older)
	require.NoError(t, olderErr)
	require.ErrorContains(t, upgradedErr, "23505", "the upgraded insert must fail on the older pod's unique entry, not wait for it")
	links, err := e.store.LinksForIdentity(ctx, id.ID)
	require.NoError(t, err)
	require.Len(t, links, 1)
	require.Equal(t, "older", links[0].CreatedBy)
}

// The same for an operator's membership grant: a pod that predates the identity lock inserts
// the membership's (identity, tenant) unique entry first and then takes FOR KEY SHARE on the
// identity. The upgraded grant parked after its identity lock must leave that check free.
func TestPostgresOperatorMembershipRacingAnOlderPodsInsert(t *testing.T) {
	e := newMfaPgEnv(t)
	s, _, _ := inviteTwoTenants(t, e, "new@example.com")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	const email = "pat@example.com"
	e.member(t, email, "password") // a member of acme only
	id, err := e.store.IdentityByEmail(ctx, email)
	require.NoError(t, err)
	upgraded := func() error {
		_, err := s.AddMembership(ctx, email, "globex", nil)
		return err
	}
	older := func() error { // v1.15's AddMembership: no identity lock before the insert
		return e.db.WithContext(core.WithSystemContext(ctx)).Transaction(func(tx *gorm.DB) error {
			return tx.Create(&iam.Membership{IdentityID: id.ID, TenantId: "globex", Enabled: true}).Error
		})
	}
	upgradedErr, olderErr := raceAtWriteBoth(t, e.db, "iam_memberships:create", false, upgraded, older)
	require.NoError(t, olderErr)
	require.Error(t, upgradedErr)
	require.NotContains(t, upgradedErr.Error(), "waited", "the upgraded grant blocked the older pod's insert")
	_, err = e.store.MembershipByIdentityTenant(ctx, id.ID, "globex")
	require.NoError(t, err)
}

// A tenant administrator's scope change decides on the scope it read: a retry of the same
// scope needs nothing, a widening needs the delegated grant ceiling. An operator narrowing
// the same membership must not commit between that read and the write, or the write puts
// the wider scope back as an apparent retry. Both take the identity's membership lock before
// reading, so the operator waits, and its narrowing is the one that stands.
func TestPostgresOperatorNarrowingRacingATenantScopeRetry(t *testing.T) {
	e := newMfaPgEnv(t)
	s, _, _ := inviteTwoTenants(t, e, "new@example.com")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	const worker = "worker@example.com"
	anchors := func(tokens ...string) []admin.ScopeAnchorInput {
		out := make([]admin.ScopeAnchorInput, 0, len(tokens))
		for _, token := range tokens {
			out = append(out, admin.ScopeAnchorInput{Kind: auth.AnchorKindCustomer, Token: token})
		}
		return out
	}
	_, err := s.CreateIdentity(ctx, admin.CreateIdentityInput{Email: worker, Password: "pw", Enabled: true})
	require.NoError(t, err)
	_, err = s.AddScopedMembership(ctx, worker, "acme", nil, anchors("c1", "c2"))
	require.NoError(t, err)
	boss := auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "acme",
		Username: "boss-acme@example.com", Authorities: []string{"*"}})

	retry := func() error {
		_, err := s.SetMemberScope(boss, worker, anchors("c1", "c2"))
		return err
	}
	narrow := func() error {
		_, err := s.SetMembershipScope(ctx, worker, "acme", anchors("c1"))
		return err
	}
	require.NoError(t, raceAtWrite(t, e.db, "iam_memberships:update", true, retry, narrow))
	id, err := e.store.IdentityByEmail(ctx, worker)
	require.NoError(t, err)
	mem, err := e.store.MembershipByIdentityTenant(ctx, id.ID, "acme")
	require.NoError(t, err)
	require.Equal(t, []string{"customer:c1"}, []string(mem.Scope), "the operator's narrowing was overwritten")
}

// An operator whose system roles do not cover a membership may not change it. The resolver
// judges that before the write transaction begins, so a tenant administrator can promote the
// member in between; the operator's write must be judged again on the membership as read
// under the identity's membership lock, which the tenant plane's promotion also takes. The
// promotion parks before it writes, holding the lock, and the operator's removal waits for it:
// what it then reads is the promoted membership, which it has no authority over.
func TestPostgresOperatorAuthorityIsJudgedOnTheMembershipItChanges(t *testing.T) {
	e := newMfaPgEnv(t)
	s, _, _ := inviteTwoTenants(t, e, "new@example.com")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	const worker, desk = "worker@example.com", "desk@example.com"
	deskAuthorities := []string{"user:read", "user:write"}
	require.NoError(t, e.store.CreateRole(ctx, &iam.Role{Scope: iam.ScopeSystem, Token: "member-desk", Authorities: deskAuthorities}))
	_, err := s.CreateIdentity(ctx, admin.CreateIdentityInput{Email: desk, Password: "pw", Enabled: true, SystemRoles: []string{"member-desk"}})
	require.NoError(t, err)
	_, err = s.CreateIdentity(ctx, admin.CreateIdentityInput{Email: worker, Password: "pw", Enabled: true})
	require.NoError(t, err)
	_, err = s.AddScopedMembership(ctx, worker, "acme", nil, nil)
	require.NoError(t, err)
	operator := auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Username: desk, Authorities: deskAuthorities})
	boss := auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "acme",
		Username: "boss-acme@example.com", Authorities: []string{"*"}})

	// What the resolver does first: a roleless member is within the desk's authority.
	require.NoError(t, s.CheckAdminMembership(operator, worker, "acme"))
	promote := func() error {
		_, err := s.SetMemberRoles(boss, worker, []string{iam.TenantAdminRoleToken})
		return err
	}
	remove := func() error {
		_, err := s.RemoveMembership(operator, worker, "acme")
		return err
	}
	err = raceAtWrite(t, e.db, "iam_membership_tenant_roles:create", true, promote, remove)
	require.ErrorContains(t, err, "which you do not hold", "the operator changed a membership it has no authority over")

	id, err := e.store.IdentityByEmail(ctx, worker)
	require.NoError(t, err)
	mem, err := e.store.MembershipByIdentityTenant(ctx, id.ID, "acme")
	require.NoError(t, err, "the promoted membership was removed")
	require.Len(t, mem.TenantRoles, 1)
	require.Equal(t, iam.TenantAdminRoleToken, mem.TenantRoles[0].Token)
}

// operatorOverWorker sets up a limited operator (the desk) and a worker whose acme
// membership the desk may change as it stands: deskAuthorities covers role "crew".
func operatorOverWorker(ctx context.Context, t *testing.T, e *mfaPgEnv, s *admin.Service) (operator context.Context, worker string) {
	t.Helper()
	const desk = "desk@example.com"
	worker = "worker@example.com"
	deskAuthorities := []string{"user:read", "user:write", string(auth.DeviceRead)}
	require.NoError(t, e.store.CreateRole(ctx, &iam.Role{Scope: iam.ScopeSystem, Token: "member-desk", Authorities: deskAuthorities}))
	_, err := s.CreateIdentity(ctx, admin.CreateIdentityInput{Email: desk, Password: "pw", Enabled: true, SystemRoles: []string{"member-desk"}})
	require.NoError(t, err)
	_, err = s.CreateIdentity(ctx, admin.CreateIdentityInput{Email: worker, Password: "pw", Enabled: true})
	require.NoError(t, err)
	operator = auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Username: desk, Authorities: deskAuthorities})
	return operator, worker
}

// An identity provider's sign-in promotes a membership its connection manages. It is a writer
// of what that membership grants, so it takes the identity's membership lock before it reads
// the membership, as an operator's change does: the promotion parks before it writes, holding
// the lock, and an operator's scope change waits for it and then judges the promoted
// membership, which it has no authority over. Without the lock the operator's change commits
// beside the promotion, judged on the membership as it was.
func TestPostgresOperatorAuthorityRacingAnSsoPromotion(t *testing.T) {
	e := newMfaPgEnv(t)
	s, _, _ := inviteTwoTenants(t, e, "new@example.com")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	operator, worker := operatorOverWorker(ctx, t, e, s)
	crew := &iam.Role{Scope: iam.ScopeTenant, Token: "crew", Authorities: []string{string(auth.DeviceRead)}}
	require.NoError(t, e.store.CreateRole(ctx, crew))
	tenantAdmin, err := e.store.AssignableRolesByTokens(ctx, "acme", []string{iam.TenantAdminRoleToken})
	require.NoError(t, err)

	now := time.Now()
	conn := &iam.IdpConnection{
		Token: "acme-idp", Name: "acme", Kind: iam.IdpKindTenant, Enabled: true,
		Issuer: "https://idp.example.com", ClientID: "c", ClientSecretRef: "r", EmailClaim: "email",
		GroupsClaim: "groups", SessionMaxAgeSeconds: iam.DefaultSessionMaxAgeSeconds, DiscoveryApprovedAt: &now,
	}
	db := e.db.WithContext(core.WithSystemContext(ctx))
	require.NoError(t, db.Create(conn).Error)
	require.NoError(t, db.Create(&iam.IdpConnectionTenant{ConnectionID: conn.ID, TenantId: "acme"}).Error)
	id, err := e.store.IdentityByEmail(ctx, worker)
	require.NoError(t, err)
	link := &iam.IdentityLink{IdentityID: id.ID, ConnectionID: conn.ID, Subject: "sub-worker", CreatedBy: "test"}
	require.NoError(t, db.Create(link).Error)
	links := []iam.IdentityLink{*link}
	changed, err := e.store.SyncManagedMembership(ctx, id.ID, "acme", conn.ID, links[0].ID, []iam.Role{*crew})
	require.NoError(t, err)
	require.True(t, changed)

	// What the resolver does first: a crew member is within the desk's authority.
	require.NoError(t, s.CheckAdminMembership(operator, worker, "acme"))
	promote := func() error {
		_, err := e.store.SyncManagedMembership(ctx, id.ID, "acme", conn.ID, links[0].ID, append([]iam.Role{*crew}, tenantAdmin...))
		return err
	}
	scope := func() error {
		_, err := s.SetMembershipScope(operator, worker, "acme", []admin.ScopeAnchorInput{{Kind: auth.AnchorKindCustomer, Token: "c1"}})
		return err
	}
	err = raceAtWrite(t, e.db, "iam_membership_tenant_roles:create", true, promote, scope)
	require.ErrorContains(t, err, "which you do not hold", "the operator changed a membership it has no authority over")

	mem, err := e.store.MembershipByIdentityTenant(ctx, id.ID, "acme")
	require.NoError(t, err)
	require.Empty(t, mem.Scope, "the operator's scope change landed on the promoted membership")
	require.Len(t, mem.TenantRoles, 2)
}

// A tenant administrator widening a role the tenant owns changes what every holder's
// membership grants, so it locks the holders' identities before it writes. An operator whose
// authority covered the role as it was waits for the widening and then judges the widened
// role, which it does not cover. Without the holders' locks the operator's change commits
// beside the widening, judged on the role as it was.
func TestPostgresOperatorAuthorityRacingATenantRoleWidening(t *testing.T) {
	e := newMfaPgEnv(t)
	s, _, _ := inviteTwoTenants(t, e, "new@example.com")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	operator, worker := operatorOverWorker(ctx, t, e, s)
	boss := auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "acme",
		Username: "boss-acme@example.com", Authorities: []string{"*"}})
	_, err := s.CreateTenantRole(boss, admin.TenantRoleInput{Token: "crew", Authorities: []string{string(auth.DeviceRead)}})
	require.NoError(t, err)
	_, err = s.AddScopedMembership(ctx, worker, "acme", []string{"crew"}, nil)
	require.NoError(t, err)

	require.NoError(t, s.CheckAdminMembership(operator, worker, "acme"))
	widen := func() error {
		_, err := s.UpdateTenantRole(boss, "crew", &admin.RoleUpdateRequest{Authorities: dcgraphql.OptionalStringList{
			Set: true, Value: []string{string(auth.DeviceRead), string(auth.MemberWrite)},
		}})
		return err
	}
	scope := func() error {
		_, err := s.SetMembershipScope(operator, worker, "acme", []admin.ScopeAnchorInput{{Kind: auth.AnchorKindCustomer, Token: "c1"}})
		return err
	}
	err = raceAtWrite(t, e.db, "iam_roles:update", true, widen, scope)
	require.ErrorContains(t, err, "which you do not hold", "the operator changed a membership whose role it does not cover")

	id, err := e.store.IdentityByEmail(ctx, worker)
	require.NoError(t, err)
	mem, err := e.store.MembershipByIdentityTenant(ctx, id.ID, "acme")
	require.NoError(t, err)
	require.Empty(t, mem.Scope, "the operator's scope change landed on a membership granting what it never judged")
	require.Len(t, mem.TenantRoles, 1)
	require.ElementsMatch(t, []string{string(auth.DeviceRead), string(auth.MemberWrite)}, mem.TenantRoles[0].Authorities)
}

// Two tenants' administrators widen their own roles, each held by the same two people, at
// once. Each locks the holders' identities in id order, so neither waits on the other in a
// cycle: both widenings land.
func TestPostgresTenantRoleWideningsShareHolders(t *testing.T) {
	e := newMfaPgEnv(t)
	s, _, _ := inviteTwoTenants(t, e, "new@example.com")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	bosses := map[string]context.Context{}
	for _, tenant := range []string{"acme", "globex"} {
		bosses[tenant] = auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: tenant,
			Username: "boss-" + tenant + "@example.com", Authorities: []string{"*"}})
		_, err := s.CreateTenantRole(bosses[tenant], admin.TenantRoleInput{Token: "crew-" + tenant, Authorities: []string{string(auth.DeviceRead)}})
		require.NoError(t, err)
	}
	for _, who := range []string{"a@example.com", "b@example.com"} {
		_, err := s.CreateIdentity(ctx, admin.CreateIdentityInput{Email: who, Password: "pw", Enabled: true})
		require.NoError(t, err)
		for _, tenant := range []string{"acme", "globex"} {
			_, err = s.AddScopedMembership(ctx, who, tenant, []string{"crew-" + tenant}, nil)
			require.NoError(t, err)
		}
	}
	widen := func(tenant string) func() error {
		return func() error {
			_, err := s.UpdateTenantRole(bosses[tenant], "crew-"+tenant, &admin.RoleUpdateRequest{Authorities: dcgraphql.OptionalStringList{
				Set: true, Value: []string{string(auth.DeviceRead), string(auth.AlarmRead)},
			}})
			return err
		}
	}
	// The first parks before its role write, holding both holders. The second waits for it,
	// and lands once it commits.
	require.NoError(t, raceAtWrite(t, e.db, "iam_roles:update", true, widen("acme"), widen("globex")))
}
