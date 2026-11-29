// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build windows

package bootstrap

import (
	"os"
	"path/filepath"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The artifact's access list must grant the user who wrote it, and nobody else, and
// carry nothing inherited from its directory. The directory here is given an
// inheritable entry for Everyone first, as a shared --escrow-file directory has, and
// a plain file created beside the artifact is the negative control: it must show that
// entry, inherited, or the check on the artifact proves nothing.
//
// It goes through WriteEscrow, the caller, so the access list read back is the one on
// the PUBLISHED artifact, after the write, the verify and the publish, not only on the
// temporary file restrictFileToOwner was handed.
func TestWindowsEscrowArtifactAccessListIsOwnerOnly(t *testing.T) {
	dir := t.TempDir()
	everyone, err := windows.CreateWellKnownSid(windows.WinWorldSid)
	if err != nil {
		t.Fatal(err)
	}
	grantInheritableRead(t, dir, everyone)

	control := filepath.Join(dir, "control.txt")
	if err := os.WriteFile(control, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !hasInheritedEntryFor(t, control, everyone) {
		t.Fatal("negative control: a plain file in the directory does not inherit its Everyone entry, " +
			"so the directory does not exercise what the artifact's access list must not have")
	}

	path := filepath.Join(dir, "prod.escrow")
	if err := WriteEscrow(EscrowPlan{Path: path, Passphrase: "pw"}, testRootKey, "prod", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	ctl, _, err := sd.Control()
	if err != nil {
		t.Fatal(err)
	}
	if ctl&windows.SE_DACL_PROTECTED == 0 {
		t.Error("the artifact's access list still inherits from its directory")
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		t.Fatalf("reading the artifact's access list: %v", err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	if dacl.AceCount != 1 {
		for i := 0; i < int(dacl.AceCount); i++ {
			var ace *windows.ACCESS_ALLOWED_ACE
			if windows.GetAce(dacl, uint32(i), &ace) == nil {
				t.Logf("entry %d: type %d flags %#x mask %#x sid %s", i, ace.Header.AceType,
					ace.Header.AceFlags, ace.Mask, (*windows.SID)(unsafe.Pointer(&ace.SidStart)))
			}
		}
		t.Fatalf("the artifact's access list has %d entries, want exactly one", dacl.AceCount)
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(dacl, 0, &ace); err != nil {
		t.Fatal(err)
	}
	if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
		t.Errorf("the one entry is of type %d, want an allow entry", ace.Header.AceType)
	}
	if ace.Header.AceFlags != 0 {
		t.Errorf("the one entry carries flags %#x, want none (not inherited, not inheritable)", ace.Header.AceFlags)
	}
	if ace.Mask != fileAllAccess {
		t.Errorf("the one entry grants %#x, want full access %#x", ace.Mask, fileAllAccess)
	}
	sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
	if !sid.Equals(user.User.Sid) {
		t.Errorf("the one entry grants %s, want the current user %s", sid, user.User.Sid)
	}
	// The publish leaves only the artifact and the control: no temporary file, which
	// would have carried the same key under a second name.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Errorf("the directory holds %d entries after the write, want the artifact and the control", len(entries))
	}
}

// grantInheritableRead adds an entry to dir's access list that grants sid read access
// and is inherited by every file created in it.
func grantInheritableRead(t *testing.T, dir string, sid *windows.SID) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	old, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.FILE_GENERIC_READ,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_WELL_KNOWN_GROUP,
			TrusteeValue: windows.TrusteeValueFromSID(sid),
		},
	}}, old)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION,
		nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
}

// hasInheritedEntryFor says whether the access list of the file at path holds an
// inherited entry for sid.
func hasInheritedEntryFor(t *testing.T, path string, sid *windows.SID) bool {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		t.Fatalf("reading the access list of %s: %v", path, err)
	}
	for i := 0; i < int(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, uint32(i), &ace); err != nil {
			t.Fatal(err)
		}
		if ace.Header.AceFlags&windows.INHERITED_ACE != 0 && (*windows.SID)(unsafe.Pointer(&ace.SidStart)).Equals(sid) {
			return true
		}
	}
	return false
}

// The temporary directory is on a volume that keeps access lists, so the flags must be
// readable there and say so; otherwise every Windows write would take the warning path.
func TestWindowsEscrowTempDirectoryVolumeKeepsAccessLists(t *testing.T) {
	flags, ok := volumeFlags(t.TempDir())
	if !ok {
		t.Fatal("could not read the flags of the temporary directory's volume")
	}
	if volumeKeepsNoAccessLists(flags) {
		t.Errorf("the temporary directory's volume reports no access lists (flags %#x)", flags)
	}
}

// The temporary file must already carry the owner-only, non-inheriting access list at
// the instant restrictToOwner is first handed it: narrowing it only afterwards leaves a
// window in which another account could open the empty file and keep the handle. The
// restriction is replaced by a probe that reads the access list as it stands THEN, in a
// directory that grants Everyone an inheritable entry.
func TestWindowsEscrowTempFileIsOwnerOnlyFromCreation(t *testing.T) {
	dir := t.TempDir()
	everyone, err := windows.CreateWellKnownSid(windows.WinWorldSid)
	if err != nil {
		t.Fatal(err)
	}
	grantInheritableRead(t, dir, everyone)

	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	orig := restrictToOwner
	t.Cleanup(func() { restrictToOwner = orig })
	probed := false
	restrictToOwner = func(p string) error {
		probed = true
		sd, err := windows.GetNamedSecurityInfo(p, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Errorf("reading the temporary file's access list: %v", err)
			return nil
		}
		ctl, _, _ := sd.Control()
		if ctl&windows.SE_DACL_PROTECTED == 0 {
			t.Error("the temporary file inherits its directory's access list before it is restricted")
		}
		dacl, _, err := sd.DACL()
		if err != nil || dacl == nil || dacl.AceCount != 1 {
			t.Errorf("the temporary file's access list is not a single entry before it is restricted (err %v)", err)
			return nil
		}
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, 0, &ace); err != nil {
			t.Error(err)
			return nil
		}
		if sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart)); !sid.Equals(user.User.Sid) {
			t.Errorf("the temporary file's one entry grants %s, want the current user", sid)
		}
		return nil
	}
	path := filepath.Join(dir, "prod.escrow")
	if err := WriteEscrow(EscrowPlan{Path: path, Passphrase: "pw"}, testRootKey, "prod", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if !probed {
		t.Fatal("restrictToOwner was never called, so nothing was checked")
	}
}

// A directory named by a UNC path gets the share's descriptor: one protected entry for
// OWNER RIGHTS, none for the process user, whose SID the server need not hold. The
// share does not exist and is never contacted: a UNC path is known from its spelling.
// The local temporary directory is the control, and must get the process user's SID.
func TestWindowsEscrowDescriptorOnAShareGrantsTheOwnerRights(t *testing.T) {
	ownerRights, err := windows.CreateWellKnownSid(windows.WinCreatorOwnerRightsSid)
	if err != nil {
		t.Fatal(err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		dir  string
		want *windows.SID
	}{
		{`\\dcctl-test-no-such-host.invalid\backup`, ownerRights},
		{t.TempDir(), user.User.Sid},
	} {
		sd, err := ownerOnlyDescriptor(tc.dir)
		if err != nil {
			t.Fatalf("%s: %v", tc.dir, err)
		}
		dacl, _, err := sd.DACL()
		if err != nil || dacl == nil || dacl.AceCount != 1 {
			t.Fatalf("%s: the descriptor's access list is not one entry (err %v)", tc.dir, err)
		}
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, 0, &ace); err != nil {
			t.Fatal(err)
		}
		if sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart)); !sid.Equals(tc.want) {
			t.Errorf("%s: the one entry grants %s, want %s", tc.dir, sid, tc.want)
		}
	}
}

// What the share's descriptor is for, shown on a local volume where it can be: a file
// created with it is readable after its create handle closes by the account that owns
// it, whatever that account's SID. The control is a descriptor whose one entry names a
// SID this process does not hold, as the process user's SID is to a server that
// authorised another account: that file must NOT reopen, or the test cannot tell a
// descriptor that follows the owner from one that names an account.
func TestWindowsEscrowShareDescriptorReopensForTheOwner(t *testing.T) {
	dir := t.TempDir()
	stranger := "S-1-5-21-1111111111-2222222222-3333333333-1001"
	if err := writeWithDescriptor(t, filepath.Join(dir, "control"), ownerOnlySDDL(false, stranger)); err == nil {
		t.Fatal("negative control: a file granting only a SID this process does not hold reopened, " +
			"so reopening proves nothing about whose entry the descriptor carries")
	}
	if err := writeWithDescriptor(t, filepath.Join(dir, "artifact"), ownerOnlySDDL(true, stranger)); err != nil {
		t.Errorf("a file created with the share's descriptor did not reopen for its owner: %v", err)
	}
}

// writeWithDescriptor creates name with the descriptor sddl, writes to it through the
// create handle, closes it, and returns the error of reading it back. It then opens the
// file's access list back up so the test's directory can be removed.
func writeWithDescriptor(t *testing.T, name, sddl string) error {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		t.Fatal(err)
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, sa,
		windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	f := os.NewFile(uintptr(h), name)
	if _, err := f.Write([]byte("sealed")); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// The owner keeps the right to change the access list (WRITE_DAC) either way.
		open, err := windows.SecurityDescriptorFromString("D:(A;;FA;;;WD)")
		if err != nil {
			t.Error(err)
			return
		}
		dacl, _, _ := open.DACL()
		if err := windows.SetNamedSecurityInfo(name, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION,
			nil, nil, dacl, nil); err != nil {
			t.Errorf("opening %s back up for removal: %v", name, err)
		}
	})
	// Read back with a plain CreateFile, not os.ReadFile: Go opens a file for reading
	// with FILE_FLAG_BACKUP_SEMANTICS (so a directory opens too), and a token holding
	// the backup privilege, as an elevated CI runner's does, then reads past the access
	// list, which would make the control below reopen whatever it grants.
	h, err = windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil,
		windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return err
	}
	return windows.CloseHandle(h)
}
