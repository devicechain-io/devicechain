// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package escrow

import (
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
)

const (
	recipientKeyPrefix  = "x25519-v1:"
	recipientKeySize    = 32
	recipientMagic      = "DCES"
	recipientVersion    = 1
	recipientHeaderSize = len(recipientMagic) + 1 + recipientKeySize
	recipientKeyInfo    = "devicechain/root-key-escrow/recipient/v1"
)

// RecipientBinding identifies the operation and escrow generation the root key
// belongs to. Both sides supply it from their trusted operation metadata.
type RecipientBinding struct {
	Instance     string
	OperationUID string
	Generation   int64
}

func (b RecipientBinding) valid() bool {
	return b.Instance != "" && b.OperationUID != "" && b.Generation > 0
}

func (b RecipientBinding) additionalData(header []byte) []byte {
	data := append([]byte(nil), header...)
	data = binary.BigEndian.AppendUint64(data, uint64(b.Generation))
	data = binary.BigEndian.AppendUint64(data, uint64(len(b.Instance)))
	data = append(data, b.Instance...)
	return append(data, b.OperationUID...)
}

// GenerateRecipientKey generates an owner encryption key and its versioned public
// enrollment value. Nothing in this package stores the private key: whoever holds
// it must keep it encrypted at rest, and this slice ships no writer for it.
func GenerateRecipientKey() (private *ecdh.PrivateKey, recipient string, err error) {
	private, err = ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, "", fmt.Errorf("escrow: generate recipient key: %w", err)
	}
	return private, recipientKeyPrefix + base64.RawURLEncoding.EncodeToString(private.PublicKey().Bytes()), nil
}

func parseRecipientKey(recipient string) (*ecdh.PublicKey, error) {
	encoded, ok := strings.CutPrefix(recipient, recipientKeyPrefix)
	if !ok || len(encoded) != base64.RawURLEncoding.EncodedLen(recipientKeySize) {
		return nil, errors.New("escrow: invalid recipient key format")
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil {
		return nil, errors.New("escrow: invalid recipient key encoding")
	}
	return ecdh.X25519().NewPublicKey(raw)
}

// SealForRecipient seals a root key to the enrolled owner for one operation.
// Version 1 stores DCES, a version byte, the ephemeral X25519 public key,
// the GCM nonce, and the authenticated ciphertext. The recipient and ephemeral
// public keys are included in the KDF, and the header and binding are AEAD data.
func SealForRecipient(rootKey []byte, recipient string, binding RecipientBinding) ([]byte, error) {
	if len(rootKey) != RootKeySize || !binding.valid() {
		return nil, errors.New("escrow: recipient seal needs a root key and a complete operation binding")
	}
	owner, err := parseRecipientKey(recipient)
	if err != nil {
		return nil, err
	}
	ephemeral, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("escrow: generate ephemeral key: %w", err)
	}
	ephemeralPublic := ephemeral.PublicKey().Bytes()
	aead, err := recipientCipher(ephemeral, owner, ephemeralPublic, owner.Bytes())
	if err != nil {
		return nil, err
	}
	header := make([]byte, 0, recipientHeaderSize)
	header = append(header, recipientMagic...)
	header = append(header, recipientVersion)
	header = append(header, ephemeralPublic...)
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("escrow: generate recipient nonce: %w", err)
	}
	return aead.Seal(append(header, nonce...), nonce, rootKey, binding.additionalData(header)), nil
}

// OpenForRecipient opens a sealed root key for the expected operation binding and
// returns it only if its Fingerprint is wantFingerprint, the deployed root key's
// fingerprint taken from a source the owner trusts independently of the artifact.
//
// 🔴 THE FINGERPRINT CHECK IS NOT OPTIONAL, because sealing needs only the public
// recipient value. Anyone who has seen it can seal a key of their own choosing under
// the right binding, and the AEAD will authenticate it: it proves who the artifact is
// FOR, never who made it. An owner who escrowed a substitute would hold a key that
// opens nothing. So the check lives here, not with each caller, and the call fails
// without an expected fingerprint rather than returning an unverified key.
//
// The caller owns the returned key and must zero it when done.
func OpenForRecipient(sealed []byte, owner *ecdh.PrivateKey, binding RecipientBinding, wantFingerprint string) ([]byte, error) {
	if owner == nil || owner.Curve() != ecdh.X25519() || !binding.valid() {
		return nil, errors.New("escrow: recipient open needs an X25519 key and a complete operation binding")
	}
	if wantFingerprint == "" {
		return nil, errors.New("escrow: recipient open needs the deployed root key's fingerprint")
	}
	if len(sealed) < recipientHeaderSize || string(sealed[:len(recipientMagic)]) != recipientMagic {
		return nil, errors.New("escrow: invalid sealed recipient artifact header")
	}
	if sealed[len(recipientMagic)] != recipientVersion {
		return nil, errors.New("escrow: unsupported sealed recipient artifact version")
	}
	header := sealed[:recipientHeaderSize]
	ephemeralPublic := header[len(recipientMagic)+1:]
	ephemeral, err := ecdh.X25519().NewPublicKey(ephemeralPublic)
	if err != nil {
		return nil, err
	}
	aead, err := recipientCipher(owner, ephemeral, ephemeralPublic, owner.PublicKey().Bytes())
	if err != nil {
		return nil, err
	}
	body := sealed[recipientHeaderSize:]
	if len(body) != aead.NonceSize()+RootKeySize+aead.Overhead() {
		return nil, errors.New("escrow: invalid sealed recipient artifact size")
	}
	nonce, ciphertext := body[:aead.NonceSize()], body[aead.NonceSize():]
	rootKey, err := aead.Open(nil, nonce, ciphertext, binding.additionalData(header))
	if err != nil {
		return nil, errors.New("escrow: cannot authenticate sealed recipient artifact")
	}
	// A plain comparison: a fingerprint is public by design (it is printed on every
	// escrow artifact), so there is nothing for its timing to reveal.
	if Fingerprint(rootKey) != wantFingerprint {
		zero(rootKey)
		return nil, errors.New("escrow: sealed recipient artifact holds a root key other than the deployed one")
	}
	return rootKey, nil
}

func recipientCipher(private *ecdh.PrivateKey, peer *ecdh.PublicKey, ephemeral, owner []byte) (cipher.AEAD, error) {
	sharedSecret, err := private.ECDH(peer)
	if err != nil {
		return nil, fmt.Errorf("escrow: invalid X25519 peer key: %w", err)
	}
	defer zero(sharedSecret)
	salt := make([]byte, 0, 2*recipientKeySize)
	salt = append(salt, ephemeral...)
	salt = append(salt, owner...)
	key, err := hkdf.Key(sha256.New, sharedSecret, salt, recipientKeyInfo, RootKeySize)
	if err != nil {
		return nil, fmt.Errorf("escrow: derive recipient key: %w", err)
	}
	defer zero(key)
	return newGCM(key)
}
