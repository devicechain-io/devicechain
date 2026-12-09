// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package replaycoverage

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
)

// The transport by which a route owner reaches the coverage ledger in event-management.
//
// It is a dedicated mutually authenticated HTTPS listener, separate from the reading-quota
// control listener. The two trust different things: a reading-quota certificate is a per-tenant
// source capability, while a coverage certificate names a whole AREA. Sharing one listener would
// put both authorities in one client-trust pool, where either could issue the other's identity.
//
// Who the caller is comes only from its certificate. A coverage identity carries exactly one URI,
//
//	devicechain-replay-coverage://<instance>/<owner>
//
// issued by the coverage authority, mounted into that owner's workload alone. The server takes the
// owner from the verified certificate and never from the request: the wire carries no owner at
// all, and a body naming one is refused as an unknown field. A route of a provable class can
// therefore be declared only by the area that controls it (Route.Validate, applied with the
// authenticated owner), whichever area presents a request.
//
// Every request names exactly one tenant; the ledger runs scoped to it, and a tenant that has been
// deleted is refused (410), so a late call cannot recreate inventory a purge removed.
//
// Like the reading-quota listener, nothing serves or calls this while failed-event replay is
// locked off (readingquota.RequireReplayActivation); see LoadActivatedClient.

// IdentityScheme is the URI scheme of a route owner's coverage certificate.
const IdentityScheme = "devicechain-replay-coverage"

// Request paths. A server that does not serve one (an older event-management) answers 404, which
// the client reads as unavailable: the owner does not proceed.
const (
	PathInvalidateRoute  = "/v1/coverage/route/invalidate"
	PathRetireRoute      = "/v1/coverage/route/retire"
	PathInvalidateStream = "/v1/coverage/stream/invalidate"
	PathCensus           = "/v1/coverage/census"
	PathDepart           = "/v1/coverage/replica/depart"
)

const (
	// MaxCensusRoutes bounds one census, so one request has a bounded size.
	MaxCensusRoutes = 4096
	maxRequestBytes = 4096
	maxCensusBytes  = 1 << 20
	maxReplyBytes   = 4096
	serverDeadline  = 5 * time.Second
)

// Transport errors. A client returns ErrInvalidRoute for a request the ledger (or the client
// itself) refuses as malformed.
var (
	// ErrPermission: the caller is not an authenticated route owner of this instance.
	ErrPermission = errors.New("replay coverage: caller is not an authenticated route owner")
	// ErrTenantGone: the tenant has been deleted; its inventory is gone with it.
	ErrTenantGone = errors.New("replay coverage: tenant has been deleted")
	// ErrUnavailable: the ledger did not confirm the change (unreachable, busy, failed, or an
	// event-management that does not serve this path). Nothing is known to have changed.
	ErrUnavailable = errors.New("replay coverage: ledger unavailable")
	// ErrNoDeadline: a client call was made with a context that never ends. The client retries an
	// unavailable ledger until the context ends, so it must end.
	ErrNoDeadline = errors.New("replay coverage: call needs a context deadline")
)

// Ledger is the coverage ledger as the transport sees it. ctx carries the request's tenant
// (core.WithTenant); owner is always the authenticated caller. Each method returns the tenant's
// new inventory revision.
type Ledger interface {
	InvalidateRoute(ctx context.Context, route Route) (int64, error)
	RetireRoute(ctx context.Context, owner Owner, key string) (int64, error)
	InvalidateStream(ctx context.Context, owner Owner, stream string) (int64, error)
	Census(ctx context.Context, owner Owner, replica Replica, routes []Route) (int64, error)
	Depart(ctx context.Context, owner Owner, replica Replica) (int64, error)
}

// WireRoute is a Route on the wire: it has no owner, which the server takes from the caller.
type WireRoute struct {
	Key        string `json:"key"`
	Class      Class  `json:"class"`
	Bypassable bool   `json:"bypassable"`
	Binding    string `json:"binding,omitempty"`
}

func (w WireRoute) route(owner Owner) Route {
	return Route{Owner: owner, Key: w.Key, Class: w.Class, Bypassable: w.Bypassable, Binding: w.Binding}
}

func wireRoute(r Route) WireRoute {
	return WireRoute{Key: r.Key, Class: r.Class, Bypassable: r.Bypassable, Binding: r.Binding}
}

// InvalidateRouteRequest is the body of PathInvalidateRoute.
type InvalidateRouteRequest struct {
	Tenant string    `json:"tenant"`
	Route  WireRoute `json:"route"`
}

// RetireRouteRequest is the body of PathRetireRoute.
type RetireRouteRequest struct {
	Tenant string `json:"tenant"`
	Key    string `json:"key"`
}

// InvalidateStreamRequest is the body of PathInvalidateStream.
type InvalidateStreamRequest struct {
	Tenant string `json:"tenant"`
	Stream string `json:"stream"`
}

// CensusRequest is the body of PathCensus. Replica and Incarnation name the replica whose
// census it is (Replica); a census without them is refused.
type CensusRequest struct {
	Tenant      string      `json:"tenant"`
	Replica     string      `json:"replica"`
	Incarnation int64       `json:"incarnation"`
	Routes      []WireRoute `json:"routes"`
}

// DepartRequest is the body of PathDepart: the replica has stopped serving the tenant's routes.
type DepartRequest struct {
	Tenant      string `json:"tenant"`
	Replica     string `json:"replica"`
	Incarnation int64  `json:"incarnation"`
}

// Reply is the body of every successful (200) answer.
type Reply struct {
	Revision int64 `json:"revision"`
}

// ownerFromCertificate reads the route owner a verified coverage certificate names, for this
// instance only.
func ownerFromCertificate(cert *x509.Certificate, instance string, now time.Time) (Owner, bool) {
	if cert == nil || instance == "" || len(cert.URIs) != 1 ||
		now.Before(cert.NotBefore) || !now.Before(cert.NotAfter) {
		return "", false
	}
	uri := cert.URIs[0]
	if uri.Scheme != IdentityScheme || uri.Host != instance || uri.User != nil || uri.Opaque != "" ||
		uri.RawQuery != "" || uri.ForceQuery || uri.Fragment != "" || !strings.HasPrefix(uri.Path, "/") {
		return "", false
	}
	owner := Owner(strings.TrimPrefix(uri.Path, "/"))
	if !owner.Valid() {
		return "", false
	}
	return owner, true
}

// ServerTLS requires every client to present a certificate issued by the coverage authority.
func ServerTLS(identity tls.Certificate, owners *x509.CertPool) (*tls.Config, error) {
	if len(identity.Certificate) == 0 || identity.PrivateKey == nil || owners == nil || len(owners.Subjects()) == 0 {
		return nil, errors.New("replay coverage requires a server identity and an owner authority")
	}
	return &tls.Config{Certificates: []tls.Certificate{identity}, ClientCAs: owners,
		ClientAuth: tls.RequireAndVerifyClientCert, MinVersion: tls.VersionTLS13, SessionTicketsDisabled: true}, nil
}

// Mounted file names. The server's authority directory holds tls.crt, tls.key and owner-ca.crt;
// an owner's identity directory holds tls.crt, tls.key and ledger-ca.crt.
const (
	CertFile     = "tls.crt"
	KeyFile      = "tls.key"
	OwnerCAFile  = "owner-ca.crt"
	LedgerCAFile = "ledger-ca.crt"
)

// LoadServerTLS verifies the authority mount at startup and reloads it on every handshake, so a
// rotated identity or owner authority takes effect without a restart.
func LoadServerTLS(dir string) (*tls.Config, error) {
	config, err := loadServerTLS(dir)
	if err != nil {
		return nil, err
	}
	config.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) { return loadServerTLS(dir) }
	return config, nil
}

func loadServerTLS(dir string) (*tls.Config, error) {
	identity, err := tls.LoadX509KeyPair(filepath.Join(dir, CertFile), filepath.Join(dir, KeyFile))
	if err != nil {
		return nil, err
	}
	owners, err := loadPool(filepath.Join(dir, OwnerCAFile))
	if err != nil {
		return nil, err
	}
	return ServerTLS(identity, owners)
}

func loadPool(path string) (*x509.CertPool, error) {
	pem, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, errors.New("replay coverage trust bundle contains no certificates")
	}
	return pool, nil
}

// NewServer builds the coverage listener. deleted reports a tenant that has been deleted; it is
// required, so a server cannot be built that would write inventory for one.
func NewServer(addr, instance string, tlsConfig *tls.Config, ledger Ledger, deleted func(string) bool) (*http.Server, error) {
	if addr == "" || instance == "" || tlsConfig == nil || ledger == nil || deleted == nil {
		return nil, errors.New("replay coverage requires its own listener, ledger and tenant directory")
	}
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	server := &http.Server{
		Addr: addr, TLSConfig: tlsConfig, Protocols: protocols,
		Handler:           Handler(instance, ledger, deleted, 8),
		ReadHeaderTimeout: time.Second, ReadTimeout: 3 * time.Second, WriteTimeout: serverDeadline + time.Second,
		IdleTimeout: 30 * time.Second, MaxHeaderBytes: 4096,
	}
	// Each request is a new handshake, so it is authenticated against the trust mounted now.
	server.SetKeepAlivesEnabled(false)
	return server, nil
}

// Handler serves the owner operations. See the top of this file for who may call it.
func Handler(instance string, ledger Ledger, deleted func(string) bool, concurrent int) http.Handler {
	slots := make(chan struct{}, max(concurrent, 1))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.VerifiedChains[0]) == 0 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		owner, ok := ownerFromCertificate(r.TLS.VerifiedChains[0][0], instance, time.Now())
		if !ok || ledger == nil || deleted == nil {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), serverDeadline)
		defer cancel()
		var (
			tenant string
			call   func(context.Context) (int64, error)
		)
		switch r.URL.Path {
		case PathInvalidateRoute:
			var req InvalidateRouteRequest
			if !decode(w, r, maxRequestBytes, &req) {
				return
			}
			tenant, call = req.Tenant, func(ctx context.Context) (int64, error) {
				return ledger.InvalidateRoute(ctx, req.Route.route(owner))
			}
		case PathRetireRoute:
			var req RetireRouteRequest
			if !decode(w, r, maxRequestBytes, &req) {
				return
			}
			tenant, call = req.Tenant, func(ctx context.Context) (int64, error) {
				return ledger.RetireRoute(ctx, owner, req.Key)
			}
		case PathInvalidateStream:
			var req InvalidateStreamRequest
			if !decode(w, r, maxRequestBytes, &req) {
				return
			}
			tenant, call = req.Tenant, func(ctx context.Context) (int64, error) {
				return ledger.InvalidateStream(ctx, owner, req.Stream)
			}
		case PathCensus:
			var req CensusRequest
			if !decode(w, r, maxCensusBytes, &req) {
				return
			}
			if len(req.Routes) > MaxCensusRoutes {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			replica := Replica{Name: req.Replica, Incarnation: req.Incarnation}
			if replica.Validate() != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			routes := make([]Route, 0, len(req.Routes))
			for _, wr := range req.Routes {
				routes = append(routes, wr.route(owner))
			}
			tenant, call = req.Tenant, func(ctx context.Context) (int64, error) {
				return ledger.Census(ctx, owner, replica, routes)
			}
		case PathDepart:
			var req DepartRequest
			if !decode(w, r, maxRequestBytes, &req) {
				return
			}
			replica := Replica{Name: req.Replica, Incarnation: req.Incarnation}
			if replica.Validate() != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			tenant, call = req.Tenant, func(ctx context.Context) (int64, error) {
				return ledger.Depart(ctx, owner, replica)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if core.ValidateToken(tenant) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if deleted(tenant) {
			w.WriteHeader(http.StatusGone)
			return
		}
		revision, err := call(core.WithTenant(ctx, tenant))
		switch {
		case err == nil && revision > 0:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(Reply{Revision: revision})
		case errors.Is(err, ErrInvalidRoute):
			w.WriteHeader(http.StatusBadRequest)
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	})
}

func decode(w http.ResponseWriter, r *http.Request, limit int64, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if dec.Decode(dst) != nil || dec.Decode(new(any)) != io.EOF {
		w.WriteHeader(http.StatusBadRequest)
		return false
	}
	return true
}
