// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"crypto/ecdh"
	"crypto/x509"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/devicechain-io/dc-microservice/secrets/escrow"
)

func TestOwnerRecipientKeyStorage(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "owner-recipient.key")
	public, err := writeOwnerRecipientKey(path)
	if err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zeroBytes(original)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("owner recipient key has mode %o, want 0600", info.Mode().Perm())
	}
	parsed, err := x509.ParsePKCS8PrivateKey(original)
	if err != nil {
		t.Fatal(err)
	}
	private, ok := parsed.(*ecdh.PrivateKey)
	if !ok {
		t.Fatal("saved key is not an ECDH private key")
	}
	rootKey := bytes.Repeat([]byte{23}, escrow.RootKeySize)
	binding := escrow.RecipientBinding{Instance: "prod", OperationUID: "operation-a", Generation: 1}
	sealed, err := escrow.SealForRecipient(rootKey, public, binding)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := escrow.OpenForRecipient(sealed, private, binding)
	if err != nil || !bytes.Equal(opened, rootKey) {
		t.Fatal("saved private key does not open escrow sealed to the returned recipient")
	}
	defer zeroBytes(opened)
	if public, err := writeOwnerRecipientKey(path); !errors.Is(err, fs.ErrExist) || public != "" {
		t.Fatalf("second write must fail on the existing key, got %v", err)
	}
	current, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zeroBytes(current)
	if !bytes.Equal(current, original) {
		t.Fatal("second write changed the existing key")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 || entries[0].Name() != filepath.Base(path) {
		t.Fatalf("only the published private file should remain, got %v, %v", entries, err)
	}
}

func TestOwnerRecipientKeyStorageRefusesMissingAccessControls(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "owner-recipient.key")
	create := createOwnerRecipientTemp
	t.Cleanup(func() { createOwnerRecipientTemp = create })
	createOwnerRecipientTemp = func(dir string) (*os.File, error, error) {
		f, _, err := create(dir)
		return f, errNoAccessLists, err
	}
	if public, err := writeOwnerRecipientKey(path); !errors.Is(err, errNoAccessLists) || public != "" {
		t.Fatalf("write must refuse unavailable access controls, got %v", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("no private file should remain, got %v, %v", entries, err)
	}
}

func TestOwnerRecipientKeyStorageRefusesFailedSync(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "owner-recipient.key")
	sync := syncOwnerRecipientTemp
	t.Cleanup(func() { syncOwnerRecipientTemp = sync })
	syncFailed := errors.New("sync failed")
	syncOwnerRecipientTemp = func(*os.File) error { return syncFailed }
	if public, err := writeOwnerRecipientKey(path); !errors.Is(err, syncFailed) || public != "" {
		t.Fatalf("write must refuse failed sync, got %v", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("no private file should remain, got %v, %v", entries, err)
	}
}
