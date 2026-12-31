// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/devicechain-io/dc-microservice/auth"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// GrantsFullAuthority reports whether a role grants the super-authority.
func (r Role) GrantsFullAuthority() bool {
	return slices.Contains(r.Authorities, string(auth.AuthorityAll))
}

func scimGrantDirectory(db *gorm.DB, connectionID uint) (uint, error) {
	var d ScimDirectory
	err := db.Select("id").Where("connection_id = ? AND grants_from_scim = ?", connectionID, true).Find(&d).Error
	return d.ID, err
}

// ScimGrantDirectory returns zero for normal assertion-based provisioning.
// Both writers check the selection again under the connection lock.
func (s *Store) ScimGrantDirectory(ctx context.Context, connectionID uint) (uint, error) {
	return scimGrantDirectory(s.sys(ctx), connectionID)
}

// SyncScimLogin never accepts roles or assertion groups. The mapping parent
// serializes sign-in, group writes and ReplaceIdpRoleMappings even with no
// mappings. READ COMMITTED sees the winner's edges after waiting for it.
//
// ErrScimDenied refuses the sign-in. Any other error is the store's.
func (s *Store) SyncScimLogin(ctx context.Context, directory uint, link *IdentityLink) error {
	err := s.InTransactionAt(ctx, sql.LevelReadCommitted, func(tx *Store) error {
		db := tx.sys(ctx)
		d, err := tx.lockScimDirectory(ctx, directory, "SHARE")
		if err != nil {
			return err
		}
		if !d.GrantsFromScim || d.ConnectionID != link.ConnectionID {
			return ErrScimDenied
		}
		if err := lockMappingTenant(db, d.ConnectionID, d.TenantId); err != nil {
			return err
		}
		u, err := tx.ScimUserByExternalID(ctx, d, link.Subject)
		if err != nil {
			return err
		}
		if !u.Active || u.IdentityID != link.IdentityID {
			return ErrScimDenied
		}
		if err := tx.syncScimGrants(ctx, d, []ScimUser{*u}); err != nil {
			return err
		}
		// Unlink takes the same identity lock held by syncScimGrants.
		return db.Clauses(clause.Locking{Strength: "SHARE"}).Where("id = ? AND identity_id = ? AND connection_id = ? AND subject = ?",
			link.ID, u.IdentityID, d.ConnectionID, u.ExternalID).Take(&IdentityLink{}).Error
	})
	for _, refusal := range []error{gorm.ErrRecordNotFound, ErrIdentityLinkGone, ErrConnectionUnusable} {
		if errors.Is(err, refusal) {
			return ErrScimDenied
		}
	}
	return err
}

// SetScimGrants is an operator action. Drain the previous writer's grants
// before handing over. Each commit either retires up to maxScimMembers old
// grants or reconciles one page. Repeating true rescans from the beginning.
// Handing the grants back works on a disabled or unapproved connection too.
func (s *Store) SetScimGrants(ctx context.Context, id uint, on bool) error {
	var pinned ScimDirectory
	if err := s.sys(ctx).Select("connection_id").First(&pinned, id).Error; err != nil {
		return err
	}
	var after uint
	draining := false
	for {
		more := false
		err := s.InTransactionAt(ctx, sql.LevelReadCommitted, func(tx *Store) error {
			if err := tx.LockIdpConnectionForUpdate(ctx, pinned.ConnectionID); err != nil {
				return err
			}
			d, err := tx.lockScimDirectoryOf(ctx, id, "UPDATE", on)
			if err != nil {
				return err
			}
			db := tx.sys(ctx)
			if err := lockMappingTenant(db, d.ConnectionID, d.TenantId); err != nil {
				return err
			}
			// Asked before anybody loses anything. A group that goes later leaves a mapping that
			// grants nothing, and stopping there would leave people without either writer's roles.
			if on && !d.GrantsFromScim && !draining {
				var missing []IdpRoleMapping
				keys := scimGrantKeys(db, d)
				if err := db.Where("connection_id = ? AND tenant_id = ? AND group_value NOT IN (?)",
					d.ConnectionID, d.TenantId, keys).Order("id").Limit(1).Find(&missing).Error; err != nil {
					return err
				}
				if len(missing) > 0 {
					return fmt.Errorf("mapping %d for %q needs a SCIM group with that externalId", missing[0].ID, missing[0].GroupValue)
				}
			}
			if d.GrantsFromScim != on {
				if after != 0 {
					return ErrScimConflict
				}
				var ids []uint
				if err := db.Model(&Membership{}).Where("tenant_id = ? AND managed_by = ? AND enabled = ?", d.TenantId, d.ConnectionID, true).
					Order("identity_id").Limit(maxScimMembers).Pluck("identity_id", &ids).Error; err != nil {
					return err
				}
				for _, uid := range ids {
					if err := syncManagedMembershipIn(db, uid, d.TenantId, d.ConnectionID, nil, new(bool)); err != nil {
						return err
					}
				}
				if len(ids) > 0 {
					more, draining = true, true
					return nil
				}
				if err := oneRow(db.Model(d).Update("grants_from_scim", on)); err != nil {
					return err
				}
			}
			if !on {
				return nil
			}
			var users []ScimUser
			if err := scimUsers(db, d).Where("identity_id > ?", after).Order("identity_id").Limit(maxScimMembers).Find(&users).Error; err != nil {
				return err
			}
			more = len(users) == maxScimMembers
			if more {
				after = users[len(users)-1].IdentityID
			}
			return tx.syncScimGrants(ctx, d, users)
		})
		if err != nil || !more {
			return err
		}
	}
}

func scimGrantKeys(db *gorm.DB, d *ScimDirectory) *gorm.DB {
	return scimGroups(db, d).Select("external_id").Where("external_id <> ''")
}

// syncScimGrants runs under the mapping parent lock. The caller supplies at
// most maxScimMembers users from the locked directory. Identity locks serialize
// with unlink and manual changes. Pin catalogue roles in ascending order.
func (s *Store) syncScimGrants(ctx context.Context, d *ScimDirectory, users []ScimUser) error {
	db := s.sys(ctx)
	ids := make([]uint, len(users))
	for i, u := range users {
		ids[i] = u.IdentityID
	}
	if _, err := s.LockIdentitiesForMembership(ctx, ids); err != nil {
		return err
	}
	for _, u := range users {
		var roles []Role
		if u.Active && d.GrantsFromScim {
			edges := db.Model(&scimGroupMember{}).Select("group_id").
				Where("directory_id = ? AND tenant_id = ? AND user_id = ?", d.ID, d.TenantId, u.ID)
			keys := scimGrantKeys(db, d).Where("id IN (?)", edges)
			mapped := db.Model(&IdpRoleMapping{}).Select("role_id").
				Where("connection_id = ? AND tenant_id = ? AND group_value IN (?)", d.ConnectionID, d.TenantId, keys)
			if err := catalogueRoles(db, ScopeTenant).Clauses(clause.Locking{Strength: "SHARE"}).
				Where("id IN (?)", mapped).Order("id").Find(&roles).Error; err != nil {
				return err
			}
			roles = slices.DeleteFunc(roles, Role.GrantsFullAuthority)
		}
		if err := syncManagedMembershipIn(db, u.IdentityID, d.TenantId, d.ConnectionID, roles, new(bool)); err != nil {
			return err
		}
	}
	return nil
}
