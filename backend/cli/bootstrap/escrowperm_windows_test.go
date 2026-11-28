// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build windows

package bootstrap

import (
	"path/filepath"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The artifact's access list must be protected from inheritance and grant only the
// user who wrote it: a temporary directory, like a custom --escrow-file directory,
// hands its own entries down otherwise.
func TestEscrowArtifactAccessListIsOwnerOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prod.escrow")
	if err := WriteEscrow(EscrowPlan{Path: path, Passphrase: "pw"}, testRootKey, "prod", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	control, _, err := sd.Control()
	if err != nil {
		t.Fatal(err)
	}
	if control&windows.SE_DACL_PROTECTED == 0 {
		t.Error("the artifact's access list still inherits from its directory")
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		t.Fatalf("reading the artifact's access list: %v", err)
	}
	if dacl.AceCount != 1 {
		t.Fatalf("the artifact's access list has %d entries, want exactly one", dacl.AceCount)
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(dacl, 0, &ace); err != nil {
		t.Fatal(err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
	if !sid.Equals(user.User.Sid) {
		t.Errorf("the one entry grants %s, want the current user %s", sid, user.User.Sid)
	}
}

// The temporary directory is on a volume that keeps access lists, so the flags must be
// readable there and say so; otherwise every Windows write would take the warning path.
func TestATempDirectoryVolumeKeepsAccessLists(t *testing.T) {
	flags, ok := volumeFlags(t.TempDir())
	if !ok {
		t.Fatal("could not read the flags of the temporary directory's volume")
	}
	if volumeKeepsNoAccessLists(flags) {
		t.Errorf("the temporary directory's volume reports no access lists (flags %#x)", flags)
	}
}
