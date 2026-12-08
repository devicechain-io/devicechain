// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package credential

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
)

func TestShareLinkCredentialRoundTripsAndIsKeyed(t *testing.T) {
	root := bytes.Repeat([]byte{7}, 32)
	key, err := DeriveShareLinkKey(root, "1")
	if err != nil {
		t.Fatal(err)
	}
	credential, digest, err := key.NewShareLinkCredential()
	if err != nil {
		t.Fatal(err)
	}
	if len(credential) != ShareLinkCredentialLength || !strings.HasPrefix(credential, "dcsl1_") {
		t.Fatalf("credential %q has the wrong shape", credential)
	}
	secret, err := base64.RawURLEncoding.Strict().DecodeString(strings.TrimPrefix(credential, "dcsl1_"))
	if err != nil || len(secret) != 32 {
		t.Fatalf("decoded credential has %d bytes, want 32 (decode error: %v)", len(secret), err)
	}
	if strings.Contains(string(digest), credential) || len(digest) != 32 {
		t.Fatal("the digest is not a 32-byte MAC")
	}
	again, ok := key.ShareLinkDigest(credential)
	if !ok || !bytes.Equal(again, digest) {
		t.Fatal("the presented credential does not digest to the stored digest")
	}
	other, _ := DeriveShareLinkKey(bytes.Repeat([]byte{8}, 32), "1")
	if d, _ := other.ShareLinkDigest(credential); bytes.Equal(d, digest) {
		t.Fatal("another root key made the same digest")
	}
	moved, _ := DeriveShareLinkKey(root, "2")
	if d, _ := moved.ShareLinkDigest(credential); bytes.Equal(d, digest) {
		t.Fatal("moving the epoch kept the digest: a restored link would still open")
	}
	if moved.KeyId() == key.KeyId() {
		t.Fatal("two epochs share a key id")
	}
	second, _, _ := key.NewShareLinkCredential()
	if second == credential {
		t.Fatal("two credentials are equal")
	}
}

func TestShareLinkDigestRefusesMalformedCredentials(t *testing.T) {
	key, _ := DeriveShareLinkKey(bytes.Repeat([]byte{7}, 32), "1")
	credential, _, _ := key.NewShareLinkCredential()
	for name, bad := range map[string]string{
		"empty":         "",
		"other prefix":  "dcsx1_" + credential[6:],
		"short":         credential[:len(credential)-1],
		"padded":        credential + "=",
		"not base64url": credential[:len(credential)-1] + "+",
		"non-canonical": credential[:len(credential)-1] + "B",
	} {
		if _, ok := key.ShareLinkDigest(bad); ok {
			t.Errorf("%s: a malformed credential was digested", name)
		}
	}
	var nilKey *ShareLinkKey
	if _, ok := nilKey.ShareLinkDigest(credential); ok {
		t.Fatal("a nil key digested a credential")
	}
}

func TestShareLinkKeyRefusesBadInputs(t *testing.T) {
	if _, err := DeriveShareLinkKey(make([]byte, 16), "1"); err == nil {
		t.Fatal("a short root key was accepted")
	}
	for _, epoch := range []string{"", "A", "1-2", strings.Repeat("1", 17)} {
		if _, err := DeriveShareLinkKey(make([]byte, 32), epoch); err == nil {
			t.Errorf("epoch %q was accepted", epoch)
		}
	}
}
