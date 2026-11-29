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

// At the default path, a file whose access cannot be narrowed is not published: that
// path is dcctl's own choice, on a volume where the call is expected to work, so a
// failure there is a fault to stop on. The operator-path test below is its pair: the
// same failure, one path away, must not refuse.
func TestWriteEscrowRefusesAtTheDefaultPathWhenTheArtifactCannotBeRestricted(t *testing.T) {
	orig := restrictToOwner
	t.Cleanup(func() { restrictToOwner = orig })
	restrictToOwner = func(string) error { return errors.New("access list refused") }
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // os.UserHomeDir on Windows

	path, err := DefaultEscrowPath("prod")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(path, home) {
		t.Fatalf("the default escrow path %s is not under the test home %s", path, home)
	}
	err = WriteEscrow(EscrowPlan{Path: path, Passphrase: "pw"}, testRootKey, "prod", time.Now().UTC())
	if err == nil {
		t.Fatal("WriteEscrow published an artifact at the default path whose access could not be restricted")
	}
	if !strings.Contains(err.Error(), "access list refused") || !strings.Contains(err.Error(), "--escrow-file") {
		t.Errorf("the refusal does not say why and where to write instead: %v", err)
	}
	entries, rerr := os.ReadDir(filepath.Dir(path))
	if rerr != nil {
		t.Fatal(rerr)
	}
	if len(entries) != 0 {
		t.Errorf("a refused write left %d files behind", len(entries))
	}
}

// At a path the operator named with --escrow-file, the same failure writes the
// artifact, which still opens, and says what it could not do: refusing would leave
// the root key with no copy outside the cluster to protect one sealed by its
// passphrase anyway.
func TestWriteEscrowWarnsAndWritesAtAnOperatorPathThatCannotBeRestricted(t *testing.T) {
	origR, origW := restrictToOwner, escrowWarn
	t.Cleanup(func() { restrictToOwner, escrowWarn = origR, origW })
	restrictToOwner = func(string) error { return errors.New("access list refused") }
	var warnings []string
	escrowWarn = func(msg string) { warnings = append(warnings, msg) }
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	path := filepath.Join(t.TempDir(), "prod.escrow")
	if err := WriteEscrow(EscrowPlan{Path: path, Passphrase: "pw"}, testRootKey, "prod", time.Now().UTC()); err != nil {
		t.Fatalf("WriteEscrow refused an operator-chosen path: %v", err)
	}
	if err := verifyWrittenArtifact(path, "pw", testRootKey); err != nil {
		t.Fatalf("the artifact written there does not open: %v", err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], path) || !strings.Contains(warnings[0], "access list refused") {
		t.Fatalf("warnings = %q, want one naming %s and the failure", warnings, path)
	}
}

func TestIsDefaultEscrowPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	def, err := DefaultEscrowPath("prod")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path string
		want bool
	}{
		{def, true},
		{filepath.Join(filepath.Dir(def), ".", filepath.Base(def)), true}, // the same place, spelled differently
		{filepath.Join(filepath.Dir(def), "other-rootkey"+EscrowFileExt), false},
		{filepath.Join(t.TempDir(), filepath.Base(def)), false}, // the default's name in another directory
	} {
		if got := isDefaultEscrowPath(tc.path, "prod"); got != tc.want {
			t.Errorf("isDefaultEscrowPath(%s) = %v, want %v", tc.path, got, tc.want)
		}
	}
	if isDefaultEscrowPath(def, "staging") {
		t.Errorf("%s is the default for prod, not for staging", def)
	}
}

// A volume with no per-file access lists (a FAT or exFAT removable drive) is where an
// escrow artifact was always written with its mode alone, so it still is, with a
// warning that says what that means. It runs at the DEFAULT path, where any other
// restriction failure refuses (the refusal test above is its pair), so only the
// errNoAccessLists branch can let the write through, and only it says "access lists".
func TestWriteEscrowWarnsAndWritesOnAVolumeWithNoAccessLists(t *testing.T) {
	origR, origW := restrictToOwner, escrowWarn
	t.Cleanup(func() { restrictToOwner, escrowWarn = origR, origW })
	restrictToOwner = func(p string) error { return fmt.Errorf("%w: %s", errNoAccessLists, p) }
	var warnings []string
	escrowWarn = func(msg string) { warnings = append(warnings, msg) }
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	path, err := DefaultEscrowPath("prod")
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteEscrow(EscrowPlan{Path: path, Passphrase: "pw"}, testRootKey, "prod", time.Now().UTC()); err != nil {
		t.Fatalf("WriteEscrow refused a default path on a volume with no access lists: %v", err)
	}
	if err := verifyWrittenArtifact(path, "pw", testRootKey); err != nil {
		t.Fatalf("the artifact written there does not open: %v", err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], path) || !strings.Contains(warnings[0], "keeps no per-file access lists") {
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

// A network share is told from a local volume by the path alone for a UNC path, in
// each of its spellings, and by the drive's type for a drive letter; the drive's type
// is never asked of a UNC path (that would mean a network round trip per write).
func TestEscrowPathIsRemote(t *testing.T) {
	const fixed, remote = 3, winDriveRemote
	for _, tc := range []struct {
		path  string
		drive uint32 // what the drive-type probe answers
		want  bool
		root  string // the drive root the probe must be asked about, "" for none
	}{
		{`\\nas\backup\prod.escrow`, remote, true, ""},
		{`//nas/backup/prod.escrow`, remote, true, ""},
		{`\\?\UNC\nas\backup\prod.escrow`, remote, true, ""},
		{`\\?\unc\nas\backup\prod.escrow`, remote, true, ""},
		{`\\.\UNC\nas\backup\prod.escrow`, remote, true, ""},
		{`Z:\backup\prod.escrow`, remote, true, `Z:\`},
		{`z:\backup\prod.escrow`, remote, true, `z:\`},
		{`\\?\Z:\backup\prod.escrow`, remote, true, `Z:\`},
		{`C:\Users\op\.devicechain\prod.escrow`, fixed, false, `C:\`},
		{`\\?\C:\Users\op\prod.escrow`, fixed, false, `C:\`},
		{`\nas\backup\prod.escrow`, remote, false, ""}, // rooted on the current drive, not UNC
		{`relative\prod.escrow`, remote, false, ""},
		{``, remote, false, ""},
	} {
		asked := ""
		got := escrowPathIsRemote(tc.path, func(root string) uint32 { asked = root; return tc.drive })
		if got != tc.want {
			t.Errorf("escrowPathIsRemote(%q) with drive type %d = %v, want %v", tc.path, tc.drive, got, tc.want)
		}
		if asked != tc.root {
			t.Errorf("escrowPathIsRemote(%q) asked the drive type of %q, want %q", tc.path, asked, tc.root)
		}
	}
}

// On a share the access list must name no SID of the client's: the server authorises
// the share session's account, which need not be the process's, and an entry for the
// process's SID would lock that account out of the file it just created. Its one entry
// is for the owner the server assigns. Locally it is the process user's own SID.
func TestOwnerOnlySDDLOnAShareNamesTheOwnerNotTheClient(t *testing.T) {
	const client = "S-1-5-21-1111111111-2222222222-3333333333-1001"
	if got := ownerOnlySDDL(true, client); strings.Contains(got, client) || got != "D:P(A;;FA;;;OW)" {
		t.Errorf("on a share the descriptor is %q, want the one OWNER RIGHTS entry and no client SID", got)
	}
	if got := ownerOnlySDDL(false, client); got != "D:P(A;;FA;;;"+client+")" {
		t.Errorf("locally the descriptor is %q, want the one entry for the process user %s", got, client)
	}
}
