// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build windows

package bootstrap

import (
	"fmt"
	"io/fs"

	"golang.org/x/sys/windows"
)

// passphraseFileExposure does not judge a passphrase file on Windows. Its mode bits
// say nothing about who can read it there (Go reports 0666 or 0444 for every file),
// and the access list that does say it is inherited from wherever the operator put
// the file, so this has nothing reliable to warn on. Keep the file under your own
// profile directory, which only your account can read by default.
func passphraseFileExposure(string, fs.FileInfo) string { return "" }

// restrictFileToOwner replaces the access list of the file at path with one that grants
// the current user, and nobody else, full access, and stops it inheriting anything
// from its directory.
//
// 🔴 WITHOUT THIS THE MODE WriteEscrow SETS DOES NOTHING HERE. os.Chmod on Windows
// toggles only the read-only attribute, so an artifact written to a custom
// --escrow-file inherits its directory's access list: in a shared directory, every
// account that can read the directory can read the artifact and guess at its
// passphrase offline. It is called on the temporary file BEFORE anything is written
// to it, and the published artifact is that same file (a hard link, or a rename on
// the same volume), so it carries this access list from the first byte.
func restrictFileToOwner(path string) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return fmt.Errorf("reading the current user: %w", err)
	}
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.GENERIC_ALL,
		AccessMode:        windows.SET_ACCESS,
		Inheritance:       windows.NO_INHERITANCE,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_USER,
			TrusteeValue: windows.TrusteeValueFromSID(user.User.Sid),
		},
	}}, nil)
	if err != nil {
		return fmt.Errorf("building an owner-only access list: %w", err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, acl, nil); err != nil {
		return fmt.Errorf("setting an owner-only access list on %s: %w", path, err)
	}
	return nil
}
