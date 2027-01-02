// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/devicechain-io/dcctl/bootstrap"
	"github.com/devicechain-io/dcctl/dcdir"
)

// A single pending attempt belongs to this endpoint and operator. The OS releases
// the lock on process exit, including a crash. Keep the lock file's identity stable.
func lockTenantAttempt(endpoint, email string) (string, *os.File, error) {
	dir, err := dcdir.Sibling(dcdir.TenantAttempts)
	if err != nil {
		return "", nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", nil, err
	}
	key := sha256.Sum256([]byte(endpoint + "\x00" + email))
	path := filepath.Join(dir, fmt.Sprintf("%x.json", key))
	f, err := lockJournal(path)
	if err != nil {
		return "", nil, fmt.Errorf("could not lock the tenant attempt at %s: %w", path, err)
	}
	return path, f, nil
}

func lockJournal(path string) (*os.File, error) {
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := lockTenantFile(f); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func saveTenantAttempt(path string, attempt tenantAttempt) error {
	return saveJournal(path, attempt)
}

func saveJournal(path string, record any) error {
	f, err := bootstrap.CreateOwnerOnlyTemp(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := errors.Join(json.NewEncoder(f).Encode(record), f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
