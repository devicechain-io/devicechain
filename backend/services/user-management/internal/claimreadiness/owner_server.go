// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	zlog "github.com/rs/zerolog/log"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
)

// Any pod can dial the port where no NetworkPolicy is enforced. One address can use
// only its own small share, so it cannot keep the owners out. An owner holds one
// connection and sends two requests in thirty seconds.
const (
	ownerConns, ownerConnsPerSource       = 256, 8
	ownerRequests, ownerRequestsPerSource = 300, 10
	ownerRequestWindow                    = 10 * time.Second
	ownerConcurrent                       = 8
	ownerConcurrentPerSource              = 2
	ownerRequestTimeout                   = 5 * time.Second
)

// sourceLimit counts what each source holds. With a window the counts start again when
// it ends. Without one a holder gives its place back. Only admitted sources are stored,
// so the map never exceeds the total.
type sourceLimit struct {
	total, perSource int
	window           time.Duration

	mu    sync.Mutex
	ends  time.Time
	count int
	held  map[string]int
}

func (l *sourceLimit) take(source string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.held == nil || (l.window > 0 && !now.Before(l.ends)) {
		l.held, l.count, l.ends = make(map[string]int), 0, now.Add(l.window)
	}
	if l.count >= l.total || l.held[source] >= l.perSource {
		return false
	}
	l.count++
	l.held[source]++
	return true
}

func (l *sourceLimit) give(source string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.count--
	if l.held[source]--; l.held[source] == 0 {
		delete(l.held, source)
	}
}

func sourceOf(address string) string {
	if host, _, err := net.SplitHostPort(address); err == nil {
		return host
	}
	return address
}

// boundedListener closes a connection over the limit before any TLS work.
type boundedListener struct {
	net.Listener
	conns *sourceLimit
}

func (l boundedListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		source := sourceOf(c.RemoteAddr().String())
		if l.conns.take(source, time.Now()) {
			return &boundedConn{Conn: c, release: sync.OnceFunc(func() { l.conns.give(source) })}, nil
		}
		_ = c.Close()
	}
}

type boundedConn struct {
	net.Conn
	release func()
}

func (c *boundedConn) Close() error {
	defer c.release()
	return c.Conn.Close()
}

// servingPair parses the mounted key pair only when its bytes change, so a rotation needs
// no restart. While the mount holds no usable pair the last good one still serves.
type servingPair struct {
	dir       string
	mu        sync.Mutex
	cert, key []byte
	pair      *tls.Certificate
}

func (s *servingPair) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	cert, certErr := os.ReadFile(filepath.Join(s.dir, "tls.crt"))
	key, keyErr := os.ReadFile(filepath.Join(s.dir, "tls.key"))
	err := errors.Join(certErr, keyErr)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil && (s.pair == nil || !bytes.Equal(cert, s.cert) || !bytes.Equal(key, s.key)) {
		var pair tls.Certificate
		if pair, err = tls.X509KeyPair(cert, key); err == nil {
			s.cert, s.key, s.pair = cert, key, &pair
		}
	}
	if s.pair == nil {
		return nil, err
	}
	return s.pair, nil
}

// OwnerServer is the enrolment listener. Nil is a listener that is off.
type OwnerServer struct{ server *http.Server }

// StartOwnerEnrolment opens the separate TLS-only internal port. It is off unless the chart
// names an owner account, and a port that cannot open stops nothing else.
func StartOwnerEnrolment(ctx context.Context, instance string, issuer OwnerIssuer) *OwnerServer {
	if os.Getenv("DC_OWNER_DM_ACCOUNT") == "" && os.Getenv("DC_OWNER_CD_ACCOUNT") == "" {
		return nil
	}
	listener, err := net.Listen("tcp", ":"+cj.OwnerPort)
	if err != nil {
		zlog.Warn().Err(err).Msg("Claims owner TLS listener unavailable")
		return nil
	}
	check, review, publisher := inClusterReview(instance, censusMount)
	handler := newEnrolment(issuer, check, review)
	handler.publisher = publisher
	return serveOwners(ctx, listener, cj.OwnerMount, handler)
}

func serveOwners(ctx context.Context, listener net.Listener, mount string, handler http.Handler) *OwnerServer {
	pair := &servingPair{dir: mount}
	s := &OwnerServer{server: &http.Server{Handler: handler, ReadTimeout: ownerRequestTimeout, WriteTimeout: 2 * ownerRequestTimeout, IdleTimeout: 15 * time.Second,
		MaxHeaderBytes: 16 << 10, ErrorLog: log.New(io.Discard, "", 0),
		// A request in flight ends with the service, not after it.
		BaseContext: func(net.Listener) context.Context { return ctx },
		TLSConfig:   &tls.Config{MinVersion: tls.VersionTLS13, GetCertificate: pair.get}}}
	bounded := boundedListener{listener, &sourceLimit{total: ownerConns, perSource: ownerConnsPerSource}}
	go func() {
		if err := s.server.ServeTLS(bounded, "", ""); !errors.Is(err, http.ErrServerClosed) {
			zlog.Warn().Err(err).Msg("Claims owner TLS listener stopped")
		}
	}()
	return s
}

// Shutdown stops the listener and waits for its handlers. Call it before the database
// closes: a handler may be reading the key registry.
func (s *OwnerServer) Shutdown(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if err := s.server.Shutdown(ctx); err != nil {
		return errors.Join(err, s.server.Close())
	}
	return nil
}
