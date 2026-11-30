// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package bootstrap

import (
	"fmt"
	"io/fs"
	"os"
)

// passphraseGroupOtherRead is the group and other read bits: a passphrase file with
// either set can be read by a user who is not its owner.
const passphraseGroupOtherRead = 0o044

// passphraseFileExposure returns the warning for a passphrase file whose mode lets a
// user other than its owner read it, and "" otherwise.
func passphraseFileExposure(path string, info fs.FileInfo) string {
	perm := info.Mode().Perm()
	if perm&passphraseGroupOtherRead == 0 {
		return ""
	}
	return fmt.Sprintf("the escrow passphrase file %s can be read by users other than its owner (mode %04o). "+
		"Restrict it with: chmod 600 %s", path, perm, path)
}

// restrictFileToOwner is a no-op here: the mode WriteEscrow sets (escrowFileMode) is the
// whole of a file's access on these platforms.
func restrictFileToOwner(string) error { return nil }

// createEscrowTemp creates the temporary file the artifact is written to. os.CreateTemp
// makes it with mode 0600 here, so it is owner-only from the moment it exists, and
// there is no access list for the create call to refuse.
func createEscrowTemp(dir string) (f *os.File, refused error, err error) {
	f, err = createPlainEscrowTemp(dir)
	return f, nil, err
}

// reopenForAccessCheck opens name for reading and closes it. It is never asked here
// (escrowDirIsRemote is false), and the mode is the whole of the answer anyway.
func reopenForAccessCheck(name string) error {
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	return f.Close()
}

// discardEscrowTemp closes and removes the temporary file f. It is only asked of a
// file a share locked this account out of, which does not happen here.
func discardEscrowTemp(f *os.File) error {
	f.Close()
	return os.Remove(f.Name())
}

// escrowDirIsRemote is false here: the mode is the whole of a file's access, on a
// network mount as anywhere else, so nothing about the write depends on it.
func escrowDirIsRemote(string) bool { return false }
