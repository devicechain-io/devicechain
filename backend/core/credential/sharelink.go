// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package credential

import (
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
)

// A public dashboard share link's credential is stored as a KEYED DIGEST, never as the
// credential. The credential is the only thing an anonymous viewer presents, so it is also
// what the link is LOOKED UP by, and the digest is deterministic: HMAC-SHA-256 of the 32
// random bytes under a key derived from the instance root key. A copy of the database alone
// yields nothing a viewer could present, or test a guess against offline.
//
// No salt, for the reason an access token has none: the credential is 256 bits from the
// server's random source, not something a person chose, so there is nothing to guess.
//
// 🔴 THE KEY CARRIES AN EPOCH. Restoring a backup brings back every link that existed when
// it was taken, including ones revoked since. The operator's remedy is to move the epoch
// (DC_DASHBOARD_SHARE_LINK_EPOCH on dashboard-management): every digest made under the old
// key then matches nothing, and the restored links are dead without touching a row.

// shareLinkKeyInfo is the HKDF info that separates this key from every other key formed from
// the same root key. The epoch is appended to it.
const shareLinkKeyInfo = "devicechain/dashboard-share-link/v1/"

// shareLinkCredentialPrefix marks a share-link credential, so a secret scanner can recognise
// one in a paste and a viewer can refuse anything else without a lookup.
const shareLinkCredentialPrefix = "dcsl1_"

// ShareLinkSecretBytes is the credential's entropy.
const ShareLinkSecretBytes = 32

// ShareLinkCredentialLength is the exact length of a well-formed credential.
var ShareLinkCredentialLength = len(shareLinkCredentialPrefix) + base64.RawURLEncoding.EncodedLen(ShareLinkSecretBytes)

// ShareLinkKey digests share-link credentials.
type ShareLinkKey struct {
	key [sha256.Size]byte
	id  string
}

// ValidShareLinkEpoch is the epoch rule: 1 to 16 characters of [0-9a-z].
func ValidShareLinkEpoch(epoch string) bool {
	if len(epoch) < 1 || len(epoch) > 16 {
		return false
	}
	for _, c := range epoch {
		if (c < '0' || c > '9') && (c < 'a' || c > 'z') {
			return false
		}
	}
	return true
}

// DeriveShareLinkKey derives the share-link key for epoch from the instance root key
// (HKDF-SHA-256). The root key must be the 32 bytes config.SecretsConfiguration DecodedRootKey
// returns.
func DeriveShareLinkKey(rootKey []byte, epoch string) (*ShareLinkKey, error) {
	if len(rootKey) != 32 {
		return nil, fmt.Errorf("credential: the share link key needs a 32-byte root key, got %d bytes", len(rootKey))
	}
	if !ValidShareLinkEpoch(epoch) {
		return nil, fmt.Errorf("credential: share link epoch %q must be 1 to 16 characters of 0-9 and a-z", epoch)
	}
	raw, err := hkdf.Key(sha256.New, rootKey, nil, shareLinkKeyInfo+epoch, sha256.Size)
	if err != nil {
		return nil, err
	}
	k := &ShareLinkKey{}
	copy(k.key[:], raw)
	m := hmac.New(sha256.New, k.key[:])
	m.Write([]byte("devicechain/dashboard-share-link/key-id"))
	k.id = hex.EncodeToString(m.Sum(nil)[:4])
	return k, nil
}

// KeyId names the key in the rows it digested. It is not secret.
func (k *ShareLinkKey) KeyId() string { return k.id }

// NewShareLinkCredential returns a fresh credential and its digest.
func (k *ShareLinkKey) NewShareLinkCredential() (string, []byte, error) {
	secret := make([]byte, ShareLinkSecretBytes)
	if _, err := rand.Read(secret); err != nil {
		return "", nil, err
	}
	return shareLinkCredentialPrefix + base64.RawURLEncoding.EncodeToString(secret), k.digest(secret), nil
}

// ShareLinkDigest returns the digest of a presented credential, or false for anything that is
// not a well-formed credential. It does no lookup, so a malformed credential costs nothing.
func (k *ShareLinkKey) ShareLinkDigest(credential string) ([]byte, bool) {
	if k == nil || len(credential) != ShareLinkCredentialLength || !strings.HasPrefix(credential, shareLinkCredentialPrefix) {
		return nil, false
	}
	secret, err := base64.RawURLEncoding.Strict().DecodeString(credential[len(shareLinkCredentialPrefix):])
	if err != nil || len(secret) != ShareLinkSecretBytes {
		return nil, false
	}
	return k.digest(secret), true
}

func (k *ShareLinkKey) digest(secret []byte) []byte {
	m := hmac.New(sha256.New, k.key[:])
	m.Write(secret)
	return m.Sum(nil)
}
