// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"io"
	"os"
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
