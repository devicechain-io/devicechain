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
	ErrScimUnsupported = errors.New("SCIM deactivation and deletion are not supported yet")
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

func pageScim[T ScimUser | ScimGroup](ctx context.Context, s *Store, d *ScimDirectory, startIndex, count int) ([]T, int64, error) {
	var rows []T
	var total int64
	err := s.readPageSnapshot(ctx, func(ctx context.Context) error {
		q := s.sys(ctx).Model(new(T)).Where("directory_id = ? AND tenant_id = ?", d.ID, d.TenantId)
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
	err := s.InTransaction(ctx, func(tx *Store) error {
		d, err := tx.LockScim(ctx, keys, raw)
		if err != nil {
			return err
		}
		if !in.Active {
			return ErrScimUnsupported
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

func (s *Store) CreateScimUser(ctx context.Context, keys secrets.SecretStore, raw string, in ScimUserInput) (*ScimUser, error) {
	return s.writeScimUser(ctx, keys, raw, in, func(tx *Store, d *ScimDirectory, in ScimUserInput) (*ScimUser, error) {
		db := tx.sys(ctx)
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
		return u, nil
	})
}

// UpdateScimUser takes the complete desired state. Only displayName may change.
func (s *Store) UpdateScimUser(ctx context.Context, keys secrets.SecretStore, raw, id string, version int64, in ScimUserInput) (*ScimUser, error) {
	return s.writeScimUser(ctx, keys, raw, in, func(tx *Store, d *ScimDirectory, in ScimUserInput) (*ScimUser, error) {
		db := tx.sys(ctx)
		u, err := findScimUser(scimUsers(db, d).Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id))
		if err != nil {
			return nil, err
		}
		if u.Version != version {
			return nil, ErrScimVersion
		}
		if in.ExternalID != u.ExternalID || in.UserName != u.UserName {
			return nil, ErrScimInvalid
		}
		if in.DisplayName == u.DisplayName {
			return u, nil
		}
		u.DisplayName = in.DisplayName
		u.Version++
		err = oneRow(scimUsers(db, d).Where("id = ?", id).Select("DisplayName", "Version", "UpdatedAt").Updates(u))
		return u, err
	})
}

// DeleteScimUser must refuse deletion until it can revoke sessions atomically.
func (s *Store) DeleteScimUser(ctx context.Context, keys secrets.SecretStore, raw, id string) error {
	return s.InTransaction(ctx, func(tx *Store) error {
		d, err := tx.LockScim(ctx, keys, raw)
		if err != nil {
			return err
		}
		if _, err := tx.ScimUserByID(ctx, d, id); err != nil {
			return err
		}
		return ErrScimUnsupported
	})
}
