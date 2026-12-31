// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"fmt"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm/clause"
)

// maxScimTokensShown bounds the list an operator sees. Live tokens come first, so none is missing.
const maxScimTokensShown = 50

// maxScimLiveTokens is how many tokens of a directory work at once: the one in use and its
// successor while the provider is moved over.
const maxScimLiveTokens = 2

var (
	// ErrScimNoDirectory answers a connection that has no directory.
	ErrScimNoDirectory = rdb.NewNotFound("this connection has no SCIM directory")
	// ErrScimStale refuses to act on another directory than the one the caller saw. The directory of
	// a connection can be deleted and created again, for another tenant as well.
	ErrScimStale error = rdb.NewStaleWriteError("SCIM directory")
	// ErrScimTokenLimit refuses a third live token.
	ErrScimTokenLimit = fmt.Errorf("%w: a directory has at most %d tokens that work; revoke one first", ErrScimDenied, maxScimLiveTokens)
)

// ScimDirectoryView is a directory as an operator sees it. Digests are not read.
type ScimDirectoryView struct {
	Directory ScimDirectory
	Users     int64
	Groups    int64
	Tokens    []ScimToken
}

// ScimDirectoryOf returns the directory of a connection, or ErrScimNoDirectory.
func (s *Store) ScimDirectoryOf(ctx context.Context, connectionID uint) (*ScimDirectoryView, error) {
	var v ScimDirectoryView
	err := s.ReadSnapshot(ctx, func(ctx context.Context) error {
		db := s.sys(ctx)
		found := db.Where("connection_id = ?", connectionID).Limit(1).Find(&v.Directory)
		if found.Error != nil {
			return found.Error
		}
		if found.RowsAffected == 0 {
			return ErrScimNoDirectory
		}
		if err := scimUsers(db, &v.Directory).Count(&v.Users).Error; err != nil {
			return err
		}
		if err := scimGroups(db, &v.Directory).Count(&v.Groups).Error; err != nil {
			return err
		}
		return db.Omit("digest", "key_id").Where("directory_id = ?", v.Directory.ID).
			Order("revoked_at IS NOT NULL, expires_at DESC, id DESC").Limit(maxScimTokensShown).Find(&v.Tokens).Error
	})
	if err != nil {
		return nil, err
	}
	return &v, nil
}

// DeleteScimDirectory deletes a connection's directory with its tokens, users and groups, and
// disables the memberships it gave, as ReplaceConnectionTenants does for a dropped tenant. The
// connection keeps its links and all it trusts. It asks nothing of the connection or the tenant,
// so access can always be closed. The directory it returns is the one that is gone.
//
// A directory that does not decide the roles gave nothing: what its people have came from their
// sign-ins, and stays.
//
// seen is the directory the caller means: if the connection has another by now, ErrScimStale.
func (s *Store) DeleteScimDirectory(ctx context.Context, connectionID, seen uint) (*ScimDirectory, error) {
	var d ScimDirectory
	err := s.scimWrite(ctx, func(tx *Store) error {
		// First, as every writer of the memberships and of the directory: one in flight ends
		// before this, or finds the directory gone.
		if err := tx.LockIdpConnectionForUpdate(ctx, connectionID); err != nil {
			return err
		}
		db := tx.sys(ctx)
		d = ScimDirectory{}
		found := db.Clauses(clause.Locking{Strength: "UPDATE"}).Where("connection_id = ?", connectionID).Limit(1).Find(&d)
		if found.Error != nil {
			return found.Error
		}
		if found.RowsAffected == 0 {
			return ErrScimNoDirectory
		}
		if d.ID != seen {
			return ErrScimStale
		}
		if d.GrantsFromScim {
			if err := db.Model(&Membership{}).Where("managed_by = ? AND tenant_id = ?", connectionID, d.TenantId).
				Update("enabled", false).Error; err != nil {
				return err
			}
		}
		return oneRow(db.Where("id = ?", d.ID).Delete(&ScimDirectory{}))
	})
	if err != nil {
		return nil, err
	}
	return &d, nil
}
