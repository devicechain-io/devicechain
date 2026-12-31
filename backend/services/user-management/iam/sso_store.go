// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Persistence for external-IdP single sign-on. Nothing here is reachable from GraphQL or
// HTTP yet; the slices that serve it call these methods.
//
// Every delete is a HARD delete (the models carry no DeletedAt), and every multi-row
// change runs in one transaction. Cascades are performed EXPLICITLY here as well as
// declared as foreign keys in the migration: the database enforces them on Postgres, and
// the explicit statements are what make the behaviour identical, and testable, wherever
// the foreign keys are not being enforced.

var (
	// ErrDomainTaken refuses a domain already asserted for a connection. One domain belongs
	// to one IdP, instance-wide.
	ErrDomainTaken = errors.New("that domain is already asserted for an identity provider connection")
	// ErrSubjectLinked refuses linking an external account that is already linked.
	ErrSubjectLinked = errors.New("that external account is already linked to an identity")
	// ErrIdentityAlreadyLinked refuses a second external account for an identity already
	// linked on that connection. A different subject presenting a linked identity's email is
	// what a recycled email address looks like, so it needs a person to look at it, not an
	// automatic relink.
	ErrIdentityAlreadyLinked = errors.New("that identity is already linked to a different account on this connection")
	// ErrNotTenantConnection refuses giving an instance connection a tenant set.
	ErrNotTenantConnection = errors.New("only a tenant connection serves tenants")
	// ErrUnknownTenant refuses serving a tenant that does not exist or is being purged.
	ErrUnknownTenant = errors.New("unknown tenant")
	// ErrInvalidIdpConnection carries the reason a connection was refused before any write.
	ErrInvalidIdpConnection = errors.New("invalid identity provider connection")
)

// CreateIdpConnection inserts a connection. It refuses an unknown kind, and fills the two
// columns whose zero value would be wrong: an unset session ceiling is the 12 hour default
// (not "expire immediately"), and an unset email claim is "email".
func (s *Store) CreateIdpConnection(ctx context.Context, c *IdpConnection) error {
	return createIdpConnection(s.sys(ctx), c)
}

func createIdpConnection(db *gorm.DB, c *IdpConnection) error {
	if !c.Kind.Valid() {
		return fmt.Errorf("%w: kind must be %q or %q", ErrInvalidIdpConnection, IdpKindTenant, IdpKindInstance)
	}
	if c.Protocol == "" {
		c.Protocol = IdpProtocolOidc
	}
	if c.Protocol != IdpProtocolOidc {
		return fmt.Errorf("%w: protocol must be %q here", ErrInvalidIdpConnection, IdpProtocolOidc)
	}
	if c.SessionMaxAgeSeconds == 0 {
		c.SessionMaxAgeSeconds = DefaultSessionMaxAgeSeconds
	}
	if c.EmailClaim == "" {
		c.EmailClaim = "email"
	}
	return db.Create(c).Error
}

// CreateIdpConnectionWithSecret commits the connection, its sealed client secret
// and the reference together. A public client has no secret to seal.
func (s *Store) CreateIdpConnectionWithSecret(ctx context.Context, c *IdpConnection, store secrets.SecretStore, secret string) error {
	if secret == "" {
		return s.CreateIdpConnection(ctx, c)
	}
	if store == nil {
		return errors.New("no secret store is configured")
	}
	return s.sys(ctx).Transaction(func(tx *gorm.DB) error {
		sealed, err := secrets.BindTx(store, tx)
		if err != nil {
			return err
		}
		if err := createIdpConnection(tx, c); err != nil {
			return err
		}
		ref := IdpConnectionSecretRef(c.ID)
		if err := sealed.Put(ctx, ref, []byte(secret)); err != nil {
			return err
		}
		return setIdpClientSecretRef(tx, c, ref.Name)
	})
}

var errIdpConflict = rdb.NewStaleWriteError("identity provider connection")

// UpdateIdpConnection writes ONLY the named fields (Go field names) of an already-loaded
// connection, and only while the row is still the version c was loaded at (UpdatedAt). Each
// caller names the columns its own operation changes: an ordinary edit the fields its
// request set, required claims, discovery approval and the provisioning settings their own.
// The version guard is what makes the caller's validation hold at write time: enabling is
// checked against the approved snapshot, an approval against the fingerprint the
// administrator was shown, claim rules against the claims beside them -- all read from c.
// Approval also checks the endpoints under a row lock because an older refresh writer can
// replace the snapshot without advancing its version.
// A concurrent change refuses with a STALE_WRITE conflict; a deleted connection returns
// gorm.ErrRecordNotFound and is never re-inserted. UpdatedAt moves, which is what every
// replica's provider cache is keyed on.
func (s *Store) UpdateIdpConnection(ctx context.Context, c *IdpConnection, fields ...string) error {
	if !c.Kind.Valid() {
		return fmt.Errorf("%w: kind must be %q or %q", ErrInvalidIdpConnection, IdpKindTenant, IdpKindInstance)
	}
	db := s.sys(ctx)
	cols, err := idpColumns(db, c, fields)
	if err != nil {
		return err
	}
	if _, approves := cols["discovery_approved_at"]; !approves || c.DiscoveryApprovedAt == nil {
		return updateIAMRecord(db, c, c.ID, c.UpdatedAt, cols, errIdpConflict)
	}
	if c.ID == 0 || c.DiscoverySnapshot == nil {
		return errIdpConflict
	}
	return db.Transaction(func(tx *gorm.DB) error {
		current, err := rdb.LockPinned[IdpConnection](tx.Select("id", "discovery_snapshot"), c.ID, "NO KEY UPDATE")
		if err != nil {
			return err
		}
		if current.DiscoverySnapshot == nil || !current.DiscoverySnapshot.SameEndpoints(*c.DiscoverySnapshot) {
			return errIdpConflict
		}
		return updateIAMRecord(tx, c, c.ID, c.UpdatedAt, cols, errIdpConflict)
	})
}

// idpUpdatable is every column UpdateIdpConnection may be asked to write. Identity
// (token, kind, issuer), the secret reference (SetIdpClientSecretRef), the CA bundle and
// the discovery snapshot (UpdateIdpConnectionFields) have writers of their own.
var idpUpdatable = map[string]bool{
	"Name": true, "ClientID": true, "Enabled": true, "EmailClaim": true, "GroupsClaim": true,
	"Scopes": true, "RequiredAmr": true, "RequiredClaims": true, "ProviderSignOut": true,
	"JitEnabled": true, "DefaultTenantRoles": true, "SessionMaxAgeSeconds": true,
	"DiscoveryApprovedAt": true, "DiscoveryApprovedBy": true,
}

// idpColumns maps the named Go fields of c to their columns and current values. An empty
// list, an unknown name or a field outside idpUpdatable fails loudly: a write that names
// nothing would otherwise succeed while storing nothing.
func idpColumns(db *gorm.DB, c *IdpConnection, fields []string) (map[string]any, error) {
	if len(fields) == 0 {
		return nil, errors.New("iam.UpdateIdpConnection: name the fields this write changes")
	}
	stmt := &gorm.Statement{DB: db}
	if err := stmt.Parse(c); err != nil {
		return nil, err
	}
	rv := reflect.ValueOf(c).Elem()
	cols := make(map[string]any, len(fields))
	for _, name := range fields {
		f := stmt.Schema.LookUpField(name)
		if f == nil || !idpUpdatable[f.Name] {
			return nil, fmt.Errorf("iam.UpdateIdpConnection: %q is not a field this write may change", name)
		}
		cols[f.DBName] = rv.FieldByName(f.Name).Interface()
	}
	return cols, nil
}

// SetIdpClientSecretRef updates the stored reference for an existing connection.
func (s *Store) SetIdpClientSecretRef(ctx context.Context, c *IdpConnection, ref string) error {
	return setIdpClientSecretRef(s.sys(ctx), c, ref)
}

// This also runs immediately after Create, before reading back the stored timestamp.
func setIdpClientSecretRef(db *gorm.DB, c *IdpConnection, ref string) error {
	return rdb.UpdateLoaded(db, c, c.UpdatedAt, map[string]any{"client_secret_ref": ref})
}

// UpdateIdpConnectionFields writes ONLY the named fields (Go field names) of c, so an edit
// made concurrently to any other column -- disabling a connection during an incident -- is
// not reverted by a writer that loaded the row earlier. updated_at still advances.
func (s *Store) UpdateIdpConnectionFields(ctx context.Context, c *IdpConnection, fields ...string) error {
	if len(fields) == 0 {
		return nil
	}
	cols := make([]interface{}, len(fields)-1)
	for i, f := range fields[1:] {
		cols[i] = f
	}
	if c.ID == 0 {
		return gorm.ErrMissingWhereClause
	}
	return s.sys(ctx).Transaction(func(tx *gorm.DB) error {
		current, err := rdb.LockPinned[IdpConnection](tx.Select("id", "updated_at"), c.ID, "NO KEY UPDATE")
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil // The partial update has no effect if the connection was deleted.
		}
		if err != nil {
			return err
		}
		// A caller can hold a stale copy. Advance from the locked row's version so
		// two writers with the same clock reading still store different versions.
		return rdb.AdvancingFrom(tx, current.UpdatedAt).Model(current).Select(fields[0], cols...).Updates(c).Error
	})
}

// IdpConnectionByToken resolves a connection by its slug, or gorm.ErrRecordNotFound.
func (s *Store) IdpConnectionByToken(ctx context.Context, token string) (*IdpConnection, error) {
	var c IdpConnection
	if err := s.sys(ctx).Where("token = ?", token).First(&c).Error; err != nil {
		return nil, err
	}
	return &c, nil
}

// IdpConnectionByID resolves a connection by primary key, or gorm.ErrRecordNotFound.
func (s *Store) IdpConnectionByID(ctx context.Context, id uint) (*IdpConnection, error) {
	var c IdpConnection
	if err := s.sys(ctx).First(&c, "id = ?", id).Error; err != nil {
		return nil, err
	}
	return &c, nil
}

// ListIdpConnections returns every connection, ordered by token.
func (s *Store) ListIdpConnections(ctx context.Context) ([]IdpConnection, error) {
	var out []IdpConnection
	err := s.sys(ctx).Order("token").Find(&out).Error
	return out, err
}

// IdpConnectionByDomain resolves the connection that has been asserted for a domain, or
// gorm.ErrRecordNotFound. The caller passes the normalised form.
func (s *Store) IdpConnectionByDomain(ctx context.Context, domain string) (*IdpConnection, error) {
	var d IdpConnectionDomain
	if err := s.sys(ctx).Where("domain = ?", domain).First(&d).Error; err != nil {
		return nil, err
	}
	return s.IdpConnectionByID(ctx, d.ConnectionID)
}

// DeleteIdpConnection removes a connection and everything hanging off it, in one
// transaction:
//
//   - the memberships it manages are DISABLED and keep their managed_by. Deleting them
//     would discard access history; clearing managed_by would turn what the IdP granted
//     into manual grants that no later login would ever revoke. Disabled and still marked
//     is the only state that cannot be mistaken for something an administrator chose.
//   - its role mappings, tenant set, domains, identity links and pending link requests are
//     deleted.
//   - its sealed client secret (IdpConnectionSecretRef) is deleted IN THE SAME
//     TRANSACTION, through secrets.BindTx. The secret and the row are one fact: written as
//     two commits, a crash between them leaves ciphertext nothing refers to and nothing can
//     find (the secret store has no listing), and leaving the delete to "the caller" is a
//     step the first caller to forget it would leak silently. store is therefore required;
//     a nil one is refused before anything is deleted.
func (s *Store) DeleteIdpConnection(ctx context.Context, store secrets.SecretStore, c *IdpConnection) error {
	if store == nil {
		return errors.New("deleting an identity provider connection needs the secret store its client secret is sealed in")
	}
	return s.sys(ctx).Transaction(func(tx *gorm.DB) error {
		// The connection row first (lockConnection): a sign-in's membership sync holds it
		// shared, so it either finishes first and its grants are disabled below, or waits and
		// finds the connection gone.
		if _, err := lockConnection(tx, c.ID, "UPDATE"); err != nil {
			return err
		}
		sealed, err := secrets.BindTx(store, tx)
		if err != nil {
			return err
		}
		if err := sealed.Delete(ctx, IdpConnectionSecretRef(c.ID)); err != nil {
			return fmt.Errorf("deleting the connection's client secret: %w", err)
		}
		if err := tx.Model(&Membership{}).Where("managed_by = ?", c.ID).
			Update("enabled", false).Error; err != nil {
			return err
		}
		// Children before parents, so the order is right whether or not the database is
		// enforcing the foreign keys that would also do it.
		for _, model := range []any{
			&SamlAssertion{}, &SamlCertificate{}, &SamlConnection{},
			&IdpRoleMapping{}, &IdpConnectionTenant{}, &IdpConnectionDomain{},
			&IdentityLink{}, &SsoLinkRequest{},
		} {
			if err := tx.Where("connection_id = ?", c.ID).Delete(model).Error; err != nil {
				return err
			}
		}
		return tx.Delete(&IdpConnection{}, "id = ?", c.ID).Error
	})
}

// ConnectionTenants returns the tokens of the tenants a connection serves, sorted.
func (s *Store) ConnectionTenants(ctx context.Context, connectionID uint) ([]string, error) {
	var out []string
	err := s.sys(ctx).Model(&IdpConnectionTenant{}).
		Where("connection_id = ?", connectionID).Order("tenant_id").Pluck("tenant_id", &out).Error
	return out, err
}

// ReplaceConnectionTenants makes a tenant connection serve exactly the given tenants.
//
// Only a kind=tenant connection has a tenant set; an instance connection is refused. Every
// named tenant must exist and not be mid-purge. A tenant dropped from the set takes its role
// mappings with it (a mapping may never name a tenant the connection does not serve), and
// the memberships the connection manages there are disabled: the sign-in recompute walks
// only the tenants still served, so nothing else would ever revoke them.
func (s *Store) ReplaceConnectionTenants(ctx context.Context, c *IdpConnection, tenants []string) error {
	if c.Kind != IdpKindTenant {
		return ErrNotTenantConnection
	}
	want := make([]string, 0, len(tenants))
	seen := make(map[string]struct{}, len(tenants))
	for _, t := range tenants {
		if _, dup := seen[t]; dup {
			continue
		}
		seen[t] = struct{}{}
		want = append(want, t)
	}
	sort.Strings(want)

	return s.sys(ctx).Transaction(func(tx *gorm.DB) error {
		// As DeleteIdpConnection: a membership sync in flight finishes first or sees the new set.
		if _, err := lockConnection(tx, c.ID, "UPDATE"); err != nil {
			return err
		}
		// A directory gives and takes roles in one tenant only. Dropping that tenant disables what
		// it gave and, by the foreign key, deletes the directory; a second one would strand both.
		if len(want) > 1 {
			var d ScimDirectory
			if err := tx.Select("id", "tenant_id").Where("connection_id = ?", c.ID).Limit(1).Find(&d).Error; err != nil {
				return err
			}
			if _, kept := seen[d.TenantId]; kept && d.ID != 0 {
				return ErrScimOneTenant
			}
		}
		if len(want) > 0 {
			var live []string
			if err := tx.Model(&Tenant{}).
				Where("token IN ? AND purge_state = ?", want, PurgeActive).
				Pluck("token", &live).Error; err != nil {
				return err
			}
			have := make(map[string]struct{}, len(live))
			for _, l := range live {
				have[l] = struct{}{}
			}
			for _, w := range want {
				if _, ok := have[w]; !ok {
					return fmt.Errorf("%w: %q", ErrUnknownTenant, w)
				}
			}
		}

		// The memberships this connection manages in a dropped tenant are DISABLED, keeping
		// managed_by, exactly as a connection delete leaves them. The sign-in recompute walks
		// only the tenants the connection still serves, so a membership left enabled here
		// would keep what the provider's groups granted for good, reachable by any other way
		// into the tenant (a password, another connection), with nothing ever revoking it.
		disable := tx.Model(&Membership{}).Where("managed_by = ?", c.ID)
		if len(want) > 0 {
			disable = disable.Where("tenant_id NOT IN ?", want)
		}
		if err := disable.Update("enabled", false).Error; err != nil {
			return err
		}
		// Mappings first (they reference the tenant rows), then the tenant rows.
		for _, model := range []any{&IdpRoleMapping{}, &IdpConnectionTenant{}} {
			drop := tx.Where("connection_id = ?", c.ID)
			if len(want) > 0 {
				drop = drop.Where("tenant_id NOT IN ?", want)
			}
			if err := drop.Delete(model).Error; err != nil {
				return err
			}
		}
		if len(want) == 0 {
			return nil
		}
		rows := make([]IdpConnectionTenant, 0, len(want))
		for _, w := range want {
			rows = append(rows, IdpConnectionTenant{ConnectionID: c.ID, TenantId: w})
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error
	})
}

// AddIdpDomain asserts a domain for a connection. The domain must already be the
// normalised, validated form (emailaddr.NormalizeDomain / ValidateDomain); the store refuses
// anything that is visibly not, because a domain stored in two spellings is two domains.
//
// A domain that is already asserted — for this connection or any other — is ErrDomainTaken.
func (s *Store) AddIdpDomain(ctx context.Context, connectionID uint, domain, verifiedBy string) (*IdpConnectionDomain, error) {
	if domain == "" || domain != strings.ToLower(strings.TrimSpace(domain)) || strings.HasSuffix(domain, ".") {
		return nil, fmt.Errorf("%w: domain %q is not in normalised form", ErrInvalidIdpConnection, domain)
	}
	row := &IdpConnectionDomain{
		Domain: domain, ConnectionID: connectionID,
		VerifiedAt: time.Now().UTC(), VerifiedBy: verifiedBy,
	}
	err := s.sys(ctx).Transaction(func(tx *gorm.DB) error {
		var n int64
		if err := tx.Model(&IdpConnectionDomain{}).Where("domain = ?", domain).Count(&n).Error; err != nil {
			return err
		}
		if n > 0 {
			return ErrDomainTaken
		}
		return tx.Create(row).Error
	})
	if err != nil {
		return nil, err
	}
	return row, nil
}

// RemoveIdpDomain removes a domain from a connection, reporting whether it was there.
func (s *Store) RemoveIdpDomain(ctx context.Context, connectionID uint, domain string) (bool, error) {
	res := s.sys(ctx).Where("connection_id = ? AND domain = ?", connectionID, domain).
		Delete(&IdpConnectionDomain{})
	return res.RowsAffected > 0, res.Error
}

// ListIdpDomains returns a connection's domains, sorted.
func (s *Store) ListIdpDomains(ctx context.Context, connectionID uint) ([]IdpConnectionDomain, error) {
	var out []IdpConnectionDomain
	err := s.sys(ctx).Where("connection_id = ?", connectionID).Order("domain").Find(&out).Error
	return out, err
}

// CountIdpRoleMappingsForRole counts the mappings that name a role — the legible refusal
// that sits in front of the RESTRICT foreign key.
func (s *Store) CountIdpRoleMappingsForRole(ctx context.Context, roleID uint) (int64, error) {
	var n int64
	err := s.sys(ctx).Model(&IdpRoleMapping{}).Where("role_id = ?", roleID).Count(&n).Error
	return n, err
}

// LinkBySubject resolves the identity link for an external account, or
// gorm.ErrRecordNotFound. This is the only way a sign-in finds its identity.
func (s *Store) LinkBySubject(ctx context.Context, connectionID uint, subject string) (*IdentityLink, error) {
	var l IdentityLink
	if err := s.sys(ctx).Where("connection_id = ? AND subject = ?", connectionID, subject).First(&l).Error; err != nil {
		return nil, err
	}
	return &l, nil
}

// LinksForIdentity returns every link an identity holds, oldest first.
func (s *Store) LinksForIdentity(ctx context.Context, identityID uint) ([]IdentityLink, error) {
	var out []IdentityLink
	err := s.sys(ctx).Where("identity_id = ?", identityID).Order("id").Find(&out).Error
	return out, err
}

// CreateIdentityLink records an explicit link. It refuses an external account that is
// already linked (ErrSubjectLinked) and an identity that already has a link on the
// connection under a different subject (ErrIdentityAlreadyLinked).
func (s *Store) CreateIdentityLink(ctx context.Context, l *IdentityLink) error {
	return s.sys(ctx).Transaction(func(tx *gorm.DB) error {
		// As with self-service linking, take the identity before the link's
		// unique entries. Waiting for the FK check would reverse unlink's order.
		// FOR NO KEY UPDATE, not FOR UPDATE: a pod that predates this lock inserts the
		// same link unique entry first and then takes FOR KEY SHARE on the identity for
		// the foreign key, which FOR UPDATE would block while this insert waits on its
		// unique entry. NO KEY UPDATE still conflicts with ClearPassword's FOR UPDATE.
		if err := lockIdentityForMembership(tx, l.IdentityID); err != nil {
			return err
		}
		return createIdentityLinkIn(tx, l)
	})
}

// ErrLinkSessionEnded refuses a self-service link whose sign-in ended (a password reset,
// "sign out everywhere", a disable or a delete) before the link was written.
var ErrLinkSessionEnded = errors.New("the sign-in that began the link has ended")

// ErrLinkStepUpMissing refuses a self-service link for an identity whose password came from an
// invitation, begun without the fresh sign-in such a link needs.
var ErrLinkStepUpMissing = errors.New("the link was begun without the fresh sign-in it needs")

// CreateSelfServiceLink writes the link a person completed for their own identity, under the
// sign-in that began it: in the same transaction, the identity row is held FOR SHARE and must
// still be enabled at epoch, and an identity whose password came from an invitation must have
// stepped up. A reset, revoke or disable writes that row, so it either commits first and this
// refuses (ErrLinkSessionEnded), or waits for the link to commit. One that waits ends the
// sign-in, not the link, which stands: only deleting the identity removes its links.
func (s *Store) CreateSelfServiceLink(ctx context.Context, l *IdentityLink, epoch string, steppedUp bool) error {
	return s.sys(ctx).Transaction(func(tx *gorm.DB) error {
		return createSelfServiceLinkIn(tx, l, epoch, steppedUp)
	})
}

// createSelfServiceLinkIn is CreateSelfServiceLink inside its transaction.
func createSelfServiceLinkIn(tx *gorm.DB, l *IdentityLink, epoch string, steppedUp bool) error {
	var ids []Identity
	if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).
		Select("id", "enabled", "session_epoch", "password_from_invitation").
		Where("id = ?", l.IdentityID).Find(&ids).Error; err != nil {
		return err
	}
	if epoch == "" || len(ids) == 0 || !ids[0].Enabled || ids[0].SessionEpoch != epoch {
		return ErrLinkSessionEnded
	}
	if ids[0].PasswordFromInvitation && !steppedUp {
		return ErrLinkStepUpMissing
	}
	return createIdentityLinkIn(tx, l)
}

// createIdentityLinkIn is CreateIdentityLink inside its transaction.
func createIdentityLinkIn(tx *gorm.DB, l *IdentityLink) error {
	var n int64
	if err := tx.Model(&IdentityLink{}).
		Where("connection_id = ? AND subject = ?", l.ConnectionID, l.Subject).Count(&n).Error; err != nil {
		return err
	}
	if n > 0 {
		return ErrSubjectLinked
	}
	if err := tx.Model(&IdentityLink{}).
		Where("connection_id = ? AND identity_id = ?", l.ConnectionID, l.IdentityID).Count(&n).Error; err != nil {
		return err
	}
	if n > 0 {
		return ErrIdentityAlreadyLinked
	}
	return insertSsoLink(tx, l)
}

// Check after claiming the unique subject. An insert that waited for a
// concurrent unlink must see the committed reservation or roll back.
func insertSsoLink(tx *gorm.DB, l *IdentityLink) error {
	if err := tx.Create(l).Error; err != nil {
		return err
	}
	// Only tenant connections can have directory-owned subjects.
	var tenant int64
	if err := tx.Model(&IdpConnection{}).Where("id = ? AND kind = ?", l.ConnectionID, IdpKindTenant).Count(&tenant).Error; err != nil {
		return err
	}
	if tenant == 0 {
		return nil
	}
	return checkScimSubject(tx, l)
}

// DeleteIdentityLink removes an identity's link on a connection, reporting whether there
// was one.
func (s *Store) DeleteIdentityLink(ctx context.Context, identityID, connectionID uint) (bool, error) {
	return s.deleteIdentityLink(ctx, identityID, "connection_id = ?", connectionID)
}

// DeleteIdentityLinkByID removes one link by its id, reporting whether it was there. A link
// removed and made again is a new row, so this never removes a replacement.
func (s *Store) DeleteIdentityLinkByID(ctx context.Context, identityID, linkID uint) (bool, error) {
	if linkID == 0 {
		return false, errors.New("a link to remove needs its id")
	}
	return s.deleteIdentityLink(ctx, identityID, "id = ?", linkID)
}

// Both an administrator's unlink and a self-service rollback must serialize
// with ClearPassword's check for another way in, through commit. FOR NO KEY UPDATE
// conflicts with ClearPassword's FOR UPDATE and a self-service link's FOR SHARE, and
// leaves an older pod's foreign-key check on the identity free (see CreateIdentityLink).
func (s *Store) deleteIdentityLink(ctx context.Context, identityID uint, predicate string, key uint) (bool, error) {
	var removed bool
	err := s.sys(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockIdentityForMembership(tx, identityID); err != nil {
			return err
		}
		res := tx.Where("identity_id = ?", identityID).Where(predicate, key).Delete(&IdentityLink{})
		removed = res.RowsAffected > 0
		return res.Error
	})
	return removed && err == nil, err
}

// UpsertLinkRequest records a refused sign-in for a superuser to decide. The same external
// account refused twice is ONE request: the email and digest are refreshed to the latest
// attempt and the row is not duplicated.
func (s *Store) UpsertLinkRequest(ctx context.Context, r *SsoLinkRequest) error {
	return s.sys(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "connection_id"}, {Name: "subject"}},
		DoUpdates: clause.AssignmentColumns([]string{"email", "claims_digest"}),
	}).Create(r).Error
}

// ListSsoLinkRequests returns the pending requests, oldest first.
func (s *Store) ListSsoLinkRequests(ctx context.Context) ([]SsoLinkRequest, error) {
	var out []SsoLinkRequest
	err := s.sys(ctx).Order("created_at, id").Find(&out).Error
	return out, err
}

// SsoLinkRequestByID resolves a request, or gorm.ErrRecordNotFound.
func (s *Store) SsoLinkRequestByID(ctx context.Context, id uint) (*SsoLinkRequest, error) {
	var r SsoLinkRequest
	if err := s.sys(ctx).First(&r, "id = ?", id).Error; err != nil {
		return nil, err
	}
	return &r, nil
}

// DeleteSsoLinkRequest removes a decided request, reporting whether it was there.
func (s *Store) DeleteSsoLinkRequest(ctx context.Context, id uint) (bool, error) {
	res := s.sys(ctx).Where("id = ?", id).Delete(&SsoLinkRequest{})
	return res.RowsAffected > 0, res.Error
}

// MarkMembershipsManagedBy records that a connection manages an identity's memberships in the
// given tenants: their roles will follow the connection, and deleting the connection disables
// them. It touches only memberships no connection manages yet.
//
// It holds the connection row shared first (lockConnection), as a sign-in's sync does, and
// converts only memberships in tenants the connection still serves: a delete or a tenant
// removal that commits first leaves nothing for it to convert, and one that comes after
// disables what it converted.
func (s *Store) MarkMembershipsManagedBy(ctx context.Context, identityID uint, tenants []string, connectionID uint) error {
	if len(tenants) == 0 {
		return nil
	}
	return s.sys(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := lockConnection(tx, connectionID, "SHARE"); err != nil {
			return err
		}
		served := tx.Model(&IdpConnectionTenant{}).Select("tenant_id").Where("connection_id = ?", connectionID)
		return tx.Model(&Membership{}).
			Where("identity_id = ? AND tenant_id IN ? AND managed_by IS NULL AND tenant_id IN (?)", identityID, tenants, served).
			Update("managed_by", connectionID).Error
	})
}

// IdentityLinkedTo reports whether an identity has a link on a connection.
func (s *Store) IdentityLinkedTo(ctx context.Context, identityID, connectionID uint) (bool, error) {
	var n int64
	err := s.sys(ctx).Model(&IdentityLink{}).
		Where("identity_id = ? AND connection_id = ?", identityID, connectionID).Count(&n).Error
	return n > 0, err
}

// IdentityLinkOn resolves an identity's link on a connection, or gorm.ErrRecordNotFound.
func (s *Store) IdentityLinkOn(ctx context.Context, identityID, connectionID uint) (*IdentityLink, error) {
	var l IdentityLink
	if err := s.sys(ctx).Where("identity_id = ? AND connection_id = ?", identityID, connectionID).First(&l).Error; err != nil {
		return nil, err
	}
	return &l, nil
}

// IdentityLinkStands reports whether the one link a single sign-on rested on, by its id, still
// binds that identity on that connection. Removing a link and linking again creates a NEW
// row with a new id, so a sign-in the old link admitted does not stand on its replacement.
func (s *Store) IdentityLinkStands(ctx context.Context, linkID, identityID, connectionID uint) (bool, error) {
	var n int64
	err := s.sys(ctx).Model(&IdentityLink{}).
		Where("id = ? AND identity_id = ? AND connection_id = ?", linkID, identityID, connectionID).Count(&n).Error
	return n > 0, err
}

// ErrTenantNotServed refuses a role mapping for a tenant the connection does not serve. The
// migration's composite foreign key refuses it too; this is the sentence an administrator can
// act on.
var ErrTenantNotServed = errors.New("the connection does not serve that tenant")

// IdpRoleMappingView is a mapping with the role it names resolved, for display and for the
// sign-in's recompute.
type IdpRoleMappingView struct {
	Mapping IdpRoleMapping
	Role    Role
}

// ListIdpRoleMappings returns a connection's mappings with their roles, ordered by tenant,
// then group, then role.
func (s *Store) ListIdpRoleMappings(ctx context.Context, connectionID uint) ([]IdpRoleMappingView, error) {
	var rows []IdpRoleMapping
	if err := s.sys(ctx).Where("connection_id = ?", connectionID).
		Order("tenant_id, group_value, role_id").Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	ids := make([]uint, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.RoleID)
	}
	var roles []Role
	if err := s.sys(ctx).Where("id IN ?", ids).Find(&roles).Error; err != nil {
		return nil, err
	}
	byID := make(map[uint]Role, len(roles))
	for _, r := range roles {
		byID[r.ID] = r
	}
	out := make([]IdpRoleMappingView, 0, len(rows))
	for _, r := range rows {
		role, ok := byID[r.RoleID]
		if !ok {
			// The RESTRICT foreign key makes this unreachable on a database that enforces it;
			// failing loudly is the right answer where one does not.
			return nil, fmt.Errorf("role mapping %d names role %d, which does not exist", r.ID, r.RoleID)
		}
		out = append(out, IdpRoleMappingView{Mapping: r, Role: role})
	}
	return out, nil
}

func lockMappingTenant(tx *gorm.DB, connectionID uint, tenant string) error {
	return tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("connection_id = ? AND tenant_id = ?", connectionID, tenant).Take(&IdpConnectionTenant{}).Error
}

// ReplaceIdpRoleMappings makes the given mappings the whole set for (connection, tenant),
// replacing what was there, in one transaction. The tenant must be one the connection serves.
// The mappings' ConnectionID and TenantId are set here, never taken from the caller.
func (s *Store) ReplaceIdpRoleMappings(ctx context.Context, connectionID uint, tenant string, mappings []IdpRoleMapping) error {
	return s.ReplaceIdpRoleMappingsSeen(ctx, connectionID, tenant, nil, mappings)
}

// RoleMappingKey is what one mapping says.
type RoleMappingKey struct{ Group, Role string }

// ErrRoleMappingsStale refuses to replace another set of mappings than the caller saw.
var ErrRoleMappingsStale error = rdb.NewStaleWriteError("list of group mappings")

// ReplaceIdpRoleMappingsSeen is ReplaceIdpRoleMappings for a caller that says which set it
// replaces. A nil seen says nothing, and the last write wins.
func (s *Store) ReplaceIdpRoleMappingsSeen(ctx context.Context, connectionID uint, tenant string, seen map[RoleMappingKey]bool, mappings []IdpRoleMapping) error {
	return s.sys(ctx).Transaction(func(tx *gorm.DB) error {
		// Serialize replacements on the served tenant, even when there are
		// no mapping rows to lock. A waiting DELETE sees the prior commit.
		err := lockMappingTenant(tx, connectionID, tenant)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("%w: %q", ErrTenantNotServed, tenant)
		}
		if err != nil {
			return err
		}
		if seen != nil {
			var now []RoleMappingKey
			if err := tx.Model(&IdpRoleMapping{}).Joins("JOIN iam_roles ON iam_roles.id = iam_idp_role_mappings.role_id").
				Where("iam_idp_role_mappings.connection_id = ? AND iam_idp_role_mappings.tenant_id = ?", connectionID, tenant).
				Select(`iam_idp_role_mappings.group_value AS "group", iam_roles.token AS role`).Scan(&now).Error; err != nil {
				return err
			}
			if len(now) != len(seen) {
				return ErrRoleMappingsStale
			}
			for _, k := range now {
				if !seen[k] {
					return ErrRoleMappingsStale
				}
			}
		}
		if err := tx.Where("connection_id = ? AND tenant_id = ?", connectionID, tenant).
			Delete(&IdpRoleMapping{}).Error; err != nil {
			return err
		}
		if len(mappings) == 0 {
			return nil
		}
		rows := make([]IdpRoleMapping, 0, len(mappings))
		for _, m := range mappings {
			rows = append(rows, IdpRoleMapping{
				ConnectionID: connectionID, TenantId: tenant, GroupValue: m.GroupValue, RoleID: m.RoleID,
			})
		}
		return tx.Create(&rows).Error
	})
}

// CountConnectionsDefaultingToRole counts the connections that grant a role to every person
// they provision or sign in. default_tenant_roles is a list of role tokens inside a json
// column, so no foreign key protects it; the role-delete guard asks here instead.
func (s *Store) CountConnectionsDefaultingToRole(ctx context.Context, token string) (int64, error) {
	conns, err := s.ListIdpConnections(ctx)
	if err != nil {
		return 0, err
	}
	var n int64
	for _, c := range conns {
		for _, t := range c.DefaultTenantRoles {
			if t == token {
				n++
				break
			}
		}
	}
	return n, nil
}

// CreateProvisionedIdentity inserts a new identity and its link in one transaction, so a
// sign-in never leaves an identity no external account can reach, nor a link to nothing. The
// identity is refused (ErrEmailTaken) if the email is already an identity's: provisioning
// never adopts an existing one.
func (s *Store) CreateProvisionedIdentity(ctx context.Context, id *Identity, l *IdentityLink) error {
	return s.createProvisionedIdentity(ctx, id, l, true)
}

func (s *Store) createProvisionedIdentity(ctx context.Context, id *Identity, l *IdentityLink, jit bool) error {
	if err := requireCanonicalEmail(id.Email); err != nil {
		return err
	}
	return s.sys(ctx).Transaction(func(tx *gorm.DB) error {
		if jit {
			if err := lockAssertionWriter(tx, l.ConnectionID); err != nil {
				return err
			}
		}
		var n int64
		if err := tx.Model(&Identity{}).Where("email = ?", id.Email).Count(&n).Error; err != nil {
			return err
		}
		if n > 0 {
			return ErrEmailTaken
		}
		if err := tx.Create(id).Error; err != nil {
			return err
		}
		l.IdentityID = id.ID
		if jit {
			return insertSsoLink(tx, l)
		}
		return tx.Create(l).Error
	})
}

// ErrEmailTaken refuses provisioning an identity for an address that already has one.
var ErrEmailTaken = errors.New("an identity with that email already exists")

func lockLoginConnection(tx *gorm.DB, connectionID uint) error {
	conn, err := lockConnection(tx, connectionID, "SHARE")
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrIdentityLinkGone
		}
		return err
	}
	return checkLoginConnection(tx, conn)
}

func checkLoginConnection(tx *gorm.DB, conn *IdpConnection) error {
	// Disabling a connection, or withdrawing its approval, writes this row, so under the
	// shared lock what is read here is what stands until this commits.
	switch conn.Protocol {
	case IdpProtocolOidc:
		if conn.Enabled && conn.DiscoveryApprovedAt != nil {
			return nil
		}
	case IdpProtocolSaml:
		// Every decision about its trust and its switch takes the same row.
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		if d, err := readSamlDetail(tx, conn.ID, now); err != nil {
			return err
		} else if d.on() {
			return nil
		}
	}
	return ErrConnectionUnusable
}

// An assertion already in flight when the operator switches writers
// must neither provision an identity nor restore an old grant. A SAML assertion
// never decides either.
func lockAssertionWriter(tx *gorm.DB, connectionID uint) error {
	if err := lockLoginConnection(tx, connectionID); err != nil {
		return err
	}
	var oidc int64
	if err := tx.Model(&IdpConnection{}).Where("id = ? AND protocol = ?", connectionID, IdpProtocolOidc).Count(&oidc).Error; err != nil {
		return err
	}
	if oidc == 0 {
		return ErrConnectionUnusable
	}
	id, err := scimGrantDirectory(tx, connectionID)
	if id != 0 {
		return ErrConnectionUnusable
	}
	return err
}

// SyncManagedMembership makes the membership connectionID manages for (identity, tenant)
// match roles, in one transaction:
//
//   - none exists: one is created, managed, when roles is not empty;
//   - one exists and this connection manages it: its roles become roles, and it is enabled
//     exactly when roles is not empty (an empty set DISABLES it; nothing is deleted);
//   - one exists that no connection manages, or another connection does: it is not touched.
//     A manual grant is an administrator's, and another connection's is that connection's.
//
// The single sign-on it follows rests on link linkID. That link must still stand when the
// transaction commits: it is read FOR SHARE last, after the membership rows (the order a
// connection or identity delete takes them in), so an unlink either waits for this
// transaction or wins and rolls it back with ErrIdentityLinkGone. A sign-in through a link
// removed meanwhile changes no membership.
//
// Before either, the CONNECTION row is held shared (lockConnection), and the tenant must still
// be one it serves. Deleting the connection and replacing its tenant set take that row for
// update before they disable the memberships it manages, so a membership this creates cannot
// slip in after their disable: either this commits first and they disable it, or they commit
// first and this finds the connection gone (ErrIdentityLinkGone) or the tenant no longer
// served (nothing changes).
//
// It reports whether anything changed.
func (s *Store) SyncManagedMembership(ctx context.Context, identityID uint, tenant string, connectionID, linkID uint, roles []Role) (bool, error) {
	changed := false
	err := s.sys(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockAssertionWriter(tx, connectionID); err != nil {
			return err
		}
		var served int64
		if err := tx.Model(&IdpConnectionTenant{}).
			Where("connection_id = ? AND tenant_id = ?", connectionID, tenant).Count(&served).Error; err != nil {
			return err
		}
		if served == 0 {
			return nil
		}
		// Provisioning checked the tenant before this transaction. Hold it
		// through the membership write so a purge cannot pass its zero count
		// in between. Concurrent sign-ins may share the lock.
		err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Select("id").
			Where("token = ? AND purge_state = ?", tenant, PurgeActive).First(&Tenant{}).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := syncManagedMembershipIn(tx, identityID, tenant, connectionID, roles, &changed); err != nil {
			return err
		}
		var links []IdentityLink
		if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Select("id").
			Where("id = ? AND identity_id = ? AND connection_id = ?", linkID, identityID, connectionID).
			Find(&links).Error; err != nil {
			return err
		}
		if len(links) == 0 {
			return ErrIdentityLinkGone
		}
		return nil
	})
	if err != nil {
		changed = false
	}
	return changed, err
}

// LockIdpConnectionForUpdate takes the connection lock before a provisioning settings edit.
func (s *Store) LockIdpConnectionForUpdate(ctx context.Context, id uint) error {
	_, err := lockConnection(s.sys(ctx), id, "NO KEY UPDATE")
	return err
}

// lockConnection takes a connection's row with the given strength, or
// returns gorm.ErrRecordNotFound when there is none. It is the first lock every writer of the
// memberships a connection manages takes, so they serialize on it.
func lockConnection(tx *gorm.DB, connectionID uint, strength string) (*IdpConnection, error) {
	var rows []IdpConnection
	if err := tx.Clauses(clause.Locking{Strength: strength}).Select("id", "protocol", "issuer", "enabled", "discovery_approved_at").
		Where("id = ?", connectionID).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	return &rows[0], nil
}

// ErrConnectionUnusable refuses a membership sync through a connection disabled, or whose
// discovery approval was withdrawn, since the sign-in judged it.
var ErrConnectionUnusable = errors.New("the identity provider connection was disabled")

// ErrIdentityLinkGone refuses a membership sync whose single sign-on's link was removed.
var ErrIdentityLinkGone = errors.New("the identity link the sign-in rests on was removed")

// syncManagedMembershipIn is SyncManagedMembership's membership half, inside its transaction.
func syncManagedMembershipIn(tx *gorm.DB, identityID uint, tenant string, connectionID uint, roles []Role, changed *bool) error {
	find := func() (Membership, error) {
		var mem Membership
		err := tx.Preload("TenantRoles").
			Where("identity_id = ? AND tenant_id = ?", identityID, tenant).First(&mem).Error
		return mem, err
	}
	// The identity is locked before its membership is read, whether this creates the
	// membership or changes the roles or enabled state of one it already manages: FOR NO KEY
	// UPDATE, as every membership writer takes it (lockIdentityForMembership). A creation
	// without it could deadlock its unique entry against an operator's addition holding the
	// lock. A promotion without it could commit while an operator holds the lock, after the
	// operator judged its authority over the membership's roles and before its write, so the
	// operator's change would land on a membership it never judged. The connection is held
	// first (SyncManagedMembership); nothing takes an identity and then a connection.
	if err := lockIdentityForMembership(tx, identityID); err != nil {
		return err
	}
	mem, err := find()
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		if len(roles) == 0 {
			return nil
		}
		by := connectionID
		*changed = true
		return tx.Create(&Membership{
			IdentityID: identityID, TenantId: tenant, Enabled: true, ManagedBy: &by, TenantRoles: roles,
		}).Error
	case err != nil:
		return err
	}
	if mem.ManagedBy == nil || *mem.ManagedBy != connectionID {
		return nil
	}
	want := make(map[uint]struct{}, len(roles))
	for _, r := range roles {
		want[r.ID] = struct{}{}
	}
	same := len(mem.TenantRoles) == len(want)
	for _, r := range mem.TenantRoles {
		if _, ok := want[r.ID]; !ok {
			same = false
		}
	}
	if !same {
		if err := tx.Model(&mem).Association("TenantRoles").Replace(roles); err != nil {
			return err
		}
		*changed = true
	}
	if enabled := len(roles) > 0; mem.Enabled != enabled {
		if err := tx.Model(&mem).Update("enabled", enabled).Error; err != nil {
			return err
		}
		*changed = true
	}
	return nil
}
