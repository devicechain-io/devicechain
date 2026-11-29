// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build windows

package bootstrap

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

// passphraseFileExposure does not judge a passphrase file on Windows. Its mode bits
// say nothing about who can read it there (Go reports 0666 or 0444 for every file),
// and the access list that does say it is inherited from wherever the operator put
// the file, so this has nothing reliable to warn on. Keep the file under your own
// profile directory, which only your account can read by default.
func passphraseFileExposure(string, fs.FileInfo) string { return "" }

// restrictFileToOwner replaces the access list of the file at path with one that grants
// its owner, and nobody else, full access, and stops it inheriting anything from its
// directory: the current user on a local volume, the account the server made the
// file's owner on a network share (ownerOnlySDDL says why those differ).
//
// 🔴 WITHOUT THIS THE MODE WriteEscrow SETS DOES NOTHING HERE. os.Chmod on Windows
// toggles only the read-only attribute, so an artifact written to a custom
// --escrow-file inherits its directory's access list: in a shared directory, every
// account that can read the directory can read the artifact and guess at its
// passphrase offline. It is called on the temporary file BEFORE anything is written
// to it, and the published artifact is that same file (a hard link, or a rename on
// the same volume), so it carries this access list from the first byte.
//
// A volume that keeps no per-file access lists (FAT, exFAT, some network drives)
// has nothing to set, and is answered with errNoAccessLists rather than a failure:
// asked of its flags first when they can be read, and recognised by the call's own
// refusal when they cannot.
func restrictFileToOwner(path string) error {
	flags, flagsKnown := volumeFlags(path)
	if flagsKnown && volumeKeepsNoAccessLists(flags) {
		return fmt.Errorf("%w: %s", errNoAccessLists, path)
	}
	sd, err := ownerOnlyDescriptor(filepath.Dir(path))
	if err != nil {
		return err
	}
	acl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("building an owner-only access list: %w", err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, acl, nil); err != nil {
		if !flagsKnown && accessListCallUnsupported(err) {
			return fmt.Errorf("%w: %s (%v)", errNoAccessLists, path, err)
		}
		return fmt.Errorf("setting an owner-only access list on %s: %w", path, err)
	}
	return nil
}

// fileAllAccess is FILE_ALL_ACCESS, which golang.org/x/sys/windows does not define:
// every specific right on a file plus the standard ones, and what the "FA" right in
// ownerOnlySDDL stores on the file. It is what a reader of the artifact's access list
// (TestEscrowArtifactAccessListIsOwnerOnly) must find granted.
const fileAllAccess windows.ACCESS_MASK = windows.STANDARD_RIGHTS_REQUIRED | windows.SYNCHRONIZE | 0x1FF

// volumeFlags returns the GetVolumeInformation flags of the volume holding path, and
// whether they could be read at all.
func volumeFlags(path string) (flags uint32, ok bool) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return 0, false
	}
	p, err := windows.UTF16PtrFromString(abs)
	if err != nil {
		return 0, false
	}
	var root [1024]uint16 // a mount-folder root can be longer than MAX_PATH
	if err := windows.GetVolumePathName(p, &root[0], uint32(len(root))); err != nil {
		return 0, false
	}
	if err := windows.GetVolumeInformation(&root[0], nil, 0, nil, nil, &flags, nil, 0); err != nil {
		return 0, false
	}
	return flags, true
}

// The mirrored constants in escrowperm.go must be the Windows ones: each array below
// has length zero only when its pair is equal, so a difference does not compile.
var (
	_ [winFilePersistentACLs ^ windows.FILE_PERSISTENT_ACLS]struct{}          = [0]struct{}{}
	_ [winErrorInvalidFunc ^ uintptr(windows.ERROR_INVALID_FUNCTION)]struct{} = [0]struct{}{}
	_ [winErrorNotSupported ^ uintptr(windows.ERROR_NOT_SUPPORTED)]struct{}   = [0]struct{}{}
	_ [winDriveRemote ^ windows.DRIVE_REMOTE]struct{}                         = [0]struct{}{}
)

// ownerOnlyDescriptor is the owner-only security descriptor for a file created in dir:
// ownerOnlySDDL, for a share when dir is on one. The directory is resolved through any
// link first, so a local directory that is a link to a share is judged by the share.
func ownerOnlyDescriptor(dir string) (*windows.SECURITY_DESCRIPTOR, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("reading the current user: %w", err)
	}
	sd, err := windows.SecurityDescriptorFromString(ownerOnlySDDL(dirIsRemote(dir), user.User.Sid.String()))
	if err != nil {
		return nil, fmt.Errorf("building an owner-only security descriptor: %w", err)
	}
	return sd, nil
}

// dirIsRemote says whether dir is on a network share (escrowPathIsRemote), after
// resolving it through any link.
//
// The path as given is judged first, so a UNC path is known for one without asking the
// network anything.
func dirIsRemote(dir string) bool {
	if abs, err := filepath.Abs(dir); err == nil && escrowPathIsRemote(abs, driveTypeOf) {
		return true
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	abs, err := filepath.Abs(resolved)
	if err != nil {
		return false
	}
	return escrowPathIsRemote(abs, driveTypeOf)
}

// driveTypeOf is GetDriveType for a drive root such as "Z:\".
func driveTypeOf(root string) uint32 {
	p, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return windows.DRIVE_UNKNOWN
	}
	return windows.GetDriveType(p)
}

// createEscrowTemp creates the temporary file the artifact is written to with an
// owner-only, non-inheriting access list supplied at creation. os.CreateTemp would
// give the new file its directory's inherited access list, and narrowing it afterwards
// leaves a window in which another account can open the empty file and keep a handle,
// which a later change to the access list does not revoke. The access list is applied
// by the create call itself, so no handle exists that it did not govern.
func createEscrowTemp(dir string) (*os.File, error) {
	sd, err := ownerOnlyDescriptor(dir)
	if err != nil {
		return nil, err
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	for try := 0; try < 100; try++ {
		var rnd [8]byte
		if _, err := rand.Read(rnd[:]); err != nil {
			return nil, err
		}
		name := filepath.Join(dir, ".escrow-"+hex.EncodeToString(rnd[:])+".tmp")
		p, err := windows.UTF16PtrFromString(name)
		if err != nil {
			return nil, err
		}
		h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE,
			windows.FILE_SHARE_READ, sa, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
		if err == nil {
			return os.NewFile(uintptr(h), name), nil
		}
		if !errors.Is(err, windows.ERROR_FILE_EXISTS) && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			return nil, &fs.PathError{Op: "createfile", Path: name, Err: err}
		}
	}
	return nil, fmt.Errorf("could not find an unused temporary name in %s", dir)
}
