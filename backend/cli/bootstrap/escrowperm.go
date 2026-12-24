// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/fatih/color"
)

// readPassphraseFile reads an escrow passphrase file and, beside its contents, the
// warning to show when the file is readable by users other than its owner.
//
// 🔴 A WARNING, NOT A REFUSAL. The passphrase is what protects the escrow artifact,
// so a passphrase file anyone on the machine can read gives the artifact away to
// whoever can also read that. But a CI job that writes its secret with a shell
// redirect under a permissive umask is ordinary, the run it belongs to may be a
// recovery, and refusing there would cost more than it protects. So the run goes on
// and says plainly what to fix. What counts as "readable by others" is the
// platform's to say: passphraseFileExposure.
//
// The mode is read from the handle the contents come from, so the warning describes
// the file that was read rather than whatever the path names a moment later.
func readPassphraseFile(path string) (raw []byte, warning string, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	if info, statErr := f.Stat(); statErr == nil {
		warning = passphraseFileExposure(path, info)
	}
	raw, err = io.ReadAll(f)
	if err != nil {
		return nil, "", err
	}
	return raw, warning, nil
}

// ReadEscrowPassphraseFile is readPassphraseFile for the other commands that take an
// --escrow-passphrase-file, so every one of them reads it, and warns about it, alike.
func ReadEscrowPassphraseFile(path string) (raw []byte, warning string, err error) {
	return readPassphraseFile(path)
}

// restrictToOwner is how WriteEscrow limits the artifact to its owner beyond its mode;
// restrictFileToOwner is the platform's answer. A test replaces it to see that it is
// called, and when.
var restrictToOwner = restrictFileToOwner

// errNoAccessLists is what restrictFileToOwner wraps when the file lives on a volume
// that keeps no per-file access lists, so there is nothing to narrow beyond the mode.
// WriteEscrow warns and writes on it; any other error refuses the write at the default
// path and warns elsewhere (see WriteEscrow).
var errNoAccessLists = errors.New("the volume keeps no per-file access lists")

// isDefaultEscrowPath says whether path is DefaultEscrowPath(instance), the place dcctl
// chose rather than one the operator named. A default that cannot be resolved (no home
// directory) matches nothing, so the path is treated as the operator's. Windows paths
// compare without regard to case, as the file system names them.
func isDefaultEscrowPath(path, instance string) bool {
	def, err := DefaultEscrowPath(instance)
	if err != nil {
		return false
	}
	a, errA := filepath.Abs(path)
	b, errB := filepath.Abs(def)
	if errA != nil || errB != nil {
		return false
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// escrowWarn is where WriteEscrow says what it could not do but did not refuse over.
// A test replaces it to read the warning.
var escrowWarn = func(msg string) { fmt.Println(color.YellowString("  warning: %s", msg)) }

// errShareLocksOutWriter is what writeEscrowTemp wraps when a temporary file given the
// owner-only access list on a network share cannot be opened again by this process:
// the server made some other account the file's owner, so the one entry, for the
// owner, grants that account and not the one that wrote it (see ownerOnlySDDL).
// WriteEscrow then takes the custom-path fallback.
var errShareLocksOutWriter = errors.New("the share made another account the owner of the files it creates")

// reopenEscrowTemp opens the temporary file at name again and closes it, which is how
// writeEscrowTemp learns, on a share, whether the owner-only access list still admits
// this process: reopenForAccessCheck, which on Windows is an open the access list
// governs for every token. A test replaces it to count when it is asked.
var reopenEscrowTemp = reopenForAccessCheck

// createPlainEscrowTemp creates a temporary file in dir with the platform's ordinary
// permissions: mode 0600 where the mode is the whole of a file's access, its
// directory's inherited access list on Windows.
func createPlainEscrowTemp(dir string) (*os.File, error) {
	return os.CreateTemp(dir, ".escrow-*.tmp")
}

// CreateOwnerOnlyTemp fails unless the temporary file is owner-only from creation.
func CreateOwnerOnlyTemp(dir string) (*os.File, error) {
	f, refused, err := createEscrowTemp(dir)
	if err != nil {
		return nil, err
	}
	if refused == nil && escrowDirIsRemote(dir) {
		refused = reopenForAccessCheck(f.Name())
	}
	if refused != nil {
		return nil, errors.Join(refused, discardEscrowTemp(f))
	}
	return f, nil
}

// ownerOnlyRefusal is the refusal at the default path when the artifact cannot be
// limited to its owner: the default is dcctl's own choice, where that is expected to
// work, so a failure there is a fault to stop on (see WriteEscrow).
func ownerOnlyRefusal(path string, err error) error {
	return fmt.Errorf("securing the escrow artifact: could not limit %s to your account (%w). "+
		"Nothing was written; re-run with --escrow-file naming a directory on an NTFS volume "+
		"under your user profile", path, err)
}

// ownerOnlyFailure applies the one fallback policy to err, a failure to limit the
// artifact at path to its owner, whichever step it came from (the create call refusing
// the owner-only access list, or the restriction after it): a volume that keeps no
// access lists warns and writes; any other failure refuses at the default path, and
// warns and writes at a path the operator named. It returns the refusal, or nil when
// the write goes on.
func ownerOnlyFailure(path, instance string, err error) error {
	switch {
	case errors.Is(err, errNoAccessLists):
		escrowWarn(fmt.Sprintf("the volume holding %s keeps no per-file access lists (FAT, exFAT and some "+
			"network drives do not), so the escrow artifact can be read by anyone who can read that "+
			"drive. Keep the drive in your own custody, or move the artifact to an NTFS directory under "+
			"your user profile.", path))
		return nil
	case isDefaultEscrowPath(path, instance):
		return ownerOnlyRefusal(path, err)
	default:
		escrowWarn(fmt.Sprintf("could not limit the escrow artifact %s to your account (%v), so it keeps "+
			"the access list of its directory and anyone who can read that directory can read it. "+
			"Restrict the directory, or move the artifact to a directory under your user profile.",
			path, err))
		return nil
	}
}

// Windows values the classifier below needs, mirrored so it builds and is tested on
// every platform. escrowperm_windows.go fails to compile if one ever differs from
// golang.org/x/sys/windows, and CI's windows vet step compiles it.
const (
	winFilePersistentACLs = 0x00000008 // FILE_PERSISTENT_ACLS, a GetVolumeInformation flag
	winErrorInvalidFunc   = 1          // ERROR_INVALID_FUNCTION
	winErrorNotSupported  = 50         // ERROR_NOT_SUPPORTED
)

// volumeKeepsNoAccessLists says, from a volume's GetVolumeInformation flags, whether
// it keeps no per-file access lists (FAT and exFAT report no FILE_PERSISTENT_ACLS).
func volumeKeepsNoAccessLists(volumeFlags uint32) bool {
	return volumeFlags&winFilePersistentACLs == 0
}

// accessListCallUnsupported says whether the access-list call's own refusal means the
// volume keeps none, for when the volume's flags could not be read to ask it first: a
// FAT volume answers with ERROR_NOT_SUPPORTED, and some redirectors with
// ERROR_INVALID_FUNCTION. Any other error, or none, is not this case.
func accessListCallUnsupported(err error) bool {
	return errors.Is(err, syscall.Errno(winErrorNotSupported)) ||
		errors.Is(err, syscall.Errno(winErrorInvalidFunc))
}

// winDriveRemote is DRIVE_REMOTE, the GetDriveType answer for a drive letter mapped to
// a network share; mirrored like the constants above.
const winDriveRemote = 4

// escrowPathIsRemote says whether the absolute Windows path names a file on a network
// share: a UNC path (\\server\share\..., or its \\?\UNC\ and \\.\UNC\ long forms), or
// a path on a drive letter that driveType reports as DRIVE_REMOTE. driveType is handed
// the drive's root ("Z:\") and is asked only for a drive-letter path. Anything else,
// including a path it cannot parse, is local: the local descriptor is the one that
// fails closed (see ownerOnlySDDL).
func escrowPathIsRemote(abs string, driveType func(root string) uint32) bool {
	p := strings.ReplaceAll(abs, "/", `\`)
	for _, long := range []string{`\\?\`, `\\.\`} {
		if strings.HasPrefix(p, long) {
			rest := p[len(long):]
			if len(rest) >= 4 && strings.EqualFold(rest[:4], `UNC\`) {
				return true
			}
			p = rest // \\?\C:\... is the drive path it wraps
			break
		}
	}
	if strings.HasPrefix(p, `\\`) {
		return true
	}
	if len(p) >= 2 && p[1] == ':' && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) {
		return driveType(p[:2]+`\`) == winDriveRemote
	}
	return false
}

// ownerOnlySDDL is the protected, owner-only access list the escrow artifact is given,
// at creation and again by restrictFileToOwner, as SDDL.
//
// 🔴 ON A NETWORK SHARE THE PROCESS'S OWN SID IS THE WRONG ONE. The server checks every
// open against the account the share's session authenticated as, which is the
// process's account only when the two are the same domain account. A share connected
// with other credentials (`net use \\nas\backup /user:nas\backup`), or a workgroup
// machine reached as its same-named local account, authorises a different SID: local
// account SIDs are per machine. An entry for the client's SID then grants nobody the
// server knows, so the file the create handle could still write becomes unreadable
// the moment that handle closes, the verify that reopens it fails, and bootstrap fails
// with it (upgrade reports it and carries on with no escrow artifact at all).
//
// The client cannot name the server's SID before the file exists, but the server
// knows it: it makes the session's account the new file's owner. So on a share the one
// entry is for OWNER RIGHTS (S-1-3-4), which an access check applies to whoever owns
// the object, and the descriptor names no owner, leaving the server to set it. The
// file is still owner-only from its first byte, for the account the server says owns
// it. Locally the entry stays the process user's own SID: there the owner can be the
// Administrators group (an elevated token's default owner), which OWNER RIGHTS would
// open the artifact to.
//
// 🔴 LIMITATION: A SERVER THAT CHOOSES ANOTHER OWNER. A Samba share set to
// `inherit owner = yes` makes the parent directory's owner the owner of a new file,
// so OWNER RIGHTS grants that account, not the one writing. The client cannot detect
// that before the file exists, so writeEscrowTemp reopens the file on a share after
// setting the list, and a denial is errShareLocksOutWriter: the custom-path fallback,
// not a failure (see WriteEscrow).
func ownerOnlySDDL(remote bool, userSID string) string {
	if remote {
		return "D:P(A;;FA;;;OW)"
	}
	return "D:P(A;;FA;;;" + userSID + ")"
}
