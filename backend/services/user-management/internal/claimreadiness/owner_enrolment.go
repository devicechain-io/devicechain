// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"sync"
	"time"

	zlog "github.com/rs/zerolog/log"

	"github.com/devicechain-io/dc-microservice/auth"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
)

// OwnerIssuer is the activation key registry (identity.ActivationSigner). It has no
// way to create a key here: until an activation has made one, enrolment answers 503.
type OwnerIssuer interface {
	// Active is ErrNoKey before the first activation.
	Active(ctx context.Context) error
	Sign(ctx context.Context, purpose cj.ActivationPurpose, payload []byte) ([]byte, error)
	PublicKey(ctx context.Context, keyID string) (ed25519.PublicKey, error)
}

type reviewOwner func(context.Context, string, cj.OwnerHello) (cj.OwnerBoot, time.Time, error)

type pendingChallenge struct {
	hello      cj.OwnerHello
	challenge  cj.OwnerChallenge
	projection [sha256.Size]byte
	until      time.Time
}

// Challenges stay on the issuing replica. The owner reuses one TLS connection.
// A disconnect, replica change or restart requires a fresh challenge.
type enrolment struct {
	issuer  OwnerIssuer
	review  reviewOwner
	mu      sync.Mutex
	pending map[string]pendingChallenge
}

func (e *enrolment) issue(q cj.OwnerHello, token string, boot cj.OwnerBoot) (cj.OwnerChallenge, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := time.Now()
	for id, p := range e.pending {
		if !now.Before(p.until) {
			delete(e.pending, id)
		}
	}
	if len(e.pending) >= 1024 {
		return cj.OwnerChallenge{}, errReview
	}
	c := cj.OwnerChallenge{Nonce: rand.Text(), Boot: boot}
	e.pending[c.Nonce] = pendingChallenge{q, c, sha256.Sum256([]byte(token)), now.Add(15 * time.Second)}
	return c, nil
}

func (e *enrolment) finish(ctx context.Context, token string, a cj.OwnerAnswer) (cj.OwnerResult, error) {
	e.mu.Lock()
	p, ok := e.pending[a.Nonce]
	delete(e.pending, a.Nonce)
	e.mu.Unlock()
	if !ok || !time.Now().Before(p.until) || sha256.Sum256([]byte(token)) != p.projection ||
		!p.challenge.Verify(p.hello.PublicKey, a.Proof) {
		return cj.OwnerResult{}, errReview
	}
	boot, expires, err := e.review(ctx, token, p.hello)
	now := time.Now()
	if err != nil || boot != p.challenge.Boot || !now.Before(p.until) || !expires.After(now) {
		return cj.OwnerResult{}, errReview
	}
	statement, err := cj.EndorseOwner(boot, p.hello.PublicKey, now, expires)
	if err != nil {
		return cj.OwnerResult{}, errReview
	}
	var result cj.OwnerResult
	result.Endorsement, err = e.issuer.Sign(ctx, cj.PurposeKeyEndorsement, statement)
	if err != nil {
		return cj.OwnerResult{}, fmt.Errorf("sign owner endorsement: %w", err)
	}
	// The registry holds every public half it has signed with, so this read also
	// works when a rotation retires the key between the two calls.
	_, err = cj.VerifyActivationEvidence(cj.PurposeKeyEndorsement, result.Endorsement, func(kid string) (ed25519.PublicKey, error) {
		result.Issuer, err = e.issuer.PublicKey(ctx, kid)
		return result.Issuer, err
	})
	if err != nil {
		return cj.OwnerResult{}, fmt.Errorf("check owner endorsement: %w", err)
	}
	return result, nil
}

func (e *enrolment) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.TLS == nil || r.Method != http.MethodPost {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	token, ok := auth.BearerToken(r.Header)
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, cj.MaxOwnerBytes))
	if !ok || len(r.Header.Values("Authorization")) != 1 || err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	// Ask the registry first: without a key no token is reviewed and no pod is read.
	if err := e.issuer.Active(ctx); err != nil {
		refuse(w, err)
		return
	}
	var out any
	switch r.URL.Path {
	case "/challenge":
		var q cj.OwnerHello
		if cj.DecodeEnrolment(body, &q) != nil || len(q.PublicKey) != ed25519.PublicKeySize {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var boot cj.OwnerBoot
		boot, _, err = e.review(ctx, token, q)
		if err == nil {
			out, err = e.issue(q, token, boot)
		}
	case "/endorse":
		var a cj.OwnerAnswer
		if cj.DecodeEnrolment(body, &a) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		out, err = e.finish(ctx, token, a)
	default:
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if err != nil {
		refuse(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	data, err := json.Marshal(out)
	if err != nil || len(data) > cj.MaxOwnerBytes {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	_, _ = w.Write(data)
}

// refuse separates a refused workload, the state before the first key, and a fault
// in the registry. Only the fault is logged: the other two repeat by design.
func refuse(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errReview):
		w.WriteHeader(http.StatusForbidden)
	case errors.Is(err, ErrNoKey):
		w.WriteHeader(http.StatusServiceUnavailable)
	default:
		zlog.Warn().Err(err).Msg("Claims owner enrolment cannot use the activation key registry")
		w.WriteHeader(http.StatusInternalServerError)
	}
}

// StartOwnerEnrolment uses a separate TLS-only internal port. Reload projected
// certificates on every handshake so a chart rotation needs no pod restart.
func StartOwnerEnrolment(ctx context.Context, instance string, issuer OwnerIssuer) {
	if os.Getenv("DC_OWNER_DM_ACCOUNT") == "" && os.Getenv("DC_OWNER_CD_ACCOUNT") == "" {
		return
	}
	handler := &enrolment{issuer: issuer, review: inClusterReview(instance), pending: make(map[string]pendingChallenge)}
	server := &http.Server{Addr: ":" + cj.OwnerPort, Handler: handler, ReadTimeout: 6 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 15 * time.Second,
		MaxHeaderBytes: 16 << 10, ErrorLog: log.New(io.Discard, "", 0),
		TLSConfig: &tls.Config{MinVersion: tls.VersionTLS13, GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			cert, err := tls.LoadX509KeyPair(cj.OwnerMount+"/tls.crt", cj.OwnerMount+"/tls.key")
			return &cert, err
		}}}
	context.AfterFunc(ctx, func() { _ = server.Close() })
	go func() {
		if err := server.ListenAndServeTLS("", ""); err != nil && err != http.ErrServerClosed {
			zlog.Warn().Msg("Claims owner TLS listener unavailable")
		}
	}()
}
