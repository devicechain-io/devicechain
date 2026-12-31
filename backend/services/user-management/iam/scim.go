// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/credential"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrScimDenied = errors.New("SCIM credential refused")

type ScimDirectory struct {
	ID                uint
	ConnectionID      uint
	TenantId          string
	TenantIncarnation uint
	Active            bool
	GrantsFromScim    bool
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// ErrScimOneTenant refuses a second tenant for a connection with a SCIM directory.
var ErrScimOneTenant = errors.New("this connection has a SCIM directory and serves only its tenant; use another connection for other tenants, or remove the tenant first, which also removes the directory")

func (ScimDirectory) TableName() string { return "iam_scim_directories" }

type ScimToken struct {
	ID          uint
	DirectoryID uint
	TenantId    string
	Digest      string `json:"-"`
	KeyID       string
	CreatedAt   time.Time
	ExpiresAt   time.Time
	RevokedAt   *time.Time
	CreatedBy   string
}

func (ScimToken) TableName() string { return "iam_scim_tokens" }

// scimTenant is the tenant of a connection people can sign in through.
func (s *Store) scimTenant(ctx context.Context, connectionID uint) (string, uint, error) {
	return s.scimTenantOf(ctx, connectionID, true)
}

// A connection's tenant set changes under the connection lock. Take that lock
// before the tenant, then the directory and finally its tokens.
func (s *Store) scimTenantOf(ctx context.Context, connectionID uint, usable bool) (string, uint, error) {
	tx := s.sys(ctx)
	c, err := rdb.LockPinned[IdpConnection](tx, connectionID, "SHARE")
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", 0, err
	}
	if err != nil || c.Kind != IdpKindTenant {
		return "", 0, ErrScimDenied
	}
	if usable {
		if err := checkLoginConnection(tx, c); errors.Is(err, ErrConnectionUnusable) {
			return "", 0, ErrScimDenied
		} else if err != nil {
			return "", 0, err
		}
	}
	served, err := s.ConnectionTenants(ctx, connectionID)
	if err != nil {
		return "", 0, err
	}
	if len(served) != 1 {
		return "", 0, ErrScimDenied
	}
	id, err := holdLiveTenant(tx.Where("enabled = ?", true), served[0])
	if errors.Is(err, ErrUnknownTenant) || errors.Is(err, gorm.ErrRecordNotFound) {
		// The error names the tenant, which may not be the caller's.
		return "", 0, ErrScimDenied
	}
	if err != nil {
		return "", 0, err
	}
	if c.Protocol == IdpProtocolSaml {
		var settings SamlConnection
		if err := tx.First(&settings, "connection_id = ? AND tenant_id = ? AND tenant_incarnation = ?", c.ID, served[0], id).Error; err != nil {
			return "", 0, err
		}
	}
	return served[0], id, nil
}

func (s *Store) CreateScimDirectory(ctx context.Context, connectionID uint) (*ScimDirectory, error) {
	var d ScimDirectory
	err := s.InTransaction(ctx, func(tx *Store) error {
		tenant, id, err := tx.scimTenant(ctx, connectionID)
		if err != nil {
			return err
		}
		d = ScimDirectory{ConnectionID: connectionID, TenantId: tenant, TenantIncarnation: id, Active: true}
		return tx.sys(ctx).Create(&d).Error
	})
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// lockScimDirectory locks a directory whose connection people can sign in through.
func (s *Store) lockScimDirectory(ctx context.Context, id uint, strength string) (*ScimDirectory, error) {
	return s.lockScimDirectoryOf(ctx, id, strength, true)
}

// lockScimDirectoryOf with usable false is only for taking rights away.
func (s *Store) lockScimDirectoryOf(ctx context.Context, id uint, strength string, usable bool) (*ScimDirectory, error) {
	tx := s.sys(ctx)
	var pinned ScimDirectory
	if err := tx.Select("connection_id").First(&pinned, "id = ?", id).Error; err != nil {
		return nil, err
	}
	tenant, incarnation, err := s.scimTenantOf(ctx, pinned.ConnectionID, usable)
	if err != nil {
		return nil, err
	}
	d, err := rdb.LockPinned[ScimDirectory](tx, id, strength)
	if err != nil {
		return nil, err
	}
	if !d.Active || d.ConnectionID != pinned.ConnectionID || tenant != d.TenantId || incarnation != d.TenantIncarnation {
		return nil, ErrScimDenied
	}
	return d, nil
}

// AccessTokenDigest gives an indexed lookup under a dedicated, sealed SCIM root.
// The directory ID is public routing information. Bind it and the tenant to the digest.
func (d *ScimDirectory) digest(ctx context.Context, store secrets.SecretStore, raw string, issue bool) (string, string, error) {
	ref := secrets.SecretRef{Scope: secrets.ScopeInstance, Name: "scim/digest/v1"}
	root, err := store.Resolve(ctx, ref)
	if issue && errors.Is(err, secrets.ErrSecretNotFound) {
		fresh := make([]byte, 32)
		rand.Read(fresh)
		if _, err := secrets.CreateIfAbsent(ctx, store, ref, fresh); err != nil {
			return "", "", err
		}
		root, err = store.Resolve(ctx, ref)
	}
	if err != nil {
		return "", "", err
	}
	key, err := credential.DeriveDeviceSecretKey(root)
	if err != nil {
		return "", "", err
	}
	digest, err := key.AccessTokenDigest(fmt.Sprintf("%d/%d/%s", d.ID, d.TenantIncarnation, d.TenantId), raw)
	return digest, key.KeyId(), err
}

// IssueScimToken returns the bearer once, after the insert commits.
func (s *Store) IssueScimToken(ctx context.Context, keys secrets.SecretStore, directoryID uint, ttl time.Duration, by string) (uint, string, error) {
	if ttl <= 0 || by == "" {
		return 0, "", ErrScimDenied
	}
	var token ScimToken
	var raw string
	// Whoever waited for the directory must count what the one before issued.
	err := s.InTransactionAt(ctx, sql.LevelReadCommitted, func(tx *Store) error {
		d, err := tx.lockScimDirectory(ctx, directoryID, "UPDATE")
		if err != nil {
			return err
		}
		db := tx.sys(ctx)
		store, err := secrets.BindTx(keys, db)
		if err != nil {
			return err
		}
		random := make([]byte, 32)
		rand.Read(random)
		raw = fmt.Sprintf("%d.%s", d.ID, base64.RawURLEncoding.EncodeToString(random))
		digest, keyID, err := d.digest(ctx, store, raw, true)
		if err != nil {
			return err
		}
		now, err := rdb.WallNow(db, time.Now)
		if err != nil {
			return err
		}
		var live int64
		if err := db.Model(&ScimToken{}).Where("directory_id = ? AND revoked_at IS NULL AND expires_at > ?", d.ID, now).Count(&live).Error; err != nil {
			return err
		}
		if live >= maxScimLiveTokens {
			return ErrScimTokenLimit
		}
		token = ScimToken{DirectoryID: d.ID, TenantId: d.TenantId, Digest: digest, KeyID: keyID,
			CreatedAt: now, ExpiresAt: now.Add(ttl), CreatedBy: by}
		return db.Create(&token).Error
	})
	if err != nil {
		return 0, "", err
	}
	return token.ID, raw, nil
}

func (s *Store) RevokeScimToken(ctx context.Context, directoryID, tokenID uint) error {
	db := s.sys(ctx)
	return oneRow(db.Model(&ScimToken{ID: tokenID}).Where("directory_id = ? AND id = ? AND revoked_at IS NULL", directoryID, tokenID).
		Update("revoked_at", rdb.WallNowExpr(db, time.Now)))
}

func (s *Store) AuthenticateScim(ctx context.Context, keys secrets.SecretStore, raw string) (*ScimDirectory, error) {
	var d *ScimDirectory
	err := s.InTransaction(ctx, func(tx *Store) error {
		var err error
		d, err = tx.LockScim(ctx, keys, raw)
		return err
	})
	if err != nil {
		return nil, err
	}
	return d, nil
}

// ScimTokenDirectory reads the directory a token names, and false for text no token can have. It
// asks nobody: the token of an existing shape may still be one that was never issued.
func ScimTokenDirectory(raw string) (uint, bool) {
	prefix, suffix, ok := strings.Cut(raw, ".")
	id, err := strconv.ParseUint(prefix, 10, 63)
	secret, bad := base64.RawURLEncoding.DecodeString(suffix)
	return uint(id), ok && err == nil && id != 0 && bad == nil && len(secret) == 32
}

// LockScim repeats admission on the Store supplied by InTransaction, holding
// the tenant, directory and token through the caller's write.
//
// ErrScimDenied is a refusal of the bearer. Any other error is the store's and says nothing about
// the bearer: a provider that takes it for "not found" may drop its people.
func (s *Store) LockScim(ctx context.Context, keys secrets.SecretStore, raw string) (*ScimDirectory, error) {
	id, ok := ScimTokenDirectory(raw)
	if !ok {
		return nil, ErrScimDenied
	}
	d, err := s.lockScimDirectory(ctx, id, "SHARE")
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrScimDenied
	}
	if err != nil {
		return nil, err
	}
	db := s.sys(ctx)
	store, err := secrets.BindTx(keys, db)
	if err != nil {
		return nil, err
	}
	digest, keyID, err := d.digest(ctx, store, raw, false)
	if errors.Is(err, secrets.ErrSecretNotFound) {
		// The first token makes the key. Without tokens nobody holds one; with them it was lost.
		var issued int64
		if err := db.Model(&ScimToken{}).Where("directory_id = ?", d.ID).Count(&issued).Error; err != nil {
			return nil, err
		}
		if issued == 0 {
			return nil, ErrScimDenied
		}
	}
	if err != nil {
		return nil, err
	}
	var token ScimToken
	if err := db.Clauses(clause.Locking{Strength: "SHARE"}).
		Where("directory_id = ? AND tenant_id = ? AND digest = ? AND key_id = ?", d.ID, d.TenantId, digest, keyID).
		First(&token).Error; errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrScimDenied
	} else if err != nil {
		return nil, err
	}
	now, err := rdb.WallNow(db, time.Now)
	if err != nil {
		return nil, err
	}
	if token.RevokedAt != nil || !now.Before(token.ExpiresAt) {
		return nil, ErrScimDenied
	}
	return d, nil
}
