// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build windows

package bootstrap

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// These tests drive WriteEscrow, the production path, to a destination this machine
// can only stand in for: a drive mapped to a share, a redirector that refuses an access
// list, a share that makes another account the owner. Each replaces only the call that
// asks Windows the question (driveTypeProbe, createFileWithSA, setNamedSecurityInfo,
// volumeFlagsOf, reopenEscrowTemp); what WriteEscrow does with the answer is the
// production code. They are named TestWindowsEscrow* so that CI's native Windows job
// can count them (.github/workflows/ci.yml, tui-windows).

// asRemoteDrive makes dir's drive letter answer DRIVE_REMOTE, as a drive mapped to a
// share does, for the rest of the test.
func asRemoteDrive(t *testing.T, dir string) {
	t.Helper()
	abs, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.VolumeName(abs) + `\`
	if len(root) != 3 {
		t.Fatalf("%s is not on a drive letter", abs)
	}
	orig := driveTypeProbe
	t.Cleanup(func() { driveTypeProbe = orig })
	driveTypeProbe = func(r string) uint32 {
		if strings.EqualFold(r, root) {
			return windows.DRIVE_REMOTE
		}
		return orig(r)
	}
}

// soleEntry returns the one entry of the access list of the file at path, and whether
// that list is protected from inheritance; it fails the test when there is not exactly
// one entry.
func soleEntry(t *testing.T, path string) (sid *windows.SID, mask windows.ACCESS_MASK, flags uint8, protected bool) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	ctl, _, err := sd.Control()
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		t.Fatalf("reading the access list of %s: %v", path, err)
	}
	if dacl.AceCount != 1 {
		t.Fatalf("the access list of %s has %d entries, want exactly one", path, dacl.AceCount)
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(dacl, 0, &ace); err != nil {
		t.Fatal(err)
	}
	return (*windows.SID)(unsafe.Pointer(&ace.SidStart)), ace.Mask, ace.Header.AceFlags, ctl&windows.SE_DACL_PROTECTED != 0
}

// isProtected says whether the access list of the file at path is protected from
// inheritance, which is what the owner-only list is and a file that keeps its
// directory's list is not.
func isProtected(t *testing.T, path string) bool {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	ctl, _, err := sd.Control()
	if err != nil {
		t.Fatal(err)
	}
	return ctl&windows.SE_DACL_PROTECTED != 0
}

// collectWarnings captures WriteEscrow's warnings for the rest of the test.
func collectWarnings(t *testing.T) *[]string {
	t.Helper()
	orig := escrowWarn
	t.Cleanup(func() { escrowWarn = orig })
	var got []string
	escrowWarn = func(msg string) { got = append(got, msg) }
	return &got
}

// testDefaultEscrowPath points the user's home at a temporary directory and returns
// the default escrow path for "prod" under it.
func testDefaultEscrowPath(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	path, err := DefaultEscrowPath("prod")
	if err != nil {
		t.Fatal(err)
	}
	if !isDefaultEscrowPath(path, "prod") {
		t.Fatalf("%s is not recognised as the default escrow path", path)
	}
	return path
}

// leftBehind lists what is in dir, which a refused write must leave empty.
func leftBehind(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// On a drive mapped to a share, the PUBLISHED artifact carries the share's descriptor:
// one protected entry for OWNER RIGHTS, not the process user's SID, which the server
// need not hold. The descriptor is chosen by the production path (WriteEscrow, through
// createEscrowTemp and restrictToOwner); only the drive's type is stood in for. A
// write to the same volume as a local drive is the control and must carry the user's
// SID, or the test cannot tell the two descriptors apart.
func TestWindowsEscrowOnAMappedDriveGetsTheShareDescriptor(t *testing.T) {
	ownerRights, err := windows.CreateWellKnownSid(windows.WinCreatorOwnerRightsSid)
	if err != nil {
		t.Fatal(err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}

	local := filepath.Join(t.TempDir(), "prod.escrow")
	if err := WriteEscrow(EscrowPlan{Path: local, Passphrase: "pw"}, testRootKey, "prod", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if sid, _, _, _ := soleEntry(t, local); !sid.Equals(user.User.Sid) {
		t.Fatalf("control: the artifact on a local drive grants %s, want the current user %s", sid, user.User.Sid)
	}

	dir := t.TempDir()
	asRemoteDrive(t, dir)
	path := filepath.Join(dir, "prod.escrow")
	if err := WriteEscrow(EscrowPlan{Path: path, Passphrase: "pw"}, testRootKey, "prod", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	sid, mask, flags, protected := soleEntry(t, path)
	if !sid.Equals(ownerRights) {
		t.Errorf("the artifact on a mapped drive grants %s, want OWNER RIGHTS %s", sid, ownerRights)
	}
	if mask != fileAllAccess || flags != 0 || !protected {
		t.Errorf("the artifact's entry is mask %#x flags %#x protected %v, want full access, no flags, protected",
			mask, flags, protected)
	}
}

// The same through a real UNC path: the local drive's administrative share, reached
// over loopback SMB, so the share decision is made from the path's spelling and the
// file is created, restricted, reopened, verified and published by the SMB redirector.
// It needs no elevation, but it does need the drive's administrative share, which a
// Windows machine has unless the server service or the shares are turned off.
func TestWindowsEscrowOnALoopbackShareGetsTheShareDescriptor(t *testing.T) {
	ownerRights, err := windows.CreateWellKnownSid(windows.WinCreatorOwnerRightsSid)
	if err != nil {
		t.Fatal(err)
	}
	abs, err := filepath.Abs(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	vol := filepath.VolumeName(abs)
	if len(vol) != 2 {
		t.Fatalf("%s is not on a drive letter", abs)
	}
	dir := `\\localhost\` + vol[:1] + `$` + abs[len(vol):]
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("the administrative share is not reachable over loopback (%v); this test needs it", err)
	}
	path := filepath.Join(dir, "prod.escrow")
	if !dirIsRemote(dir) {
		t.Fatalf("%s is not judged to be on a share", dir)
	}
	if err := WriteEscrow(EscrowPlan{Path: path, Passphrase: "pw"}, testRootKey, "prod", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if sid, _, _, protected := soleEntry(t, path); !sid.Equals(ownerRights) || !protected {
		t.Errorf("the artifact on the share grants %s (protected %v), want only OWNER RIGHTS %s", sid, protected, ownerRights)
	}
	if err := verifyWrittenArtifact(path, "pw", testRootKey); err != nil {
		t.Errorf("the published artifact does not reopen through the share: %v", err)
	}
}

// A redirector that creates files but refuses a security descriptor supplied with the
// create (and refuses one set afterwards, as such a redirector does) gets the same
// fallback as a refused restriction: a volume with no access lists warns and writes, a
// path the operator named warns and writes with its directory's access list, and the
// default path refuses and leaves nothing. Where the create call refuses the list but
// the restriction after it is accepted, the artifact ends owner-only but is still
// warned about: it was not owner-only from creation, and a reader that opened it in
// between keeps its handle (TestWindowsEscrowARetainedReaderOutlivesTheRestriction).
func TestWindowsEscrowCreationRefusalFollowsTheFallback(t *testing.T) {
	for _, tc := range []struct {
		name        string
		refusal     windows.Errno
		flagsKnown  bool // false: the volume's flags cannot be read, so the call's refusal is the evidence
		restrictOK  bool // the restriction after the create is accepted
		defaultPath bool
		wantErr     string // "" for a written artifact
		wantWarn    string // the one warning, "" for none
		wantOwner   bool   // the published artifact is owner-only
	}{
		{name: "unsupported at the default path", refusal: windows.ERROR_NOT_SUPPORTED, defaultPath: true,
			wantWarn: "keeps no per-file access lists"},
		{name: "refused at an operator path", refusal: windows.ERROR_ACCESS_DENIED, flagsKnown: true,
			wantWarn: "could not limit the escrow artifact"},
		{name: "refused at the default path", refusal: windows.ERROR_ACCESS_DENIED, flagsKnown: true, defaultPath: true,
			wantErr: "Nothing was written"},
		{name: "refused at creation, accepted after", refusal: windows.ERROR_ACCESS_DENIED, flagsKnown: true,
			restrictOK: true, wantOwner: true, wantWarn: "before it was restricted"},
		// At the default path the create call's refusal is itself the fault to stop on:
		// a restriction accepted afterwards would leave the empty file's first moments
		// governed by the directory's list, which is what creating it owner-only is for.
		{name: "refused at creation at the default path, accepted after", refusal: windows.ERROR_ACCESS_DENIED,
			flagsKnown: true, restrictOK: true, defaultPath: true, wantErr: "Nothing was written"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			origC, origS, origV := createFileWithSA, setNamedSecurityInfo, volumeFlagsOf
			t.Cleanup(func() { createFileWithSA, setNamedSecurityInfo, volumeFlagsOf = origC, origS, origV })
			refusedCreates := 0
			createFileWithSA = func(name *uint16, access, mode uint32, sa *windows.SecurityAttributes,
				disposition, attrs uint32, template windows.Handle) (windows.Handle, error) {
				if sa != nil {
					refusedCreates++
					return windows.InvalidHandle, tc.refusal
				}
				return origC(name, access, mode, sa, disposition, attrs, template)
			}
			if !tc.restrictOK {
				setNamedSecurityInfo = func(string, windows.SE_OBJECT_TYPE, windows.SECURITY_INFORMATION,
					*windows.SID, *windows.SID, *windows.ACL, *windows.ACL) error {
					return tc.refusal
				}
			}
			if !tc.flagsKnown {
				volumeFlagsOf = func(string) (uint32, bool) { return 0, false }
			}
			warnings := collectWarnings(t)

			var path string
			if tc.defaultPath {
				path = testDefaultEscrowPath(t)
			} else {
				path = filepath.Join(t.TempDir(), "prod.escrow")
			}
			err := WriteEscrow(EscrowPlan{Path: path, Passphrase: "pw"}, testRootKey, "prod", time.Now().UTC())
			if refusedCreates == 0 {
				t.Fatal("the create call was never handed a descriptor, so nothing was refused")
			}
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || !strings.Contains(err.Error(), "--escrow-file") {
					t.Fatalf("WriteEscrow = %v, want the default path's refusal (%q, naming --escrow-file)", err, tc.wantErr)
				}
				if left := leftBehind(t, filepath.Dir(path)); len(left) != 0 {
					t.Errorf("a refused write left %q behind", left)
				}
				return
			}
			if err != nil {
				t.Fatalf("WriteEscrow refused: %v", err)
			}
			if err := verifyWrittenArtifact(path, "pw", testRootKey); err != nil {
				t.Fatalf("the artifact written does not open: %v", err)
			}
			switch {
			case tc.wantWarn == "" && len(*warnings) != 0:
				t.Errorf("warnings = %q, want none", *warnings)
			case tc.wantWarn != "" && (len(*warnings) != 1 || !strings.Contains((*warnings)[0], tc.wantWarn) ||
				!strings.Contains((*warnings)[0], path)):
				t.Errorf("warnings = %q, want one naming %s and saying %q", *warnings, path, tc.wantWarn)
			}
			if got := isProtected(t, path); got != tc.wantOwner {
				t.Errorf("the artifact's access list is protected %v, want %v", got, tc.wantOwner)
			}
			if left := leftBehind(t, filepath.Dir(path)); len(left) != 1 {
				t.Errorf("the directory holds %q after the write, want the artifact alone", left)
			}
		})
	}
}

// A share that makes another account the owner of the files it creates (a Samba share
// with `inherit owner = yes`) turns the share's owner-only list against the writer: it
// grants the owner, who is not this account, so the file cannot be opened again. That
// is the custom-path fallback, not a failure: at a path the operator named it is
// written with its directory's access list and a warning, and at the default path it
// is refused with nothing left behind. The denial is stood in for by reopenEscrowTemp;
// on a local drive, the control, the reopen is never asked.
func TestWindowsEscrowShareThatAssignsAnotherOwnerFallsBack(t *testing.T) {
	// anotherOwner makes every descriptor-carrying create grant only a SID this process
	// does not hold, which is what the share's OWNER RIGHTS entry grants when the server
	// made another account the owner. The reopen that detects it is the real one.
	anotherOwner := func(t *testing.T) {
		t.Helper()
		stranger, err := windows.SecurityDescriptorFromString(ownerOnlySDDL(false, strangerSID))
		if err != nil {
			t.Fatal(err)
		}
		sa := &windows.SecurityAttributes{SecurityDescriptor: stranger}
		sa.Length = uint32(unsafe.Sizeof(*sa))
		orig := createFileWithSA
		t.Cleanup(func() { createFileWithSA = orig })
		createFileWithSA = func(name *uint16, access, mode uint32, given *windows.SecurityAttributes,
			disposition, attrs uint32, template windows.Handle) (windows.Handle, error) {
			if given != nil {
				given = sa
			}
			return orig(name, access, mode, given, disposition, attrs, template)
		}
	}
	denyReopen := func(t *testing.T) *int {
		t.Helper()
		orig := reopenEscrowTemp
		t.Cleanup(func() { reopenEscrowTemp = orig })
		calls := 0
		reopenEscrowTemp = func(name string) error {
			calls++
			return &fs.PathError{Op: "open", Path: name, Err: windows.ERROR_ACCESS_DENIED}
		}
		return &calls
	}

	t.Run("an operator path is written with its directory's access list", func(t *testing.T) {
		anotherOwner(t)
		warnings := collectWarnings(t)
		dir := t.TempDir()
		asRemoteDrive(t, dir)
		path := filepath.Join(dir, "prod.escrow")
		if err := WriteEscrow(EscrowPlan{Path: path, Passphrase: "pw"}, testRootKey, "prod", time.Now().UTC()); err != nil {
			t.Fatalf("WriteEscrow refused an operator path on a share that assigns another owner: %v", err)
		}
		if err := verifyWrittenArtifact(path, "pw", testRootKey); err != nil {
			t.Fatalf("the artifact written does not open: %v", err)
		}
		if len(*warnings) != 1 || !strings.Contains((*warnings)[0], "another account the owner") ||
			!strings.Contains((*warnings)[0], path) {
			t.Errorf("warnings = %q, want one naming %s and the owner the share assigned", *warnings, path)
		}
		if isProtected(t, path) {
			t.Error("the artifact carries the owner-only list that would lock its writer out, want its directory's")
		}
		if left := leftBehind(t, dir); len(left) != 1 {
			t.Errorf("the directory holds %q after the write, want the artifact alone", left)
		}
	})

	t.Run("the default path is refused", func(t *testing.T) {
		anotherOwner(t)
		path := testDefaultEscrowPath(t)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		asRemoteDrive(t, filepath.Dir(path))
		err := WriteEscrow(EscrowPlan{Path: path, Passphrase: "pw"}, testRootKey, "prod", time.Now().UTC())
		if err == nil || !strings.Contains(err.Error(), "another account the owner") || !strings.Contains(err.Error(), "--escrow-file") {
			t.Fatalf("WriteEscrow = %v, want the default path's refusal naming the owner and --escrow-file", err)
		}
		if left := leftBehind(t, filepath.Dir(path)); len(left) != 0 {
			t.Errorf("a refused write left %q behind", left)
		}
	})

	// A redirector that ignores the descriptor supplied with the create leaves the file
	// open to its writer until the restriction sets the list, so the lock-out shows
	// only then: it is asked again after the restriction, before anything is written.
	t.Run("a lock-out the restriction causes is caught too", func(t *testing.T) {
		stranger, err := windows.SecurityDescriptorFromString(ownerOnlySDDL(false, strangerSID))
		if err != nil {
			t.Fatal(err)
		}
		strangerACL, _, err := stranger.DACL()
		if err != nil {
			t.Fatal(err)
		}
		origS := setNamedSecurityInfo
		t.Cleanup(func() { setNamedSecurityInfo = origS })
		restricted := false
		setNamedSecurityInfo = func(name string, ot windows.SE_OBJECT_TYPE, si windows.SECURITY_INFORMATION,
			owner, group *windows.SID, _ *windows.ACL, sacl *windows.ACL) error {
			restricted = true
			return origS(name, ot, si, owner, group, strangerACL, sacl)
		}
		warnings := collectWarnings(t)
		dir := t.TempDir()
		asRemoteDrive(t, dir)
		path := filepath.Join(dir, "prod.escrow")
		if err := WriteEscrow(EscrowPlan{Path: path, Passphrase: "pw"}, testRootKey, "prod", time.Now().UTC()); err != nil {
			t.Fatalf("WriteEscrow refused: %v", err)
		}
		if !restricted {
			t.Fatal("the restriction never ran, so nothing was checked after it")
		}
		if len(*warnings) != 1 || !strings.Contains((*warnings)[0], "another account the owner") {
			t.Errorf("warnings = %q, want the one about the owner the share assigned", *warnings)
		}
		if isProtected(t, path) {
			t.Error("the artifact carries the owner-only list that would lock its writer out, want its directory's")
		}
	})

	t.Run("a local drive never asks", func(t *testing.T) {
		calls := denyReopen(t)
		path := filepath.Join(t.TempDir(), "prod.escrow")
		if err := WriteEscrow(EscrowPlan{Path: path, Passphrase: "pw"}, testRootKey, "prod", time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		if *calls != 0 {
			t.Errorf("the reopen was asked %d times on a local drive, want never", *calls)
		}
		if !isProtected(t, path) {
			t.Error("the artifact on a local drive is not owner-only")
		}
	})
}

// strangerSID is a SID this process does not hold: an access list granting only it is
// one that admits another account and not this one.
const strangerSID = "S-1-5-21-1111111111-2222222222-3333333333-1001"

// openPlain opens path for reading with a plain CreateFile and the share mode given:
// the open a reader in another process makes, which the access list governs.
func openPlain(t *testing.T, path string, share uint32) (windows.Handle, error) {
	t.Helper()
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	return windows.CreateFile(p, windows.GENERIC_READ, share, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
}

// The reopen WriteEscrow asks on a share is decided by the file's access list and
// nothing else: refused for a file granting only another account, admitted for one
// granting its owner. os.Open would add FILE_FLAG_BACKUP_SEMANTICS, which a token with
// the backup privilege reads past (CI's elevated runner did, in the descriptor test's
// control), and the check would then admit the writer to a file it is locked out of.
func TestWindowsEscrowReopenCheckHonoursTheAccessList(t *testing.T) {
	dir := t.TempDir()
	locked := filepath.Join(dir, "locked")
	writeWithDescriptor(t, locked, ownerOnlySDDL(false, strangerSID))
	if err := reopenForAccessCheck(locked); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("the reopen check on a file granting only another account = %v, want a permission error", err)
	}
	owned := filepath.Join(dir, "owned")
	writeWithDescriptor(t, owned, ownerOnlySDDL(true, strangerSID))
	if err := reopenForAccessCheck(owned); err != nil {
		t.Errorf("the reopen check on a file granting its owner = %v, want it admitted", err)
	}
}

// Why a list applied after creation is warned about even when it is applied: a handle
// opened before it keeps reading. A reader opens the temporary file between its plain
// creation (the create call refused the owner-only list) and the restriction, and
// after WriteEscrow it still reads the whole artifact, even once the published file's
// list admits nobody and a fresh open is refused.
func TestWindowsEscrowARetainedReaderOutlivesTheRestriction(t *testing.T) {
	origC, origR := createFileWithSA, restrictToOwner
	t.Cleanup(func() { createFileWithSA, restrictToOwner = origC, origR })
	createFileWithSA = func(name *uint16, access, mode uint32, sa *windows.SecurityAttributes,
		disposition, attrs uint32, template windows.Handle) (windows.Handle, error) {
		if sa != nil {
			return windows.InvalidHandle, windows.ERROR_ACCESS_DENIED
		}
		return origC(name, access, mode, sa, disposition, attrs, template)
	}
	var reader windows.Handle = windows.InvalidHandle
	t.Cleanup(func() {
		if reader != windows.InvalidHandle {
			windows.CloseHandle(reader)
		}
	})
	restrictToOwner = func(p string) error {
		h, err := openPlain(t, p, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE)
		if err != nil {
			t.Errorf("the reader could not open the temporary file before its restriction: %v", err)
		} else {
			reader = h
		}
		return origR(p)
	}
	warnings := collectWarnings(t)
	path := filepath.Join(t.TempDir(), "prod.escrow")
	if err := WriteEscrow(EscrowPlan{Path: path, Passphrase: "pw"}, testRootKey, "prod", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if reader == windows.InvalidHandle {
		t.Fatal("no reader was opened, so nothing was shown")
	}
	if len(*warnings) != 1 || !strings.Contains((*warnings)[0], "before it was restricted") {
		t.Errorf("warnings = %q, want the one saying a reader could have opened it before it was restricted", *warnings)
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Close the published file to everyone, then read through the retained handle.
	none, err := windows.SecurityDescriptorFromString("D:P")
	if err != nil {
		t.Fatal(err)
	}
	empty, _, _ := none.DACL()
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, empty, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		open, _ := windows.SecurityDescriptorFromString("D:(A;;FA;;;WD)")
		dacl, _, _ := open.DACL()
		windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
	})
	if h, err := openPlain(t, path, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE); err == nil {
		windows.CloseHandle(h)
		t.Fatal("control: a fresh open of a file whose list admits nobody succeeded, so it proves nothing about the handle")
	}
	got := make([]byte, len(want)+1)
	var n uint32
	if err := windows.ReadFile(reader, got, &n, nil); err != nil {
		t.Fatalf("the retained handle no longer reads: %v", err)
	}
	if string(got[:n]) != string(want) {
		t.Errorf("the retained handle read %d bytes, want the %d-byte artifact", n, len(want))
	}
}

// A temporary file another process holds open without FILE_SHARE_DELETE cannot be
// removed, and it is a second copy of the artifact, so it is reported by name: a
// warning at a path the operator named, an error at the default path. While it is
// being written the creating handle's DELETE access keeps such a reader out, so the
// holder opens it once it is closed, between the verify and the publish, and keeps it
// across the publish and the cleanup.
func TestWindowsEscrowATempFileHeldOpenIsReported(t *testing.T) {
	hold := func(t *testing.T, dir string) *string {
		t.Helper()
		t.Cleanup(func() { escrowBeforePublish = nil })
		var held string
		escrowBeforePublish = func() {
			temps, err := filepath.Glob(filepath.Join(dir, ".escrow-*.tmp"))
			if err != nil || len(temps) != 1 {
				t.Errorf("want one temporary file in %s before the publish, found %q (%v)", dir, temps, err)
				return
			}
			h, err := openPlain(t, temps[0], windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE)
			if err != nil {
				t.Errorf("could not hold the temporary file: %v", err)
				return
			}
			held = temps[0]
			t.Cleanup(func() { windows.CloseHandle(h) })
		}
		return &held
	}

	t.Run("an operator path warns", func(t *testing.T) {
		warnings := collectWarnings(t)
		dir := t.TempDir()
		held := hold(t, dir)
		path := filepath.Join(dir, "prod.escrow")
		if err := WriteEscrow(EscrowPlan{Path: path, Passphrase: "pw"}, testRootKey, "prod", time.Now().UTC()); err != nil {
			t.Fatalf("WriteEscrow = %v, want the artifact written and the leftover warned about", err)
		}
		if *held == "" {
			t.Fatal("nothing held the temporary file, so nothing was shown")
		}
		if len(*warnings) != 1 || !strings.Contains((*warnings)[0], *held) || !strings.Contains((*warnings)[0], "could not be removed") {
			t.Errorf("warnings = %q, want one naming the leftover %s", *warnings, *held)
		}
		if err := verifyWrittenArtifact(path, "pw", testRootKey); err != nil {
			t.Errorf("the published artifact does not open: %v", err)
		}
	})

	t.Run("the default path fails", func(t *testing.T) {
		path := testDefaultEscrowPath(t)
		held := hold(t, filepath.Dir(path))
		err := WriteEscrow(EscrowPlan{Path: path, Passphrase: "pw"}, testRootKey, "prod", time.Now().UTC())
		if *held == "" {
			t.Fatal("nothing held the temporary file, so nothing was shown")
		}
		if err == nil || !strings.Contains(err.Error(), *held) || !strings.Contains(err.Error(), "could not be removed") {
			t.Errorf("WriteEscrow = %v, want an error naming the leftover %s", err, *held)
		}
	})
}

// denyDeleteChild gives dir an access list that lets this account do everything in it
// EXCEPT delete a child by name (FILE_DELETE_CHILD), as a share that grants create and
// write but not delete does, and restores an open list when the test ends so that its
// temporary directory can be removed.
func denyDeleteChild(t *testing.T, dir string) {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	// 0x40 is FILE_DELETE_CHILD; the SDDL abbreviation "DC" reads as a different right here.
	sid := user.User.Sid.String()
	sd, err := windows.SecurityDescriptorFromString("D:P(D;;0x40;;;" + sid + ")(A;;FA;;;" + sid + ")")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		open, _ := windows.SecurityDescriptorFromString("D:(A;;FA;;;WD)")
		d, _, _ := open.DACL()
		windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, d, nil)
	})
}

// withoutBypassPrivileges disables, for the rest of the test, the privileges that let an
// account past an access list: an elevated administrator's token carries SeRestore and
// SeBackup, which the file system honours for a plain delete when they are enabled, so
// a locked-out file would still be deleted by name and the test would prove nothing. A
// privilege can always be disabled by its holder, and is enabled again afterwards.
func withoutBypassPrivileges(t *testing.T) {
	t.Helper()
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &tok); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tok.Close() })
	for _, name := range []string{"SeRestorePrivilege", "SeBackupPrivilege", "SeTakeOwnershipPrivilege", "SeSecurityPrivilege"} {
		var luid windows.LUID
		if err := windows.LookupPrivilegeValue(nil, windows.StringToUTF16Ptr(name), &luid); err != nil {
			t.Fatal(err)
		}
		off := windows.Tokenprivileges{PrivilegeCount: 1}
		off.Privileges[0] = windows.LUIDAndAttributes{Luid: luid}
		var prev windows.Tokenprivileges
		var n uint32
		// ERROR_NOT_ALL_ASSIGNED means the token never held it, which is the goal.
		err := windows.AdjustTokenPrivileges(tok, false, &off, uint32(unsafe.Sizeof(prev)), &prev, &n)
		if err != nil && !errors.Is(err, windows.ERROR_NOT_ALL_ASSIGNED) {
			t.Fatalf("disabling %s: %v", name, err)
		}
		if prev.PrivilegeCount > 0 {
			t.Cleanup(func() { windows.AdjustTokenPrivileges(tok, false, &prev, 0, nil, nil) })
		}
	}
}

var lookupPrivilegeName = windows.NewLazySystemDLL("advapi32.dll").NewProc("LookupPrivilegeNameW")

// enabledPrivileges names what the process token holds enabled, for a failure message.
func enabledPrivileges() string {
	tok := windows.GetCurrentProcessToken()
	var n uint32
	windows.GetTokenInformation(tok, windows.TokenPrivileges, nil, 0, &n)
	if n == 0 {
		return "unknown"
	}
	buf := make([]byte, n)
	if err := windows.GetTokenInformation(tok, windows.TokenPrivileges, &buf[0], n, &n); err != nil {
		return "unknown: " + err.Error()
	}
	tp := (*windows.Tokenprivileges)(unsafe.Pointer(&buf[0]))
	privs := unsafe.Slice(&tp.Privileges[0], tp.PrivilegeCount)
	var on []string
	for _, p := range privs {
		if p.Attributes&windows.SE_PRIVILEGE_ENABLED == 0 {
			continue
		}
		var size uint32 = 128
		name := make([]uint16, size)
		if r, _, _ := lookupPrivilegeName.Call(0, uintptr(unsafe.Pointer(&p.Luid)),
			uintptr(unsafe.Pointer(&name[0])), uintptr(unsafe.Pointer(&size))); r != 0 {
			on = append(on, windows.UTF16ToString(name))
		}
	}
	return strings.Join(on, ",")
}

// A temporary file this account is locked out of is removed through the handle that
// created it, which holds DELETE from its creation. The other cleanup tests keep the
// file in a directory that lets the account delete by name, so a creation access
// without DELETE would still be cleaned up there and nothing would notice. Here the
// directory permits creation and denies FILE_DELETE_CHILD, so only the handle's own
// DELETE can remove the file.
func TestWindowsEscrowLockedOutTempFileIsRemovedWithoutDeleteChild(t *testing.T) {
	path := testDefaultEscrowPath(t)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	denyDeleteChild(t, dir)
	withoutBypassPrivileges(t)

	// Control: a file locked out the same way (its list grants only a stranger) cannot
	// be deleted by name in this directory once its handle is closed, so a pass below
	// is the creating handle's doing and not a delete by name.
	stranger, err := windows.SecurityDescriptorFromString(ownerOnlySDDL(false, strangerSID))
	if err != nil {
		t.Fatal(err)
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: stranger}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	control := filepath.Join(dir, "control.tmp")
	cp, err := windows.UTF16PtrFromString(control)
	if err != nil {
		t.Fatal(err)
	}
	h, err := createFileWithSA(cp, windows.GENERIC_READ|windows.GENERIC_WRITE|windows.DELETE, windows.FILE_SHARE_READ,
		sa, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatalf("control: the directory refused the creation it must permit: %v", err)
	}
	if err := windows.CloseHandle(h); err != nil {
		t.Fatal(err)
	}
	// The directory's list is opened again when the test ends, which lets the control
	// file be removed with the directory.
	if err := os.Remove(control); err == nil {
		elevated := windows.GetCurrentProcessToken().IsElevated()
		t.Fatalf("control: a file locked out of this account was deleted by name in a directory that denies delete-child, so the test below cannot tell the handle's DELETE from a delete by name (elevated=%v, privileges enabled: %s)", elevated, enabledPrivileges())
	} else if !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("control: deleting by name failed with %v, want access denied", err)
	}

	// A share that makes another account the owner: every owner-only create grants only
	// the stranger, and the real reopen finds the account locked out.
	orig := createFileWithSA
	t.Cleanup(func() { createFileWithSA = orig })
	createFileWithSA = func(name *uint16, access, mode uint32, given *windows.SecurityAttributes,
		disposition, attrs uint32, template windows.Handle) (windows.Handle, error) {
		if given != nil {
			given = sa
		}
		return orig(name, access, mode, given, disposition, attrs, template)
	}
	asRemoteDrive(t, dir)
	err = WriteEscrow(EscrowPlan{Path: path, Passphrase: "pw"}, testRootKey, "prod", time.Now().UTC())
	if err == nil || !strings.Contains(err.Error(), "another account the owner") {
		t.Fatalf("WriteEscrow = %v, want the default path's refusal naming the owner", err)
	}
	if strings.Contains(err.Error(), "and removing") {
		t.Errorf("the lock-out cleanup reported a failed removal: %v", err)
	}
	var left []string
	for _, n := range leftBehind(t, dir) {
		if n != filepath.Base(control) {
			left = append(left, n)
		}
	}
	if len(left) != 0 {
		t.Errorf("a refused write left %q behind in a directory that denies delete-child", left)
	}
}
