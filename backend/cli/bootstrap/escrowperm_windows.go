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
	flags, flagsKnown := volumeFlagsOf(path)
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
	if err := setNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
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
// (TestWindowsEscrowArtifactAccessListIsOwnerOnly) must find granted.
const fileAllAccess windows.ACCESS_MASK = windows.STANDARD_RIGHTS_REQUIRED | windows.SYNCHRONIZE | 0x1FF

// The calls below that ask Windows about, or act on, the volume and its files, as
// variables so a test can stand in for a volume or a redirector this machine does not
// have: a drive mapped to a share, one whose flags cannot be read, one that refuses an
// access list. Everything that decides what to do with their answers is still the
// production code.
var (
	volumeFlagsOf        = volumeFlags
	driveTypeProbe       = driveTypeOf
	createFileWithSA     = windows.CreateFile
	setNamedSecurityInfo = windows.SetNamedSecurityInfo
)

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
	if abs, err := filepath.Abs(dir); err == nil && escrowPathIsRemote(abs, driveTypeProbe) {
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
	return escrowPathIsRemote(abs, driveTypeProbe)
}

// reopenForAccessCheck opens the file at name for reading and closes it, with a plain
// CreateFile that the file's access list decides.
//
// 🔴 NOT os.Open. Go opens a file for reading with FILE_FLAG_BACKUP_SEMANTICS (so a
// directory opens too), and a token with the backup privilege enabled, as an elevated
// administrator's or a backup service's can be, then reads past the access list. The
// check would say the writer is admitted by a list that grants only another owner,
// and the artifact would be written into a file its writer cannot open again. The
// share mode admits the create handle, which is open for writing.
func reopenForAccessCheck(name string) error {
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return &fs.PathError{Op: "open", Path: name, Err: err}
	}
	return windows.CloseHandle(h)
}

// discardEscrowTemp removes the temporary file f through its own handle, which holds
// DELETE from its creation (createEscrowTemp), and closes it. By name the delete could
// be refused by the very access list that made the file useless.
func discardEscrowTemp(f *os.File) error {
	info := struct{ DeleteFile uint8 }{1} // FILE_DISPOSITION_INFO
	err := windows.SetFileInformationByHandle(windows.Handle(f.Fd()), windows.FileDispositionInfo,
		(*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// escrowDirIsRemote is dirIsRemote, for writeEscrowTemp to ask whether the owner-only
// list it sets can lock this process out (errShareLocksOutWriter).
func escrowDirIsRemote(dir string) bool { return dirIsRemote(dir) }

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
//
// A create call that refuses the descriptor is told apart from one that refuses the
// file: the same name is created again without it. If that works, the descriptor was
// what was refused, and the file is returned WITHOUT the owner-only list together with
// refused, which says why (errNoAccessLists when the volume keeps none), for
// WriteEscrow's fallback policy to decide on, as it decides on a failed restriction. If
// it does not, the first error is the failure.
func createEscrowTemp(dir string) (f *os.File, refused error, err error) {
	sd, err := ownerOnlyDescriptor(dir)
	if err != nil {
		return nil, nil, err
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	// DELETE as well, granted to the creator whatever the list says: a file the list
	// turns out to lock this account out of (errShareLocksOutWriter) is then removed
	// through this handle (discardEscrowTemp), where a later delete by name would be
	// refused by that same list and leave it behind.
	const access = windows.GENERIC_READ | windows.GENERIC_WRITE | windows.DELETE
	for try := 0; try < 100; try++ {
		var rnd [8]byte
		if _, err := rand.Read(rnd[:]); err != nil {
			return nil, nil, err
		}
		name := filepath.Join(dir, ".escrow-"+hex.EncodeToString(rnd[:])+".tmp")
		p, err := windows.UTF16PtrFromString(name)
		if err != nil {
			return nil, nil, err
		}
		h, err := createFileWithSA(p, access, windows.FILE_SHARE_READ, sa, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
		if err == nil {
			return os.NewFile(uintptr(h), name), nil, nil
		}
		if errors.Is(err, windows.ERROR_FILE_EXISTS) || errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			continue
		}
		h, plainErr := createFileWithSA(p, access, windows.FILE_SHARE_READ, nil, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
		if plainErr != nil {
			return nil, nil, &fs.PathError{Op: "createfile", Path: name, Err: err}
		}
		flags, flagsKnown := volumeFlagsOf(dir)
		if (flagsKnown && volumeKeepsNoAccessLists(flags)) || (!flagsKnown && accessListCallUnsupported(err)) {
			refused = fmt.Errorf("%w: %s (%v)", errNoAccessLists, name, err)
		} else {
			refused = fmt.Errorf("creating %s with an owner-only access list: %w", name, err)
		}
		return os.NewFile(uintptr(h), name), refused, nil
	}
	return nil, nil, fmt.Errorf("could not find an unused temporary name in %s", dir)
}
