// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package evidencekeys

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/bulkevidence"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/secrets"
)

const (
	namespace = "bulk-change-evidence"
	prefix    = namespace + "/v1/"
	pending   = "PENDING"
	active    = "ACTIVE"
	retired   = "RETIRED"
	revoked   = "REVOKED"
)

var registryRef = secrets.SecretRef{Scope: secrets.ScopeInstance, Name: prefix + "registry"}

func seedRef(kid string) secrets.SecretRef {
	return secrets.SecretRef{Scope: secrets.ScopeInstance, Name: prefix + "key/" + kid}
}

type publicKey struct {
	KeyID       string                  `json:"keyId"`
	PublicKey   string                  `json:"publicKey"`
	ActivatedAt *bulkevidence.Timestamp `json:"activatedAt"`
	RetiredAt   *bulkevidence.Timestamp `json:"retiredAt"`
	RevokedAt   *bulkevidence.Timestamp `json:"revokedAt"`
	Compromised bool                    `json:"compromised"`
}

type keyRecord struct {
	publicKey
	State     string                 `json:"state"`
	CreatedAt bulkevidence.Timestamp `json:"createdAt"`
}

type registry struct {
	IssuerID     string                  `json:"issuerId"`
	Keys         []keyRecord             `json:"keys"`
	LastSignedAt *bulkevidence.Timestamp `json:"lastSignedAt"`
}

// Keyring owns the instance's evidence issuer and its dedicated signing keys.
type Keyring struct {
	store secrets.SecretStore
}

// ErrNotInitialized reports a store that holds no evidence issuer yet. Nothing on a
// tenant path creates one: the instance operator does, explicitly (Initialize).
var ErrNotInitialized = errors.New("the evidence issuer is not initialized")

// ErrInvalidRegistry reports a stored registry that cannot be the one this instance
// published: not canonical, or breaking the lifecycle's invariants (one active key at
// most, one pending key at most, unique key IDs, a timestamp for every state). A restore
// that left the registry in such a state must be reconciled by the operator, not read.
var ErrInvalidRegistry = errors.New("the evidence key registry is invalid")

// New attaches to the existing store. It provisions nothing: Initialize does.
func New(store secrets.SecretStore) *Keyring {
	return &Keyring{store: store}
}

func timestamp(t time.Time) bulkevidence.Timestamp {
	return bulkevidence.Timestamp(t.UTC().Format(bulkevidence.TimestampLayout))
}

func (r registry) nextTimestamp() bulkevidence.Timestamp {
	now := timestamp(time.Now())
	var latest bulkevidence.Timestamp
	if r.LastSignedAt != nil {
		latest = *r.LastSignedAt
	}
	for _, key := range r.Keys {
		latest = max(latest, key.CreatedAt)
		for _, stamp := range []*bulkevidence.Timestamp{key.ActivatedAt, key.RetiredAt, key.RevokedAt} {
			if stamp != nil {
				latest = max(latest, *stamp)
			}
		}
	}
	if now > latest {
		return now
	}
	t, _ := time.Parse(bulkevidence.TimestampLayout, string(latest))
	return timestamp(t.Add(time.Nanosecond))
}

func newKey(ctx context.Context, tx secrets.SecretStore, createdAt bulkevidence.Timestamp) (keyRecord, error) {
	var seed [ed25519.SeedSize]byte
	rand.Read(seed[:])
	defer clear(seed[:])
	private := ed25519.NewKeyFromSeed(seed[:])
	defer clear(private)
	public := private.Public().(ed25519.PublicKey)
	key := keyRecord{
		publicKey: publicKey{KeyID: bulkevidence.KeyID(public), PublicKey: base64.RawURLEncoding.EncodeToString(public)},
		State:     pending,
		CreatedAt: createdAt,
	}
	return key, tx.Put(ctx, seedRef(key.KeyID), seed[:])
}

func saveRegistry(ctx context.Context, tx secrets.SecretStore, r *registry) error {
	raw, err := ledger.Canonical(r)
	if err != nil {
		return err
	}
	return tx.Put(ctx, registryRef, raw)
}

func provision(ctx context.Context, tx secrets.SecretStore) (*registry, error) {
	var id [16]byte
	rand.Read(id[:])
	now := timestamp(time.Now())
	key, err := newKey(ctx, tx, now)
	if err != nil {
		return nil, err
	}
	key.State, key.ActivatedAt = active, &now
	r := &registry{IssuerID: hex.EncodeToString(id[:]), Keys: []keyRecord{key}}
	return r, saveRegistry(ctx, tx, r)
}

func (k *Keyring) withRegistry(ctx context.Context, initialize bool, fn func(secrets.SecretStore, *registry) error) error {
	ok, err := secrets.WithLock(ctx, k.store, "", namespace, func(tx secrets.SecretStore) error {
		r := &registry{}
		raw, err := tx.Resolve(ctx, registryRef)
		switch {
		case errors.Is(err, secrets.ErrSecretNotFound) && initialize:
			r, err = provision(ctx, tx)
		case errors.Is(err, secrets.ErrSecretNotFound):
			err = ErrNotInitialized
		case err == nil:
			err = json.Unmarshal(raw, r)
			if err == nil {
				canonical, canonicalErr := ledger.Canonical(r)
				if canonicalErr != nil || !bytes.Equal(canonical, raw) || r.valid() != nil {
					err = ErrInvalidRegistry
				}
			}
		}
		if err != nil {
			return err
		}
		return fn(tx, r)
	})
	if err != nil {
		return fmt.Errorf("evidence key store: %w", err)
	}
	if !ok {
		return errors.New("evidence key store does not support transactional locking")
	}
	return nil
}

// valid checks the lifecycle invariants every writer below keeps. A registry that breaks
// one was not written by this code, so nothing reads it as if it had been.
func (r *registry) valid() error {
	if r.IssuerID == "" || len(r.Keys) == 0 {
		return ErrInvalidRegistry
	}
	seen := make(map[string]bool, len(r.Keys))
	var activeKeys, pendingKeys int
	for _, key := range r.Keys {
		if key.KeyID == "" || seen[key.KeyID] {
			return ErrInvalidRegistry
		}
		seen[key.KeyID] = true
		var ok bool
		switch key.State {
		case pending:
			pendingKeys++
			ok = key.ActivatedAt == nil && key.RetiredAt == nil && key.RevokedAt == nil
		case active:
			activeKeys++
			ok = key.ActivatedAt != nil && key.RetiredAt == nil && key.RevokedAt == nil
		case retired:
			ok = key.ActivatedAt != nil && key.RetiredAt != nil && key.RevokedAt == nil
		case revoked:
			ok = key.RevokedAt != nil
		}
		if !ok {
			return ErrInvalidRegistry
		}
	}
	if activeKeys > 1 || pendingKeys > 1 {
		return ErrInvalidRegistry
	}
	return nil
}

func (k *Keyring) read(ctx context.Context) (registry, error) {
	var out registry
	err := k.withRegistry(ctx, false, func(_ secrets.SecretStore, r *registry) error {
		out = *r
		return nil
	})
	return out, err
}

// Initialize creates the instance's evidence issuer and its first active key, or returns
// the issuer that already exists: every replica that races it adopts the one committed
// first. It is the operator's explicit action; no tenant request reaches it.
func (k *Keyring) Initialize(ctx context.Context) (string, error) {
	var issuer string
	err := k.withRegistry(ctx, true, func(_ secrets.SecretStore, r *registry) error {
		issuer = r.IssuerID
		return nil
	})
	return issuer, err
}

// Issuer identifies the instance independently of any single key. It never provisions:
// an instance whose operator has not initialized evidence answers ErrNotInitialized.
func (k *Keyring) Issuer(ctx context.Context) (string, error) {
	r, err := k.read(ctx)
	return r.IssuerID, err
}

// TrustBundle returns the offline verifier's canonical public trust format, read from the
// existing registry. It never provisions and never reads a private seed.
func (k *Keyring) TrustBundle(ctx context.Context) ([]byte, error) {
	r, err := k.read(ctx)
	if err != nil {
		return nil, err
	}
	keys := make([]publicKey, 0, len(r.Keys))
	for _, key := range r.Keys {
		keys = append(keys, key.publicKey)
	}
	raw, err := ledger.Canonical(struct {
		Version  int64       `json:"version"`
		IssuerID string      `json:"issuerId"`
		Keys     []publicKey `json:"keys"`
	}{bulkevidence.Version, r.IssuerID, keys})
	if err != nil {
		return nil, err
	}
	if _, err := bulkevidence.ParseTrust(bytes.NewReader(raw)); err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

func resolveKey(ctx context.Context, tx secrets.SecretStore, key keyRecord) (ed25519.PrivateKey, error) {
	seed, err := tx.Resolve(ctx, seedRef(key.KeyID))
	if err != nil {
		return nil, err
	}
	defer clear(seed)
	if len(seed) != ed25519.SeedSize {
		return nil, errors.New("invalid evidence seed size")
	}
	private := ed25519.NewKeyFromSeed(seed)
	public := private.Public().(ed25519.PublicKey)
	if bulkevidence.KeyID(public) != key.KeyID || base64.RawURLEncoding.EncodeToString(public) != key.PublicKey {
		clear(private)
		return nil, errors.New("evidence seed does not match the registry")
	}
	return private, nil
}

// Sign signs a complete staged snapshot while holding the lifecycle lock.
func (k *Keyring) Sign(ctx context.Context, body bulkevidence.BodySummary) ([]byte, error) {
	var trailer []byte
	err := k.withRegistry(ctx, false, func(tx secrets.SecretStore, r *registry) error {
		if body.IssuerID != r.IssuerID {
			return errors.New("evidence issuer changed")
		}
		var key *keyRecord
		for i := range r.Keys {
			if r.Keys[i].State == active {
				if key != nil {
					return errors.New("multiple active evidence signing keys")
				}
				key = &r.Keys[i]
			}
		}
		if key == nil || key.ActivatedAt == nil || key.RetiredAt != nil || key.RevokedAt != nil || key.Compromised {
			return errors.New("no active evidence signing key")
		}
		private, err := resolveKey(ctx, tx, *key)
		if err != nil {
			return err
		}
		defer clear(private)
		signedAt := max(r.nextTimestamp(), body.CapturedAt)
		trailer, err = body.SignedTrailer(signedAt, private)
		if err != nil {
			return err
		}
		r.LastSignedAt = &signedAt
		return saveRegistry(ctx, tx, r)
	})
	if err != nil {
		return nil, err
	}
	return trailer, nil
}

// Prepare seals and publishes a pending key. All replicas return the same ID
// until an operator activates or revokes it.
func (k *Keyring) Prepare(ctx context.Context) (string, error) {
	var kid string
	err := k.withRegistry(ctx, false, func(tx secrets.SecretStore, r *registry) error {
		for _, key := range r.Keys {
			if key.State == pending {
				kid = key.KeyID
				return nil
			}
		}
		key, err := newKey(ctx, tx, r.nextTimestamp())
		if err != nil {
			return err
		}
		kid = key.KeyID
		r.Keys = append(r.Keys, key)
		return saveRegistry(ctx, tx, r)
	})
	if err != nil {
		return "", err
	}
	return kid, nil
}

func (r *registry) find(kid string) *keyRecord {
	for i := range r.Keys {
		if r.Keys[i].KeyID == kid {
			return &r.Keys[i]
		}
	}
	return nil
}

// Activate starts signing with a published pending key, retiring the previous
// key and deleting its seed in the same transaction.
func (k *Keyring) Activate(ctx context.Context, kid string) error {
	return k.withRegistry(ctx, false, func(tx secrets.SecretStore, r *registry) error {
		key := r.find(kid)
		if key == nil || (key.State != pending && key.State != active) {
			return errors.New("evidence key is not pending")
		}
		if key.State == active {
			return nil
		}
		private, err := resolveKey(ctx, tx, *key)
		if err != nil {
			return err
		}
		clear(private)
		now := r.nextTimestamp()
		for i := range r.Keys {
			old := &r.Keys[i]
			if old.State == active {
				if err := tx.Delete(ctx, seedRef(old.KeyID)); err != nil {
					return err
				}
				old.State, old.RetiredAt = retired, &now
			}
		}
		key.State, key.ActivatedAt = active, &now
		return saveRegistry(ctx, tx, r)
	})
}

// Revoke marks a key unusable even for historical verification and removes
// any remaining seed. Revoking the active key pauses signing until activation.
func (k *Keyring) Revoke(ctx context.Context, kid string) error {
	return k.withRegistry(ctx, false, func(tx secrets.SecretStore, r *registry) error {
		key := r.find(kid)
		if key == nil {
			return errors.New("unknown evidence key")
		}
		if key.State == revoked {
			return nil
		}
		if err := tx.Delete(ctx, seedRef(key.KeyID)); err != nil {
			return err
		}
		now := r.nextTimestamp()
		key.State, key.RevokedAt = revoked, &now
		return saveRegistry(ctx, tx, r)
	})
}
