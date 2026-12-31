// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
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

const (
	// maxScimMembers is how many people one change names, and one page of a deletion takes out.
	maxScimMembers = 100

	// maxScimReplace is the largest group whose members can be replaced. That is one transaction,
	// and every sign-in through the connection waits for it: 8.5 seconds at this size on a
	// PostgreSQL 16 of a busy workstation.
	maxScimReplace = 1000
)

var ErrScimTooManyMembers = errors.New("too many members for one SCIM change")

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

// versionScimGroupsOf advances the groups an identity is in, before its deletion takes the
// memberships with it, so that a provider which read a group before cannot write over the change.
// It is not a trigger: the deletion cascades as the tables' owner, and a database login that can
// make an owner run code is refused (rdb.VerifyRuntimePrivileges), the provider console's too.
func versionScimGroupsOf(tx *gorm.DB, identityID uint) error {
	// The people first, deleted ones too: from here on nobody can put them into another group.
	var users, groups []string
	if err := tx.Unscoped().Model(&ScimUser{}).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("identity_id = ?", identityID).Order("id").Pluck("id", &users).Error; err != nil || len(users) == 0 {
		return err
	}
	// In one order, or two people of the same groups deleted at once deadlock.
	in := tx.Model(&scimGroupMember{}).Select("group_id").Where("user_id IN (?)",
		tx.Unscoped().Model(&ScimUser{}).Select("id").Where("identity_id = ?", identityID))
	if err := tx.Model(&ScimGroup{}).Clauses(clause.Locking{Strength: "NO KEY UPDATE"}).
		Where("id IN (?)", in).Order("id").Pluck("id", &groups).Error; err != nil || len(groups) == 0 {
		return err
	}
	return tx.Model(&ScimGroup{}).Where("id IN (?)", in).Update("version", gorm.Expr("version + 1")).Error
}

// scimWrite is one write of a directory's users or groups. A group's holds the group and then
// people, while deleting an identity holds the person and then the groups; a
// replacement also takes people page by page, and a leaver's groups are taken in no order. So
// PostgreSQL may end either side, and the write runs again.
func (s *Store) scimWrite(ctx context.Context, write func(tx *Store) error) error {
	return retryOnConflict(ctx, "A SCIM write", func() error {
		return s.InTransactionAt(ctx, sql.LevelReadCommitted, write)
	})
}

// CreateScimGroup returns created=false for an exact replay with an externalId.
func (s *Store) CreateScimGroup(ctx context.Context, keys secrets.SecretStore, raw string, in ScimGroupInput, ids []string) (*ScimGroup, bool, error) {
	var g ScimGroup
	var created bool
	err := s.scimWrite(ctx, func(tx *Store) error {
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
		created = result.RowsAffected == 1
		if created {
			_, err = ScimMemberChanges{Add: ids}.apply(ctx, tx, d, &g)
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
		return nil, false, err
	}
	return &g, created, nil
}

// editScimGroup makes one change of the group at version, or at whatever version it has if nil.
func (s *Store) editScimGroup(ctx context.Context, keys secrets.SecretStore, raw, id string, version *int64,
	change func(context.Context, *Store, *ScimDirectory, *ScimGroup) (bool, error)) (*ScimGroup, error) {
	var g ScimGroup
	err := s.scimWrite(ctx, func(tx *Store) error {
		d, err := tx.lockScimGroupWriter(ctx, keys, raw)
		if err != nil {
			return err
		}
		db := tx.sys(ctx)
		g = ScimGroup{}
		if err := scimGroups(db, d).Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).Take(&g).Error; err != nil {
			return goneIsMoved(err)
		}
		if version != nil && g.Version != *version {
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

// ScimGroupOperation renames the group or changes its members. Replace with
// an empty Add clears the group. Operations see all earlier changes in the edit.
type ScimGroupOperation struct {
	Rename  *string
	Members ScimMemberChanges
}

func (s *Store) ApplyScimGroupEdit(ctx context.Context, keys secrets.SecretStore, raw, id string, version int64, ops []ScimGroupOperation) (*ScimGroup, error) {
	return s.editScimGroup(ctx, keys, raw, id, &version, func(ctx context.Context, tx *Store, d *ScimDirectory, g *ScimGroup) (bool, error) {
		if len(ops) == 0 {
			return false, ErrScimInvalid
		}
		total := 0
		for _, op := range ops {
			total += len(op.Members.Add) + len(op.Members.Remove)
			if total > maxScimMembers {
				return false, ErrScimTooManyMembers
			}
		}
		changed := false
		for _, op := range ops {
			members := op.Members.Replace || len(op.Members.Add)+len(op.Members.Remove) > 0
			if members == (op.Rename != nil) {
				return false, ErrScimInvalid
			}
			if op.Rename != nil {
				changed = changed || g.DisplayName != *op.Rename
				g.DisplayName = *op.Rename
				if !g.ScimGroupInput.valid() {
					return false, ErrScimInvalid
				}
				continue
			}
			op.Members.Add = slices.Compact(slices.Sorted(slices.Values(op.Members.Add)))
			op.Members.Remove = slices.Compact(slices.Sorted(slices.Values(op.Members.Remove)))
			applied, err := op.Members.apply(ctx, tx, d, g)
			if err != nil {
				return false, err
			}
			changed = changed || applied
		}
		return changed, nil
	})
}

func (s *Store) RenameScimGroup(ctx context.Context, keys secrets.SecretStore, raw, id string, version int64, name string) (*ScimGroup, error) {
	return s.ApplyScimGroupEdit(ctx, keys, raw, id, version, []ScimGroupOperation{{Rename: &name}})
}

// DeleteScimGroup takes the members out page by page, each page committed with the roles it takes
// away, and the last page together with the group. So a group of one page goes at once, and nobody
// waits for more than a page of a large one.
//
// A deletion that is cut off leaves a smaller group. That errs in the direction the caller asked
// for, and deleting the group again goes on from there. version is what the caller read, and holds
// for the first page. An edit that comes between two pages does not stop the rest, but each page
// asks again whether the caller may.
func (s *Store) DeleteScimGroup(ctx context.Context, keys secrets.SecretStore, raw, id string, version int64) error {
	expected := &version
	for {
		more := false
		_, err := s.editScimGroup(ctx, keys, raw, id, expected, func(ctx context.Context, tx *Store, d *ScimDirectory, g *ScimGroup) (bool, error) {
			db := tx.sys(ctx)
			members := db.Where("group_id = ?", g.ID)
			if _, err := tx.removeScimPage(ctx, d, g, members); err != nil {
				return false, err
			}
			var left []string
			if err := db.Model(&scimGroupMember{}).Where("group_id = ?", g.ID).Limit(1).Pluck("user_id", &left).Error; err != nil {
				return false, err
			}
			if more = len(left) > 0; more {
				return true, nil
			}
			return false, oneRow(scimGroups(db, d).Where("id = ?", id).Delete(g))
		})
		if expected == nil && errors.Is(err, ErrScimVersion) {
			return nil // between two pages somebody else finished the deletion
		}
		if err != nil || !more {
			return err
		}
		expected = nil
	}
}

// removeScimPage takes out up to maxScimMembers of the members q selects.
func (tx *Store) removeScimPage(ctx context.Context, d *ScimDirectory, g *ScimGroup, q *gorm.DB) (int64, error) {
	var ids []string
	err := q.Session(&gorm.Session{}).Model(&scimGroupMember{}).Order("user_id").Limit(maxScimMembers).Pluck("user_id", &ids).Error
	if err == nil && len(ids) > 0 {
		_, err = (ScimMemberChanges{Remove: ids}).apply(ctx, tx, d, g)
	}
	return int64(len(ids)), err
}

// Replace makes Add the complete desired set, including an empty set.
type ScimMemberChanges struct {
	Add, Remove []string
	Replace     bool
}

func (s *Store) ChangeScimGroupMembers(ctx context.Context, keys secrets.SecretStore, raw, id string, version int64, changes ScimMemberChanges) (*ScimGroup, error) {
	return s.ApplyScimGroupEdit(ctx, keys, raw, id, version, []ScimGroupOperation{{Members: changes}})
}

func (c ScimMemberChanges) apply(ctx context.Context, tx *Store, d *ScimDirectory, g *ScimGroup) (bool, error) {
	db := tx.sys(ctx)
	if len(c.Add)+len(c.Remove) > maxScimMembers {
		return false, ErrScimTooManyMembers
	}
	ids := slices.Concat(c.Add, c.Remove)
	slices.Sort(ids)
	if (c.Replace && len(c.Remove) > 0) || len(slices.Compact(ids)) != len(ids) {
		return false, ErrScimInvalid
	}
	var users []ScimUser
	if err := rdb.FindByKeys(scimUsers(db, d).Order("identity_id").Clauses(clause.Locking{Strength: "KEY SHARE"}), &users, "id", ids); err != nil {
		return false, err
	}
	// Whoever is added must be here. Removing somebody who is not a member, or not even known,
	// changes nothing: a provider repeats a removal whose answer it lost.
	known := make(map[string]bool, len(users))
	for _, u := range users {
		known[u.ID] = true
	}
	if slices.ContainsFunc(c.Add, func(id string) bool { return !known[id] }) {
		return false, ErrScimInvalid
	}
	if c.Replace {
		var held int64
		if err := db.Model(&scimGroupMember{}).Where("group_id = ?", g.ID).Count(&held).Error; err != nil {
			return false, err
		}
		if held > maxScimReplace {
			return false, fmt.Errorf("%w: the members of a group of more than %d cannot be replaced; remove them in steps of at most %d, or delete the group",
				ErrScimTooManyMembers, maxScimReplace, maxScimMembers)
		}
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
