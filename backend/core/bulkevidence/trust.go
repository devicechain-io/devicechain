// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bulkevidence

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"fmt"
	"io"
)

// Trust contains a separately supplied, canonical v1 trust bundle. The zero
// value trusts no issuer or key. ParseTrust validates a bundle before use.
type Trust struct {
	id     string
	issuer string
	keys   map[string]trustedKey
}

type trustDocument struct {
	Version  int64      `json:"version"`
	IssuerID string     `json:"issuerId"`
	Keys     []trustKey `json:"keys"`
}

type trustKey struct {
	KeyID       string     `json:"keyId"`
	PublicKey   string     `json:"publicKey"`
	ActivatedAt *Timestamp `json:"activatedAt"`
	RetiredAt   *Timestamp `json:"retiredAt"`
	RevokedAt   *Timestamp `json:"revokedAt"`
	Compromised bool       `json:"compromised"`
}

type trustedKey struct {
	trustKey
	public ed25519.PublicKey
}

// ParseTrust reads one canonical JSON object with an optional final LF. The
// returned bundle's identifier is the SHA-256 of the canonical object bytes.
func ParseTrust(r io.Reader) (Trust, error) {
	raw, err := io.ReadAll(io.LimitReader(r, MaxRecordSize+2))
	if err != nil {
		return Trust{}, fmt.Errorf("%w: reading bundle: %v", ErrTrust, err)
	}
	raw = bytes.TrimSuffix(raw, []byte{'\n'})
	if len(raw) > MaxRecordSize {
		return Trust{}, fmt.Errorf("%w: bundle too large", ErrTrust)
	}
	if err := checkJSON(raw); err != nil {
		return Trust{}, fmt.Errorf("%w: %v", ErrTrust, err)
	}
	var doc trustDocument
	if err := decodeCanonical(raw, &doc); err != nil {
		return Trust{}, fmt.Errorf("%w: %v", ErrTrust, err)
	}
	if doc.Version != Version || doc.IssuerID == "" || len(doc.Keys) == 0 {
		return Trust{}, fmt.Errorf("%w: invalid version, issuer or key list", ErrTrust)
	}
	keys := make(map[string]trustedKey, len(doc.Keys))
	for _, entry := range doc.Keys {
		public, err := decodeBase64URL(entry.PublicKey, ed25519.PublicKeySize)
		if err != nil || KeyID(public) != entry.KeyID {
			return Trust{}, fmt.Errorf("%w: key encoding or key ID mismatch", ErrTrust)
		}
		if _, duplicate := keys[entry.KeyID]; duplicate {
			return Trust{}, fmt.Errorf("%w: duplicate key ID", ErrTrust)
		}
		if entry.RetiredAt != nil && (entry.ActivatedAt == nil || *entry.RetiredAt <= *entry.ActivatedAt) {
			return Trust{}, fmt.Errorf("%w: invalid signing interval", ErrTrust)
		}
		keys[entry.KeyID] = trustedKey{trustKey: entry, public: public}
	}
	return Trust{id: digestString(sha256.Sum256(raw)), issuer: doc.IssuerID, keys: keys}, nil
}

func (t Trust) keyFor(m Manifest) (ed25519.PublicKey, error) {
	key, ok := t.keys[m.KeyID]
	if !ok {
		return nil, fmt.Errorf("%w: unrecognized key", ErrTrust)
	}
	if key.Compromised || key.RevokedAt != nil {
		return nil, fmt.Errorf("%w: compromised or revoked key", ErrTrust)
	}
	if key.ActivatedAt == nil || m.SignedAt < *key.ActivatedAt || (key.RetiredAt != nil && m.SignedAt >= *key.RetiredAt) {
		return nil, fmt.Errorf("%w: signing time outside the key interval", ErrTrust)
	}
	return key.public, nil
}
