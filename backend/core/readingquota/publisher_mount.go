// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package readingquota

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const publisherMountRefresh = time.Second

type publisherMount struct {
	endpoint, dir, instance, incarnation string
	roots                                *x509.CertPool
	files                                map[string]publisherMountFile
}

type publisherMountFile struct {
	chain  [][]byte
	source *publisherCredit
}

// load reuses unchanged workers, so an ordinary scan leaves their leases and
// registrations intact. Changes create new transports with the new trust.
func (m *publisherMount) load() (map[sourceKey]*publisherCredit, error) {
	roots, err := LoadTrustPool(filepath.Join(m.dir, "server-ca.crt"))
	if err != nil {
		return nil, err
	}
	files, err := os.ReadDir(m.dir)
	if err != nil {
		return nil, err
	}
	sameRoots := m.roots != nil && m.roots.Equal(roots)
	next := make(map[string]publisherMountFile)
	sources := make(map[sourceKey]*publisherCredit)
	holders := make(map[string]bool)
	for _, file := range files {
		name := file.Name()
		if file.IsDir() || !strings.HasSuffix(name, ".crt") || name == "server-ca.crt" {
			continue
		}
		identity, err := tls.LoadX509KeyPair(filepath.Join(m.dir, name), filepath.Join(m.dir, strings.TrimSuffix(name, ".crt")+".key"))
		if err != nil {
			return nil, err
		}
		entry := m.files[name]
		if !sameRoots || !slices.EqualFunc(entry.chain, identity.Certificate, bytes.Equal) {
			client, err := NewClient(m.endpoint, m.instance, identity, roots, 1, 0)
			if err != nil {
				return nil, err
			}
			client.incarnation = m.incarnation
			entry = publisherMountFile{chain: identity.Certificate, source: newPublisherCredit(client)}
		}
		source := entry.source.client.Source()
		key := sourceKey{source.Tenant, source.Scope}
		if sources[key] != nil || holders[source.Holder] {
			return nil, errors.New("duplicate reading quota source or workload key")
		}
		holders[source.Holder] = true
		sources[key] = entry.source
		next[name] = entry
	}
	m.roots, m.files = roots, next
	return sources, nil
}
