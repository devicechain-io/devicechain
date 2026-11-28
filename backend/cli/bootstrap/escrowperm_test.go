// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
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
	if !strings.Contains(err.Error(), "access list refused") || !strings.Contains(err.Error(), "--escrow-file") {
		t.Errorf("the refusal does not say why and where to write instead: %v", err)
	}
	entries, rerr := os.ReadDir(dir)
	if rerr != nil {
		t.Fatal(rerr)
	}
	if len(entries) != 0 {
		t.Errorf("a refused write left %d files behind", len(entries))
	}
}

// A volume with no per-file access lists (a FAT or exFAT removable drive) is where an
// escrow artifact was always written with its mode alone, so it still is, with a
// warning that says what that means. The plain refusal above is its negative control:
// only errNoAccessLists, however wrapped, is let through.
func TestWriteEscrowWarnsAndWritesOnAVolumeWithNoAccessLists(t *testing.T) {
	origR, origW := restrictToOwner, escrowWarn
	t.Cleanup(func() { restrictToOwner, escrowWarn = origR, origW })
	restrictToOwner = func(p string) error { return fmt.Errorf("%w: %s", errNoAccessLists, p) }
	var warnings []string
	escrowWarn = func(msg string) { warnings = append(warnings, msg) }

	path := filepath.Join(t.TempDir(), "prod.escrow")
	if err := WriteEscrow(EscrowPlan{Path: path, Passphrase: "pw"}, testRootKey, "prod", time.Now().UTC()); err != nil {
		t.Fatalf("WriteEscrow refused a volume with no access lists: %v", err)
	}
	if err := verifyWrittenArtifact(path, "pw", testRootKey); err != nil {
		t.Fatalf("the artifact written there does not open: %v", err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], path) || !strings.Contains(warnings[0], "access lists") {
		t.Fatalf("warnings = %q, want one naming %s and its missing access lists", warnings, path)
	}
}

func TestVolumeKeepsNoAccessListsReadsThePersistentACLFlag(t *testing.T) {
	for _, tc := range []struct {
		flags uint32
		want  bool
	}{
		{0, true},                      // FAT, exFAT
		{0x00000002, true},             // case-preserving only
		{winFilePersistentACLs, false}, // the flag alone
		{0x00000002 | winFilePersistentACLs | 0x10, false}, // NTFS reports several
	} {
		if got := volumeKeepsNoAccessLists(tc.flags); got != tc.want {
			t.Errorf("volumeKeepsNoAccessLists(%#x) = %v, want %v", tc.flags, got, tc.want)
		}
	}
}

func TestOnlyAnUnsupportedCallMeansNoAccessLists(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{syscall.Errno(winErrorNotSupported), true},
		{syscall.Errno(winErrorInvalidFunc), true},
		{fmt.Errorf("wrapped: %w", syscall.Errno(winErrorNotSupported)), true},
		{syscall.Errno(5), false}, // ERROR_ACCESS_DENIED: a refusal, not a FAT volume
		{errors.New("not supported"), false},
		{nil, false},
	} {
		if got := accessListCallUnsupported(tc.err); got != tc.want {
			t.Errorf("accessListCallUnsupported(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}
