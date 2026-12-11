// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"crypto/x509"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/devicechain-io/dc-microservice/secrets/escrow"
)

var createOwnerRecipientTemp = createEscrowTemp
var syncOwnerRecipientTemp = (*os.File).Sync

// writeOwnerRecipientKey publishes the owner's private key as PKCS#8 DER in
// an existing local directory. The public enrollment value is returned only
// after the private file has been synced and published at a new name.
func writeOwnerRecipientKey(path string) (recipient string, retErr error) {
	private, public, err := escrow.GenerateRecipientKey()
	if err != nil {
		return "", err
	}
	encoded, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		return "", fmt.Errorf("encode owner recipient key: %w", err)
	}
	defer zeroBytes(encoded)

	dir := filepath.Dir(path)
	tmp, refused, err := createOwnerRecipientTemp(dir)
	if err != nil {
		return "", fmt.Errorf("create owner recipient key file: %w", err)
	}
	if refused != nil {
		return "", errors.Join(refused, discardEscrowTemp(tmp))
	}
	defer func() {
		tmp.Close()
		if err := os.Remove(tmp.Name()); err != nil && !errors.Is(err, fs.ErrNotExist) {
			recipient = ""
			retErr = errors.Join(retErr, fmt.Errorf("remove temporary owner recipient key: %w", err))
		}
	}()
	if err := tmp.Chmod(escrowFileMode); err != nil {
		return "", fmt.Errorf("secure owner recipient key file: %w", err)
	}
	if err := reopenForAccessCheck(tmp.Name()); err != nil {
		return "", fmt.Errorf("reopen owner recipient key file: %w", err)
	}
	if _, err := tmp.Write(encoded); err != nil {
		return "", fmt.Errorf("write owner recipient key file: %w", err)
	}
	if err := syncOwnerRecipientTemp(tmp); err != nil {
		return "", fmt.Errorf("sync owner recipient key file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("close owner recipient key file: %w", err)
	}
	// A hard link publishes the complete file without replacing an existing key,
	// even if two attempts target the same name.
	if err := os.Link(tmp.Name(), path); err != nil {
		return "", fmt.Errorf("publish owner recipient key: %w", err)
	}
	syncDir(dir)
	return public, nil
}
