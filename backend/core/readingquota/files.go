// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package readingquota

import (
	"crypto/x509"
	"errors"
	"os"
)

// LoadTrustPool loads the mounted trust roots for one direction of the
// dedicated quota connection.
func LoadTrustPool(path string) (*x509.CertPool, error) {
	pem, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		return nil, errors.New("reading quota trust bundle contains no certificates")
	}
	return roots, nil
}
