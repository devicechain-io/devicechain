// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package readingquota carries live reservation control traffic over mutually
// authenticated HTTPS, independently of the broker's data connections.
package readingquota

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
)

const (
	capabilityScheme = "devicechain-reading-quota"
	maxControlBytes  = 4096
	controlDeadline  = 2 * time.Second
	MaxGrant         = 4096
)

// Source comes from a client certificate issued by the quota source authority.
// The certificate binds the instance, tenant and scope using the URI
// devicechain-reading-quota://<instance>/<tenant>/<scope>. The process
// registers an independent random incarnation when it starts.
type Source struct {
	Tenant      string
	Scope       string
	Holder      string
	Incarnation string
}

// ReservationHolder names the holder-incarnation pair in the ledger. The
// registration secret itself stays out of the database.
func (s Source) ReservationHolder() string {
	incarnation := sha256.Sum256([]byte(s.Incarnation))
	return s.Holder + ":" + hex.EncodeToString(incarnation[:])
}

// SparkplugScope encodes the complete host ID into a certifiable source scope.
func SparkplugScope(hostID string) string {
	digest := sha256.Sum256([]byte(hostID))
	return "sparkplug-" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(digest[:]))
}

const incarnationHeader = "DeviceChain-Quota-Incarnation"

func validIncarnation(id string) bool {
	return len(id) == 26 && strings.IndexFunc(id, func(r rune) bool {
		return (r < 'A' || r > 'Z') && (r < '2' || r > '7')
	}) == -1
}

func certificateSource(cert *x509.Certificate, instance string) (Source, bool) {
	if cert == nil || instance == "" || len(cert.URIs) != 1 {
		return Source{}, false
	}
	uri := cert.URIs[0]
	if uri.Scheme != capabilityScheme || uri.Host != instance || uri.User != nil ||
		uri.RawQuery != "" || uri.ForceQuery || uri.Fragment != "" {
		return Source{}, false
	}
	parts := strings.Split(strings.TrimPrefix(uri.Path, "/"), "/")
	if len(parts) != 2 || len(parts[0]) > 128 || len(parts[1]) > 64 ||
		core.ValidateToken(parts[0]) != nil || core.ValidateToken(parts[1]) != nil {
		return Source{}, false
	}
	holder := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return Source{Tenant: parts[0], Scope: parts[1], Holder: hex.EncodeToString(holder[:])}, true
}

// ServerTLS uses a trust pool dedicated to quota source capabilities.
func ServerTLS(identity tls.Certificate, sources *x509.CertPool) (*tls.Config, error) {
	if len(identity.Certificate) == 0 || identity.PrivateKey == nil || sources == nil || len(sources.Subjects()) == 0 {
		return nil, errors.New("reading quota requires a server identity and a source authority")
	}
	return &tls.Config{Certificates: []tls.Certificate{identity}, ClientCAs: sources,
		ClientAuth: tls.RequireAndVerifyClientCert, MinVersion: tls.VersionTLS13}, nil
}

type Issue struct {
	RequestID string
	Tokens    int64
	MinTokens int64
}

type Policy struct {
	Generation uint64
	Burst      int
}

type Grant struct {
	ID         string
	RequestID  string
	Generation uint64
	Tokens     int64
	Burst      int
	Open       bool
}

type Close struct {
	ID         string
	Spent      int64
	Generation uint64
}

var (
	ErrPermission  = errors.New("reading quota source lacks permission")
	ErrStale       = errors.New("reading quota generation is stale")
	ErrExhausted   = errors.New("reading quota exhausted")
	ErrOversize    = errors.New("requested readings exceed the tenant reading quota burst")
	ErrBusy        = errors.New("reading quota control is saturated")
	ErrUnavailable = errors.New("reading quota control is unavailable")
)

type Authority interface {
	Register(context.Context, Source) error
	Issue(context.Context, Source, Issue) (Grant, error)
	Close(context.Context, Source, Close) error
	Probe(context.Context, Source) (Policy, error)
}

func Handler(instance string, authority Authority, concurrent int) http.Handler {
	slots := make(chan struct{}, concurrent)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.VerifiedChains[0]) == 0 {
			http.Error(w, ErrPermission.Error(), http.StatusForbidden)
			return
		}
		source, ok := certificateSource(r.TLS.VerifiedChains[0][0], instance)
		if !ok {
			http.Error(w, ErrPermission.Error(), http.StatusForbidden)
			return
		}
		// TLS sessions can outlive their client certificate.
		if now := time.Now(); now.Before(r.TLS.VerifiedChains[0][0].NotBefore) || !now.Before(r.TLS.VerifiedChains[0][0].NotAfter) {
			http.Error(w, ErrPermission.Error(), http.StatusForbidden)
			return
		}
		source.Incarnation = r.Header.Get(incarnationHeader)
		if !validIncarnation(source.Incarnation) {
			writeControlError(w, ErrPermission)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			writeControlError(w, ErrBusy)
			return
		}
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), controlDeadline)
		defer cancel()
		switch r.URL.Path {
		case "/register":
			writeControlError(w, authority.Register(ctx, source))
		case "/issue":
			var req Issue
			if !decodeControl(w, r, &req) || !validID(req.RequestID) || req.Tokens < 1 || req.Tokens > MaxGrant ||
				req.MinTokens < 1 || req.MinTokens > req.Tokens {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			grant, err := authority.Issue(ctx, source, req)
			if err != nil {
				writeControlError(w, err)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(grant)
		case "/close":
			var req Close
			if !decodeControl(w, r, &req) || !validID(req.ID) || req.Spent < 0 || req.Spent > MaxGrant || req.Generation == 0 || req.Generation > 1<<63-1 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			writeControlError(w, authority.Close(ctx, source, req))
		case "/probe":
			policy, err := authority.Probe(ctx, source)
			if err != nil {
				writeControlError(w, err)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(policy)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

func validID(id string) bool {
	return len(id) > 0 && len(id) <= 128 && core.ValidateToken(id) == nil
}

func decodeControl(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxControlBytes))
	dec.DisallowUnknownFields()
	return dec.Decode(dst) == nil && dec.Decode(new(any)) == io.EOF
}

func writeControlError(w http.ResponseWriter, err error) {
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, ErrPermission):
		w.WriteHeader(http.StatusForbidden)
	case errors.Is(err, ErrStale):
		w.WriteHeader(http.StatusConflict)
	case errors.Is(err, ErrExhausted):
		w.WriteHeader(http.StatusTooManyRequests)
	case errors.Is(err, ErrOversize):
		http.Error(w, ErrOversize.Error(), http.StatusRequestEntityTooLarge)
	case errors.Is(err, ErrBusy):
		w.WriteHeader(http.StatusServiceUnavailable)
	default:
		w.WriteHeader(http.StatusBadGateway)
	}
}
