// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bulkchange

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestEvidenceOutputPublishesOnlyAfterCompleteTransfer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "evidence")
	if err := os.WriteFile(path, []byte("previous"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := publishEvidence(path, func(f *os.File) error {
		if _, err := f.WriteString("partial"); err != nil {
			return err
		}
		return errors.New("transfer interrupted")
	}); err == nil {
		t.Fatal("partial transfer succeeded")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "previous" {
		t.Fatalf("failed transfer changed destination: %q, %v", data, err)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 1 {
		t.Fatalf("failed transfer left a staging file: %v, %v", entries, err)
	}
	if err := publishEvidence(path, func(f *os.File) error {
		_, err := f.WriteString("completed")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(path)
	if err != nil || string(data) != "completed" {
		t.Fatalf("completed output not published: %q, %v", data, err)
	}
}
