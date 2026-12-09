// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"slices"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// PrincipalStanding is a person's current membership and authority standing in a tenant.
type PrincipalStanding struct {
	Principal string
	Qualifies bool
}

// PrincipalStanding reads current records, returning each distinct principal in first-seen
// order. A missing identity does not qualify; a store failure aborts the entire answer.
//
// 🔴 IT IS BOUND TO THE EMAIL, NOT TO THE PERSON WHO SIGNED IN. A tenant access token names its
// subject by email, so an identity deleted and its email re-created for another qualifying
// member answers for the new identity while the old identity's access token is still live.
// PrincipalSessionStanding binds the answer to the sign-in the token descends from instead.
func (m *Manager) PrincipalStanding(ctx context.Context, tenant string, principals []string, authorities []auth.Authority) ([]PrincipalStanding, error) {
	out := make([]PrincipalStanding, 0, len(principals))
	seen := make(map[string]bool, len(principals))
	for _, principal := range principals {
		if seen[principal] {
			continue
		}
		seen[principal] = true
		standing := PrincipalStanding{Principal: principal}
		id, err := m.iam.IdentityByEmail(ctx, principal)
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
		case err != nil:
			return nil, err
		case id.Enabled:
			standing.Qualifies = membershipQualifies(id, tenant, authorities)
		}
		out = append(out, standing)
	}
	return out, nil
}

// membershipQualifies reports whether id holds an enabled, unscoped membership of tenant with
// every one of authorities (or the super-authority).
func membershipQualifies(id *iam.Identity, tenant string, authorities []auth.Authority) bool {
	mem := findMembership(id.Memberships, tenant)
	if mem == nil || !mem.Enabled || mem.IsScoped() {
		return false
	}
	held := mem.TenantAuthorities()
	if slices.Contains(held, string(auth.AuthorityAll)) {
		return true
	}
	for _, authority := range authorities {
		if !slices.Contains(held, string(authority)) {
			return false
		}
	}
	return true
}

// PrincipalSession names a person by the email a token carries AND the sign-in (the "sid"
// claim) that token descends from.
type PrincipalSession struct {
	Principal string
	Sid       string
}

// PrincipalSessionStanding is a sign-in's current standing in a tenant.
type PrincipalSessionStanding struct {
	Principal string
	Sid       string
	Qualifies bool
}

// PrincipalSessionStanding is PrincipalStanding bound to a SIGN-IN rather than to an email. A
// pair qualifies only while all of these hold, read at the moment of asking:
//
//   - sid is a canonical session id and its sign-in record is still open (loadSession: it
//     exists, it names this email, and a password sign-in is within its absolute lifetime);
//   - an identity with this email exists and is enabled;
//   - the sign-in was started under the session epoch that identity holds NOW. A delete and
//     re-create of the email gives the new identity a fresh epoch, and so does every other
//     "sign out everywhere" rotation (password or MFA reset, disable), so a token minted for
//     the old identity cannot speak for the new one even if its record survived;
//   - the sign-in may still enter this tenant, under the same admission a refresh applies
//     (resolveTenantGrantRecord): a single sign-on whose connection is disabled, deleted or no
//     longer serves the tenant, or whose identity was unlinked, does not qualify, and neither
//     does a password sign-in into a tenant that now requires single sign-on or a missing
//     second factor, nor a member of a deleted or disabled tenant;
//   - the identity's membership qualifies exactly as PrincipalStanding's does.
//
// 🔴 A PAIR WITH NO SID DOES NOT QUALIFY. There is no fallback to the email: a fallback is the
// email-bound answer this exists to replace, and a caller that wants it can still ask
// PrincipalStanding by name. Every console and OAuth tenant access token this build mints
// carries its sign-in's sid, and an access token lives minutes, so a token without one is a
// service account's (never a person) or one minted before the binding existed, and either
// re-authenticates. A malformed sid is the same refusal, read before any store is touched.
//
// Pairs are answered once each, in first-seen order. A store failure aborts the whole answer,
// never a partial one.
func (m *Manager) PrincipalSessionStanding(ctx context.Context, tenant string, sessions []PrincipalSession, authorities []auth.Authority) ([]PrincipalSessionStanding, error) {
	out := make([]PrincipalSessionStanding, 0, len(sessions))
	seen := make(map[PrincipalSession]bool, len(sessions))
	for _, s := range sessions {
		if seen[s] {
			continue
		}
		seen[s] = true
		qualifies, err := m.sessionQualifies(ctx, tenant, s, authorities)
		if err != nil {
			return nil, err
		}
		out = append(out, PrincipalSessionStanding{Principal: s.Principal, Sid: s.Sid, Qualifies: qualifies})
	}
	return out, nil
}

func (m *Manager) sessionQualifies(ctx context.Context, tenant string, s PrincipalSession, authorities []auth.Authority) (bool, error) {
	// A sid is minted by uuid.NewString, so only the canonical 36-character form is one; the
	// length test also refuses the urn:, braced and undashed forms uuid.Parse accepts, and no
	// other string reaches the session store as a key.
	if _, err := uuid.Parse(s.Sid); len(s.Sid) != 36 || err != nil {
		return false, nil
	}
	rec, err := m.loadSession(auth.SessionID(s.Sid), s.Principal)
	switch {
	case errors.Is(err, errSessionEnded):
		return false, nil
	case err != nil:
		return false, err
	}
	id, err := m.iam.IdentityByEmail(ctx, s.Principal)
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return false, nil
	case err != nil:
		return false, err
	case !id.Enabled:
		return false, nil
	}
	if rec.Epoch == "" || id.SessionEpoch == "" || rec.Epoch != id.SessionEpoch {
		return false, nil
	}
	mem := findMembership(id.Memberships, tenant)
	if mem == nil || !mem.Enabled {
		return false, nil
	}
	// The sign-in's own terms and the tenant's, exactly as a refresh re-checks them: a single
	// sign-on whose connection was disabled, deleted or stopped serving this tenant, or whose
	// identity was unlinked, has ended even though its record, the epoch and the membership
	// remain; a password sign-in into a tenant that now requires single sign-on or a second
	// factor it lacks is refused; a deleted or disabled tenant admits no member. su is false
	// (as for a proposer's and an approver's standing), so a superuser is held to a member's
	// rules and never reaches the audited break-glass paths: this read writes nothing.
	if _, _, _, _, err := m.resolveTenantGrantRecord(ctx, rec, id, tenant, mem, false); err != nil {
		if errors.Is(err, errTenantAccessDenied) || errors.Is(err, errSessionEnded) {
			return false, nil
		}
		return false, err
	}
	return membershipQualifies(id, tenant, authorities), nil
}
