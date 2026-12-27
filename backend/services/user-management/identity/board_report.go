// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/boardreport"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// reportAuthorities is everything a report token may ever carry. TestReportAuthoritiesAreReads
// keeps it to reads.
var reportAuthorities = []string{
	string(auth.DashboardRead), string(auth.EventRead), string(auth.DeviceRead), string(auth.StateRead),
}

// reportStanding is what a report may be read with now.
type reportStanding struct {
	membership *iam.Membership
	scope      auth.Scope
	roles      []string
	authority  []string
}

// CreateReportPermission records that board reports may be read with the rights of the person
// holding owner, the verified claims of their own live access token in tenant.
//
// Only a person signed in directly may agree to it. A service account, an OAuth client (agents
// included) and an operator acting in the tenant are refused: the first two would lend a
// machine's or an application's access a life beyond its own, and the last has no membership
// whose rights could be read again later.
func (m *Manager) CreateReportPermission(ctx context.Context, tenant string, owner *auth.Claims) (boardreport.Permission, error) {
	refused := func(r boardreport.Refusal) (boardreport.Permission, error) {
		return boardreport.Permission{Refusal: r}, nil
	}
	if m.providerOnly {
		return boardreport.Permission{}, errInstanceOnly
	}
	if owner == nil || owner.TokenType != auth.TokenTypeAccess || owner.Tenant != tenant ||
		auth.IsAgentOrigin(owner) || owner.ActingAsSuperuser ||
		strings.HasPrefix(owner.Username, auth.ServiceAccountSubjectPrefix) || strings.HasPrefix(owner.Subject, auth.ServiceAccountSubjectPrefix) ||
		owner.Email == "" || owner.Email != owner.Username || owner.SessionID == "" {
		return refused(boardreport.RefusalCaller)
	}
	if !owner.HasAuthority(auth.ReportWrite) {
		return refused(boardreport.RefusalRights)
	}
	rec, err := m.loadSession(owner.SessionID, owner.Email)
	if errors.Is(err, errSessionEnded) {
		return refused(boardreport.RefusalCaller)
	}
	if err != nil {
		return boardreport.Permission{}, err
	}
	// A single sign-on record with no link id (written by v1.14) names no link that could be
	// checked again later.
	if rec.Epoch == "" || (rec.Method == SessionMethodSso && rec.LinkID == 0) {
		return refused(boardreport.RefusalCaller)
	}
	var standing *reportStanding
	var refusal boardreport.Refusal
	err = m.iam.ReadSnapshot(ctx, func(ctx context.Context) error {
		id, err := m.iam.IdentityByEmail(ctx, owner.Email)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			refusal = boardreport.RefusalCaller
			return nil
		}
		if err != nil {
			return err
		}
		standing, refusal, err = m.reportStanding(ctx, tenant, id, findMembership(id.Memberships, tenant), rec, identityIncarnation(rec.Epoch))
		return err
	})
	if err != nil {
		return boardreport.Permission{}, err
	}
	if refusal != "" {
		return refused(refusal)
	}
	p := &iam.ReportPermission{
		Token: uuid.NewString(), TenantId: tenant, MembershipID: standing.membership.ID, Scope: standing.membership.Scope,
		IdentityIncarnation: identityIncarnation(rec.Epoch), SignInMethod: rec.Method, SecondFactor: rec.secondFactor(),
		ConnectionID: rec.ConnectionID, LinkID: rec.LinkID, ExpiresAt: m.clock().UTC().Add(boardreport.PermissionTTL),
	}
	// The journal names the person who agreed, not the service that carried the request.
	if err := m.iam.CreateReportPermission(auth.WithClaims(core.WithTenant(ctx, tenant), owner), p); err != nil {
		return boardreport.Permission{}, err
	}
	return boardreport.Permission{ID: p.Token, ExpiresAt: p.ExpiresAt}, nil
}

// IssueReportToken returns a read-only access token carrying what the owner of a permission may
// see NOW and which of recipients may be sent it, or the reason there is no token. Every record
// it rests on is read in one snapshot. A store failure is an error, never a refusal and never a
// token.
//
// The token is a service account's in form (IssueServiceAccountAccess): it lives the scoped
// access lifetime, has no refresh token, and its subject names the permission.
//
// 🔴 ITS SUBJECT MUST NEVER BE THE OWNER'S ADDRESS. Self-service operations (me, updateProfile,
// step-up) act on whoever "username" names and check no authority, so a read-only token carrying
// the address could still act as the person there.
func (m *Manager) IssueReportToken(ctx context.Context, tenant, permission string, recipients []string) (boardreport.Token, error) {
	if m.providerOnly {
		return boardreport.Token{}, errInstanceOnly
	}
	var standing *reportStanding
	var refusal boardreport.Refusal
	var owner string
	var admitted []string
	err := m.iam.ReadSnapshot(ctx, func(ctx context.Context) error {
		p, err := m.iam.ReportPermission(ctx, tenant, permission)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			refusal = boardreport.RefusalNotFound
			return nil
		}
		if err != nil {
			return err
		}
		if p.RevokedAt != nil {
			refusal = boardreport.RefusalRevoked
			return nil
		}
		if !m.clock().Before(p.ExpiresAt) {
			refusal = boardreport.RefusalExpired
			return nil
		}
		mem, err := m.iam.MembershipByID(ctx, p.MembershipID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			refusal = boardreport.RefusalNotFound // the foreign key removes a permission with its membership
			return nil
		}
		if err != nil {
			return err
		}
		id, err := m.iam.IdentityByID(ctx, mem.IdentityID)
		if err != nil {
			return err
		}
		owner = id.Email
		// The tenant's sign-in rules are judged against the sign-in the permission was made from.
		// Its anchor is now, because the permission's own end replaces the session's age limit.
		rec := &sessionRecord{Email: id.Email, Method: p.SignInMethod, ConnectionID: p.ConnectionID, LinkID: p.LinkID, Anchor: m.clock()}
		if p.SecondFactor {
			rec.Amr = []string{auth.AmrMFA}
		}
		standing, refusal, err = m.reportStanding(ctx, tenant, id, mem, rec, p.IdentityIncarnation)
		if err == nil && refusal == "" && !sameAnchors(p.Scope, mem.Scope) {
			refusal = boardreport.RefusalScope
		}
		if err != nil || refusal != "" {
			return err
		}
		admitted, err = m.iam.WholeTenantMembers(ctx, tenant, recipients)
		return err
	})
	if err != nil {
		return boardreport.Token{}, err
	}
	if refusal != "" {
		return boardreport.Token{Refusal: refusal}, nil
	}
	subject := auth.ServiceAccountSubject(boardreport.ClientID + ":" + permission)
	m.mu.RLock()
	issuer := m.issuer
	m.mu.RUnlock()
	issued, err := issuer.IssueServiceAccountAccess(tenant, subject, standing.roles, standing.authority, "", nil,
		standing.scope, boardreport.ClientID, uuid.NewString())
	if err != nil {
		return boardreport.Token{}, err
	}
	// Not best-effort, unlike a sign-in's row: a token issued for somebody who is not present is
	// handed out only once it is in the journal.
	if err := m.db.RecordAuthEventLabeled(ctx, rdb.AuditOpReportToken, subject, tenant, owner); err != nil {
		return boardreport.Token{}, err
	}
	return boardreport.Token{Token: issued.Token, ExpiresAt: issued.ExpiresAt, Recipients: admitted}, nil
}

// RevokeReportPermission ends a permission for good.
func (m *Manager) RevokeReportPermission(ctx context.Context, tenant, permission string) (boardreport.Revoked, error) {
	if m.providerOnly {
		return boardreport.Revoked{}, errInstanceOnly
	}
	done, err := m.iam.RevokeReportPermission(rdb.WithAuditActor(core.WithTenant(ctx, tenant), boardreport.Subject), tenant, permission, m.clock().UTC())
	return boardreport.Revoked{Revoked: done}, err
}

// reportStanding judges a member as a report's owner, from records read in the caller's snapshot.
// incarnation is the identity the sign-in belonged to. The member is held to a member's rules
// even when they are a superuser, so this never reaches the audited break-glass path.
func (m *Manager) reportStanding(ctx context.Context, tenant string, id *iam.Identity, mem *iam.Membership, rec *sessionRecord, incarnation string) (*reportStanding, boardreport.Refusal, error) {
	live, err := m.tenantLive(ctx, tenant)
	if err != nil {
		return nil, "", err
	}
	if !live {
		return nil, boardreport.RefusalTenant, nil
	}
	if !id.Enabled || mem == nil || mem.TenantId != tenant || !mem.Enabled {
		return nil, boardreport.RefusalOwner, nil
	}
	if current := identityIncarnation(id.SessionEpoch); current == "" || current != incarnation || admitStoredEmail(id) != nil {
		return nil, boardreport.RefusalSignIn, nil
	}
	roles, held, scope, _, err := m.resolveTenantGrantRecord(ctx, rec, id, tenant, mem, false)
	if errors.Is(err, errTenantAccessDenied) || errors.Is(err, errSessionEnded) {
		return nil, boardreport.RefusalSignIn, nil
	}
	if err != nil {
		return nil, "", err
	}
	if !slices.Contains(held, string(auth.AuthorityAll)) && !slices.Contains(held, string(auth.ReportWrite)) {
		return nil, boardreport.RefusalRights, nil
	}
	return &reportStanding{membership: mem, scope: scope, roles: roles,
		authority: auth.IntersectAuthorities(unionStrings(held, viewerAuthorities), reportAuthorities)}, "", nil
}

// sameAnchors compares two scopes as sets.
func sameAnchors(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(slices.Compact(a), slices.Compact(b))
}
