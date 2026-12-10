// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// IdentitySession names a person by the sign-in name an identity token carries AND the sign-in
// (the "sid" claim) that token belongs to.
type IdentitySession struct {
	Principal string
	Sid       string
}

// IdentitySessionStanding is a sign-in's current standing on the identity plane. Incarnation
// names the identity that holds the sign-in (identityIncarnation); it is set only when
// Qualifies is.
type IdentitySessionStanding struct {
	Principal   string
	Sid         string
	Qualifies   bool
	Incarnation string
}

// IdentitySessionStanding is PrincipalSessionStanding without a tenant: whether a sign-in is
// still one its identity token could be exchanged under, read at the moment of asking. It is
// the question a provider asks about an identity token it admitted earlier, whose own lifetime
// says nothing about a sign-out since. A pair qualifies only while all of these hold:
//
//   - sid is a canonical session id;
//   - an identity holding exactly this sign-in name exists and is enabled, and its stored
//     email is canonical (admitStoredEmail);
//   - the sign-in's record is still open and names this identity (loadSession: a sign-out, a
//     record that ran out and a password sign-in past its absolute lifetime all end it), and
//     a single sign-on still stands on its connection (admitSsoSession: the connection exists
//     and is enabled, the link it rested on stands, the connection's ceiling has not passed);
//   - the sign-in was started under the session epoch the identity holds NOW, both non-empty,
//     so a delete and re-create of the email, a password or second-factor reset, a disable
//     and a "sign out everywhere" each end it.
//
// It checks no tenant, membership or authority: what a provider identity may do is the
// provider's own grant, keyed on the incarnation returned here.
//
// A pair with no sid, or a malformed one, does not qualify and touches no store. Pairs are
// answered once each, in first-seen order. A store failure aborts the whole answer, never a
// partial one.
func (m *Manager) IdentitySessionStanding(ctx context.Context, sessions []IdentitySession) ([]IdentitySessionStanding, error) {
	out := make([]IdentitySessionStanding, 0, len(sessions))
	seen := make(map[IdentitySession]bool, len(sessions))
	for _, s := range sessions {
		if seen[s] {
			continue
		}
		seen[s] = true
		incarnation, err := m.identitySessionQualifies(ctx, s)
		if err != nil {
			return nil, err
		}
		out = append(out, IdentitySessionStanding{Principal: s.Principal, Sid: s.Sid, Qualifies: incarnation != "", Incarnation: incarnation})
	}
	return out, nil
}

// identitySessionQualifies returns the incarnation of the identity holding a qualifying
// sign-in, and "" for one that does not qualify.
func (m *Manager) identitySessionQualifies(ctx context.Context, s IdentitySession) (string, error) {
	// Only the canonical 36-character form is a sid (see sessionQualifies).
	if _, err := uuid.Parse(s.Sid); len(s.Sid) != 36 || err != nil {
		return "", nil
	}
	id, err := m.iam.IdentityByEmail(ctx, s.Principal)
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return "", nil
	case err != nil:
		return "", err
	// The lookup is an exact match today; the comparison keeps that so under a collation
	// that is not, since the sign-in record names the stored email.
	case !id.Enabled || id.Email != s.Principal:
		return "", nil
	}
	if err := admitStoredEmail(id); err != nil {
		return "", nil
	}
	rec, err := m.standingSession(ctx, auth.SessionID(s.Sid), id)
	switch {
	case errors.Is(err, errSessionEnded):
		return "", nil
	case err != nil:
		return "", err
	}
	if rec.Epoch == "" || id.SessionEpoch == "" || rec.Epoch != id.SessionEpoch {
		return "", nil
	}
	return identityIncarnation(id.SessionEpoch), nil
}
