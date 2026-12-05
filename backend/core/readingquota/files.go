// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package readingquota

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"os"
	"path/filepath"
)

// LoadServerTLS verifies the mount at startup and reloads its dedicated
// identity and client trust on each new handshake.
func LoadServerTLS(dir string) (*tls.Config, error) {
	config, err := loadServerTLS(dir)
	if err != nil {
		return nil, err
	}
	config.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
		return loadServerTLS(dir)
	}
	return config, nil
}

func loadServerTLS(dir string) (*tls.Config, error) {
	identity, err := tls.LoadX509KeyPair(filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key"))
	if err != nil {
		return nil, err
	}
	roots, err := LoadTrustPool(filepath.Join(dir, "source-ca.crt"))
	if err != nil {
		return nil, err
	}
	config, err := ServerTLS(identity, roots)
	if err != nil {
		return nil, err
	}
	// A resumed session must also use the newly mounted trust.
	config.SessionTicketsDisabled = true
	return config, nil
}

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
