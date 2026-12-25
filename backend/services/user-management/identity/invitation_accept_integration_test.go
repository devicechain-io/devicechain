// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package identity

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/admin"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/internal/concurrencytest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The old-pod controls remove both the row locks and the new password predicate.
// The latter alone now prevents duplicate password writes even without the locks.
func useOldInvitationPasswordWrite(t *testing.T, db *gorm.DB) {
	t.Helper()
	const callback = "test:old-invitation-password-write"
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table != "iam_identities" {
			return
		}
		where, ok := tx.Statement.Clauses["WHERE"].Expression.(clause.Where)
		if !ok {
			return
		}
		where.Exprs = slices.DeleteFunc(where.Exprs, func(expr clause.Expression) bool {
			predicate, ok := expr.(clause.Expr)
			return ok && predicate.SQL == "password_hash = ?"
		})
		delete(tx.Statement.Clauses, "WHERE")
		if len(where.Exprs) > 0 {
			tx.Statement.AddClause(where)
		}
	}))
	t.Cleanup(func() { _ = db.Callback().Update().Remove(callback) })
}

func TestPostgresInvitationIsRedeemedOnceConcurrently(t *testing.T) {
	for _, unlocked := range []bool{false, true} {
		t.Run(fmt.Sprintf("without_invitation_lock=%t", unlocked), func(t *testing.T) {
			e := newMfaPgEnv(t)
			if unlocked {
				useOldInvitationPasswordWrite(t, e.db)
			}
			s := admin.NewService(e.store, 0, 0, nil)
			s.SetViewerBaseline(ViewerAuthorities())
			require.NoError(t, e.store.CreateRole(context.Background(), &iam.Role{Scope: iam.ScopeTenant, Token: iam.TenantAdminRoleToken, Authorities: []string{"*"}}))
			_, err := s.CreateIdentity(context.Background(), admin.CreateIdentityInput{Email: "boss@example.com", Password: "pw", Enabled: true})
			require.NoError(t, err)
			_, err = s.AddMembership(context.Background(), "boss@example.com", "acme", []string{iam.TenantAdminRoleToken})
			require.NoError(t, err)
			boss := auth.WithClaims(context.Background(), &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "acme", Username: "boss@example.com", Authorities: []string{"*"}})
			_, code, err := s.InviteMember(boss, admin.InviteInput{Email: "new@example.com"})
			require.NoError(t, err)
			var accepted atomic.Int32
			require.NoError(t, e.db.Callback().Update().After("gorm:update").Register("test:accepted", func(tx *gorm.DB) {
				if tx.Statement.Table == "iam_invitations" && tx.Error == nil {
					accepted.Add(1)
				}
			}))
			t.Cleanup(func() { e.db.Callback().Update().Remove("test:accepted") })
			release := concurrencytest.Park(t, e.db, true, func(tx *gorm.DB) bool { return tx.Statement.Table == "iam_identities" })
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			const n = 8
			start := make(chan struct{})
			errs := make(chan struct {
				i   int
				err error
			}, n)
			for i := 0; i < n; i++ {
				go func(i int) {
					<-start
					pw := fmt.Sprintf("invitation-password-%d", i)
					if unlocked {
						// Keep the post-commit Login from hiding a second redemption
						// behind another worker's password overwrite in the control.
						pw = "shared-negative-control-password"
					}
					_, err := e.m.AcceptInvitation(concurrencytest.Context(ctx, unlocked), code, &pw, nil)
					errs <- struct {
						i   int
						err error
					}{i, err}
				}(i)
			}
			close(start)
			release(n)
			winner, wins := -1, 0
			for i := 0; i < n; i++ {
				r := <-errs
				if r.err == nil {
					winner, wins = r.i, wins+1
				} else if !unlocked {
					require.True(t, isInvalidInvitation(r.err), "worker %d: %v", r.i, r.err)
				} else {
					// Every unlocked redemption commits and re-sets the password, which ends
					// the sessions begun before it; the sign-in after a redemption another
					// one overtook is refused for that (ErrInvalidCredentials), not for the
					// code. The redemption count below is what proves the control.
					if !errors.Is(r.err, ErrInvalidCredentials) {
						require.NoError(t, r.err, "negative control worker %d", r.i)
					}
				}
			}
			if unlocked {
				require.EqualValues(t, n, accepted.Load(), "negative control did not redeem the code repeatedly")
				return
			}
			require.Equal(t, 1, wins)
			require.EqualValues(t, 1, accepted.Load())
			for i := 0; i < n; i++ {
				_, err := e.m.Login(ctx, "new@example.com", fmt.Sprintf("invitation-password-%d", i))
				if i == winner {
					require.NoError(t, err)
				} else {
					require.ErrorIs(t, err, ErrInvalidCredentials)
				}
			}
		})
	}
}

// inviteTwoTenants invites one new address to acme and to a second tenant, globex, and
// returns both codes. Each tenant's own administrator issues its invitation.
func inviteTwoTenants(t *testing.T, e *mfaPgEnv, email string) (*admin.Service, string, string) {
	t.Helper()
	ctx := context.Background()
	s := admin.NewService(e.store, 0, 0, nil)
	s.SetViewerBaseline(ViewerAuthorities())
	require.NoError(t, e.store.CreateRole(ctx, &iam.Role{Scope: iam.ScopeTenant, Token: iam.TenantAdminRoleToken, Authorities: []string{"*"}}))
	tier, err := e.store.TenantTierByToken(ctx, "silver")
	require.NoError(t, err)
	require.NoError(t, e.store.CreateTenant(ctx, &iam.Tenant{Token: "globex", Enabled: true, TierID: tier.ID, PurgeState: iam.PurgeActive}))
	codes := map[string]string{}
	for _, tenant := range []string{"acme", "globex"} {
		bossEmail := "boss-" + tenant + "@example.com"
		_, err := s.CreateIdentity(ctx, admin.CreateIdentityInput{Email: bossEmail, Password: "pw", Enabled: true})
		require.NoError(t, err)
		_, err = s.AddMembership(ctx, bossEmail, tenant, []string{iam.TenantAdminRoleToken})
		require.NoError(t, err)
		boss := auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: tenant, Username: bossEmail, Authorities: []string{"*"}})
		_, code, err := s.InviteMember(boss, admin.InviteInput{Email: email})
		require.NoError(t, err)
		codes[tenant] = code
	}
	return s, codes["acme"], codes["globex"]
}

// Two tenants invite the same new address and both codes are redeemed with a password at
// once. The password path may set a password only on an identity nobody has used, so the
// second redemption must see the first one's password and be refused: otherwise the last
// password written signs in to BOTH tenants, each of which vouched for a different one.
func TestPostgresTwoTenantsCannotBothSetTheNewPersonsPassword(t *testing.T) {
	for _, unlocked := range []bool{false, true} {
		t.Run(fmt.Sprintf("without_identity_lock=%t", unlocked), func(t *testing.T) {
			e := newMfaPgEnv(t)
			_, codeA, codeB := inviteTwoTenants(t, e, "new@example.com")
			if unlocked {
				useOldInvitationPasswordWrite(t, e.db)
			}
			release := concurrencytest.Park(t, e.db, true, func(tx *gorm.DB) bool { return tx.Statement.Table == "iam_identities" })
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			type result struct {
				tenant string
				err    error
			}
			results := make(chan result, 2)
			for tenant, code := range map[string]string{"acme": codeA, "globex": codeB} {
				go func(tenant, code string) {
					pw := "password-chosen-through-" + tenant
					_, err := e.m.AcceptInvitation(concurrencytest.Context(ctx, unlocked), code, &pw, nil)
					results <- result{tenant, err}
				}(tenant, code)
			}
			release(2)
			wins := map[string]bool{}
			for i := 0; i < 2; i++ {
				r := <-results
				if r.err == nil {
					wins[r.tenant] = true
				} else if !unlocked {
					require.True(t, isInvalidInvitation(r.err), "%s: %v", r.tenant, r.err)
				}
			}
			id, err := e.store.IdentityByEmail(ctx, "new@example.com")
			require.NoError(t, err)
			admitting := 0
			for _, mem := range id.Memberships {
				if mem.Enabled && mem.AdmitsInvitedPassword {
					admitting++
				}
			}
			if unlocked {
				require.Equal(t, 2, admitting, "negative control: both redemptions must commit without the identity lock")
				return
			}
			require.Len(t, wins, 1, "exactly one tenant's code sets the password")
			require.Equal(t, 1, admitting, "only the winning tenant admits the invitation password")
			for tenant := range map[string]bool{"acme": true, "globex": true} {
				ia, err := e.m.Login(ctx, "new@example.com", "password-chosen-through-"+tenant)
				if !wins[tenant] {
					require.ErrorIs(t, err, ErrInvalidCredentials)
					continue
				}
				require.NoError(t, err)
				other := "globex"
				if tenant == "globex" {
					other = "acme"
				}
				_, err = e.m.SelectTenant(ctx, ia.IdentityToken, other)
				require.Error(t, err, "the winner's password must not enter the other tenant")
			}
		})
	}
}

// An operator granting a system role to an address while a tenant's invitation for it is
// redeemed with a password: the grant is refused for an identity whose password came from
// an invitation, so it must see a redemption that committed while it waited, and the
// redemption must see a grant that committed first. Neither order may leave an invitation
// password on an identity that holds a system role.
func TestPostgresSystemRoleGrantRacingAnInvitationPassword(t *testing.T) {
	for _, unlocked := range []bool{false, true} {
		t.Run(fmt.Sprintf("without_identity_lock=%t", unlocked), func(t *testing.T) {
			e := newMfaPgEnv(t)
			s, codeA, _ := inviteTwoTenants(t, e, "new@example.com")
			require.NoError(t, e.store.CreateRole(context.Background(), &iam.Role{Scope: iam.ScopeSystem, Token: iam.SuperuserRoleToken, Authorities: []string{"*"}}))
			// Only the redemption's password write parks; the grant's own writes do not.
			release := concurrencytest.Park(t, e.db, true, func(tx *gorm.DB) bool {
				set, ok := tx.Statement.Dest.(map[string]any)
				return ok && tx.Statement.Table == "iam_identities" && set["password_hash"] != nil
			})
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			accepted := make(chan error, 1)
			go func() {
				pw := "password-chosen-by-acme"
				_, err := e.m.AcceptInvitation(concurrencytest.Context(ctx, unlocked), codeA, &pw, nil)
				accepted <- err
			}()
			granted := make(chan error, 1)
			// The grant starts only once the redemption has read the identity and is parked
			// before its write: the window the grant must not slip through.
			require.Eventually(t, func() bool {
				var n int64
				e.db.Raw(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()
					AND wait_event_type = 'Lock' AND query LIKE '%pg_advisory_xact_lock_shared%'`).Scan(&n)
				return n == 1
			}, 15*time.Second, 10*time.Millisecond)
			go func() {
				_, err := s.SetSystemRoles(concurrencytest.Context(ctx, unlocked), "new@example.com", []string{iam.SuperuserRoleToken})
				granted <- err
			}()
			var grantErr error
			if unlocked {
				grantErr = <-granted
				require.NoError(t, grantErr, "negative control: the unlocked grant does not wait")
				release(1)
			} else {
				require.Eventually(t, func() bool {
					var n int64
					e.db.Raw(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()
						AND wait_event_type = 'Lock' AND query LIKE '%FOR UPDATE%'`).Scan(&n)
					return n == 1 || len(granted) > 0
				}, 15*time.Second, 10*time.Millisecond)
				require.Zero(t, len(granted), "the grant must wait for the redemption's hold on the identity")
				release(2)
			}
			require.NoError(t, <-accepted)
			if !unlocked {
				grantErr = <-granted
			}
			id, err := e.store.IdentityByEmail(ctx, "new@example.com")
			require.NoError(t, err)
			if unlocked {
				require.True(t, id.PasswordFromInvitation && len(id.SystemRoles) > 0,
					"negative control: the race must be able to leave an invitation password on a superuser")
				return
			}
			require.ErrorIs(t, grantErr, admin.ErrInvitationPassword)
			require.True(t, id.PasswordFromInvitation)
			require.Empty(t, id.SystemRoles)
			ia, err := e.m.Login(ctx, "new@example.com", "password-chosen-by-acme")
			require.NoError(t, err)
			require.False(t, ia.Superuser)
		})
	}
}

// An operator adding a membership while a tenant's invitation for the address is redeemed
// with a password: the addition is refused for an identity whose password came from an
// invitation (INVITATION_PASSWORD), so it must see a redemption that committed while it waited.
func TestPostgresMembershipAddRacingAnInvitationPassword(t *testing.T) {
	for _, unlocked := range []bool{false, true} {
		t.Run(fmt.Sprintf("without_identity_lock=%t", unlocked), func(t *testing.T) {
			e := newMfaPgEnv(t)
			s, codeA, _ := inviteTwoTenants(t, e, "new@example.com")
			tier, err := e.store.TenantTierByToken(context.Background(), "silver")
			require.NoError(t, err)
			require.NoError(t, e.store.CreateTenant(context.Background(), &iam.Tenant{Token: "initech", Enabled: true, TierID: tier.ID, PurgeState: iam.PurgeActive}))
			release := concurrencytest.Park(t, e.db, true, func(tx *gorm.DB) bool {
				set, ok := tx.Statement.Dest.(map[string]any)
				return ok && tx.Statement.Table == "iam_identities" && set["password_hash"] != nil
			})
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			accepted := make(chan error, 1)
			go func() {
				pw := "password-chosen-by-acme"
				_, err := e.m.AcceptInvitation(concurrencytest.Context(ctx, unlocked), codeA, &pw, nil)
				accepted <- err
			}()
			require.Eventually(t, func() bool {
				var n int64
				e.db.Raw(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()
					AND wait_event_type = 'Lock' AND query LIKE '%pg_advisory_xact_lock_shared%'`).Scan(&n)
				return n == 1
			}, 15*time.Second, 10*time.Millisecond)
			added := make(chan error, 1)
			go func() {
				_, err := s.AddMembership(concurrencytest.Context(ctx, unlocked), "new@example.com", "initech", nil)
				added <- err
			}()
			var addErr error
			if unlocked {
				addErr = <-added
				require.NoError(t, addErr, "negative control: the unlocked addition does not wait")
				release(1)
			} else {
				require.Eventually(t, func() bool {
					var n int64
					e.db.Raw(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()
						AND wait_event_type = 'Lock' AND (query LIKE '%FOR UPDATE%' OR query LIKE '%FOR NO KEY UPDATE%')`).Scan(&n)
					return n == 1 || len(added) > 0
				}, 15*time.Second, 10*time.Millisecond)
				require.Zero(t, len(added), "the addition must wait for the redemption's hold on the identity")
				release(2)
			}
			require.NoError(t, <-accepted)
			if !unlocked {
				addErr = <-added
			}
			id, err := e.store.IdentityByEmail(ctx, "new@example.com")
			require.NoError(t, err)
			has := false
			for _, mem := range id.Memberships {
				has = has || mem.TenantId == "initech"
			}
			if unlocked {
				require.True(t, id.PasswordFromInvitation && has, "negative control: the race must be able to add a membership beside an invitation password")
				return
			}
			require.ErrorIs(t, addErr, admin.ErrInvitationPassword)
			require.False(t, has)
		})
	}
}

func TestPostgresInvitationPasswordWaitsForAnOperatorMembershipGrant(t *testing.T) {
	t.Setenv("DC_IT_PGHOST", "127.0.0.1")
	e := newMfaPgEnv(t)
	const email, tenant = "new@example.com", "initech"
	s, code, _ := inviteTwoTenants(t, e, email)
	ctx, cancel := context.WithCancel(t.Context())
	var workers sync.WaitGroup
	proceed := make(chan struct{})
	release := sync.OnceFunc(func() { close(proceed) })
	defer func() {
		cancel()
		release()
		workers.Wait()
	}()
	tier, err := e.store.TenantTierByToken(ctx, "silver")
	require.NoError(t, err)
	require.NoError(t, e.store.CreateTenant(ctx, &iam.Tenant{Token: tenant, Enabled: true, TierID: tier.ID, PurgeState: iam.PurgeActive}))

	// Park the operator immediately before its INSERT, while its transaction
	// should still hold the lock. Record the backend so we can identify the blocker.
	parked := make(chan int, 1)
	const hook = "test:park_operator_membership_insert"
	require.NoError(t, e.db.Callback().Create().Before("gorm:create").Register(hook, func(tx *gorm.DB) {
		mem, ok := tx.Statement.Dest.(*iam.Membership)
		if !ok || mem.TenantId != tenant || tx.Error != nil {
			return
		}
		var pid int
		err := tx.Statement.ConnPool.QueryRowContext(tx.Statement.Context, "SELECT pg_backend_pid()").Scan(&pid)
		if err != nil {
			tx.AddError(err)
			return
		}
		parked <- pid
		<-proceed
	}))
	t.Cleanup(func() { e.db.Callback().Create().Remove(hook) })
	granted := make(chan error, 1)
	workers.Go(func() {
		_, err := s.AddMembership(ctx, email, tenant, nil)
		granted <- err
	})
	var grantPID int
	select {
	case grantPID = <-parked:
	case err := <-granted:
		t.Fatalf("operator grant returned before reaching the insert barrier: %v", err)
	}

	accepted := make(chan error, 1)
	workers.Go(func() {
		password := "password-chosen-through-invitation"
		_, err := e.m.AcceptInvitation(ctx, code, &password, nil)
		accepted <- err
	})
	// Wait for PostgreSQL to report the dependency, or for the redemption to
	// return while the insert is still parked. No elapsed time decides the order.
	for {
		select {
		case err := <-accepted:
			t.Fatalf("redemption returned while the operator grant was parked: %v", err)
		default:
		}
		var blocked bool
		require.NoError(t, e.db.WithContext(ctx).Raw(`SELECT EXISTS (
			SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'
				AND query LIKE '%iam_identities%FOR UPDATE%'
				AND ? = ANY(pg_blocking_pids(pid))
		)`, grantPID).Scan(&blocked).Error)
		if blocked {
			break
		}
	}

	release()
	require.NoError(t, <-granted)
	require.ErrorIs(t, <-accepted, admin.ErrInvalidInvitation)
	id, err := e.store.IdentityByEmail(ctx, email)
	require.NoError(t, err)
	require.Empty(t, id.PasswordHash, "the refused redemption must leave the identity without a password")
	membership, err := e.store.MembershipByIdentityTenant(ctx, id.ID, tenant)
	require.NoError(t, err)
	require.True(t, membership.Enabled)
}

// waitForOneLockWaiter returns once exactly one backend in this database is waiting on a lock.
func waitForOneLockWaiter(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.Eventually(t, func() bool {
		var n int64
		db.Raw(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&n)
		return n == 1
	}, 15*time.Second, 10*time.Millisecond)
}

// lockIdentityIn holds the identity row FOR UPDATE in tx, as deleting an identity and an
// operator's membership addition do before they write.
func lockIdentityIn(t *testing.T, tx *gorm.DB, id uint) {
	t.Helper()
	var held []iam.Identity
	require.NoError(t, tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("id = ?", id).Find(&held).Error)
	require.Len(t, held, 1)
}

func TestPostgresInvitationExpiresWhileWaitingForIdentityLock(t *testing.T) {
	e := newMfaPgEnv(t)
	const email = "new@example.com"
	_, code, _ := inviteTwoTenants(t, e, email)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	var workers sync.WaitGroup
	defer func() {
		cancel()
		workers.Wait()
	}()
	id, err := e.store.IdentityByEmail(ctx, email)
	require.NoError(t, err)
	digest := admin.InvitationDigest(code)
	inv, err := e.store.InvitationByDigest(ctx, digest)
	require.NoError(t, err)
	db := e.db.WithContext(core.WithSystemContext(ctx))
	holder := db.Begin()
	require.NoError(t, holder.Error)
	defer holder.Rollback()
	lockIdentityIn(t, holder, id.ID)

	now, err := rdb.WallNow(db, time.Now)
	require.NoError(t, err)
	expiresAt := now.Add(3 * time.Second)
	require.NoError(t, db.Model(inv).Update("expires_at", expiresAt).Error)
	accepted := make(chan error, 1)
	workers.Go(func() {
		password := "invitation-password"
		_, err := e.m.AcceptInvitation(ctx, code, &password, nil)
		accepted <- err
	})
	waitForOneLockWaiter(t, db)
	now, err = rdb.WallNow(holder, time.Now)
	require.NoError(t, err)
	require.True(t, now.Before(expiresAt), "acceptance must already be waiting while the invitation is still valid")
	require.NoError(t, holder.Exec("SELECT pg_sleep_until(?)", expiresAt).Error)
	require.NoError(t, holder.Commit().Error)
	assert.ErrorIs(t, <-accepted, admin.ErrInvalidInvitation)

	inv, err = e.store.InvitationByDigest(ctx, digest)
	require.NoError(t, err)
	assert.Nil(t, inv.AcceptedAt)
	mem, err := e.store.MembershipByID(ctx, inv.MembershipID)
	require.NoError(t, err)
	assert.False(t, mem.Enabled)
	assert.False(t, mem.AdmitsInvitedPassword)
	id, err = e.store.IdentityByEmail(ctx, email)
	require.NoError(t, err)
	assert.Empty(t, id.PasswordHash)
}

// An identity's deletion holds the identity and then deletes its memberships, which cascades
// to their invitations. A redemption of one of those invitations racing it must wait for the
// identity rather than hold the invitation: the deletion completes and the redemption finds
// the invitation gone. Holding the invitation first closes a cycle Postgres breaks by
// aborting one of the two.
func TestPostgresRedemptionRacingIdentityDeletionWaitsInsteadOfDeadlocking(t *testing.T) {
	e := newMfaPgEnv(t)
	_, codeA, _ := inviteTwoTenants(t, e, "new@example.com")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	id, err := e.store.IdentityByEmail(ctx, "new@example.com")
	require.NoError(t, err)

	holder := e.db.WithContext(core.WithSystemContext(ctx)).Begin()
	require.NoError(t, holder.Error)
	defer holder.Rollback()
	lockIdentityIn(t, holder, id.ID)

	accepted := make(chan error, 1)
	go func() {
		pw := "password-chosen-by-acme"
		_, err := e.m.AcceptInvitation(ctx, codeA, &pw, nil)
		accepted <- err
	}()
	waitForOneLockWaiter(t, e.db)

	for i := range id.Memberships {
		require.NoError(t, holder.Model(&id.Memberships[i]).Association("TenantRoles").Clear())
	}
	require.NoError(t, holder.Unscoped().Where("identity_id = ?", id.ID).Delete(&iam.Membership{}).Error,
		"the deletion must not wait on an invitation the redemption holds")
	require.NoError(t, holder.Commit().Error)
	require.ErrorIs(t, <-accepted, admin.ErrInvalidInvitation)
}

// A tenant's invitation of an existing person racing an operator's addition of the same person
// to the same tenant: the operator holds the identity, so the invitation must wait for it
// before it writes a membership. Writing first leaves its unique entry for the operator's
// insert to wait on while it waits on the identity, a cycle Postgres breaks by aborting one.
func TestPostgresTenantInvitationRacingAnOperatorAdditionWaitsInsteadOfDeadlocking(t *testing.T) {
	e := newMfaPgEnv(t)
	s, _, _ := inviteTwoTenants(t, e, "new@example.com")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	person, err := e.store.IdentityByEmail(ctx, "boss-acme@example.com")
	require.NoError(t, err)

	holder := e.db.WithContext(core.WithSystemContext(ctx)).Begin()
	require.NoError(t, holder.Error)
	defer holder.Rollback()
	lockIdentityIn(t, holder, person.ID)

	invited := make(chan error, 1)
	go func() {
		boss := auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "globex", Username: "boss-globex@example.com", Authorities: []string{"*"}})
		_, _, err := s.InviteMember(boss, admin.InviteInput{Email: person.Email})
		invited <- err
	}()
	waitForOneLockWaiter(t, e.db)

	require.NoError(t, holder.Create(&iam.Membership{IdentityID: person.ID, TenantId: "globex", Enabled: true}).Error,
		"the operator's insert must not wait on a membership the invitation wrote")
	require.NoError(t, holder.Commit().Error)
	require.ErrorIs(t, <-invited, admin.ErrAlreadyMember)
}
