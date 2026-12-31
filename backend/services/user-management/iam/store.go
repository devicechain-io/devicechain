// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/emailaddr"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrTierReorderMismatch is returned by ReorderTenantTiers when the supplied token list
// is not exactly the current tier set — a duplicate, an unknown token, or the wrong
// count. It is what turns the all-or-nothing requirement into an optimistic-concurrency
// guard against a stale client.
var ErrTierReorderMismatch = errors.New("reorder token list does not match the current tiers")

// Store is the persistence layer for the iam model. The entities are
// instance-global (not tenant-scoped), so every access goes through the system
// context: reads need no tenant filter, and writes must carry it to pass the
// fail-closed tenant guard (ADR-015) — the same lane the SigningKey uses.
type Store struct {
	db *rdb.RdbManager

	// NatsShardGroups bounds placement assignments when stream sharding is configured.
	// Set from the mounted instance document before using the store.
	NatsShardGroups *config.NatsShardGroupsConfiguration
}

// NewStore wraps an RdbManager.
func NewStore(db *rdb.RdbManager) *Store { return &Store{db: db} }

// sys returns a gorm handle scoped to the instance-global system context.
func (s *Store) sys(ctx context.Context) *gorm.DB {
	if tx, ok := ctx.Value(snapshotKey{}).(*gorm.DB); ok {
		return tx.WithContext(core.WithSystemContext(ctx))
	}
	return s.db.DB(core.WithSystemContext(ctx))
}

// AuditEvents reads this instance's user-management audit journal — the auth
// events (login/login_failed/refresh) plus the identity/role/tenant/membership
// administration mutations. It runs in the system context so the read is
// instance-wide (not tenant-scoped): the admin console is cross-tenant and must
// surface tenant-less auth events and every tenant's administrative changes. The
// query itself is the core-owned RdbManager.AuditEvents helper.
func (s *Store) AuditEvents(ctx context.Context, criteria rdb.AuditEventSearchCriteria) (*rdb.AuditEventSearchResults, error) {
	if InSnapshot(ctx) {
		return nil, fmt.Errorf("AuditEvents: %w", ErrOutsideSnapshot)
	}
	return s.db.AuditEvents(core.WithSystemContext(ctx), criteria)
}

// CountIdentities returns the number of identities — the guard a first-run seed
// uses to decide whether to create the superuser.
func (s *Store) CountIdentities(ctx context.Context) (int64, error) {
	var n int64
	err := s.sys(ctx).Model(&Identity{}).Count(&n).Error
	return n, err
}

// IdentityByEmail resolves a global identity by email, preloading its system
// roles and its memberships (each with its tenant roles) so login can return the
// membership list and mint either token tier without a second round trip. The
// caller passes an already-normalized (lower-cased) email.
func (s *Store) IdentityByEmail(ctx context.Context, email string) (*Identity, error) {
	var id Identity
	err := s.sys(ctx).
		Preload("SystemRoles").
		Preload("Memberships.TenantRoles").
		Where("email = ?", email).
		First(&id).Error
	if err != nil {
		return nil, err
	}
	return &id, nil
}

// IdentityForAdmin resolves the identity an ADMINISTRATOR names, for the actions that
// manage it (disable, delete, revoke its sessions, clear its password, unlink it, change
// its roles and memberships). It looks the address up in canonical form (emailaddr.Canonical)
// and, failing that, by the exact spelling given and by that spelling trimmed and
// lower-cased -- the form addresses were stored in before the canonical one -- so an
// identity whose stored email is not canonical can still be found and repaired or removed.
//
// 🔴 NEVER call this from a path that authenticates or issues a credential. Those look an
// address up by its canonical form only (IdentityByEmail), and refuse an identity whose
// stored email is not canonical; the fallback here exists only so such an identity is not
// beyond an administrator's reach.
//
// An address that is not canonicalisable and matches no stored spelling returns the
// emailaddr.Canonical error (emailaddr.ErrInvalid); one that is valid and matches nothing returns
// gorm.ErrRecordNotFound.
func (s *Store) IdentityForAdmin(ctx context.Context, raw string) (*Identity, error) {
	canonical, cerr := emailaddr.Canonical(raw)
	if cerr == nil {
		id, err := s.IdentityByEmail(ctx, canonical)
		if err == nil || !errors.Is(err, gorm.ErrRecordNotFound) {
			return id, err
		}
	}
	trimmed := strings.TrimSpace(raw)
	for _, spelling := range []string{trimmed, strings.ToLower(trimmed)} {
		if spelling == "" || (cerr == nil && spelling == canonical) {
			continue
		}
		id, err := s.IdentityByEmail(ctx, spelling)
		if err == nil || !errors.Is(err, gorm.ErrRecordNotFound) {
			return id, err
		}
	}
	if cerr != nil {
		return nil, cerr
	}
	return nil, gorm.ErrRecordNotFound
}

// ListIdentities returns every identity, preloading system roles and memberships
// (each with its tenant roles) so the admin console can render the full directory
// in one call. Ordered by email for a stable listing.
func (s *Store) ListIdentities(ctx context.Context) ([]Identity, error) {
	var ids []Identity
	err := s.sys(ctx).
		Preload("SystemRoles").
		Preload("Memberships.TenantRoles").
		Order("email").
		Find(&ids).Error
	return ids, err
}

// ListTenants returns every control-plane tenant row (ADR-033), ordered by token,
// each with its tier preloaded (ADR-065) — the tier is a required FK, so a tenant
// read without it is incomplete by construction.
func (s *Store) ListTenants(ctx context.Context) ([]Tenant, error) {
	var tenants []Tenant
	err := s.sys(ctx).Joins("Tier").Order("iam_tenants.token").Find(&tenants).Error
	return tenants, err
}

// DefaultOrder implements rdb.Sortable. The token is unique.
func (Tenant) DefaultOrder() string { return "iam_tenants.token" }

// TenantAdmissions returns one page of every tenant's token and creation time, in token order,
// and the cursor of the next page if there is one. Like LiveTenantChoices it reads no more of the
// row than that. The table has no tenant column, so the caller's context reads all of it.
func (s *Store) TenantAdmissions(ctx context.Context, after string) ([]Tenant, *string, error) {
	tenants, page, next, err := rdb.FindKeysetPage(ctx, s.db, &Tenant{},
		func(db *gorm.DB) *gorm.DB { return db.Select("iam_tenants.token", "iam_tenants.created_at") },
		rdb.KeysetPage{After: after, Feed: "tenant-admissions", PageSize: rdb.MaxPageSize},
		func(tenant Tenant) string { return tenant.Token },
		func(db *gorm.DB, token string) *gorm.DB { return db.Where("iam_tenants.token > ?", token) })
	if err != nil || !*page.HasMore {
		next = nil
	}
	return tenants, next, err
}

// LiveTenantChoices returns at most limit enabled, active tenants ordered by token, with
// only the token, name and live state read: a tenant chooser needs nothing else, and a full row carries
// the tier, config and an inline branding logo that thousands of tenants would turn into
// hundreds of megabytes.
func (s *Store) LiveTenantChoices(ctx context.Context, limit int) ([]Tenant, error) {
	var tenants []Tenant
	err := s.sys(ctx).Select("iam_tenants.token", "iam_tenants.name", "iam_tenants.enabled", "iam_tenants.purge_state").
		Where("iam_tenants.enabled = ? AND iam_tenants.purge_state = ?", true, PurgeActive).
		Order("iam_tenants.token").Limit(limit).Find(&tenants).Error
	return tenants, err
}

// CreateIdentity inserts an identity (with any associated roles/memberships set
// on the struct).
func (s *Store) CreateIdentity(ctx context.Context, id *Identity) error {
	if err := requireCanonicalEmail(id.Email); err != nil {
		return err
	}
	return s.sys(ctx).Create(id).Error
}

// UnknownCatalogueRoleError identifies an unknown catalogue token without changing
// the validation message returned to existing callers.
type UnknownCatalogueRoleError struct {
	Scope RoleScope
	Token string
}

func (e *UnknownCatalogueRoleError) Error() string {
	return fmt.Sprintf("no %s role with token %q", e.Scope, e.Token)
}

// CatalogueRolesByScopeTokens resolves a set of role tokens within a single scope of the
// operator's CATALOGUE, erroring if any token is unknown — so an assignment that names a
// non-existent (or wrong-scope) role fails closed rather than silently granting nothing.
// Duplicate input tokens are de-duplicated.
//
// It never resolves a role a tenant owns (ADR-081): system roles and identity-provider
// grants are catalogue-only. A tenant's assignments resolve through AssignableRolesByTokens,
// which adds that tenant's own roles and nobody else's.
func (s *Store) CatalogueRolesByScopeTokens(ctx context.Context, scope RoleScope, tokens []string) ([]Role, error) {
	want := make(map[string]struct{}, len(tokens))
	uniq := make([]string, 0, len(tokens))
	for _, t := range tokens {
		if _, ok := want[t]; ok {
			continue
		}
		want[t] = struct{}{}
		uniq = append(uniq, t)
	}
	if len(uniq) == 0 {
		return nil, nil
	}
	var roles []Role
	if err := catalogueRoles(s.sys(ctx), scope).Where("token IN ?", uniq).Find(&roles).Error; err != nil {
		return nil, err
	}
	if len(roles) != len(uniq) {
		found := make(map[string]struct{}, len(roles))
		for _, r := range roles {
			found[r.Token] = struct{}{}
		}
		for _, t := range uniq {
			if _, ok := found[t]; !ok {
				return nil, &UnknownCatalogueRoleError{Scope: scope, Token: t}
			}
		}
	}
	return roles, nil
}

func catalogueRoles(db *gorm.DB, scope RoleScope) *gorm.DB {
	return db.Where("scope = ? AND tenant_id IS NULL", scope)
}

// SetIdentityEnabled flips an identity's enabled flag in place.
//
// DISABLING also rotates the session epoch, in the same UPDATE, which ends every
// refresh and identity token minted before it. The enabled check alone already
// refuses them while the identity stays disabled; the rotation is what stops a
// later RE-enable from bringing every stolen token still in the refresh store back
// to life. Enabling writes the flag only: rotating there would end the sessions of
// an identity that was already enabled, for no credential event at all.
func (s *Store) SetIdentityEnabled(ctx context.Context, id *Identity, enabled bool) error {
	fields := map[string]any{"enabled": enabled}
	if !enabled {
		fields["session_epoch"] = NewSessionEpoch()
	}
	if err := s.sys(ctx).Model(id).Updates(fields).Error; err != nil {
		return err
	}
	if epoch, ok := fields["session_epoch"].(string); ok {
		id.SessionEpoch = epoch
	}
	return nil
}

// SetPasswordHash replaces an identity's bcrypt hash AND rotates its session epoch
// in the same UPDATE, so a password reset ends every refresh token and identity
// token minted before it. The two are one write on purpose: a reset that changed the
// hash but left the epoch would let a stolen refresh token keep rotating for as long
// as it is used, and no caller can forget a rotation that is not theirs to perform.
//
// It is the OPERATOR's way of setting a password, so it also clears PasswordFromInvitation:
// the operator vouches for the password everywhere the identity is a member.
func (s *Store) SetPasswordHash(ctx context.Context, id *Identity, hash string) error {
	epoch := NewSessionEpoch()
	if err := s.sys(ctx).Model(id).Updates(map[string]any{
		"password_hash":            hash,
		"session_epoch":            epoch,
		"password_from_invitation": false,
	}).Error; err != nil {
		return err
	}
	id.PasswordHash = hash
	id.SessionEpoch = epoch
	id.PasswordFromInvitation = false
	return nil
}

// ErrInvitedPasswordUnavailable means the identity no longer has an empty password slot.
var ErrInvitedPasswordUnavailable = errors.New("the invitation can no longer set this identity's password")

// SetInvitedPasswordHash sets the password of an identity redeeming an invitation code: the
// hash, a fresh session epoch, PasswordFromInvitation, and the vouch of the accepting
// membership alone. The password then admits a password sign-in only to that tenant until
// another tenant vouches for it (AdmitInvitedPassword) or the operator sets a password.
// During a rolling upgrade, this predicate protects a new redemption when an old writer
// commits a password first. The reverse order and old membership writers still depend on
// the rollout completing so every writer takes the identity lock.
func (s *Store) SetInvitedPasswordHash(ctx context.Context, id *Identity, mem *Membership, hash string) error {
	epoch := NewSessionEpoch()
	var row Identity
	res := s.sys(ctx).Model(&row).Where("id = ?", id.ID).Where("password_hash = ?", "").Updates(map[string]any{
		"password_hash":            hash,
		"session_epoch":            epoch,
		"password_from_invitation": true,
	})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return ErrInvitedPasswordUnavailable
	}
	if err := s.AdmitInvitedPassword(ctx, mem); err != nil {
		return err
	}
	id.PasswordHash = hash
	id.SessionEpoch = epoch
	id.PasswordFromInvitation = true
	id.UpdatedAt = row.UpdatedAt
	return nil
}

// AdmitInvitedPassword records that a membership's tenant vouched for the identity's
// invitation password.
func (s *Store) AdmitInvitedPassword(ctx context.Context, mem *Membership) error {
	if err := s.sys(ctx).Model(mem).Update("admits_invited_password", true).Error; err != nil {
		return err
	}
	mem.AdmitsInvitedPassword = true
	return nil
}

// ReplaceSystemRoles replaces an identity's system-role assignments with roles.
func (s *Store) ReplaceSystemRoles(ctx context.Context, id *Identity, roles []Role) error {
	return s.sys(ctx).Model(id).Association("SystemRoles").Replace(roles)
}

// DeleteIdentity removes an identity and its dependent rows in one transaction:
// the system-role join, every membership's tenant-role join, and the memberships
// themselves — so no orphaned join rows survive (intra-iam cascade, ADR-033). The
// caller passes an identity loaded with its Memberships preloaded.
//
// Deletes are Unscoped (hard): the iam entities embed gorm.Model, so a default
// delete would only set deleted_at and leave the row occupying the unique email
// (and identity+tenant) index, blocking re-creation of the same email/membership.
// An admin "delete" frees the slot immediately; the audit trail lives in the
// separate auth-event log, not in tombstoned identity rows.
//
// Deleting ends the identity's sessions without touching the epoch here: the row
// is gone, so nothing can match a token's epoch against it, and an identity created
// again under the same email is a NEW row that BeforeCreate gives a fresh epoch —
// so the old person's refresh tokens (keyed by email) do not come back with it.
//
// store is the secret store the identity's second-factor seed is sealed in (see RemoveMfa).
//
// A write that holds a group of the identity's directory can meet this one in the opposite order
// (scimWrite). If PostgreSQL ends this side it runs again, and if that does not help it is
// refused as stale: nothing was deleted and the same call can succeed.
func (s *Store) DeleteIdentity(ctx context.Context, store secrets.SecretStore, id *Identity) error {
	err := retryOnConflict(ctx, "An identity's deletion", func() error { return s.deleteIdentity(ctx, store, id) })
	if rdb.IsTransactionConflict(err) {
		return errIdentityBusy
	}
	return err
}

var errIdentityBusy = rdb.NewStaleWriteError("identity")

func (s *Store) deleteIdentity(ctx context.Context, store secrets.SecretStore, id *Identity) error {
	return s.sys(ctx).Transaction(func(tx *gorm.DB) error {
		// The second factor's sealed seed lives in the secrets table, which no foreign key
		// reaches, so it is removed here, in this transaction. store may be nil only for an
		// identity with no factor; one that has a factor is refused before anything is deleted.
		// Lock the identity row first, as an enrolment does, so a delete and an enrolment for the
		// same identity serialize: otherwise the enrolment's seed can be sealed after this
		// transaction looked for factors, and survive the identity it belonged to. (Find, not
		// First: an identity already gone is not an error here.)
		var locked []Identity
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").
			Where("id = ?", id.ID).Find(&locked).Error; err != nil {
			return err
		}
		if _, err := removeMfaIn(ctx, tx, store, id.ID); err != nil {
			return err
		}
		if err := tx.Model(id).Association("SystemRoles").Clear(); err != nil {
			return err
		}
		for i := range id.Memberships {
			if err := tx.Model(&id.Memberships[i]).Association("TenantRoles").Clear(); err != nil {
				return err
			}
		}
		if err := tx.Unscoped().Where("identity_id = ?", id.ID).Delete(&Membership{}).Error; err != nil {
			return err
		}
		// The external accounts linked to this identity go with it. A link left behind would
		// name an identity that no longer exists, and an identity created again at the same
		// email must start with NO links — inheriting one is account takeover by recycling.
		if err := tx.Where("identity_id = ?", id.ID).Delete(&IdentityLink{}).Error; err != nil {
			return err
		}
		// Nor may a pending link request outlive the identity it names (it holds only the
		// email). Approving one later would otherwise bind an external account to whoever
		// holds that email NEXT; approval also re-resolves the identity, but a request that
		// cannot be approved should not be offered.
		if err := tx.Where("email = ?", id.Email).Delete(&SsoLinkRequest{}).Error; err != nil {
			return err
		}
		if err := versionScimGroupsOf(tx, id.ID); err != nil {
			return err
		}
		return tx.Unscoped().Delete(id).Error
	})
}

// IdentityByID resolves a global identity by primary key, with the same preloads as
// IdentityByEmail, or returns gorm.ErrRecordNotFound.
func (s *Store) IdentityByID(ctx context.Context, id uint) (*Identity, error) {
	var out Identity
	err := s.sys(ctx).
		Preload("SystemRoles").
		Preload("Memberships.TenantRoles").
		Where("id = ?", id).
		First(&out).Error
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// TenantByToken reads the tenant and its tier in one statement. A separate
// preload can see the old tier edited or deleted after a reassignment.
func (s *Store) TenantByToken(ctx context.Context, token string) (*Tenant, error) {
	var t Tenant
	if err := s.sys(ctx).Joins("Tier").Where("iam_tenants.token = ?", token).First(&t).Error; err != nil {
		return nil, err
	}
	return &t, nil
}

// TenantIncarnation is the row ID that holds the token now. A recreated tenant has another.
func (s *Store) TenantIncarnation(ctx context.Context, token string) (uint, error) {
	t, err := s.TenantByToken(ctx, token)
	if err != nil {
		return 0, err
	}
	return t.ID, nil
}

// MembershipTenants reads the tenant fields used by the sign-in roster in one
// statement. The membership subquery keeps the SQL parameter count fixed.
func (s *Store) MembershipTenants(ctx context.Context, identityID uint) (map[string]*Tenant, error) {
	db := s.sys(ctx)
	memberTokens := db.Model(&Membership{}).Select("tenant_id").Where("identity_id = ?", identityID)
	var tenants []Tenant
	if err := db.Select("iam_tenants.token, iam_tenants.name, iam_tenants.enabled, "+
		"iam_tenants.purge_state, iam_tenants.sso_enforced, iam_tenants.mfa_required").
		Joins("Tier").Where("iam_tenants.token IN (?)", memberTokens).Find(&tenants).Error; err != nil {
		return nil, err
	}
	byToken := make(map[string]*Tenant, len(tenants))
	for i := range tenants {
		byToken[tenants[i].Token] = &tenants[i]
	}
	return byToken, nil
}

// MembershipByIdentityTenant resolves an identity's membership in a tenant (with
// its tenant roles preloaded), or returns gorm.ErrRecordNotFound.
func (s *Store) MembershipByIdentityTenant(ctx context.Context, identityID uint, tenant string) (*Membership, error) {
	var m Membership
	if err := s.sys(ctx).Preload("TenantRoles").
		Where("identity_id = ? AND tenant_id = ?", identityID, tenant).First(&m).Error; err != nil {
		return nil, err
	}
	return &m, nil
}

// ReplaceMembershipRoles replaces a membership's tenant-role assignments.
func (s *Store) ReplaceMembershipRoles(ctx context.Context, mem *Membership, roles []Role) error {
	return s.sys(ctx).Model(mem).Association("TenantRoles").Replace(roles)
}

// SetMembershipEnabled flips a membership's enabled flag in place.
func (s *Store) SetMembershipEnabled(ctx context.Context, mem *Membership, enabled bool) error {
	return s.sys(ctx).Model(mem).Update("enabled", enabled).Error
}

// RemoveMembership deletes a membership and its tenant-role join rows in one
// transaction (intra-iam cascade). Unscoped (hard) delete so the identity can be
// re-added to the same tenant without colliding on the soft-deleted row's
// (identity, tenant) unique index — see DeleteIdentity.
func (s *Store) RemoveMembership(ctx context.Context, mem *Membership) error {
	return s.sys(ctx).Transaction(func(tx *gorm.DB) error {
		// Acceptance locks the identity, then the invitation, then writes the
		// membership. Serialize on that identity before the delete can hold the
		// membership and wait for the invitation through ON DELETE CASCADE.
		if err := lockIdentityForMembership(tx, mem.IdentityID); err != nil {
			return err
		}
		if err := tx.Model(mem).Association("TenantRoles").Clear(); err != nil {
			return err
		}
		return tx.Unscoped().Delete(mem).Error
	})
}

// UpsertCatalogueRole returns the catalogue role for (scope, token), creating it from r if
// absent. On a hit r is overwritten with the stored row; on a miss r is inserted as-is.
//
// 🔴 The tenant_id IS NULL is not decoration. A struct condition skips the nil TenantID,
// so without it the lookup matched a TENANT's role of the same token — and an upsert meant
// for the catalogue returned, and its caller then trusted, one tenant's role.
func (s *Store) UpsertCatalogueRole(ctx context.Context, r *Role) error {
	return s.sys(ctx).Where(Role{Scope: r.Scope, Token: r.Token}).Where("tenant_id IS NULL").FirstOrCreate(r).Error
}

// CatalogueRoleByScopeToken resolves a single CATALOGUE role by its (scope, token)
// identity. A role a tenant owns is never returned: the admin plane's role operations are
// the operator's catalogue, and a tenant's own roles are managed on its own plane.
func (s *Store) CatalogueRoleByScopeToken(ctx context.Context, scope RoleScope, token string) (*Role, error) {
	var r Role
	err := s.sys(ctx).Where("scope = ? AND token = ? AND tenant_id IS NULL", scope, token).First(&r).Error
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// LockCatalogueRole pins a previously resolved catalogue role until the transaction ends.
func (s *Store) LockCatalogueRole(ctx context.Context, role Role, strength string) (*Role, error) {
	return rdb.LockPinned[Role](s.sys(ctx).Where("scope = ? AND token = ? AND tenant_id IS NULL", role.Scope, role.Token), role.ID, strength)
}

// ListCatalogueRoles returns the operator's role catalogue, optionally filtered to a single
// scope, ordered by scope then token for a stable listing. Roles a tenant owns are not in
// it (ADR-081).
func (s *Store) ListCatalogueRoles(ctx context.Context, scope *RoleScope) ([]Role, error) {
	q := s.sys(ctx).Where("tenant_id IS NULL").Order("scope").Order("token")
	if scope != nil {
		q = q.Where("scope = ?", *scope)
	}
	var roles []Role
	err := q.Find(&roles).Error
	return roles, err
}

// CreateRole inserts a new role, catalogue or tenant-owned as r.TenantID says; a duplicate
// token on the same side violates a unique index and surfaces as an error.
func (s *Store) CreateRole(ctx context.Context, r *Role) error {
	return s.sys(ctx).Create(r).Error
}

// UpdateRole also guards the snapshot used to validate an edit when the
// caller supplied no version. Authority checks must hold at write time.
func (s *Store) UpdateRole(ctx context.Context, r *Role) error {
	return s.SaveRoleIfUnmoved(ctx, r)
}

// ErrRoleConflict tells an editor to reload a role that changed since it was read.
var ErrRoleConflict = rdb.NewStaleWriteError("role")

// SaveRoleIfUnmoved atomically persists an already validated role only while its
// loaded version still matches. Keep the loaded record for audit identity.
func (s *Store) SaveRoleIfUnmoved(ctx context.Context, r *Role) error {
	return updateIAMRecord(s.sys(ctx), r, r.ID, r.UpdatedAt, map[string]any{
		"name": r.Name, "description": r.Description, "authorities": r.Authorities,
	}, ErrRoleConflict)
}

// DeleteRole clears the role's assignment join rows (from the identity system-role,
// membership tenant-role and service-account role join tables) and hard-deletes it, so a
// deleted role leaves no dangling assignment. The join-table names match the
// many2many tags on Identity.SystemRoles / Membership.TenantRoles; like every
// other unqualified table reference here they resolve via the connection's
// schema search path.
func (s *Store) DeleteRole(ctx context.Context, r *Role) error {
	return s.sys(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("DELETE FROM iam_identity_system_roles WHERE role_id = ?", r.ID).Error; err != nil {
			return err
		}
		if err := tx.Exec("DELETE FROM iam_membership_tenant_roles WHERE role_id = ?", r.ID).Error; err != nil {
			return err
		}
		if err := tx.Exec("DELETE FROM iam_service_account_roles WHERE role_id = ?", r.ID).Error; err != nil {
			return err
		}
		return tx.Unscoped().Delete(r).Error
	})
}

// CreateTenant inserts a new control-plane tenant; a duplicate token violates the
// unique index.
func (s *Store) CreateTenant(ctx context.Context, t *Tenant) error {
	return s.sys(ctx).Create(t).Error
}

// UpdateTenant writes only the admin fields supplied by the caller. Select
// preserves the Config serializer and writes explicit nil and false values.
func (s *Store) UpdateTenant(ctx context.Context, t *Tenant, columns []string, expected *string) error {
	return updateCatalogRow(s.sys(ctx), t, t.ID, &t.Revision, columns, expected)
}

// UpdateTenantFields writes only the named columns of an already-loaded tenant,
// leaving every other column untouched. Passed a map, GORM writes each key even
// when its value is nil (a typed nil pointer sets the column to NULL) — unlike a
// struct update, which skips zero values — so this is how a nullable-override
// column (e.g. a branding_* field, ADR-038) is set OR cleared-to-inherit. A no-op
// for an empty map. Mirrors UpdateIdentityFields.
func (s *Store) UpdateTenantFields(ctx context.Context, t *Tenant, fields map[string]any) error {
	if len(fields) == 0 {
		return nil
	}
	return updateCatalogFields(s.sys(ctx), t, fields)
}

// SetTenantEnabled flips a tenant's enabled flag in place.
func (s *Store) SetTenantEnabled(ctx context.Context, t *Tenant, enabled bool) error {
	return setTenantEnabled(s.sys(ctx), t, enabled)
}

func setTenantEnabled(tx *gorm.DB, t *Tenant, enabled bool) error {
	return updateCatalogFields(tx, t, map[string]any{"enabled": enabled})
}

// ErrTenantPurging is returned when a tenant's purge has begun.
var ErrTenantPurging = errors.New("tenant is being deleted")

// SetTenantEnabledAndBumpGeneration writes the enabled flag and advances the fence in
// one transaction, even for an unchanged value. Separate transactions could disable,
// re-enable and bump, then bump the disable: its late kill would close the fence at
// the enabled tenant's newest generation indefinitely.
// The head is locked FIRST to serialize lifecycle changes for this tenant before
// either write. A kill must carry this transaction's generation, so a later re-enable
// has a strictly greater generation and reopens the fence regardless of publish order.
// The tenant row is then locked and a tenant whose purge has begun is refused with
// ErrTenantPurging; the refusal rolls back the whole transaction, a head row it
// created included. Head before tenant is the order older pods take during a rolling
// upgrade too, so the two cannot deadlock.
func (s *Store) SetTenantEnabledAndBumpGeneration(ctx context.Context, t *Tenant, enabled bool) (int, error) {
	var generation int
	err := s.sys(ctx).Transaction(func(tx *gorm.DB) error {
		head, err := lockAgentPolicyHead(tx, t.Token)
		if err != nil {
			return err
		}
		var tenant Tenant
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("token = ?", t.Token).First(&tenant).Error; err != nil {
			return err
		}
		// Before tokens were retired for good, a completed purge released the token to another tenant.
		if tenant.ID != t.ID {
			return ErrTenantPurging
		}
		if tenant.PurgeState.Deleted() {
			return ErrTenantPurging
		}
		if enabled && control.Enforced {
			// The row is locked above. The table's own check refuses this too, unreadably.
			pending, err := tenantCreationPending(tx, t.ID)
			if err != nil {
				return err
			}
			if pending != nil && *pending {
				return ErrTenantCreationUnfinished
			}
		}
		if err := setTenantEnabled(tx, t, enabled); err != nil {
			return err
		}
		head.ActuationGeneration++
		if err := tx.Save(head).Error; err != nil {
			return err
		}
		generation = head.ActuationGeneration
		return nil
	})
	return generation, err
}

// BeginLockedTenantPurge allocates a new epoch while the caller holds LockTenant
// on the active tenant. Completed records survive token reuse. Readers in other
// areas order fences by epoch, even when the clock repeats or moves backwards.
func (s *Store) BeginLockedTenantPurge(ctx context.Context, t *Tenant) error {
	db := s.sys(ctx)
	// The first entry in the descending index scan is MAX(epoch). Selecting
	// the column directly also preserves its time type on SQLite.
	var latest TenantPurge
	res := db.Select("epoch").Where("token = ?", t.Token).Order("epoch DESC").Limit(1).Find(&latest)
	if res.Error != nil {
		return res.Error
	}
	now, err := rdb.WallNow(db, time.Now)
	if err != nil {
		return err
	}
	epoch := now.UTC().Truncate(time.Microsecond)
	if res.RowsAffected != 0 && !epoch.After(latest.Epoch) {
		epoch = latest.Epoch.UTC().Add(time.Microsecond)
	}
	if err := s.BeginTenantPurge(ctx, t, epoch); err != nil {
		return err
	}
	if epoch.Sub(now) > 5*time.Minute {
		log.Warn().Str("tenant", t.Token).Time("epoch", epoch).Time("databaseTime", now).
			Msg("Purge epoch is ahead of the database clock. The token stays reserved until at least that epoch plus the token hold and mint margin.")
	}
	return nil
}

// BeginTenantPurge cuts a tenant's access and starts its ADR-077 purge: disabled, in
// state `purging`, stamped with the epoch that dates the cut.
//
// 🔴 THERE IS DELIBERATELY NO DeleteTenant ANY MORE. Hard-deleting the row freed the
// token, and the token is the isolation key every other area stores — so the next
// tenant created at that token inherited the deleted one's devices, telemetry and
// secrets. Removing the method rather than documenting the hazard makes the mistake a
// compile error instead of a code-review question.
//
// The caller must ensure no memberships still reference the tenant
// (see CountMembershipsInTenant) — that is what actually revokes human access; this
// marks the tenant so nothing can mint a token for it or re-create it afterwards.
//
// 🔴 THE DELETION RECORD IS OPENED IN THE SAME TRANSACTION AS THE CUT. A purging tenant
// therefore always has its own record at its own epoch. If the record were left to the
// coordinator's first pass, then between the delete and that pass the newest record for the
// token would be a PREDECESSOR's completed one, and anything asking "is acme erased?" by token
// would be told yes about data it had not touched. Making the record exist from the first
// instant removes the window, rather than asking every reader to guard against it.
func (s *Store) BeginTenantPurge(ctx context.Context, t *Tenant, epoch time.Time) error {
	return s.sys(ctx).Transaction(func(tx *gorm.DB) error {
		if err := updateCatalogFields(tx, t, map[string]any{
			"enabled":     false,
			"purge_state": PurgePurging,
			"purge_epoch": epoch,
		}); err != nil {
			return err
		}
		rec := TenantPurge{Token: t.Token, Epoch: epoch}
		// A collision here would bind a new cut to an earlier deletion.
		// Only the coordinator resuming an existing cut may reuse a record.
		return tx.Create(&rec).Error
	})
}

// ListTenantTiers returns the tier catalog (ADR-065) in the operator's arranged order
// (ADR-065 S5c): display_order ascending, ties broken by token so the listing is stable
// and, before anyone arranges the tiers, alphabetical rather than insertion-ordered.
func (s *Store) ListTenantTiers(ctx context.Context) ([]TenantTier, error) {
	var tiers []TenantTier
	err := s.sys(ctx).Order("display_order, token").Find(&tiers).Error
	return tiers, err
}

// ReorderTenantTiers sets display_order to match the given token order (ADR-065 S5c):
// the token at index i gets display_order i. It is all-or-nothing — the tokens must be
// exactly the current catalog, no more and no fewer — so a stale client (one that has
// not seen a tier another operator just added, or just deleted) is refused rather than
// silently dropping the tier it could not see to the top. That makes the full-set
// requirement a free optimistic-concurrency check, not busywork.
//
// Presentation only: display_order feeds ListTenantTiers' sort and nothing else. See
// TenantTier.DisplayOrder for why it is not a rank.
func (s *Store) ReorderTenantTiers(ctx context.Context, orderedTokens, expectedOrder []string) error {
	return s.sys(ctx).Transaction(func(tx *gorm.DB) error {
		// FOR UPDATE on the read: two concurrent reorders now serialize on these rows
		// instead of updating them in different orders and deadlocking (Postgres would
		// kill one with a raw deadlock error, not ErrTierReorderMismatch). The second
		// reorder blocks until the first commits, then sees its result.
		var tiers []TenantTier
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Order("id").Find(&tiers).Error; err != nil {
			return err
		}

		// Read the listing order after acquiring the locks. Sorting before a
		// blocked FOR UPDATE can reflect the previous writer's old order.
		if expectedOrder != nil {
			var current []string
			if err := tx.Model(&TenantTier{}).Order("display_order, token").Pluck("token", &current).Error; err != nil {
				return err
			}
			if !slices.Equal(expectedOrder, current) {
				return ErrCatalogConflict
			}
		}

		// VALIDATE THE WHOLE PERMUTATION BEFORE WRITING ANYTHING. The transaction would
		// roll back a partial write anyway, but validating first means a rejected reorder
		// never issues a single UPDATE — the guarantee does not lean on rollback alone,
		// and the writes below run only once the input is known to be a true permutation.
		if len(tiers) != len(orderedTokens) {
			return fmt.Errorf("%w: reorder must list every tier exactly once (have %d, got %d)",
				ErrTierReorderMismatch, len(tiers), len(orderedTokens))
		}
		byToken := make(map[string]*TenantTier, len(tiers))
		for i := range tiers {
			byToken[tiers[i].Token] = &tiers[i]
		}
		seen := make(map[string]bool, len(orderedTokens))
		for _, tok := range orderedTokens {
			if _, ok := byToken[tok]; !ok {
				return fmt.Errorf("%w: %q is not a current tier", ErrTierReorderMismatch, tok)
			}
			// A duplicate with the count already equal to the catalog size means another
			// token is absent — so this plus the unknown-token check guarantee a true
			// permutation, i.e. the writes below assign a contiguous 0..n-1.
			if seen[tok] {
				return fmt.Errorf("%w: %q listed more than once", ErrTierReorderMismatch, tok)
			}
			seen[tok] = true
		}

		for i, tok := range orderedTokens {
			if err := updateCatalogFields(tx, byToken[tok], map[string]any{"display_order": i}); err != nil {
				return err
			}
		}
		return nil
	})
}

// TenantTierByToken resolves a single tier by its token, or returns
// gorm.ErrRecordNotFound.
func (s *Store) TenantTierByToken(ctx context.Context, token string) (*TenantTier, error) {
	var t TenantTier
	if err := s.sys(ctx).Where("token = ?", token).First(&t).Error; err != nil {
		return nil, err
	}
	return &t, nil
}

// CreateTenantTier inserts a new tier; a duplicate token violates the unique index
// and surfaces as an error.
func (s *Store) CreateTenantTier(ctx context.Context, t *TenantTier) error {
	return s.sys(ctx).Create(t).Error
}

// UpdateTenantTier persists only the supplied fields, including explicit clears.
func (s *Store) UpdateTenantTier(ctx context.Context, t *TenantTier, columns []string, expected *string) error {
	return updateCatalogRow(s.sys(ctx), t, t.ID, &t.Revision, columns, expected)
}

// DeleteTenantTier hard-deletes a tier row. The caller must first establish that no
// tenant still references it (see CountTierReferences); the FK is RESTRICT, so a
// missed check fails loudly rather than orphaning tenants — but it fails as a
// REFERENCE_VIOLATION with a neutral sentence that names no tenant, which is why the
// caller checks and refuses with ErrTierInUse's account instead.
//
// Unscoped (hard), like every other iam delete: these entities embed gorm.Model, so
// a default delete would only set deleted_at and leave the row occupying the unique
// token index, blocking re-creation of a tier with the same name.
func (s *Store) DeleteTenantTier(ctx context.Context, t *TenantTier) error {
	return s.sys(ctx).Unscoped().Delete(t).Error
}

// CountTierReferences includes purging tenants until CompleteTenantPurge
// removes their rows and releases the required tier foreign key.
func (s *Store) CountTierReferences(ctx context.Context, tierID uint) (int64, error) {
	var n int64
	err := s.sys(ctx).Unscoped().Model(&Tenant{}).Where("tier_id = ?", tierID).Count(&n).Error
	return n, err
}

// CountTenantsAtTier is the active tenant count exposed by the catalog.
func (s *Store) CountTenantsAtTier(ctx context.Context, tierID uint) (int64, error) {
	var n int64
	err := s.sys(ctx).Model(&Tenant{}).
		Where("tier_id = ? AND purge_state = ?", tierID, PurgeActive).Count(&n).Error
	return n, err
}

// ListOAuthClients returns the OAuth client registry, ordered by client_id for a
// stable listing (ADR-047).
func (s *Store) ListOAuthClients(ctx context.Context) ([]OAuthClient, error) {
	var clients []OAuthClient
	err := s.sys(ctx).Order("client_id").Find(&clients).Error
	return clients, err
}

// OAuthClientByClientId resolves a single registered client by its client_id.
func (s *Store) OAuthClientByClientId(ctx context.Context, clientId string) (*OAuthClient, error) {
	var c OAuthClient
	if err := s.sys(ctx).Where("client_id = ?", clientId).First(&c).Error; err != nil {
		return nil, err
	}
	return &c, nil
}

// CreateOAuthClient inserts a new client; a duplicate client_id violates the
// unique index and surfaces as an error.
func (s *Store) CreateOAuthClient(ctx context.Context, c *OAuthClient) error {
	return s.sys(ctx).Create(c).Error
}

// UpdateOAuthClientProvisioned re-syncs the CONFIG-MANAGED fields of an
// already-loaded seeded client (redirect URIs, scopes, secret hash) by primary key.
// It deliberately does NOT touch `enabled`: enable/disable is an operational lever
// that must survive a restart, so an admin who disables a compromised seeded client
// is not overridden on the next boot. name/description are also left untouched
// (seed clients do not set them). The caller only invokes this when a field actually
// drifted, so a steady-state boot writes nothing.
func (s *Store) UpdateOAuthClientProvisioned(ctx context.Context, c *OAuthClient) error {
	return s.sys(ctx).Model(c).Select("redirect_uris", "scopes", "secret_hash").Updates(c).Error
}

var errOAuthClientConflict = rdb.NewStaleWriteError("OAuth client")

// UpdateOAuthClient checks the folded registration against the loaded version.
// A disable or secret rotation is never part of this edit.
func (s *Store) UpdateOAuthClient(ctx context.Context, c *OAuthClient) error {
	return updateIAMRecord(s.sys(ctx), c, c.ID, c.UpdatedAt, map[string]any{
		"name": c.Name, "description": c.Description,
		"redirect_uris": c.RedirectURIs, "scopes": c.Scopes,
	}, errOAuthClientConflict)
}

// These edits validate a combination of fields from a single snapshot. Refuse
// an intervening change rather than apply the result to a different version.
func updateIAMRecord(db *gorm.DB, row any, id uint, readAt time.Time, cols map[string]any, stale *rdb.StaleWriteError) error {
	// Map updates bypass GORM's serializer:json. Preserve its SQL NULL for nil.
	for column, value := range cols {
		switch value.(type) {
		case []string, map[string]string:
			data, err := json.Marshal(value)
			if err != nil {
				return err
			}
			if string(data) == "null" {
				cols[column] = nil
			} else {
				cols[column] = string(data)
			}
		}
	}
	err := rdb.UpdateIfUnmoved(db, row, readAt, cols, stale)
	if !errors.Is(err, stale) {
		return err
	}
	// The guarded UPDATE matches zero rows for both a conflict and a delete.
	var count int64
	if err := db.Model(row).Where("id = ?", id).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return gorm.ErrRecordNotFound
	}
	return stale
}

// SetOAuthClientEnabled flips a client's enabled flag in place.
func (s *Store) SetOAuthClientEnabled(ctx context.Context, c *OAuthClient, enabled bool) error {
	return rdb.UpdateLoaded(s.sys(ctx), c, c.UpdatedAt, map[string]any{"enabled": enabled})
}

// SetOAuthClientSecretHash writes a client's bcrypt secret hash in place (a
// single-column update, like SetOAuthClientEnabled) — used to mint or rotate a
// confidential client's secret without rewriting its other columns. An empty hash
// reverts the client to public.
func (s *Store) SetOAuthClientSecretHash(ctx context.Context, c *OAuthClient, hash string) error {
	return s.sys(ctx).Model(c).Update("secret_hash", hash).Error
}

// DeleteOAuthClient hard-deletes a client row.
func (s *Store) DeleteOAuthClient(ctx context.Context, c *OAuthClient) error {
	return s.sys(ctx).Unscoped().Delete(c).Error
}

// CountMembershipsInTenant returns how many memberships reference a tenant — the
// guard the admin uses before deleting a tenant so it cannot orphan a person's
// access.
func (s *Store) CountMembershipsInTenant(ctx context.Context, tenant string) (int64, error) {
	var n int64
	err := s.sys(ctx).Model(&Membership{}).Where("tenant_id = ?", tenant).Count(&n).Error
	return n, err
}

// AddMembership binds an identity to a tenant with the given (already-resolved)
// tenant roles.
func (s *Store) AddMembership(ctx context.Context, identityID uint, tenantID string, roles []Role) (*Membership, error) {
	mem := &Membership{IdentityID: identityID, TenantId: tenantID, Enabled: true, TenantRoles: roles}
	if err := s.sys(ctx).Create(mem).Error; err != nil {
		return nil, err
	}
	return mem, nil
}

// AssignSystemRoles appends system roles to an identity (idempotent on the join).
func (s *Store) AssignSystemRoles(ctx context.Context, id *Identity, roles []Role) error {
	return s.sys(ctx).Model(id).Association("SystemRoles").Append(roles)
}

// UpdateIdentityFields persists the given profile columns of an already-loaded
// identity by primary key. A column map is used (not a struct) so an explicit
// empty string is written, and only the supplied columns are touched — the
// email, password, and role associations are never affected. A no-op for an
// empty map.
func (s *Store) UpdateIdentityFields(ctx context.Context, id *Identity, fields map[string]any) error {
	if len(fields) == 0 {
		return nil
	}
	return s.sys(ctx).Model(id).Updates(fields).Error
}

// EnsureRole idempotently upserts a well-known role by (scope, token), keeping
// its name and authorities current. Safe to call on every startup — used to keep
// the built-in `viewer` role in the catalog and in sync with the code.
//
// Catalogue only (tenant_id IS NULL): see UpsertCatalogueRole for why the struct
// condition alone is not enough.
func (s *Store) EnsureRole(ctx context.Context, scope RoleScope, token, name string, authorities []string) error {
	role := Role{Scope: scope, Token: token}
	return s.sys(ctx).
		Where(Role{Scope: scope, Token: token}).Where("tenant_id IS NULL").
		Assign(Role{NamedEntity: rdb.NamedEntity{Name: rdb.NullStrOf(&name)}, Authorities: authorities}).
		FirstOrCreate(&role).Error
}

// SeedSuperuser creates, in one transaction, the superuser identity with the
// `superuser` system role (ADR-033). The bootstrap is tenant-less: no scaffold
// tenant or membership is created. A convenience `tenant-admin` tenant role is
// still seeded into the catalog so the admin has a full-authority role to assign
// when it creates the first tenant. The two authority sets are passed in so this
// package stays decoupled from the authority vocabulary (the caller passes the
// super-authority for both). Doing it transactionally avoids a half-seeded,
// locked-out superuser.
func (s *Store) SeedSuperuser(ctx context.Context, email, passwordHash string, systemAuthorities, tenantAdminAuthorities []string) error {
	if err := requireCanonicalEmail(email); err != nil {
		return err
	}
	suName, adminName := "Superuser", "Tenant Administrator"
	return s.sys(ctx).Transaction(func(tx *gorm.DB) error {
		suRole := Role{Scope: ScopeSystem, Token: SuperuserRoleToken,
			NamedEntity: rdb.NamedEntity{Name: rdb.NullStrOf(&suName)}, Authorities: systemAuthorities}
		if err := tx.Where(Role{Scope: ScopeSystem, Token: SuperuserRoleToken}).Where("tenant_id IS NULL").FirstOrCreate(&suRole).Error; err != nil {
			return err
		}
		adminRole := Role{Scope: ScopeTenant, Token: TenantAdminRoleToken,
			NamedEntity: rdb.NamedEntity{Name: rdb.NullStrOf(&adminName)}, Authorities: tenantAdminAuthorities}
		if err := tx.Where(Role{Scope: ScopeTenant, Token: TenantAdminRoleToken}).Where("tenant_id IS NULL").FirstOrCreate(&adminRole).Error; err != nil {
			return err
		}

		id := Identity{Email: email, Enabled: true, PasswordHash: passwordHash}
		if err := tx.Create(&id).Error; err != nil {
			return err
		}
		return tx.Model(&id).Association("SystemRoles").Append(&suRole)
	})
}
