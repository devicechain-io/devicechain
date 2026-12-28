// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"strings"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-user-management/iam"
)

// Favourites binds both operations to a person's live sign-in, including scoped members.
// A superuser is held to a member's rules: su is false below, so only an enabled
// membership of an enabled tenant has a list.
// A pin grants no access. Target names are resolved by the owning service at display time.
func (m *Manager) Favourites(ctx context.Context, target *iam.Favourite, pinned bool) ([]iam.Favourite, error) {
	tenant, ok := core.TenantFromContext(ctx)
	c, signed := auth.ClaimsFromContext(ctx)
	if m.providerOnly {
		return nil, errInstanceOnly
	}
	if !ok || tenant == "" || !signed || c.TokenType != auth.TokenTypeAccess || c.Tenant != tenant ||
		auth.IsAgentOrigin(c) || c.Email == "" || c.Username != c.Email || c.SessionID == "" ||
		strings.HasPrefix(c.Username, auth.ServiceAccountSubjectPrefix) || strings.HasPrefix(c.Subject, auth.ServiceAccountSubjectPrefix) {
		return nil, auth.ErrForbidden
	}
	rec, err := m.loadSession(c.SessionID, c.Username)
	if err != nil {
		return nil, favouriteAccessError(err)
	}
	id, err := m.identityAtSessionEpoch(ctx, c.Username, auth.SessionEpoch(rec.Epoch))
	if err != nil {
		return nil, favouriteAccessError(err)
	}
	mem := findMembership(id.Memberships, tenant)
	if mem == nil || !mem.Enabled {
		return nil, auth.ErrForbidden
	}
	if _, _, _, _, err := m.resolveTenantGrantRecord(ctx, rec, id, tenant, mem, false); err != nil {
		return nil, favouriteAccessError(err)
	}
	return m.iam.Favourites(ctx, mem, target, pinned)
}

func favouriteAccessError(err error) error {
	if errors.Is(err, errSessionEnded) || errors.Is(err, errTenantAccessDenied) {
		return auth.ErrForbidden
	}
	return err
}
