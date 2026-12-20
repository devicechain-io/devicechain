// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"errors"
	"slices"
)

// ProviderClient names the one console login registration a provider realm may hold.
type ProviderClient struct {
	ClientID string
	Callback string
}

// Matches reports whether c is that registration: live, enabled, public, limited to
// sign-in and returning only to the configured callback.
func (p ProviderClient) Matches(c *OAuthClient) bool {
	return c != nil && c.Enabled && !c.DeletedAt.Valid && !c.IsConfidential() && c.ClientId == p.ClientID &&
		slices.Equal(c.Scopes, []string{"openid"}) && slices.Equal(c.RedirectURIs, []string{p.Callback})
}

var errInstanceData = errors.New("instance data in provider identity database")

// CheckProviderRealm refuses instance data, even soft-deleted rows. With login nil no
// OAuth client belongs here. Otherwise the configured one must exist and no other.
func (s *Store) CheckProviderRealm(ctx context.Context, login *ProviderClient) error {
	return s.ReadSnapshot(ctx, func(ctx context.Context) error {
		for _, model := range []any{
			&Tenant{}, &Membership{}, &Role{}, &Invitation{}, &IdpConnection{},
			&IdentityLink{}, &ServiceAccount{}, &Identity{},
		} {
			q := s.sys(ctx).Unscoped().Model(model)
			if _, account := model.(*Identity); account {
				q = q.Where("password_from_invitation = ?", true)
			}
			var found int
			if err := q.Select("1").Limit(1).Find(&found).Error; err != nil {
				return err
			}
			if found != 0 {
				return errInstanceData
			}
		}
		// Two rows are enough to refuse: client IDs are unique, so at most one can match.
		var clients []OAuthClient
		if err := s.sys(ctx).Unscoped().Limit(2).Find(&clients).Error; err != nil {
			return err
		}
		if login != nil && len(clients) != 1 {
			return errors.New("provider sign-in requires exactly one seeded OAuth client")
		}
		for i := range clients {
			if login == nil || !login.Matches(&clients[i]) {
				return errors.New("unexpected OAuth client in provider identity database")
			}
		}
		return nil
	})
}
