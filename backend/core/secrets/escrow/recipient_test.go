// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package escrow

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"os"
	"strings"
	"testing"
	"time"
)

func TestOpenRecipientVersion1ReferenceArtifact(t *testing.T) {
	// A fixed X25519/HKDF/AES-GCM vector generated independently with OpenSSL
	// through Node's crypto API, with fixed keys, nonce and plaintext.
	const vector = "4443455301ce8d3ad1ccb633ec7b70c17814a5c76ecd029685050d344745ba05870e587d59" +
		"030303030303030303030303e93bded16e90a87e8d6031a5bc8f0301629952ce8608ab7e" +
		"5f583c92d801acac7f7e5af6e533fb3c636154cd7d05f358"
	sealed, err := hex.DecodeString(vector)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := ecdh.X25519().NewPrivateKey(bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	binding := RecipientBinding{Instance: "prod", OperationUID: "operation-a", Generation: 42}
	key, err := OpenForRecipient(sealed, owner, binding, Fingerprint(bytes.Repeat([]byte{4}, RootKeySize)))
	if err != nil {
		t.Fatal(err)
	}
	defer zero(key)
	if !bytes.Equal(key, bytes.Repeat([]byte{4}, RootKeySize)) {
		t.Fatal("reference artifact returned the wrong root key")
	}
}

func TestRecipientEscrowRoundTripsTheV1PassphraseArtifact(t *testing.T) {
	raw, err := os.ReadFile("testdata/v1-golden.escrow")
	if err != nil {
		t.Fatal(err)
	}
	v1, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	rootKey, err := Open(v1, goldenPassphrase)
	if err != nil {
		t.Fatal(err)
	}
	defer zero(rootKey)
	owner, recipient, binding, sealed := sealForTest(t, rootKey, v1.Instance)
	if bytes.Contains(sealed, rootKey) {
		t.Fatal("sealed artifact contains the plaintext root key")
	}
	recovered, err := OpenForRecipient(sealed, owner, binding, v1.Fingerprint)
	if err != nil {
		t.Fatal(err)
	}
	defer zero(recovered)
	if !v1.Matches(recovered) {
		t.Fatal("sealed artifact changed the v1 root key")
	}
	again, err := SealForRecipient(rootKey, recipient, binding)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(sealed[len(recipientMagic)+1:recipientHeaderSize], again[len(recipientMagic)+1:recipientHeaderSize]) {
		t.Fatal("two seals reused an ephemeral public key")
	}
	if bytes.Equal(sealed[recipientHeaderSize:recipientHeaderSize+12], again[recipientHeaderSize:recipientHeaderSize+12]) {
		t.Fatal("two seals reused a GCM nonce")
	}
	rewrapped, err := Wrap(recovered, goldenPassphrase, binding.Instance, testParams(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	raw, err = rewrapped.Encode()
	if err != nil {
		t.Fatal(err)
	}
	readback, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := Open(readback, goldenPassphrase)
	if err != nil {
		t.Fatal(err)
	}
	defer zero(opened)
	if !bytes.Equal(opened, testKey()) || readback.Fingerprint != v1.Fingerprint || readback.Instance != v1.Instance {
		t.Fatal("rewrapped v1 escrow changed the root key, fingerprint or instance")
	}
}

func TestRecipientSealRefusesMalformedInputs(t *testing.T) {
	_, recipient, binding, _ := sealForTest(t, testKey(), "prod")
	lowOrder := recipientKeyPrefix + base64.RawURLEncoding.EncodeToString(make([]byte, recipientKeySize))
	for _, invalid := range []string{"", "x25519-v2:" + strings.TrimPrefix(recipient, recipientKeyPrefix), recipient + "=", recipient[:len(recipient)-1] + "!", lowOrder} {
		if sealed, err := SealForRecipient(testKey(), invalid, binding); err == nil || sealed != nil {
			t.Fatal("sealed to an invalid or unsupported recipient")
		}
	}
	if sealed, err := SealForRecipient(testKey()[:RootKeySize-1], recipient, binding); err == nil || sealed != nil {
		t.Fatal("sealed a short root key")
	}
	for _, invalid := range []RecipientBinding{
		{Instance: "prod", Generation: 1},
		{OperationUID: "operation-a", Generation: 1},
		{Instance: "prod", OperationUID: "operation-a"},
	} {
		if sealed, err := SealForRecipient(testKey(), recipient, invalid); err == nil || sealed != nil {
			t.Fatal("sealed without a complete operation binding")
		}
	}
}

func TestRecipientSealRejectsNonCanonicalBase64URL(t *testing.T) {
	rootKey := testKey()
	owner, recipient, binding, canonical := sealForTest(t, rootKey, "prod")
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	last := len(recipient) - 1
	// A 32-byte key leaves two unused bits in the final base64url character.
	variant := recipient[:last] + string(alphabet[strings.IndexByte(alphabet, recipient[last])|1])
	decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(variant, recipientKeyPrefix))
	if err != nil || !bytes.Equal(decoded, owner.PublicKey().Bytes()) {
		t.Fatalf("variant must decode to the same public key with lax decoding, got %v", err)
	}
	if sealed, err := SealForRecipient(rootKey, variant, binding); err == nil || sealed != nil {
		t.Fatal("sealed to a recipient with nonzero base64url padding bits")
	}
	key, err := OpenForRecipient(canonical, owner, binding, Fingerprint(rootKey))
	if err != nil {
		t.Fatal(err)
	}
	defer zero(key)
	if !bytes.Equal(key, rootKey) {
		t.Fatal("canonical recipient returned the wrong root key")
	}
}

func TestRecipientOpenAuthenticatesOwnerAndOperation(t *testing.T) {
	owner, _, binding, sealed := sealForTest(t, testKey(), "prod")
	other, _, err := GenerateRecipientKey()
	if err != nil {
		t.Fatal(err)
	}
	wrongCurve, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name    string
		key     *ecdh.PrivateKey
		binding RecipientBinding
	}{
		{"different owner", other, binding},
		{"missing owner", nil, binding},
		{"wrong curve", wrongCurve, binding},
		{"different instance", owner, RecipientBinding{"dev1", binding.OperationUID, binding.Generation}},
		{"different operation", owner, RecipientBinding{binding.Instance, "operation-b", binding.Generation}},
		{"different generation", owner, RecipientBinding{binding.Instance, binding.OperationUID, binding.Generation + 1}},
		{"ambiguous concatenation", owner, RecipientBinding{"pro", "doperation-a", binding.Generation}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if key, err := OpenForRecipient(sealed, tt.key, tt.binding, Fingerprint(testKey())); err == nil || key != nil {
				t.Fatal("open returned root-key material under the wrong identity")
			}
		})
	}
}

func TestRecipientOpenRefusesModifiedWireData(t *testing.T) {
	owner, _, binding, sealed := sealForTest(t, testKey(), "prod")
	for _, tt := range []struct {
		name   string
		offset int
	}{
		{"magic", 0},
		{"version", len(recipientMagic)},
		{"ephemeral key", len(recipientMagic) + 1},
		{"nonce", recipientHeaderSize},
		{"ciphertext", len(sealed) - 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			modified := bytes.Clone(sealed)
			modified[tt.offset] ^= 1
			if key, err := OpenForRecipient(modified, owner, binding, Fingerprint(testKey())); err == nil || key != nil {
				t.Fatal("open returned root-key material from a modified artifact")
			}
		})
	}
	future := bytes.Clone(sealed)
	future[len(recipientMagic)]++
	if _, err := OpenForRecipient(future, owner, binding, Fingerprint(testKey())); err == nil || !strings.Contains(err.Error(), "unsupported sealed recipient artifact version") {
		t.Fatalf("future version should be rejected before decryption, got %v", err)
	}
	for i := range len(sealed) {
		if key, err := OpenForRecipient(sealed[:i], owner, binding, Fingerprint(testKey())); err == nil || key != nil {
			t.Fatalf("open accepted truncation at byte %d", i)
		}
	}
	if key, err := OpenForRecipient(append(bytes.Clone(sealed), 0), owner, binding, Fingerprint(testKey())); err == nil || key != nil {
		t.Fatal("open accepted trailing data")
	}
}

// TestRecipientOpenRefusesASubstitutedRootKey is the forgery the fingerprint exists
// for: sealing needs only the public recipient, so a third party can seal a key of
// its own under the right binding and the AEAD will authenticate it. Open must refuse
// it, return no key material, and still open the genuine artifact.
func TestRecipientOpenRefusesASubstitutedRootKey(t *testing.T) {
	owner, recipient, binding, genuine := sealForTest(t, testKey(), "prod")
	substitute := bytes.Repeat([]byte{9}, RootKeySize)
	forged, err := SealForRecipient(substitute, recipient, binding)
	if err != nil {
		t.Fatal(err)
	}
	if key, err := OpenForRecipient(forged, owner, binding, Fingerprint(testKey())); err == nil || key != nil {
		t.Fatal("open returned a substituted root key")
	}
	if key, err := OpenForRecipient(genuine, owner, binding, ""); err == nil || key != nil {
		t.Fatal("open returned a root key without an expected fingerprint")
	}
	key, err := OpenForRecipient(genuine, owner, binding, Fingerprint(testKey()))
	if err != nil {
		t.Fatal(err)
	}
	defer zero(key)
	if !bytes.Equal(key, testKey()) {
		t.Fatal("genuine artifact returned the wrong root key")
	}
}

// TestRecipientSealRefusesANoncanonicalRecipientKey seals to equivalent but
// noncanonical encodings of a real owner's public key (top bit set; u + p). Each
// agrees with the owner on the X25519 shared secret but would salt the HKDF
// differently from the opener, so a seal that succeeded would be unopenable. The
// seal must refuse, and the canonical encoding must still round-trip.
func TestRecipientSealRefusesANoncanonicalRecipientKey(t *testing.T) {
	// The top-bit case is the one current X25519 code would otherwise accept: the
	// shared secret is unchanged, only the HKDF salt moves. The u >= p cases are
	// refused here by the encoding check before the curve ever sees them.
	owner, recipient, binding, _ := sealForTest(t, testKey(), "prod")
	canonical, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(recipient, recipientKeyPrefix))
	if err != nil {
		t.Fatal(err)
	}
	encode := func(raw []byte) string { return recipientKeyPrefix + base64.RawURLEncoding.EncodeToString(raw) }
	topBit := bytes.Clone(canonical)
	topBit[recipientKeySize-1] |= 0x80
	for _, tt := range []struct {
		name string
		raw  []byte
	}{
		{"top bit set", topBit},
		{"u at or above p", append([]byte{0xee}, append(bytes.Repeat([]byte{0xff}, recipientKeySize-2), 0x7f)...)},
		{"p itself", append([]byte{0xed}, append(bytes.Repeat([]byte{0xff}, recipientKeySize-2), 0x7f)...)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if sealed, err := SealForRecipient(testKey(), encode(tt.raw), binding); err == nil || sealed != nil {
				t.Fatal("sealed to a noncanonical recipient key")
			}
		})
	}
	sealed, err := SealForRecipient(testKey(), encode(canonical), binding)
	if err != nil {
		t.Fatal(err)
	}
	key, err := OpenForRecipient(sealed, owner, binding, Fingerprint(testKey()))
	if err != nil {
		t.Fatal(err)
	}
	zero(key)
	edge := append([]byte{0xec}, append(bytes.Repeat([]byte{0xff}, recipientKeySize-2), 0x7f)...)
	if !canonicalX25519(edge) {
		t.Fatal("p - 1 is canonical")
	}
}

func TestParseRecipientKeyRejectsFieldModulus(t *testing.T) {
	modulus := bytes.Repeat([]byte{0xff}, recipientKeySize)
	modulus[0], modulus[recipientKeySize-1] = 0xed, 0x7f
	key, err := parseRecipientKey(recipientKeyPrefix + base64.RawURLEncoding.EncodeToString(modulus))
	if key != nil || err == nil || err.Error() != "escrow: recipient key is not a canonical X25519 encoding" {
		t.Fatalf("parsing the field modulus: got key %v, error %v; want a canonical-encoding error and no key", key, err)
	}
}

func sealForTest(t *testing.T, rootKey []byte, instance string) (*ecdh.PrivateKey, string, RecipientBinding, []byte) {
	t.Helper()
	owner, recipient, err := GenerateRecipientKey()
	if err != nil {
		t.Fatal(err)
	}
	binding := RecipientBinding{Instance: instance, OperationUID: "operation-a", Generation: 1}
	sealed, err := SealForRecipient(rootKey, recipient, binding)
	if err != nil {
		t.Fatal(err)
	}
	return owner, recipient, binding, sealed
}
