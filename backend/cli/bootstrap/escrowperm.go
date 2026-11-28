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
