// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package industrial

import (
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-edge-agent/config"
)

const (
	maxIdentityFile = 64 << 10
	minKeyBits      = 2048
)

// uaIdentity is who the server must be and who the agent is. It is read again for each connection,
// so replacing the files is enough to change it.
type uaIdentity struct {
	server   *x509.Certificate
	client   *x509.Certificate
	key      *rsa.PrivateKey
	password string
}

func loadIdentity(o *config.OPCUAEndpoint) (*uaIdentity, error) {
	raw, err := readSiteFile(o.ServerCertificateFile, false)
	if err != nil {
		return nil, fmt.Errorf("server certificate: %w", err)
	}
	if block, rest := pem.Decode(raw); block != nil {
		if len(strings.TrimSpace(string(rest))) > 0 {
			return nil, errors.New("server certificate: the file must hold the server's own certificate and nothing else")
		}
		raw = block.Bytes
	}
	id := &uaIdentity{}
	if id.server, err = x509.ParseCertificate(raw); err != nil {
		return nil, fmt.Errorf("server certificate: %w", err)
	}

	raw, err = readSiteFile(o.ClientCertificateFile, false)
	if err != nil {
		return nil, fmt.Errorf("client certificate: %w", err)
	}
	key, err := readSiteFile(o.ClientKeyFile, true)
	if err != nil {
		return nil, fmt.Errorf("client key: %w", err)
	}
	pair, err := tls.X509KeyPair(raw, key) // also checks that they belong together
	if err != nil {
		return nil, fmt.Errorf("client certificate and key: %w", err)
	}
	id.client = pair.Leaf
	var ok bool
	if id.key, ok = pair.PrivateKey.(*rsa.PrivateKey); !ok || id.key.N.BitLen() < minKeyBits {
		return nil, fmt.Errorf("client key: must be RSA with at least %d bits", minKeyBits)
	}
	if pub, ok := id.server.PublicKey.(*rsa.PublicKey); !ok || pub.N.BitLen() < minKeyBits {
		return nil, fmt.Errorf("server certificate: must have an RSA key with at least %d bits", minKeyBits)
	}
	if len(id.client.URIs) == 0 {
		return nil, errors.New("client certificate: needs the application URI as a subject alternative name")
	}
	if o.PasswordFile != "" {
		if raw, err = readSiteFile(o.PasswordFile, true); err != nil {
			return nil, fmt.Errorf("password: %w", err)
		}
		if id.password = strings.TrimRight(string(raw), "\r\n"); id.password == "" {
			return nil, errors.New("password: the file is empty")
		}
	}
	return id, id.valid(time.Now())
}

func (id *uaIdentity) valid(now time.Time) error {
	for name, c := range map[string]*x509.Certificate{"server": id.server, "client": id.client} {
		if now.Before(c.NotBefore) || now.After(c.NotAfter) {
			return fmt.Errorf("%s certificate: valid from %s to %s only", name, c.NotBefore.Format(time.RFC3339), c.NotAfter.Format(time.RFC3339))
		}
	}
	return nil
}

// readSiteFile reads a small file of the site. Its errors name the file, never what is in it.
func readSiteFile(name string, secret bool) ([]byte, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	switch {
	case err != nil:
		return nil, err
	case !info.Mode().IsRegular():
		return nil, fmt.Errorf("%s is not a regular file", name)
	case secret && runtime.GOOS != "windows" && othersMayUse(info.Mode()):
		return nil, fmt.Errorf("%s can be used by others: allow only its owner (chmod 600)", name)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxIdentityFile+1))
	if err == nil && len(raw) > maxIdentityFile {
		err = fmt.Errorf("%s is larger than %d bytes", name, maxIdentityFile)
	}
	return slices.Clip(raw), err
}

func othersMayUse(mode fs.FileMode) bool { return mode.Perm()&0o077 != 0 }
