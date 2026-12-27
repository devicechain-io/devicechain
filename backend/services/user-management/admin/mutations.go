// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package admin

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/emailaddr"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/iam"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// Admin control-plane errors. Sentinels so the resolver layer (or a future error
// mapper) can distinguish them without string matching.
var (
	ErrIdentityNotFound   = rdb.NewNotFound("identity not found")
	ErrMembershipNotFound = rdb.NewNotFound("membership not found")
	ErrTenantNotFound     = rdb.NewNotFound("tenant not found")
	// ErrAlreadyMember is a uniqueness conflict (one membership per identity and
	// tenant), so it carries extensions.code CONFLICT. dcctl's sim flow tolerates that
	// code on a re-run, which is what makes adding the membership idempotent.
	ErrAlreadyMember error = conflict.New("identity already has a membership in this tenant")
	// ErrMembershipOrphaned refuses re-enabling a membership that an identity provider
	// connection managed and that was disabled when the connection was deleted or stopped
	// serving the tenant. Nothing would ever revoke it again, so enabling it would turn a
	// grant the provider made into a permanent manual one. Remove it and add a membership on
	// purpose instead.
	ErrMembershipOrphaned = errors.New("this membership was managed by an identity provider connection that no longer exists or no longer serves this tenant; remove it and add a new membership instead of enabling it")
	// ErrMembershipManagedByIdp refuses edits that the next SSO sign-in would undo.
	ErrMembershipManagedByIdp = refuse(CodeManagedByIdp, "this membership is managed by an identity provider; to revoke access, disable the identity, remove the person from the provider's groups, or stop the connection serving the tenant")
)

// CreateIdentityInput is the data to create a global identity (ADR-033). Password
// is hashed here; SystemRoles are role tokens resolved in the system scope.
type CreateIdentityInput struct {
	Email    string
	Password string
	// FirstName / LastName are optional display text: trimmed, and nil or blank stores
	// NULL, the same rule every nullable name on the platform follows.
	FirstName   *string
	LastName    *string
	Enabled     bool
	SystemRoles []string
}

// CreateIdentity creates a global identity with the given system roles, hashing
// the password. The email is normalized; the unique constraint rejects a
// duplicate. Returns the freshly-loaded identity.
func (s *Service) CreateIdentity(ctx context.Context, in CreateIdentityInput) (*iam.Identity, error) {
	if strings.TrimSpace(in.Email) == "" {
		return nil, fmt.Errorf("email is required")
	}
	email, err := emailaddr.Canonical(in.Email)
	if err != nil {
		return nil, err
	}
	if in.Password == "" {
		return nil, fmt.Errorf("password is required")
	}
	roles, err := s.iam.CatalogueRolesByScopeTokens(ctx, iam.ScopeSystem, in.SystemRoles)
	if err != nil {
		return nil, err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	id := &iam.Identity{
		Email: email, FirstName: rdb.NullStrOf(in.FirstName), LastName: rdb.NullStrOf(in.LastName),
		Enabled: in.Enabled, PasswordHash: string(hash), SystemRoles: roles,
	}
	if err := s.iam.CreateIdentity(ctx, id); err != nil {
		return nil, err
	}
	return s.loadIdentity(ctx, email)
}

// SetIdentityEnabled enables or disables an identity (a disabled identity cannot
// authenticate).
func (s *Service) SetIdentityEnabled(ctx context.Context, email string, enabled bool) (*iam.Identity, error) {
	id, err := s.loadIdentity(ctx, email)
	if err != nil {
		return nil, err
	}
	if err := s.iam.SetIdentityEnabled(ctx, id, enabled); err != nil {
		return nil, err
	}
	return s.loadIdentity(ctx, email)
}

// CodeInvitationPassword is the wire code of ErrInvitationPassword.
const CodeInvitationPassword = "INVITATION_PASSWORD"

// ErrInvitationPassword refuses an operator grant to an identity whose password was set by
// accepting a tenant invitation (iam.Identity.PasswordFromInvitation).
//
// 🔴 SUCH A PASSWORD PROVES NOTHING ABOUT THE ADDRESS. The administrator who issued the
// invitation held the code too, and may have chosen it. A system role or a membership the
// operator grants is meant for the person who owns the address, so it is refused rather
// than handed to whoever chose the password, and refused LOUDLY rather than added in a
// state that password sign-ins silently cannot use. setPassword (the operator vouching for
// a password it hands over) or clearPassword lifts it.
var ErrInvitationPassword = &TenantRefusal{code: CodeInvitationPassword,
	msg: "this identity's password was set by accepting a tenant invitation, so it does not prove who owns the address; " +
		"set its password with setPassword (or remove it with clearPassword) first"}

// SetSystemRoles replaces an identity's system-role assignments. A non-empty set is refused
// for an identity whose password came from an invitation (ErrInvitationPassword).
//
// The check and the grant hold the identity's row lock, which an invitation redemption takes
// before it decides the identity was never used: a password set by a redemption that commits
// while this waits is seen here, and a grant that commits first is seen there.
func (s *Service) SetSystemRoles(ctx context.Context, email string, roleTokens []string) (*iam.Identity, error) {
	id, err := s.loadIdentity(ctx, email)
	if err != nil {
		return nil, err
	}
	err = s.iam.InTransaction(ctx, func(tx *iam.Store) error {
		if err := tx.LockIdentity(ctx, id.ID); err != nil {
			return err
		}
		locked, err := tx.IdentityByID(ctx, id.ID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrIdentityNotFound
		}
		if err != nil {
			return err
		}
		if len(roleTokens) > 0 && locked.PasswordFromInvitation {
			return ErrInvitationPassword
		}
		roles, err := tx.CatalogueRolesByScopeTokens(ctx, iam.ScopeSystem, roleTokens)
		if err != nil {
			return err
		}
		return tx.ReplaceSystemRoles(ctx, locked, roles)
	})
	if err != nil {
		return nil, err
	}
	return s.loadIdentity(ctx, email)
}

// SetPassword replaces an identity's password (hashed here).
func (s *Service) SetPassword(ctx context.Context, email, password string) (*iam.Identity, error) {
	if password == "" {
		return nil, fmt.Errorf("password is required")
	}
	id, err := s.loadIdentity(ctx, email)
	if err != nil {
		return nil, err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	if err := s.iam.SetPasswordHash(ctx, id, string(hash)); err != nil {
		return nil, err
	}
	return s.loadIdentity(ctx, email)
}

// DeleteIdentity removes an identity and its dependent rows. Idempotent: a missing
// identity returns (false, nil).
func (s *Service) DeleteIdentity(ctx context.Context, email string) (bool, error) {
	// IdentityForAdmin, so an identity whose stored email is not canonical can be removed.
	id, err := s.iam.IdentityForAdmin(ctx, email)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := s.iam.DeleteIdentity(ctx, s.secrets, id); err != nil {
		return false, err
	}
	return true, nil
}

// AddMembership binds an identity to an (existing) tenant with the given tenant
// roles and no scope. Rejects an unknown tenant and a duplicate membership.
func (s *Service) AddMembership(ctx context.Context, email, tenant string, roleTokens []string) (*iam.Identity, error) {
	return s.AddScopedMembership(ctx, email, tenant, roleTokens, nil)
}

// AddScopedMembership binds an identity to an (existing) tenant with the given tenant
// roles and scope (ADR-081; an empty scope is the whole tenant). The roles may be the
// catalogue's tenant-scope roles or the tenant's own. Rejects an unknown tenant and a
// duplicate membership.
func (s *Service) AddScopedMembership(ctx context.Context, email, tenant string, roleTokens []string, anchors []ScopeAnchorInput) (*iam.Identity, error) {
	scope, err := NormalizeScope(anchors)
	if err != nil {
		return nil, err
	}
	id, err := s.loadIdentity(ctx, email)
	if err != nil {
		return nil, err
	}
	if id.PasswordFromInvitation {
		return nil, ErrInvitationPassword
	}
	t, err := s.iam.TenantByToken(ctx, tenant)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrTenantNotFound
		}
		return nil, err
	}
	// A deleted tenant takes no new members (ADR-077). Its row survives only to reserve
	// the token, and the grant path refuses everyone, so a membership added here could
	// never be used: the identity would see the tenant in its menu and be told "invalid
	// credentials" on every attempt to enter, indistinguishable from a bad password.
	// It would also un-do DeleteTenant's zero-membership precondition after the fact.
	if t.PurgeState.Deleted() {
		return nil, ErrTenantDeleted
	}
	if _, err := s.iam.MembershipByIdentityTenant(ctx, id.ID, tenant); err == nil {
		return nil, ErrAlreadyMember
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	// Resolved here for its errors (an unknown role is refused before anything is locked);
	// the insert uses the roles as read again under the lock.
	if _, err := s.iam.AssignableRolesByTokens(ctx, tenant, roleTokens); err != nil {
		return nil, err
	}
	// The invitation-password refusal is decided again, and the membership written, under the
	// identity's row lock, which an invitation redemption takes before it decides: a password
	// a redemption sets while this waits is refused here, loudly, as it would be had it been
	// set first. FOR NO KEY UPDATE (LockIdentityForMembership) still conflicts with the
	// redemption's FOR UPDATE, but not with an older pod's foreign-key check on the identity
	// while it inserts the same membership: FOR UPDATE could deadlock with that insert.
	err = s.iam.InTransaction(ctx, func(tx *iam.Store) error {
		// Take the tenant before the identity, as InviteMember does. A purge
		// can have started (or the token changed hands) since the first read.
		current, err := tx.LockTenant(ctx, tenant)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrTenantDeleted
		}
		if err != nil {
			return err
		}
		if current.ID != t.ID || current.PurgeState.Deleted() {
			return ErrTenantDeleted
		}
		if err := tx.LockIdentityForMembership(ctx, id.ID); err != nil {
			return err
		}
		locked, err := tx.IdentityByID(ctx, id.ID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrIdentityNotFound
		}
		if err != nil {
			return err
		}
		if locked.PasswordFromInvitation {
			return ErrInvitationPassword
		}
		// The served caller's ceiling is judged here, on the roles as read in this transaction,
		// whatever the resolver decided earlier: it skips the role check when it sees the
		// membership already exists (the write's duplicate error answers that), and the
		// membership can be removed before this insert, which would then grant roles nobody
		// checked. See recheckAdminMembership.
		granted, err := tx.AssignableRolesByTokens(ctx, tenant, roleTokens)
		if err != nil {
			return err
		}
		if err := recheckAdminMembership(ctx, tx, id.Email, tenant, nil, granted); err != nil {
			return err
		}
		if err := CheckDelegatedAlarmRoles(tenant, granted, s.delegatedAlarmAck); err != nil {
			return err
		}
		_, err = tx.AddScopedMembership(ctx, id.ID, tenant, granted, scope, true)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.loadIdentity(ctx, email)
}

// SetMembershipScope replaces a membership's scope (ADR-081). An empty scope is the whole
// tenant.
//
// A change here (narrowing included, and the same holds for the role, enable and remove
// operations below) takes effect at the person's next token exchange, not by ending their
// session (ADR-081 decision 8, as amended 2026-10-16). Every exchange (refresh,
// selectTenant, the OAuth code and refresh grants) re-reads the membership and mints from
// it, so the next access token carries the new grant; one already issued runs to its expiry
// (at most the access lifetime, shorter for a scoped member). The session epoch is per
// IDENTITY, so rotating it here would sign the person out of every tenant they belong to,
// and would let one tenant's administrator do that to them at will.
func (s *Service) SetMembershipScope(ctx context.Context, email, tenant string, anchors []ScopeAnchorInput) (*iam.Identity, error) {
	scope, err := NormalizeScope(anchors)
	if err != nil {
		return nil, err
	}
	return s.changeMembership(ctx, email, tenant, func(tx *iam.Store, mem *iam.Membership) error {
		if !scopeWithin(scope, mem.Scope) {
			if err := CheckDelegatedAlarmRoles(tenant, mem.TenantRoles, s.delegatedAlarmAck); err != nil {
				return err
			}
		}
		return tx.SetMembershipScope(ctx, mem, scope)
	})
}

// SetMembershipRoles replaces a membership's tenant-role assignments. It takes effect at
// the next token exchange (see SetMembershipScope).
func (s *Service) SetMembershipRoles(ctx context.Context, email, tenant string, roleTokens []string) (*iam.Identity, error) {
	return s.changeMembership(ctx, email, tenant, func(tx *iam.Store, mem *iam.Membership) error {
		if err := s.checkMembershipEditable(ctx, tx, mem); err != nil {
			return err
		}
		roles, err := tx.AssignableRolesByTokens(ctx, tenant, roleTokens)
		if err != nil {
			return err
		}
		if err := recheckAdminMembership(ctx, tx, email, tenant, mem, roles); err != nil {
			return err
		}
		if !sameRoleSet(mem.TenantRoles, roles) {
			if err := CheckDelegatedAlarmRoles(tenant, roles, s.delegatedAlarmAck); err != nil {
				return err
			}
		}
		return tx.ReplaceMembershipRoles(ctx, mem, roles)
	})
}

// SetMembershipEnabled enables or disables a membership (a disabled membership
// cannot be selected for a tenant token).
//
// Neither direction is open on a membership a live connection manages for this tenant
// (MANAGED_BY_IDP): every SSO sign-in recomputes it, enabled exactly when the person's groups
// map to a role here, so the provider decides whether it is active. An operator's disable
// would be undone at the next sign-in, and an operator's enable would either be undone or
// contradict the provider until then, granting a tenant the provider has withheld.
func (s *Service) SetMembershipEnabled(ctx context.Context, email, tenant string, enabled bool) (*iam.Identity, error) {
	return s.changeMembership(ctx, email, tenant, func(tx *iam.Store, mem *iam.Membership) error {
		if err := s.checkMembershipEditable(ctx, tx, mem); err != nil {
			return err
		}
		// Past the check, a managed membership is orphaned: its connection is gone or no longer
		// serves the tenant, so nothing would ever recompute it, and enabling it would turn the
		// provider's grant into a permanent manual one. Disabling it stays open.
		if enabled && mem.ManagedBy != nil {
			return ErrMembershipOrphaned
		}
		if enabled && !mem.Enabled {
			if err := CheckDelegatedAlarmRoles(tenant, mem.TenantRoles, s.delegatedAlarmAck); err != nil {
				return err
			}
		}
		return tx.SetMembershipEnabled(ctx, mem, enabled)
	})
}

// RemoveMembership deletes an identity's membership in a tenant. The person's next token
// exchange for the tenant is refused (see SetMembershipScope); their sessions in other
// tenants are untouched.
func (s *Service) RemoveMembership(ctx context.Context, email, tenant string) (*iam.Identity, error) {
	return s.changeMembership(ctx, email, tenant, func(tx *iam.Store, mem *iam.Membership) error {
		if err := s.checkMembershipEditable(ctx, tx, mem); err != nil {
			return err
		}
		return tx.RemoveMembership(ctx, mem)
	})
}

// changeMembership runs fn on an identity's membership in a tenant, read under the identity's
// membership lock (FOR NO KEY UPDATE) in fn's transaction, after judging a served caller's
// authority over that membership as read there. A tenant-plane change takes the
// same lock before it reads the membership it decides on, so the two serialize: without it an
// operator's narrowing could commit between a tenant administrator's read and write, and the
// write, judged against the scope it read, would put the wider scope back without the checks
// a widening needs.
func (s *Service) changeMembership(ctx context.Context, email, tenant string, fn func(tx *iam.Store, mem *iam.Membership) error) (*iam.Identity, error) {
	id, err := s.loadIdentity(ctx, email)
	if err != nil {
		return nil, err
	}
	err = s.iam.InTransaction(ctx, func(tx *iam.Store) error {
		if err := tx.LockIdentityForMembership(ctx, id.ID); err != nil {
			return err
		}
		mem, err := tx.MembershipByIdentityTenant(ctx, id.ID, tenant)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrMembershipNotFound
		}
		if err != nil {
			return err
		}
		// The operator's authority over this membership is judged again on the row read
		// under the lock (recheckAdminMembership); SetMembershipRoles judges the roles it
		// grants there too.
		if err := recheckAdminMembership(ctx, tx, id.Email, tenant, mem, nil); err != nil {
			return err
		}
		return fn(tx, mem)
	})
	if err != nil {
		return nil, err
	}
	return s.loadIdentity(ctx, id.Email)
}

// checkMembershipEditable permits manual and orphaned grants. A live connection
// serving this tenant would overwrite an operator's edit on the next SSO sign-in.
func (s *Service) checkMembershipEditable(ctx context.Context, st *iam.Store, mem *iam.Membership) error {
	if mem.ManagedBy == nil {
		return nil
	}
	if _, err := st.IdpConnectionByID(ctx, *mem.ManagedBy); errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	} else if err != nil {
		return err
	}
	served, err := st.ConnectionTenants(ctx, *mem.ManagedBy)
	if err != nil {
		return err
	}
	if slices.Contains(served, mem.TenantId) {
		return ErrMembershipManagedByIdp
	}
	return nil
}

// loadIdentity resolves the identity an administrator names (iam.Store.IdentityForAdmin:
// canonical form first, then the stored spelling, so an identity whose stored email is not
// canonical can still be managed), mapping not-found to ErrIdentityNotFound.
func (s *Service) loadIdentity(ctx context.Context, email string) (*iam.Identity, error) {
	id, err := s.iam.IdentityForAdmin(ctx, email)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrIdentityNotFound
	}
	return id, err
}

// loadMembership resolves an identity and its membership in a tenant, mapping
// not-found to ErrIdentityNotFound / ErrMembershipNotFound.
func (s *Service) loadMembership(ctx context.Context, email, tenant string) (*iam.Identity, *iam.Membership, error) {
	id, err := s.loadIdentity(ctx, email)
	if err != nil {
		return nil, nil, err
	}
	mem, err := s.iam.MembershipByIdentityTenant(ctx, id.ID, tenant)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, ErrMembershipNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	return id, mem, nil
}
