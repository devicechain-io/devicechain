// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"bytes"
	"context"
	"crypto/ed25519"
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

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
)

// Any pod can dial the port where no NetworkPolicy is enforced. One address can use
// only its own small share, so it cannot keep the owners out. An owner holds one
// connection and sends two requests in thirty seconds.
const (
	ownerConns                            = 256
	ownerRequests, ownerRequestsPerSource = 300, 10
	// One request brings all credentials of one tenant. 500 tenants need about 60 in a window.
	tenantRequests, tenantRequestsPerSource = 300, 100
	ownerRequestWindow                      = 10 * time.Second
	ownerConcurrent                         = 8
	ownerConcurrentPerSource                = 2
	ownerRequestTimeout                     = 5 * time.Second
)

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

// EnrolmentConfigured reports whether the chart named an owner account, which it does only
// with the readiness census on and a release catalogue. It says nothing about whether the
// census or an owner is ready.
func EnrolmentConfigured() bool {
	return os.Getenv("DC_OWNER_DM_ACCOUNT") != "" || os.Getenv("DC_OWNER_CD_ACCOUNT") != ""
}

// StartOwnerEnrolment opens the separate TLS-only internal port. It is off unless the chart
// names an owner account, and a port that cannot open stops nothing else.
func StartOwnerEnrolment(ctx context.Context, instance string, issuer OwnerIssuer, dispatch DispatchIssuer) *OwnerServer {
	if !EnrolmentConfigured() {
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
	handler.registerDispatch(dispatch)
	if client := NewOwnerClient(instance, issuer.Sign, func(ctx context.Context) cj.CollectorKeys {
		return cj.CollectorKeys{Live: func(kid string) (ed25519.PublicKey, error) { return issuer.ActiveKey(ctx, kid) }}
	}); client != nil {
		inventory := InClusterInventory(instance)
		handler.pods = NewPublisherRecovery(client).pods
		handler.brokers = func(ctx context.Context, boot cj.OwnerBoot) (cj.BrokerPin, error) {
			return client.publisherBrokers(ctx, inventory, boot)
		}
	}
	return serveOwners(ctx, listener, cj.OwnerMount, handler)
}

func (e *enrolment) registerDispatch(issuer DispatchIssuer) {
	if control.Enforced {
		e.dispatch = issuer
	}
}

func serveOwners(ctx context.Context, listener net.Listener, mount string, handler http.Handler) *OwnerServer {
	pair := &servingPair{dir: mount}
	s := &OwnerServer{server: &http.Server{Handler: handler, ReadTimeout: ownerRequestTimeout, WriteTimeout: 2 * ownerRequestTimeout, IdleTimeout: 15 * time.Second,
		MaxHeaderBytes: 16 << 10, ErrorLog: log.New(io.Discard, "", 0),
		// A request in flight ends with the service, not after it.
		BaseContext: func(net.Listener) context.Context { return ctx },
		TLSConfig:   &tls.Config{MinVersion: tls.VersionTLS13, GetCertificate: pair.get}}}
	bounded := cj.LimitOwnerConnections(listener)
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
