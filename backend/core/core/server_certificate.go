// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"crypto/tls"
	"path/filepath"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
)

// serverCertificateReload is how often a ServerCertificate reads its files again.
const serverCertificateReload = time.Minute

// ServerCertificate is a listener's own certificate, read from tls.crt and tls.key in a directory
// (a mounted kubernetes.io/tls Secret). A renewed Secret is picked up without a restart, and files
// that cannot be read leave the certificate in use.
type ServerCertificate struct {
	dir string

	mu      sync.Mutex
	current *tls.Certificate
	readAt  time.Time
}

// LoadServerCertificate reads the certificate once, so a missing or broken one fails the start.
func LoadServerCertificate(dir string) (*ServerCertificate, error) {
	s := &ServerCertificate{dir: dir}
	_, err := s.Get()
	return s, err
}

// Get is the certificate to serve now.
func (s *ServerCertificate) Get() (*tls.Certificate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current != nil && time.Since(s.readAt) < serverCertificateReload {
		return s.current, nil
	}
	cert, err := tls.LoadX509KeyPair(filepath.Join(s.dir, "tls.crt"), filepath.Join(s.dir, "tls.key"))
	if err != nil {
		if s.current == nil {
			return nil, err
		}
		log.Error().Err(err).Msg("A renewed server certificate could not be read; the one in use stays.")
		s.readAt = time.Now()
		return s.current, nil
	}
	s.current, s.readAt = &cert, time.Now()
	return s.current, nil
}
