// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// WriteEscrow must narrow the artifact's access through restrictToOwner, on the
// temporary file, BEFORE any of the artifact is written to it — on Windows that is
// the only thing that keeps a custom --escrow-file from inheriting a shared
// directory's access list, and a call made after the write would leave a window in
// which it had. It runs here on every platform, so the wiring is checked by a Linux
// CI run even though only the Windows implementation does anything.
func TestWriteEscrowRestrictsTheArtifactBeforeWritingIt(t *testing.T) {
	orig := restrictToOwner
	t.Cleanup(func() { restrictToOwner = orig })

	dir := t.TempDir()
	path := filepath.Join(dir, "prod.escrow")
	var calls []string
	restrictToOwner = func(p string) error {
		info, err := os.Stat(p)
		if err != nil {
			t.Errorf("restrictToOwner was handed %s, which does not exist: %v", p, err)
			return nil
		}
		if info.Size() != 0 {
			t.Errorf("restrictToOwner ran after %d bytes of the artifact were already written", info.Size())
		}
		calls = append(calls, p)
		return orig(p)
	}
	if err := WriteEscrow(EscrowPlan{Path: path, Passphrase: "pw"}, testRootKey, "prod", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 {
		t.Fatalf("restrictToOwner was called %d times, want once", len(calls))
	}
	if filepath.Dir(calls[0]) != dir || calls[0] == path {
		t.Errorf("restrictToOwner was handed %s, want the temporary file beside %s", calls[0], path)
	}
}

// A file whose access cannot be narrowed is not published: an artifact readable more
// widely than intended is exactly what the call is there to prevent.
func TestWriteEscrowFailsWhenTheArtifactCannotBeRestricted(t *testing.T) {
	orig := restrictToOwner
	t.Cleanup(func() { restrictToOwner = orig })
	restrictToOwner = func(string) error { return errors.New("access list refused") }

	dir := t.TempDir()
	path := filepath.Join(dir, "prod.escrow")
	err := WriteEscrow(EscrowPlan{Path: path, Passphrase: "pw"}, testRootKey, "prod", time.Now().UTC())
	if err == nil {
		t.Fatal("WriteEscrow published an artifact whose access could not be restricted")
	}
	entries, rerr := os.ReadDir(dir)
	if rerr != nil {
		t.Fatal(rerr)
	}
	if len(entries) != 0 {
		t.Errorf("a refused write left %d files behind", len(entries))
	}
}
