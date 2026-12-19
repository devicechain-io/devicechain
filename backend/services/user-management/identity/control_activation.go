// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"gorm.io/gorm"
)

// ActivationSigner is the in-process issuer and verifier for activation evidence.
// All replicas use the same committed key registry and instance secret store.
type ActivationSigner struct {
	db    *rdb.RdbManager
	store secrets.SecretStore
}

type activationSigningKey struct {
	KeyID     string `gorm:"primaryKey"`
	PublicKey []byte
	Active    bool
}

func (activationSigningKey) TableName() string { return "iam_control_activation_signing_keys" }

var ErrActivationSigningKey = errors.New("sealed activation signing key unavailable")
var ErrUnknownActivationKey = errors.New("unknown activation verification key")

// OpenActivationSigner initializes the registry on first boot and opens the
// sealed active key on every subsequent start. A broken restore fails closed.
func OpenActivationSigner(ctx context.Context, db *rdb.RdbManager, store secrets.SecretStore) (*ActivationSigner, error) {
	signer := &ActivationSigner{db: db, store: store}
	if _, err := signer.writeKey(ctx, false); err != nil {
		return nil, fmt.Errorf("initialize activation signer: %w", err)
	}
	return signer, nil
}

// Rotate commits a fresh active key and retires the previous private half.
// Every published public half remains available.
func (s *ActivationSigner) Rotate(ctx context.Context) (string, error) {
	return s.writeKey(ctx, true)
}

// Sign returns evidence only for a committed key. A concurrent rotation can
// retire the key after this read. Its public half remains valid for this proof.
func (s *ActivationSigner) Sign(ctx context.Context, purpose controljournal.ActivationPurpose, payload []byte) ([]byte, error) {
	var evidence []byte
	db := s.database(ctx)
	err := rdb.ReadSnapshotDB(db.Statement.Context, db, rdb.SnapshotOptions{}, func(tx *gorm.DB) error {
		var current activationSigningKey
		if err := tx.Where("active").Take(&current).Error; err != nil {
			return fmt.Errorf("%w: read the active key: %w", ErrActivationSigningKey, err)
		}
		store, err := secrets.BindTx(s.store, tx)
		if err != nil {
			return err
		}
		key, err := current.open(tx.Statement.Context, store)
		if err != nil {
			return err
		}
		defer zero(key)
		evidence, err = controljournal.SignActivationEvidence(purpose, key, payload)
		return err
	})
	if err != nil {
		return nil, err
	}
	return evidence, nil
}

// Verify returns the authenticated original payload using the activation registry.
// It reads the registry through db, the caller's own transaction or snapshot: a
// second connection taken while the caller holds row locks could exhaust the pool.
func (s *ActivationSigner) Verify(db *gorm.DB, purpose controljournal.ActivationPurpose, evidence []byte) ([]byte, error) {
	return controljournal.VerifyActivationEvidence(purpose, evidence, func(kid string) (ed25519.PublicKey, error) {
		return activationPublicKey(db, kid)
	})
}

// PublicKey resolves a committed key for internal distribution to owners.
func (s *ActivationSigner) PublicKey(ctx context.Context, kid string) (ed25519.PublicKey, error) {
	return activationPublicKey(s.database(ctx), kid)
}

func activationPublicKey(db *gorm.DB, kid string) (ed25519.PublicKey, error) {
	var row activationSigningKey
	if err := db.Where("key_id = ?", kid).Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrUnknownActivationKey
		}
		return nil, err
	}
	key := ed25519.PublicKey(row.PublicKey)
	if len(key) != ed25519.PublicKeySize || controljournal.ActivationKeyID(key) != kid {
		return nil, errors.New("invalid activation registry public key")
	}
	return key, nil
}

func (s *ActivationSigner) database(ctx context.Context) *gorm.DB {
	return s.db.DB(core.WithSystemContext(ctx))
}

func (s *ActivationSigner) writeKey(ctx context.Context, rotate bool) (string, error) {
	db := s.database(ctx)
	if _, nested := db.Statement.ConnPool.(gorm.TxCommitter); nested {
		return "", errors.New("activation signer requires its own transaction")
	}
	var opts *sql.TxOptions
	if db.Dialector.Name() == "postgres" {
		opts = &sql.TxOptions{Isolation: sql.LevelReadCommitted}
	}
	var kid string
	err := db.Transaction(func(tx *gorm.DB) error {
		// Lock before the first read, including when there is no row to lock.
		// Readers can still verify during rotation. READ COMMITTED sees the
		// preceding replica's insert once the lock is granted.
		if tx.Dialector.Name() == "postgres" {
			if err := tx.Exec("LOCK TABLE iam_control_activation_signing_keys IN SHARE ROW EXCLUSIVE MODE").Error; err != nil {
				return err
			}
		}
		store, err := secrets.BindTx(s.store, tx)
		if err != nil {
			return err
		}
		var current activationSigningKey
		err = tx.Where("active").Take(&current).Error
		switch {
		case err == nil:
			key, err := current.open(ctx, store)
			if err != nil {
				return err
			}
			zero(key)
			if !rotate {
				kid = current.KeyID
				return nil
			}
			if err := tx.Model(&current).UpdateColumn("active", false).Error; err != nil {
				return err
			}
			if err := store.Delete(ctx, current.ref()); err != nil {
				return fmt.Errorf("retire activation signing key %s: %w", current.KeyID, err)
			}
		case errors.Is(err, gorm.ErrRecordNotFound):
			var count int64
			if err := tx.Model(&activationSigningKey{}).Count(&count).Error; err != nil {
				return err
			}
			if rotate || count != 0 {
				return fmt.Errorf("%w: registry has no active key", ErrActivationSigningKey)
			}
		default:
			return err
		}
		kid, err = mintActivationKey(ctx, tx, store)
		return err
	}, opts)
	if err != nil {
		return "", err
	}
	return kid, nil
}

func mintActivationKey(ctx context.Context, tx *gorm.DB, store secrets.SecretStore) (string, error) {
	public, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	defer zero(key)
	row := activationSigningKey{KeyID: controljournal.ActivationKeyID(public), PublicKey: public, Active: true}
	seed := key.Seed()
	defer zero(seed)
	created, err := secrets.CreateIfAbsent(ctx, store, row.ref(), seed)
	if err != nil {
		return "", fmt.Errorf("seal activation signing key %s: %w", row.KeyID, err)
	}
	if !created {
		return "", fmt.Errorf("sealed activation signing key %s already exists", row.KeyID)
	}
	if err := tx.Create(&row).Error; err != nil {
		return "", err
	}
	return row.KeyID, nil
}

func (row activationSigningKey) ref() secrets.SecretRef {
	return secrets.SecretRef{Scope: secrets.ScopeInstance, Name: "identity/activation-signing-key/" + row.KeyID}
}

func (row activationSigningKey) open(ctx context.Context, store secrets.SecretStore) (ed25519.PrivateKey, error) {
	seed, err := store.Resolve(ctx, row.ref())
	if err != nil {
		return nil, fmt.Errorf("%w (key ID %s, check the instance root key): %w", ErrActivationSigningKey, row.KeyID, err)
	}
	defer zero(seed)
	if len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("%w (key ID %s): invalid sealed seed", ErrActivationSigningKey, row.KeyID)
	}
	key := ed25519.NewKeyFromSeed(seed)
	public := key.Public().(ed25519.PublicKey)
	if !public.Equal(ed25519.PublicKey(row.PublicKey)) || controljournal.ActivationKeyID(public) != row.KeyID {
		zero(key)
		return nil, fmt.Errorf("%w (key ID %s): public and sealed halves differ", ErrActivationSigningKey, row.KeyID)
	}
	return key, nil
}
