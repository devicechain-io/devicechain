// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"errors"
	"slices"

	"gorm.io/gorm"
)

// ErrSamlNotReady refuses switching on a connection nobody could sign in through.
var ErrSamlNotReady = errors.New("the connection is not ready: it needs an approved sign-in address, a confirmed signing certificate that is valid now, and at least one accepted way of authenticating")

// EnableSaml lets people sign in through a connection. What they are let in by was decided
// before, piece by piece, and revision is the state the person who switches it on looked at.
func (s *Store) EnableSaml(ctx context.Context, connectionID uint, revision int64) (*SamlDetail, bool, error) {
	return s.changeSamlTrust(ctx, connectionID, true, func(tx *gorm.DB, _ *IdpConnection, t *samlTrust) (bool, error) {
		if t.settings.TrustRevision != revision {
			return false, ErrSamlStale
		}
		if t.settings.Enabled {
			return false, nil
		}
		now := SamlDetail{Settings: &t.settings, Certificates: t.certs, ReadAt: t.now}
		if len(now.Trusted()) == 0 || len(t.settings.AllowedAuthnContexts) == 0 {
			return false, ErrSamlNotReady
		}
		return true, oneRow(tx.Model(&t.settings).Update("enabled", true))
	})
}

// DisableSaml ends every way in through a connection. Like retiring a certificate it takes no
// revision, and a tenant that is being deleted does not stand in its way.
func (s *Store) DisableSaml(ctx context.Context, connectionID uint) (*SamlDetail, bool, error) {
	return s.changeSamlTrust(ctx, connectionID, false, func(tx *gorm.DB, _ *IdpConnection, t *samlTrust) (bool, error) {
		if !t.settings.Enabled {
			return false, nil
		}
		return true, oneRow(tx.Model(&t.settings).Update("enabled", false))
	})
}

// SetSamlAuthnContexts replaces the ways of authenticating at the provider that count here. They
// are asked for at each sign-in, so a session that is open stays open.
func (s *Store) SetSamlAuthnContexts(ctx context.Context, connectionID uint, contexts []string, revision int64) (*SamlDetail, bool, error) {
	if len(contexts) == 0 {
		return nil, false, ErrSamlNotReady
	}
	return s.changeSamlTrust(ctx, connectionID, true, func(tx *gorm.DB, _ *IdpConnection, t *samlTrust) (bool, error) {
		if t.settings.TrustRevision != revision {
			return false, ErrSamlStale
		}
		if slices.Equal(t.settings.AllowedAuthnContexts, contexts) {
			return false, nil
		}
		return true, oneRow(tx.Model(&t.settings).Select("AllowedAuthnContexts").Updates(&SamlConnection{AllowedAuthnContexts: contexts}))
	})
}

// CountSamlConnectionsServing is CountEnabledConnectionsServing for SAML connections: those of
// the tenant that people can sign in through now, leaving out except.
func (s *Store) CountSamlConnectionsServing(ctx context.Context, tenant string, except uint) (int64, error) {
	var ids []uint
	if err := s.sys(ctx).Model(&SamlConnection{}).Where("tenant_id = ?", tenant).Pluck("connection_id", &ids).Error; err != nil {
		return 0, err
	}
	var n int64
	for _, id := range ids {
		if id == except {
			continue
		}
		if _, err := s.SamlForSignIn(ctx, id); err == nil {
			n++
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, err
		}
	}
	return n, nil
}
