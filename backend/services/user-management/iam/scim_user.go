// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/emailaddr"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrScimNotFound    = gorm.ErrRecordNotFound
	ErrScimConflict    = errors.New("SCIM subject already in use")
	ErrScimCollision   = errors.New("SCIM address already in use")
	ErrScimVersion     = errors.New("SCIM version mismatch")
	ErrScimDomain      = errors.New("domain refused for this connection")
	ErrScimInvalid     = errors.New("invalid or immutable SCIM value")
	ErrScimUnsupported = errors.New("creating inactive SCIM users is unsupported")
)

type ScimUserInput struct {
	ExternalID  string
	UserName    string
	DisplayName string
	Active      bool
}

type ScimUser struct {
	ID          string
	DirectoryID uint
	TenantId    string
	IdentityID  uint
	ScimUserInput
	Version   int64
	CreatedAt time.Time
	UpdatedAt time.Time
	DeletedAt gorm.DeletedAt
}

func (ScimUser) TableName() string { return "iam_scim_users" }

func scimUsers(db *gorm.DB, d *ScimDirectory) *gorm.DB {
	return db.Model(&ScimUser{}).Where("directory_id = ? AND tenant_id = ?", d.ID, d.TenantId)
}

func findScimUser(q *gorm.DB) (*ScimUser, error) {
	var u ScimUser
	if err := q.Take(&u).Error; err != nil {
		return nil, err
	}
	return &u, nil
}

// goneIsMoved is for the row of a write, which its caller has read before: if it is missing under
// the lock, somebody else deleted it in between, and the caller has to read again.
func goneIsMoved(err error) error {
	if errors.Is(err, ErrScimNotFound) {
		return ErrScimVersion
	}
	return err
}

func (s *Store) ScimUserByID(ctx context.Context, d *ScimDirectory, id string) (*ScimUser, error) {
	return findScimUser(scimUsers(s.sys(ctx), d).Where("id = ?", id))
}

func (s *Store) ScimUserByExternalID(ctx context.Context, d *ScimDirectory, subject string) (*ScimUser, error) {
	return findScimUser(scimUsers(s.sys(ctx), d).Where("external_id = ?", subject))
}

func (s *Store) ScimUserByUserName(ctx context.Context, d *ScimDirectory, name string) (*ScimUser, error) {
	email, err := emailaddr.Canonical(name)
	if err != nil {
		return nil, ErrScimInvalid
	}
	return findScimUser(scimUsers(s.sys(ctx), d).Where("user_name = ?", email))
}

// PageScimUsers takes a one-based startIndex, including offsets between page boundaries.
func (s *Store) PageScimUsers(ctx context.Context, d *ScimDirectory, startIndex, count int) ([]ScimUser, int64, error) {
	return pageScim[ScimUser](ctx, s, d, startIndex, count)
}

func pageScim[T ScimUser | ScimGroup](ctx context.Context, s *Store, d *ScimDirectory, startIndex, count int, filter ...ScimPredicate) ([]T, int64, error) {
	var rows []T
	var total int64
	err := s.readPageSnapshot(ctx, func(ctx context.Context) error {
		model := new(T)
		_, users := any(model).(*ScimUser)
		scoped := s.sys(ctx).Model(model).Where("directory_id = ? AND tenant_id = ?", d.ID, d.TenantId)
		q, err := filterScim(scoped, users, filter)
		if err != nil {
			return err
		}
		if err := q.Count(&total).Error; err != nil || count <= 0 {
			return err
		}
		return q.Order("id").Offset(max(startIndex, 1) - 1).Limit(min(count, 100)).Find(&rows).Error
	})
	return rows, total, err
}

func (s *Store) writeScimUser(ctx context.Context, keys secrets.SecretStore, raw string, in ScimUserInput,
	write func(*Store, *ScimDirectory, ScimUserInput) (*ScimUser, error)) (*ScimUser, error) {
	var u *ScimUser
	err := s.scimWrite(ctx, func(tx *Store) error {
		d, err := tx.lockScimGroupWriter(ctx, keys, raw)
		if err != nil {
			return err
		}
		in.UserName, err = emailaddr.Canonical(in.UserName)
		if err != nil || len(in.UserName) > 256 || strings.TrimSpace(in.ExternalID) == "" || len(in.ExternalID) > 512 ||
			len(in.DisplayName) > 256 || !utf8.ValidString(in.ExternalID+in.DisplayName) ||
			strings.ContainsRune(in.UserName+in.ExternalID+in.DisplayName, 0) {
			return ErrScimInvalid
		}
		u, err = write(tx, d, in)
		return err
	})
	if err != nil {
		return nil, err
	}
	return u, nil
}

// CreateScimUser returns created=false for an exact replay.
func (s *Store) CreateScimUser(ctx context.Context, keys secrets.SecretStore, raw string, in ScimUserInput) (*ScimUser, bool, error) {
	var created bool
	user, err := s.writeScimUser(ctx, keys, raw, in, func(tx *Store, d *ScimDirectory, in ScimUserInput) (*ScimUser, error) {
		created = false
		db := tx.sys(ctx)
		if !in.Active {
			return nil, ErrScimUnsupported
		}
		var reserved int64
		if err := scimUsers(db, d).Unscoped().Where("external_id = ? AND active = ?", in.ExternalID, false).Count(&reserved).Error; err != nil {
			return nil, err
		}
		if reserved != 0 {
			return nil, ErrScimConflict
		}
		// Hold the assertion through provisioning, even if an admin removes it concurrently.
		err := db.Clauses(clause.Locking{Strength: "SHARE"}).
			Where("connection_id = ? AND domain = ?", d.ConnectionID, emailaddr.Domain(in.UserName)).Take(&IdpConnectionDomain{}).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrScimDomain
		}
		if err != nil {
			return nil, err
		}
		id := &Identity{Email: in.UserName, Enabled: true}
		link := &IdentityLink{ConnectionID: d.ConnectionID, Subject: in.ExternalID, CreatedBy: "scim"}
		err = tx.createProvisionedIdentity(ctx, id, link, false)
		if errors.Is(err, ErrEmailTaken) || conflict.Is(err) {
			// The provisioning savepoint rolled back. Only a committed SCIM row
			// for this subject can prove a retry, including a concurrent winner.
			u, lookup := tx.ScimUserByExternalID(ctx, d, in.ExternalID)
			if errors.Is(lookup, ErrScimNotFound) {
				return nil, ErrScimCollision
			}
			if lookup != nil {
				return nil, lookup
			}
			if u.ScimUserInput != in {
				return nil, ErrScimConflict
			}
			return u, nil
		}
		if err != nil {
			return nil, err
		}
		u := &ScimUser{ID: uuid.NewString(), DirectoryID: d.ID, TenantId: d.TenantId, IdentityID: id.ID, ScimUserInput: in, Version: 1}
		if err := db.Create(u).Error; conflict.Is(err) {
			// An operator unlinked the subject, but its user is still here.
			return nil, ErrScimConflict
		} else if err != nil {
			return nil, err
		}
		created = true
		return u, nil
	})
	return user, created && err == nil, err
}

// UpdateScimUser takes the complete desired state. Only an explicit active
// transition at the current version can restore a previously removed link.
func (s *Store) UpdateScimUser(ctx context.Context, keys secrets.SecretStore, raw, id string, version int64, in ScimUserInput) (*ScimUser, error) {
	return s.writeScimUser(ctx, keys, raw, in, func(tx *Store, d *ScimDirectory, in ScimUserInput) (*ScimUser, error) {
		u, err := findScimUser(scimUsers(tx.sys(ctx), d).Unscoped().Where("id = ?", id))
		if err != nil {
			return nil, goneIsMoved(err)
		}
		if u.DeletedAt.Valid && !in.Active {
			return nil, ErrScimVersion
		}
		if !in.Active && in == u.ScimUserInput && version == u.Version-1 {
			return u, nil // retry after a lost deactivation response
		}
		if u.Version != version {
			return nil, ErrScimVersion
		}
		if in.ExternalID != u.ExternalID || in.UserName != u.UserName {
			return nil, ErrScimInvalid
		}
		if in == u.ScimUserInput {
			return u, nil
		}
		return u, tx.changeScimUser(ctx, d, u, in, false)
	})
}

func (s *Store) DeleteScimUser(ctx context.Context, keys secrets.SecretStore, raw, id string, version int64) error {
	return s.scimWrite(ctx, func(tx *Store) error {
		d, err := tx.lockScimGroupWriter(ctx, keys, raw)
		if err != nil {
			return err
		}
		u, err := findScimUser(scimUsers(tx.sys(ctx), d).Unscoped().Where("id = ?", id))
		if err != nil || u.DeletedAt.Valid {
			return goneIsMoved(err)
		}
		if u.Version != version {
			return ErrScimVersion
		}
		in := u.ScimUserInput
		in.Active = false
		return tx.changeScimUser(ctx, d, u, in, true)
	})
}

// The mapping parent already serializes directory writes. As in SyncScimLogin,
// take the identity, roles and membership before touching the exact link last.
func (tx *Store) changeScimUser(ctx context.Context, d *ScimDirectory, u *ScimUser, in ScimUserInput, deleting bool) error {
	db := tx.sys(ctx)
	transition := u.Active != in.Active || deleting
	u.ScimUserInput = in
	if transition {
		// An inactive user has no grants even under the assertion writer.
		if err := tx.syncScimGrants(ctx, d, []ScimUser{*u}); err != nil {
			return err
		}
		if !u.Active {
			edges := db.Model(&scimGroupMember{}).Where("directory_id = ? AND tenant_id = ? AND user_id = ?", d.ID, d.TenantId, u.ID)
			if err := scimGroups(db, d).Where("id IN (?)", edges.Session(&gorm.Session{}).Select("group_id")).
				Update("version", gorm.Expr("version + 1")).Error; err != nil {
				return err
			}
			if err := edges.Delete(&scimGroupMember{}).Error; err != nil {
				return err
			}
		}
	}
	u.DeletedAt = gorm.DeletedAt{}
	if deleting {
		now, err := rdb.WallNow(db, time.Now)
		if err != nil {
			return err
		}
		u.DeletedAt = gorm.DeletedAt{Time: now, Valid: true}
	}
	u.Version++
	err := oneRow(scimUsers(db, d).Unscoped().Where("id = ?", u.ID).
		Select("DisplayName", "Active", "DeletedAt", "Version", "UpdatedAt").Updates(u))
	if err != nil || !transition {
		return err
	}
	if !u.Active {
		return db.Where("connection_id = ? AND subject = ? AND identity_id = ?", d.ConnectionID, u.ExternalID, u.IdentityID).Delete(&IdentityLink{}).Error
	}
	return db.Create(&IdentityLink{ConnectionID: d.ConnectionID, Subject: u.ExternalID, IdentityID: u.IdentityID, CreatedBy: "scim"}).Error
}

// checkScimSubject keeps JIT and explicit linking from adopting a directory
// subject even when directory writes and SCIM grants are both off.
func checkScimSubject(db *gorm.DB, link *IdentityLink) error {
	var d ScimDirectory
	if err := db.Where("connection_id = ?", link.ConnectionID).Find(&d).Error; err != nil || d.ID == 0 {
		return err
	}
	u, err := findScimUser(scimUsers(db, &d).Unscoped().Where("external_id = ?", link.Subject))
	if errors.Is(err, ErrScimNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !u.Active || u.IdentityID != link.IdentityID {
		return ErrSubjectLinked
	}
	return nil
}
