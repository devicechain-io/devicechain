// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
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

// ScimGroup belongs to one directory. It gives no rights and has no effect on roles or tenant memberships.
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

func (s *Store) CreateScimGroup(ctx context.Context, keys secrets.SecretStore, raw string, in ScimGroupInput, ids []string) (*ScimGroup, error) {
	var g ScimGroup
	err := s.InTransaction(ctx, func(tx *Store) error {
		d, err := tx.LockScim(ctx, keys, raw)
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
			if err := add.lockUsers(db, d); err != nil {
				return err
			}
			_, err := add.apply(db, d, &g)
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
// the group's.
func (s *Store) editScimGroup(ctx context.Context, keys secrets.SecretStore, raw, id string, version int64,
	first func(*gorm.DB, *ScimDirectory) error, change func(*gorm.DB, *ScimDirectory, *ScimGroup) (bool, error)) (*ScimGroup, error) {
	var g ScimGroup
	err := s.InTransaction(ctx, func(tx *Store) error {
		d, err := tx.LockScim(ctx, keys, raw)
		if err != nil {
			return err
		}
		db := tx.sys(ctx)
		if first != nil {
			if err := first(db, d); err != nil {
				return err
			}
		}
		if err := scimGroups(db, d).Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).Take(&g).Error; err != nil {
			return err
		}
		if g.Version != version {
			return ErrScimVersion
		}
		changed, err := change(db, d, &g)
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
	return s.editScimGroup(ctx, keys, raw, id, version, nil, func(db *gorm.DB, d *ScimDirectory, g *ScimGroup) (bool, error) {
		changed := g.DisplayName != name
		g.DisplayName = name
		if !g.ScimGroupInput.valid() {
			return false, ErrScimInvalid
		}
		return changed, nil
	})
}

func (s *Store) DeleteScimGroup(ctx context.Context, keys secrets.SecretStore, raw, id string, version int64) error {
	_, err := s.editScimGroup(ctx, keys, raw, id, version, nil, func(db *gorm.DB, d *ScimDirectory, g *ScimGroup) (bool, error) {
		return false, oneRow(scimGroups(db, d).Where("id = ?", id).Delete(g))
	})
	return err
}

// Replace makes Add the complete desired set, including an empty set.
type ScimMemberChanges struct {
	Add, Remove []string
	Replace     bool
}

func (s *Store) ChangeScimGroupMembers(ctx context.Context, keys secrets.SecretStore, raw, id string, version int64, changes ScimMemberChanges) (*ScimGroup, error) {
	return s.editScimGroup(ctx, keys, raw, id, version, changes.lockUsers, changes.apply)
}

// lockUsers checks the change and holds the users it names. They are locked BEFORE the group, as
// deleting a user does, whose trigger advances the user's groups: in the other order the two
// deadlock.
func (c ScimMemberChanges) lockUsers(db *gorm.DB, d *ScimDirectory) error {
	if len(c.Add)+len(c.Remove) > maxScimMembers {
		return ErrScimTooManyMembers
	}
	ids := slices.Concat(c.Add, c.Remove)
	slices.Sort(ids)
	if (c.Replace && len(c.Remove) > 0) || len(slices.Compact(ids)) != len(ids) {
		return ErrScimInvalid
	}
	var users []ScimUser
	if err := rdb.FindByKeys(scimUsers(db, d).Select("id").Clauses(clause.Locking{Strength: "KEY SHARE"}), &users, "id", ids); err != nil {
		return err
	}
	if len(users) != len(ids) {
		return ErrScimInvalid
	}
	return nil
}

func (c ScimMemberChanges) apply(db *gorm.DB, d *ScimDirectory, g *ScimGroup) (bool, error) {
	var removed int64
	if c.Replace || len(c.Remove) > 0 {
		q := db.Where("group_id = ?", g.ID)
		if !c.Replace {
			q = q.Where("user_id IN ?", c.Remove)
		} else if len(c.Add) > 0 {
			q = q.Where("user_id NOT IN ?", c.Add)
		}
		result := q.Delete(&scimGroupMember{})
		if result.Error != nil {
			return false, result.Error
		}
		removed = result.RowsAffected
	}
	if len(c.Add) == 0 {
		return removed > 0, nil
	}
	rows := make([]scimGroupMember, len(c.Add))
	for i, id := range c.Add {
		rows[i] = scimGroupMember{g.ID, id, d.ID, d.TenantId}
	}
	added := rdb.CreateChunked(db.Clauses(clause.OnConflict{DoNothing: true}), &rows)
	return removed+added.RowsAffected > 0, added.Error
}
