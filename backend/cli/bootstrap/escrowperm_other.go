// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package bootstrap

import (
	"fmt"
	"io/fs"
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
