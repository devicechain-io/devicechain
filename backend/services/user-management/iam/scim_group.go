// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const maxScimMembers = 100

var ErrScimTooManyMembers = errors.New("SCIM change names more than 100 members")

type ScimGroupInput struct {
	DisplayName string
	ExternalID  string // Empty means absent.
}

// ScimGroup belongs to one directory. It grants roles only in a directory with GrantsFromScim.
type ScimGroup struct {
	ID          string
	DirectoryID uint
	TenantId    string
	ScimGroupInput
	Version   int64
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (ScimGroup) TableName() string { return "iam_scim_groups" }

type scimGroupMember struct {
	GroupID     string
	UserID      string
	DirectoryID uint
	TenantId    string
}

func (scimGroupMember) TableName() string    { return "iam_scim_group_members" }
func (scimGroupMember) DefaultOrder() string { return "iam_scim_group_members.user_id" }

func scimGroups(db *gorm.DB, d *ScimDirectory) *gorm.DB {
	return db.Model(&ScimGroup{}).Where("directory_id = ? AND tenant_id = ?", d.ID, d.TenantId)
}

func findScimGroup(q *gorm.DB) (*ScimGroup, error) {
	var g ScimGroup
	if err := q.Take(&g).Error; err != nil {
		return nil, err
	}
	return &g, nil
}

func (s *Store) ScimGroupByID(ctx context.Context, d *ScimDirectory, id string) (*ScimGroup, error) {
	return findScimGroup(scimGroups(s.sys(ctx), d).Where("id = ?", id))
}

func (s *Store) ScimGroupByDisplayName(ctx context.Context, d *ScimDirectory, name string) (*ScimGroup, error) {
	return findScimGroup(scimGroups(s.sys(ctx), d).Where("display_name = ?", name))
}

func (s *Store) PageScimGroups(ctx context.Context, d *ScimDirectory, startIndex, count int) ([]ScimGroup, int64, error) {
	return pageScim[ScimGroup](ctx, s, d, startIndex, count)
}

func (s *Store) ScimGroupMembers(ctx context.Context, d *ScimDirectory, id, after string, size int32) ([]string, *string, error) {
	var ids []string
	var next *string
	err := s.readPageSnapshot(ctx, func(ctx context.Context) error {
		if _, err := s.ScimGroupByID(ctx, d, id); err != nil {
			return err
		}
		manager := &rdb.RdbManager{Database: s.sys(ctx)}
		rows, page, cursor, err := rdb.FindKeysetPage(core.WithTenant(ctx, d.TenantId), manager, scimGroupMember{},
			func(db *gorm.DB) *gorm.DB {
				return db.Where("directory_id = ? AND tenant_id = ? AND group_id = ?", d.ID, d.TenantId, id)
			},
			rdb.KeysetPage{Feed: "scim-members", Filters: []any{d.ID, id}, After: after, PageSize: size},
			func(m scimGroupMember) string { return m.UserID },
			func(db *gorm.DB, key string) *gorm.DB { return db.Where("user_id > ?", key) })
		if err != nil {
			return err
		}
		for _, row := range rows {
			ids = append(ids, row.UserID)
		}
		if *page.HasMore {
			next = cursor
		}
		return nil
	})
	return ids, next, err
}

func (in ScimGroupInput) valid() bool {
	return strings.TrimSpace(in.DisplayName) != "" && len(in.DisplayName) <= 256 && len(in.ExternalID) <= 512 &&
		utf8.ValidString(in.DisplayName) && utf8.ValidString(in.ExternalID) && !strings.ContainsRune(in.DisplayName+in.ExternalID, 0)
}

func (s *Store) lockScimGroupWriter(ctx context.Context, keys secrets.SecretStore, raw string) (*ScimDirectory, error) {
	d, err := s.LockScim(ctx, keys, raw)
	if err != nil {
		return nil, err
	}
	return d, lockMappingTenant(s.sys(ctx), d.ConnectionID, d.TenantId)
}

func (s *Store) CreateScimGroup(ctx context.Context, keys secrets.SecretStore, raw string, in ScimGroupInput, ids []string) (*ScimGroup, error) {
	var g ScimGroup
	err := s.InTransactionAt(ctx, sql.LevelReadCommitted, func(tx *Store) error {
		d, err := tx.lockScimGroupWriter(ctx, keys, raw)
		if err != nil {
			return err
		}
		if !in.valid() {
			return ErrScimInvalid
		}
		db := tx.sys(ctx)
		g = ScimGroup{ID: uuid.NewString(), DirectoryID: d.ID, TenantId: d.TenantId, ScimGroupInput: in, Version: 1}
		result := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&g)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 1 {
			add := ScimMemberChanges{Add: ids}
			if err := add.lock(ctx, tx, d, g.ID); err != nil {
				return err
			}
			_, err = add.apply(ctx, tx, d, &g)
			return err
		}
		if len(ids) > maxScimMembers {
			return ErrScimTooManyMembers
		}
		if in.ExternalID == "" {
			return ErrScimConflict
		}
		g = ScimGroup{}
		err = scimGroups(db, d).Clauses(clause.Locking{Strength: "UPDATE"}).Where("external_id = ?", in.ExternalID).Take(&g).Error
		if errors.Is(err, ErrScimNotFound) || err == nil && g.ScimGroupInput != in {
			return ErrScimConflict
		}
		if err != nil {
			return err
		}
		// Compare a bounded set even if the group has since grown.
		var stored []string
		if err := db.Model(&scimGroupMember{}).Where("group_id = ?", g.ID).Limit(maxScimMembers+1).Pluck("user_id", &stored).Error; err != nil {
			return err
		}
		slices.Sort(stored)
		if !slices.Equal(stored, slices.Sorted(slices.Values(ids))) {
			return ErrScimConflict
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &g, nil
}

// editScimGroup holds the group through change. first, if given, takes the locks that come before
// the group's (lockScimMembers).
func (s *Store) editScimGroup(ctx context.Context, keys secrets.SecretStore, raw, id string, version int64,
	first func(context.Context, *Store, *ScimDirectory, string) error, change func(context.Context, *Store, *ScimDirectory, *ScimGroup) (bool, error)) (*ScimGroup, error) {
	var g ScimGroup
	err := s.InTransactionAt(ctx, sql.LevelReadCommitted, func(tx *Store) error {
		d, err := tx.lockScimGroupWriter(ctx, keys, raw)
		if err != nil {
			return err
		}
		if first != nil {
			if err := first(ctx, tx, d, id); err != nil {
				return err
			}
		}
		db := tx.sys(ctx)
		if err := scimGroups(db, d).Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).Take(&g).Error; err != nil {
			return err
		}
		if g.Version != version {
			return ErrScimVersion
		}
		changed, err := change(ctx, tx, d, &g)
		if err != nil || !changed {
			return err
		}
		g.Version++
		return oneRow(scimGroups(db, d).Where("id = ?", id).Select("DisplayName", "Version", "UpdatedAt").Updates(&g))
	})
	if conflict.Is(err) {
		return nil, ErrScimConflict
	}
	if err != nil {
		return nil, err
	}
	return &g, nil
}

func (s *Store) RenameScimGroup(ctx context.Context, keys secrets.SecretStore, raw, id string, version int64, name string) (*ScimGroup, error) {
	return s.editScimGroup(ctx, keys, raw, id, version, nil, func(ctx context.Context, tx *Store, d *ScimDirectory, g *ScimGroup) (bool, error) {
		old := g.DisplayName
		changed := old != name
		g.DisplayName = name
		if !g.ScimGroupInput.valid() {
			return false, ErrScimInvalid
		}
		if changed && g.ExternalID == "" {
			var n int64
			err := tx.sys(ctx).Model(&IdpRoleMapping{}).Where("connection_id = ? AND tenant_id = ? AND group_value IN ?",
				d.ConnectionID, d.TenantId, []string{old, name}).Count(&n).Error
			if err != nil || n > 0 {
				return false, ErrScimConflict
			}
		}
		return changed, nil
	})
}

func (s *Store) DeleteScimGroup(ctx context.Context, keys secrets.SecretStore, raw, id string, version int64) error {
	for {
		more := false
		first := func(ctx context.Context, tx *Store, d *ScimDirectory, id string) error {
			if !d.GrantsFromScim {
				return nil
			}
			ids, err := scimMemberPage(tx.sys(ctx).Where("group_id = ?", id))
			if err != nil {
				return err
			}
			_, err = tx.lockScimMembers(ctx, d, ids)
			return err
		}
		g, err := s.editScimGroup(ctx, keys, raw, id, version, first, func(ctx context.Context, tx *Store, d *ScimDirectory, g *ScimGroup) (bool, error) {
			db := tx.sys(ctx)
			if d.GrantsFromScim {
				n, err := tx.removeScimPage(ctx, d, g, db.Where("group_id = ?", id))
				more = n == maxScimMembers
				if err != nil || more {
					return more, err
				}
			}
			return false, oneRow(scimGroups(db, d).Where("id = ?", id).Delete(g))
		})
		if err != nil || !more {
			return err
		}
		version = g.Version
	}
}

// Deletion commits one page at a time. Replace drains the same pages
// inside the atomic edit. The remaining edges are the durable cursor.
func (tx *Store) removeScimPage(ctx context.Context, d *ScimDirectory, g *ScimGroup, q *gorm.DB) (int64, error) {
	ids, err := scimMemberPage(q)
	if err == nil && len(ids) > 0 {
		_, err = (ScimMemberChanges{Remove: ids}).apply(ctx, tx, d, g)
	}
	return int64(len(ids)), err
}

func scimMemberPage(q *gorm.DB) (ids []string, err error) {
	err = q.Session(&gorm.Session{}).Model(&scimGroupMember{}).Order("user_id").Limit(maxScimMembers).Pluck("user_id", &ids).Error
	return ids, err
}

// lockScimMembers holds the users a change decides on, BEFORE their group, and in a directory
// that grants roles their identities before that. Deleting an identity takes the three in this
// order: the identity, by its foreign key the user, and by the user's trigger the groups. In any
// other order the two deadlock. It returns the users that are the directory's.
func (s *Store) lockScimMembers(ctx context.Context, d *ScimDirectory, ids []string) (map[string]bool, error) {
	if d.GrantsFromScim {
		var users []ScimUser
		if err := rdb.FindByKeys(scimUsers(s.sys(ctx), d).Select("identity_id"), &users, "id", ids); err != nil {
			return nil, err
		}
		identities := make([]uint, len(users))
		for i, u := range users {
			identities[i] = u.IdentityID
		}
		slices.Sort(identities)
		if _, err := s.LockIdentitiesForMembership(ctx, identities); err != nil {
			return nil, err
		}
	}
	var held []ScimUser
	if err := rdb.FindByKeys(scimUsers(s.sys(ctx), d).Select("id").Clauses(clause.Locking{Strength: "KEY SHARE"}), &held, "id", ids); err != nil {
		return nil, err
	}
	known := make(map[string]bool, len(held))
	for _, u := range held {
		known[u.ID] = true
	}
	return known, nil
}

// Replace makes Add the complete desired set, including an empty set.
type ScimMemberChanges struct {
	Add, Remove []string
	Replace     bool
}

func (s *Store) ChangeScimGroupMembers(ctx context.Context, keys secrets.SecretStore, raw, id string, version int64, changes ScimMemberChanges) (*ScimGroup, error) {
	return s.editScimGroup(ctx, keys, raw, id, version, changes.lock, changes.apply)
}

// lock checks the change and holds everybody whose membership it changes.
func (c ScimMemberChanges) lock(ctx context.Context, tx *Store, d *ScimDirectory, group string) error {
	if len(c.Add)+len(c.Remove) > maxScimMembers {
		return ErrScimTooManyMembers
	}
	ids := slices.Concat(c.Add, c.Remove)
	slices.Sort(ids)
	if (c.Replace && len(c.Remove) > 0) || len(slices.Compact(ids)) != len(ids) {
		return ErrScimInvalid
	}
	held := ids
	if c.Replace && d.GrantsFromScim {
		// The members that go lose roles. Only group writers add members, and they are held off.
		var present []string
		if err := tx.sys(ctx).Model(&scimGroupMember{}).Where("group_id = ?", group).Pluck("user_id", &present).Error; err != nil {
			return err
		}
		held = slices.Concat(ids, present)
		slices.Sort(held)
		held = slices.Compact(held)
	}
	users, err := tx.lockScimMembers(ctx, d, held)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if !users[id] {
			return ErrScimInvalid
		}
	}
	return nil
}

// apply runs with everything it changes held by lock.
func (c ScimMemberChanges) apply(ctx context.Context, tx *Store, d *ScimDirectory, g *ScimGroup) (bool, error) {
	db := tx.sys(ctx)
	var users []ScimUser
	if err := rdb.FindByKeys(scimUsers(db, d), &users, "id", slices.Concat(c.Add, c.Remove)); err != nil {
		return false, err
	}
	var affected int64
	if c.Replace || len(c.Remove) > 0 {
		q := db.Where("group_id = ?", g.ID)
		if !c.Replace {
			q = q.Where("user_id IN ?", c.Remove)
		} else if len(c.Add) > 0 {
			q = q.Where("user_id NOT IN ?", c.Add)
		}
		if c.Replace && d.GrantsFromScim {
			for {
				n, err := tx.removeScimPage(ctx, d, g, q)
				if err != nil {
					return false, err
				}
				affected += n
				if n < maxScimMembers {
					break
				}
			}
		} else {
			result := q.Delete(&scimGroupMember{})
			if result.Error != nil {
				return false, result.Error
			}
			affected = result.RowsAffected
		}
	}
	rows := make([]scimGroupMember, len(c.Add))
	for i, id := range c.Add {
		rows[i] = scimGroupMember{g.ID, id, d.ID, d.TenantId}
	}
	if len(rows) > 0 {
		added := rdb.CreateChunked(db.Clauses(clause.OnConflict{DoNothing: true}), &rows)
		if added.Error != nil {
			return false, added.Error
		}
		affected += added.RowsAffected
	}
	if affected > 0 && d.GrantsFromScim {
		return true, tx.syncScimGrants(ctx, d, users)
	}
	return affected > 0, nil
}
