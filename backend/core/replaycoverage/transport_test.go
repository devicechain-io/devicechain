// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package replaycoverage

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

const testInstance = "dc"

type ledgerCall struct {
	Op      string
	Tenant  string
	Owner   Owner
	Route   Route
	Key     string
	Routes  []Route
	Replica Replica
}

// fakeLedger validates like the real ledger does (Route.Validate on the route as the transport
// hands it over) and records what it was asked, under which tenant.
type fakeLedger struct {
	mu    sync.Mutex
	calls []ledgerCall
	fail  int // fail this many calls with an outage first
}

func (l *fakeLedger) record(ctx context.Context, call ledgerCall) (int64, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return 0, core.ErrNoTenant
	}
	call.Tenant = tenant
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fail > 0 {
		l.fail--
		return 0, errors.New("database down")
	}
	l.calls = append(l.calls, call)
	return int64(len(l.calls)), nil
}

func (l *fakeLedger) InvalidateRoute(ctx context.Context, route Route) (int64, error) {
	if err := route.Validate(); err != nil {
		return 0, err
	}
	return l.record(ctx, ledgerCall{Op: "invalidate", Owner: route.Owner, Route: route})
}

func (l *fakeLedger) RetireRoute(ctx context.Context, owner Owner, key string) (int64, error) {
	if err := ValidateKey(key); err != nil {
		return 0, err
	}
	return l.record(ctx, ledgerCall{Op: "retire", Owner: owner, Key: key})
}

func (l *fakeLedger) InvalidateStream(ctx context.Context, owner Owner, stream string) (int64, error) {
	if err := ValidateKey(stream); err != nil {
		return 0, err
	}
	return l.record(ctx, ledgerCall{Op: "stream", Owner: owner, Key: stream})
}

func (l *fakeLedger) Census(ctx context.Context, owner Owner, replica Replica, routes []Route) (int64, error) {
	// The replica is recorded as received: refusing a request without one is the transport's job.
	for _, r := range routes {
		if r.Owner != owner {
			return 0, fmt.Errorf("%w: foreign route in census", ErrInvalidRoute)
		}
		if err := r.Validate(); err != nil {
			return 0, err
		}
	}
	return l.record(ctx, ledgerCall{Op: "census", Owner: owner, Routes: routes, Replica: replica})
}

func (l *fakeLedger) Depart(ctx context.Context, owner Owner, replica Replica) (int64, error) {
	// The replica is recorded as received: refusing a request without one is the transport's job.
	return l.record(ctx, ledgerCall{Op: "depart", Owner: owner, Replica: replica})
}

func (l *fakeLedger) recorded() []ledgerCall {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]ledgerCall(nil), l.calls...)
}

type testCA struct {
	cert *x509.Certificate
	der  []byte
	key  ed25519.PrivateKey
}

func newTestCA(t *testing.T) testCA {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	now := time.Now()
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: now.Add(-time.Minute),
		NotAfter: now.Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return testCA{cert: cert, der: der, key: key}
}

func (ca testCA) pool() *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(ca.cert)
	return p
}

// issue signs a leaf. uris are the URI SANs; alter adjusts the template.
func (ca testCA) issue(t *testing.T, uris []string, alter ...func(*x509.Certificate)) tls.Certificate {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	now := time.Now()
	leaf := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), NotBefore: now.Add(-time.Minute),
		NotAfter: now.Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth},
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}}
	for _, raw := range uris {
		u, err := url.Parse(raw)
		require.NoError(t, err)
		leaf.URIs = append(leaf.URIs, u)
	}
	for _, f := range alter {
		f(leaf)
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, ca.cert, pub, ca.key)
	require.NoError(t, err)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// rigTenants is the rig's tenant directory: deleted tenants are deleted, unverified ones are
// unverified, and every other tenant is active.
type rigTenants struct{ r *rig }

func (d rigTenants) Deleted(tenant string) bool {
	d.r.tenantsMu.Lock()
	defer d.r.tenantsMu.Unlock()
	return d.r.deleted[tenant]
}

func (d rigTenants) GoneOrUnverified(tenant string) bool {
	d.r.tenantsMu.Lock()
	defer d.r.tenantsMu.Unlock()
	return d.r.deleted[tenant] || d.r.unverified[tenant]
}

// setUnverified marks tenant unverified, or verified again.
func (r *rig) setUnverified(tenant string, unverified bool) {
	r.tenantsMu.Lock()
	defer r.tenantsMu.Unlock()
	r.unverified[tenant] = unverified
}

func identityURI(owner string) string { return IdentityScheme + "://" + testInstance + "/" + owner }

func writePEM(t *testing.T, path, kind string, der []byte) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}), 0o600))
}

func writeIdentity(t *testing.T, dir string, cert tls.Certificate, ca []byte, caFile string) {
	t.Helper()
	writePEM(t, filepath.Join(dir, CertFile), "CERTIFICATE", cert.Certificate[0])
	key, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	require.NoError(t, err)
	writePEM(t, filepath.Join(dir, KeyFile), "PRIVATE KEY", key)
	writePEM(t, filepath.Join(dir, caFile), "CERTIFICATE", ca)
}

type rig struct {
	server   *httptest.Server
	ledger   *fakeLedger
	ownerCA  testCA
	ledgerCA testCA
	deleted  map[string]bool
	// unverified tenants are not deleted, and not shown to be active either.
	unverified map[string]bool
	// tenantsMu guards the two maps against a handler still answering a call its client gave up on.
	tenantsMu sync.Mutex
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{ledger: new(fakeLedger), ownerCA: newTestCA(t), ledgerCA: newTestCA(t), deleted: map[string]bool{}, unverified: map[string]bool{}}
	r.server = httptest.NewUnstartedServer(Handler(testInstance, r.ledger, rigTenants{r}, 4))
	serverDir := t.TempDir()
	writeIdentity(t, serverDir, r.ledgerCA.issue(t, nil), r.ownerCA.der, OwnerCAFile)
	var err error
	r.server.TLS, err = LoadServerTLS(serverDir)
	require.NoError(t, err)
	r.server.StartTLS()
	t.Cleanup(r.server.Close)
	return r
}

// client mounts identity (issued by the owner authority unless ca is given) and builds a client.
func (r *rig) mount(t *testing.T, cert tls.Certificate) string {
	t.Helper()
	dir := t.TempDir()
	writeIdentity(t, dir, cert, r.ledgerCA.der, LedgerCAFile)
	return dir
}

func (r *rig) client(t *testing.T, owner Owner) *Client {
	t.Helper()
	c, err := NewClient(r.server.URL, r.mount(t, r.ownerCA.issue(t, []string{identityURI(string(owner))})), testInstance)
	require.NoError(t, err)
	require.Equal(t, owner, c.Owner())
	return c
}

// raw sends body to path with the given client certificate, bypassing the Client's own checks.
func (r *rig) raw(t *testing.T, cert *tls.Certificate, path, body string) int {
	t.Helper()
	config := &tls.Config{RootCAs: r.ledgerCA.pool(), MinVersion: tls.VersionTLS13}
	if cert != nil {
		config.Certificates = []tls.Certificate{*cert}
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: config, DisableKeepAlives: true}}
	reply, err := client.Post(r.server.URL+path, "application/json", strings.NewReader(body))
	if err != nil {
		return 0
	}
	defer reply.Body.Close()
	return reply.StatusCode
}

func deadline(t *testing.T, d time.Duration) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), d)
	t.Cleanup(cancel)
	return ctx
}

var (
	esMQTT = Route{Owner: OwnerEventSources, Key: "listener/mqtt", Class: ClassDeviceMQTT, Binding: "verifier-1"}
	dmAuth = Route{Owner: OwnerDeviceManagement, Key: "binding/x509", Class: ClassDeviceAuth}
)

// The owner the ledger acts for is the certificate's, for every operation, and every call is
// scoped to exactly the tenant it names.
func TestOwnerAndTenantComeFromTheCertificateAndTheRequest(t *testing.T) {
	r := newRig(t)
	es := r.client(t, OwnerEventSources)
	dm := r.client(t, OwnerDeviceManagement)
	ctx := deadline(t, 5*time.Second)

	rev, err := es.InvalidateRoute(ctx, "acme", esMQTT)
	require.NoError(t, err)
	require.EqualValues(t, 1, rev)
	_, err = dm.InvalidateRoute(ctx, "beta", dmAuth)
	require.NoError(t, err)
	_, err = es.RetireRoute(ctx, "acme", "listener/old")
	require.NoError(t, err)
	_, err = dm.InvalidateStream(ctx, "acme", "events-1")
	require.NoError(t, err)
	_, err = es.Census(ctx, "beta", []Route{esMQTT})
	require.NoError(t, err)
	_, err = dm.Census(ctx, "acme", []Route{dmAuth})
	require.NoError(t, err)
	_, err = es.Depart(ctx, "acme")
	require.NoError(t, err)

	require.Equal(t, []ledgerCall{
		{Op: "invalidate", Tenant: "acme", Owner: OwnerEventSources, Route: esMQTT},
		{Op: "invalidate", Tenant: "beta", Owner: OwnerDeviceManagement, Route: dmAuth},
		{Op: "retire", Tenant: "acme", Owner: OwnerEventSources, Key: "listener/old"},
		{Op: "stream", Tenant: "acme", Owner: OwnerDeviceManagement, Key: "events-1"},
		{Op: "census", Tenant: "beta", Owner: OwnerEventSources, Routes: []Route{esMQTT}, Replica: es.Replica()},
		{Op: "census", Tenant: "acme", Owner: OwnerDeviceManagement, Routes: []Route{dmAuth}, Replica: dm.Replica()},
		{Op: "depart", Tenant: "acme", Owner: OwnerEventSources, Replica: es.Replica()},
	}, r.ledger.recorded())
}

// A census and a departure speak for one replica: this process, named by its host and a start
// that later processes exceed. The wire must carry it, and a request without it is refused before
// the ledger.
func TestCensusAndDepartureNameTheReplica(t *testing.T) {
	r := newRig(t)
	es := r.client(t, OwnerEventSources)
	host, err := os.Hostname()
	require.NoError(t, err)
	require.Equal(t, host, es.Replica().Name)
	require.NoError(t, es.Replica().Validate())
	later := r.client(t, OwnerEventSources)
	require.Greater(t, later.Replica().Incarnation, es.Replica().Incarnation, "a later process has a later incarnation")

	esCert := r.ownerCA.issue(t, []string{identityURI(string(OwnerEventSources))})
	for name, body := range map[string]string{
		"census without a replica":     `{"tenant":"acme","routes":[]}`,
		"census without incarnation":   `{"tenant":"acme","replica":"pod-a","routes":[]}`,
		"census with a malformed name": `{"tenant":"acme","replica":"pod a","incarnation":1,"routes":[]}`,
		"census before 1970":           `{"tenant":"acme","replica":"pod-a","incarnation":-1,"routes":[]}`,
	} {
		require.Equal(t, http.StatusBadRequest, r.raw(t, &esCert, PathCensus, body), name)
	}
	for name, body := range map[string]string{
		"departure without a replica":   `{"tenant":"acme"}`,
		"departure without incarnation": `{"tenant":"acme","replica":"pod-a"}`,
		"departure naming an owner":     `{"tenant":"acme","owner":"device-management","replica":"pod-a","incarnation":1}`,
	} {
		require.Equal(t, http.StatusBadRequest, r.raw(t, &esCert, PathDepart, body), name)
	}
	require.Empty(t, r.ledger.recorded())
	// The negative control: the same requests with a replica are taken.
	require.Equal(t, http.StatusOK, r.raw(t, &esCert, PathCensus, `{"tenant":"acme","replica":"pod-a","incarnation":1,"routes":[]}`))
	require.Equal(t, http.StatusOK, r.raw(t, &esCert, PathDepart, `{"tenant":"acme","replica":"pod-a","incarnation":1}`))
	require.Equal(t, []ledgerCall{
		{Op: "census", Tenant: "acme", Owner: OwnerEventSources, Routes: []Route{}, Replica: Replica{Name: "pod-a", Incarnation: 1}},
		{Op: "depart", Tenant: "acme", Owner: OwnerEventSources, Replica: Replica{Name: "pod-a", Incarnation: 1}},
	}, r.ledger.recorded())
}

// WRONG AREA. An owner cannot touch another owner's routes, however the request is shaped.
func TestAnOwnerCannotActForAnotherOwner(t *testing.T) {
	r := newRig(t)
	dmCert := r.ownerCA.issue(t, []string{identityURI(string(OwnerDeviceManagement))})

	// The wire has no owner: naming one is an unknown field, refused before the ledger.
	require.Equal(t, http.StatusBadRequest, r.raw(t, &dmCert, PathInvalidateRoute,
		`{"tenant":"acme","owner":"event-sources","route":{"key":"listener/mqtt","class":"device-mqtt"}}`))
	require.Equal(t, http.StatusBadRequest, r.raw(t, &dmCert, PathInvalidateRoute,
		`{"tenant":"acme","route":{"owner":"event-sources","key":"listener/mqtt","class":"device-mqtt"}}`))
	// ...even where the rest of the request is one device-management may make.
	require.Equal(t, http.StatusBadRequest, r.raw(t, &dmCert, PathInvalidateRoute,
		`{"tenant":"acme","route":{"owner":"event-sources","key":"listener/x","class":"integration"}}`))
	require.Equal(t, http.StatusBadRequest, r.raw(t, &dmCert, PathCensus,
		`{"tenant":"acme","owner":"event-sources","replica":"pod-a","incarnation":1,"routes":[]}`))
	// A provable class of another owner, sent by device-management, is judged as
	// device-management's declaration and refused.
	require.Equal(t, http.StatusBadRequest, r.raw(t, &dmCert, PathInvalidateRoute,
		`{"tenant":"acme","route":{"key":"listener/mqtt","class":"device-mqtt"}}`))
	require.Equal(t, http.StatusBadRequest, r.raw(t, &dmCert, PathCensus,
		`{"tenant":"acme","replica":"pod-a","incarnation":1,"routes":[{"key":"listener/mqtt","class":"device-mqtt"}]}`))
	// The same request from event-sources is accepted: the refusal is the caller, not the body.
	esCert := r.ownerCA.issue(t, []string{identityURI(string(OwnerEventSources))})
	require.Equal(t, http.StatusOK, r.raw(t, &esCert, PathInvalidateRoute,
		`{"tenant":"acme","route":{"key":"listener/mqtt","class":"device-mqtt"}}`))
	require.Len(t, r.ledger.recorded(), 1)

	// The client refuses locally to send another owner's route.
	dm := r.client(t, OwnerDeviceManagement)
	ctx := deadline(t, 5*time.Second)
	_, err := dm.InvalidateRoute(ctx, "acme", esMQTT)
	require.ErrorIs(t, err, ErrPermission)
	_, err = dm.Census(ctx, "acme", []Route{dmAuth, esMQTT})
	require.ErrorIs(t, err, ErrPermission)
	require.Len(t, r.ledger.recorded(), 1)
}

// WRONG AREA / UNAUTHENTICATED. Only a coverage identity of this instance, naming a known owner,
// issued by the owner authority, is a caller.
func TestOnlyAnOwnerIdentityOfThisInstanceIsACaller(t *testing.T) {
	r := newRig(t)
	body := `{"tenant":"acme","key":"listener/old"}`
	for name, uris := range map[string][]string{
		"reading-quota capability": {"devicechain-reading-quota://dc/acme/capture"},
		"another scheme":           {"devicechain-reading-quota://dc/event-sources"},
		"another instance":         {IdentityScheme + "://other/event-sources"},
		"unknown area":             {identityURI("event-processing")},
		"owner with a suffix":      {identityURI("event-sources/x")},
		"no owner":                 {IdentityScheme + "://dc/"},
		"two identities":           {identityURI("event-sources"), identityURI("device-management")},
		"no identity":              nil,
		"query":                    {identityURI("event-sources") + "?as=device-management"},
		"user info":                {IdentityScheme + "://device-management@dc/event-sources"},
	} {
		cert := r.ownerCA.issue(t, uris)
		require.Equal(t, http.StatusForbidden, r.raw(t, &cert, PathRetireRoute, body), name)
	}
	// Issued by another authority: the handshake itself fails.
	stranger := newTestCA(t).issue(t, []string{identityURI("event-sources")})
	require.Zero(t, r.raw(t, &stranger, PathRetireRoute, body), "untrusted issuer")
	// No client certificate at all.
	require.Zero(t, r.raw(t, nil, PathRetireRoute, body), "no certificate")
	require.Empty(t, r.ledger.recorded())

	// A Handler reached without verified TLS (a plain listener) refuses everything.
	rec := httptest.NewRecorder()
	Handler(testInstance, r.ledger, rigTenants{r}, 1).
		ServeHTTP(rec, httptest.NewRequest(http.MethodPost, PathRetireRoute, strings.NewReader(body)))
	require.Equal(t, http.StatusForbidden, rec.Code)
	require.Empty(t, r.ledger.recorded())

	// And a client whose own mount names another instance or a non-owner will not even start.
	_, err := NewClient(r.server.URL, r.mount(t, r.ownerCA.issue(t, []string{IdentityScheme + "://other/event-sources"})), testInstance)
	require.ErrorIs(t, err, ErrPermission)
	_, err = NewClient(r.server.URL, r.mount(t, r.ownerCA.issue(t, []string{"devicechain-reading-quota://dc/acme/capture"})), testInstance)
	require.ErrorIs(t, err, ErrPermission)
}

// An expired coverage certificate is refused by the handler even where the handshake was made.
func TestExpiredIdentityIsRefused(t *testing.T) {
	ca := newTestCA(t)
	cert := ca.issue(t, []string{identityURI("event-sources")})
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	require.NoError(t, err)
	_, ok := ownerFromCertificate(leaf, testInstance, time.Now())
	require.True(t, ok)
	_, ok = ownerFromCertificate(leaf, testInstance, leaf.NotAfter)
	require.False(t, ok)
	_, ok = ownerFromCertificate(leaf, testInstance, leaf.NotBefore.Add(-time.Second))
	require.False(t, ok)
}

// A rotated mount that names another owner is refused at the next call.
func TestRotationToAnotherOwnerIsRefused(t *testing.T) {
	r := newRig(t)
	dir := r.mount(t, r.ownerCA.issue(t, []string{identityURI("event-sources")}))
	c, err := NewClient(r.server.URL, dir, testInstance)
	require.NoError(t, err)
	writeIdentity(t, dir, r.ownerCA.issue(t, []string{identityURI("device-management")}), r.ledgerCA.der, LedgerCAFile)
	_, err = c.InvalidateRoute(deadline(t, 2*time.Second), "acme", esMQTT)
	require.ErrorIs(t, err, ErrPermission)
	require.Empty(t, r.ledger.recorded())
}

// WRONG TENANT. A request names one well-formed tenant, and a deleted tenant is refused.
func TestTenantIsRequiredWellFormedAndNotDeleted(t *testing.T) {
	r := newRig(t)
	es := r.client(t, OwnerEventSources)
	ctx := deadline(t, 5*time.Second)
	esCert := r.ownerCA.issue(t, []string{identityURI(string(OwnerEventSources))})
	for _, body := range []string{
		`{"key":"listener/old"}`,
		`{"tenant":"","key":"listener/old"}`,
		`{"tenant":"acme beta","key":"listener/old"}`,
		`{"tenant":"acme/beta","key":"listener/old"}`,
	} {
		require.Equal(t, http.StatusBadRequest, r.raw(t, &esCert, PathRetireRoute, body), body)
	}
	_, err := es.RetireRoute(ctx, "", "listener/old")
	require.ErrorIs(t, err, ErrInvalidRoute)

	r.deleted["gone"] = true
	_, err = es.InvalidateRoute(ctx, "gone", esMQTT)
	require.ErrorIs(t, err, ErrTenantGone)
	_, err = es.Census(ctx, "gone", nil)
	require.ErrorIs(t, err, ErrTenantGone)
	require.Empty(t, r.ledger.recorded())

	// Control: the same call for a live tenant goes through, scoped to it.
	_, err = es.InvalidateRoute(ctx, "acme", esMQTT)
	require.NoError(t, err)
	require.Equal(t, "acme", r.ledger.recorded()[0].Tenant)
}

// LEDGER DOWN. The client never reports success the ledger did not confirm: an outage, a ledger
// error, an unreachable listener or an event-management that does not serve the path all end in
// ErrUnavailable at the caller's deadline.
func TestLedgerDownFailsClosed(t *testing.T) {
	r := newRig(t)
	es := r.client(t, OwnerEventSources)

	r.ledger.fail = 1 << 30
	_, err := es.InvalidateRoute(deadline(t, 400*time.Millisecond), "acme", esMQTT)
	require.ErrorIs(t, err, ErrUnavailable)
	require.Empty(t, r.ledger.recorded())
	esCert := r.ownerCA.issue(t, []string{identityURI(string(OwnerEventSources))})
	require.Equal(t, http.StatusServiceUnavailable, r.raw(t, &esCert, PathRetireRoute, `{"tenant":"acme","key":"listener/old"}`),
		"a ledger error is an outage on the wire, never a success")

	// A transient outage is retried until it clears.
	r.ledger.mu.Lock()
	r.ledger.fail = 2
	r.ledger.mu.Unlock()
	rev, err := es.InvalidateRoute(deadline(t, 5*time.Second), "acme", esMQTT)
	require.NoError(t, err)
	require.EqualValues(t, 1, rev)

	// An older event-management: the listener answers, but not this path.
	old := httptest.NewUnstartedServer(http.NotFoundHandler())
	old.TLS = r.server.TLS
	old.StartTLS()
	t.Cleanup(old.Close)
	c, err := NewClient(old.URL, r.mount(t, r.ownerCA.issue(t, []string{identityURI("event-sources")})), testInstance)
	require.NoError(t, err)
	_, err = c.InvalidateRoute(deadline(t, 300*time.Millisecond), "acme", esMQTT)
	require.ErrorIs(t, err, ErrUnavailable)

	// A malformed success is not a success.
	bad := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"revision":0}`))
	}))
	bad.TLS = r.server.TLS
	bad.StartTLS()
	t.Cleanup(bad.Close)
	c, err = NewClient(bad.URL, r.mount(t, r.ownerCA.issue(t, []string{identityURI("event-sources")})), testInstance)
	require.NoError(t, err)
	_, err = c.InvalidateRoute(deadline(t, 300*time.Millisecond), "acme", esMQTT)
	require.ErrorIs(t, err, ErrUnavailable)

	// Nothing listening at all.
	r.server.Close()
	_, err = es.InvalidateRoute(deadline(t, 300*time.Millisecond), "acme", esMQTT)
	require.ErrorIs(t, err, ErrUnavailable)
}

func TestCallsNeedADeadline(t *testing.T) {
	r := newRig(t)
	es := r.client(t, OwnerEventSources)
	_, err := es.InvalidateRoute(context.Background(), "acme", esMQTT)
	require.ErrorIs(t, err, ErrNoDeadline)
	require.Empty(t, r.ledger.recorded())
}

func TestCensusIsBounded(t *testing.T) {
	r := newRig(t)
	es := r.client(t, OwnerEventSources)
	routes := make([]Route, MaxCensusRoutes+1)
	for i := range routes {
		routes[i] = Route{Owner: OwnerEventSources, Key: fmt.Sprintf("r%d", i), Class: ClassDeviceMQTT}
	}
	_, err := es.Census(deadline(t, 2*time.Second), "acme", routes)
	require.ErrorIs(t, err, ErrInvalidRoute)
	// The client refuses it itself: against an unreachable ledger it is still a refusal.
	offline, err := NewClient("https://127.0.0.1:1", r.mount(t, r.ownerCA.issue(t, []string{identityURI("event-sources")})), testInstance)
	require.NoError(t, err)
	_, err = offline.Census(deadline(t, 300*time.Millisecond), "acme", routes)
	require.ErrorIs(t, err, ErrInvalidRoute)
	require.NotErrorIs(t, err, ErrUnavailable)

	var body bytes.Buffer
	body.WriteString(`{"tenant":"acme","replica":"pod-a","incarnation":1,"routes":[`)
	for i := range routes {
		if i > 0 {
			body.WriteString(",")
		}
		fmt.Fprintf(&body, `{"key":"r%d","class":"device-mqtt"}`, i)
	}
	body.WriteString(`]}`)
	esCert := r.ownerCA.issue(t, []string{identityURI(string(OwnerEventSources))})
	require.Equal(t, http.StatusBadRequest, r.raw(t, &esCert, PathCensus, body.String()))
	require.Empty(t, r.ledger.recorded())

	_, err = es.Census(deadline(t, 5*time.Second), "acme", routes[:MaxCensusRoutes])
	require.NoError(t, err)
}

func TestHalfConfiguredOwnerFailsAtStartup(t *testing.T) {
	t.Setenv(EnvEndpoint, "")
	t.Setenv(EnvIdentityDir, "")
	c, err := LoadClient(testInstance)
	require.NoError(t, err)
	require.Nil(t, c)
	t.Setenv(EnvEndpoint, "https://127.0.0.1:1")
	_, err = LoadClient(testInstance)
	require.Error(t, err)
	t.Setenv(EnvIdentityDir, t.TempDir())
	_, err = LoadClient(testInstance)
	require.Error(t, err, "an empty identity mount")
	for _, endpoint := range []string{"http://127.0.0.1:1", "https://127.0.0.1:1/path", "https://u@127.0.0.1:1", "https://"} {
		_, err = NewClient(endpoint, t.TempDir(), testInstance)
		require.Error(t, err, endpoint)
	}
}

// Replay is locked off: an owner gets no client and calls nothing, whatever is mounted.
func TestOwnersCallNothingWhileReplayIsLocked(t *testing.T) {
	r := newRig(t)
	t.Setenv(EnvEndpoint, r.server.URL)
	t.Setenv(EnvIdentityDir, r.mount(t, r.ownerCA.issue(t, []string{identityURI("event-sources")})))
	c, err := LoadActivatedClient(testInstance)
	require.NoError(t, err)
	require.Nil(t, c)
	// Control: the same environment loads a working client when asked directly.
	c, err = LoadClient(testInstance)
	require.NoError(t, err)
	require.Equal(t, OwnerEventSources, c.Owner())
}

func TestServerRefusesIncompleteConstruction(t *testing.T) {
	ca := newTestCA(t)
	config, err := ServerTLS(ca.issue(t, nil), ca.pool())
	require.NoError(t, err)
	ledger := new(fakeLedger)
	deleted := rigTenants{&rig{deleted: map[string]bool{}, unverified: map[string]bool{}}}
	_, err = NewServer("127.0.0.1:0", testInstance, config, ledger, deleted)
	require.NoError(t, err)
	_, err = NewServer("127.0.0.1:0", testInstance, config, ledger, nil)
	require.Error(t, err, "a server with no tenant directory")
	_, err = NewServer("127.0.0.1:0", "", config, ledger, deleted)
	require.Error(t, err)
	_, err = ServerTLS(ca.issue(t, nil), x509.NewCertPool())
	require.Error(t, err, "an empty owner authority")
	require.Equal(t, tls.RequireAndVerifyClientCert, config.ClientAuth)
}

// A replica that has departed a tenant takes no further census for it: a renewal that loses the
// race with the departure would otherwise bring the departed process back to the ledger, where its
// lease lapses and blocks its owner's coverage until the quarantine.
func TestNoCensusAfterDeparture(t *testing.T) {
	r := newRig(t)
	es := r.client(t, OwnerEventSources)
	ctx := deadline(t, 5*time.Second)
	_, err := es.Census(ctx, "acme", []Route{esMQTT})
	require.NoError(t, err)
	_, err = es.Depart(ctx, "acme")
	require.NoError(t, err)
	_, err = es.Census(ctx, "acme", []Route{esMQTT})
	require.ErrorIs(t, err, ErrDeparted)
	// Another tenant is untouched.
	_, err = es.Census(ctx, "beta", []Route{esMQTT})
	require.NoError(t, err)
	require.Equal(t, []ledgerCall{
		{Op: "census", Tenant: "acme", Owner: OwnerEventSources, Routes: []Route{esMQTT}, Replica: es.Replica()},
		{Op: "depart", Tenant: "acme", Owner: OwnerEventSources, Replica: es.Replica()},
		{Op: "census", Tenant: "beta", Owner: OwnerEventSources, Routes: []Route{esMQTT}, Replica: es.Replica()},
	}, r.ledger.recorded())
}

// A departure waits for a census of the same tenant that is still running (retrying, say), so
// the census cannot land after it.
func TestDepartureWaitsForARunningCensus(t *testing.T) {
	r := newRig(t)
	es := r.client(t, OwnerEventSources)
	release, err := es.hold(deadline(t, time.Second), "acme", false)
	require.NoError(t, err)
	_, err = es.Depart(deadline(t, 50*time.Millisecond), "acme")
	require.ErrorIs(t, err, ErrUnavailable)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Empty(t, r.ledger.recorded())
	release()

	ctx := deadline(t, 5*time.Second)
	_, err = es.Census(ctx, "acme", []Route{esMQTT})
	require.ErrorIs(t, err, ErrDeparted)
	require.Empty(t, r.ledger.recorded())
	_, err = es.Census(ctx, "beta", []Route{esMQTT})
	require.NoError(t, err)
	_, err = es.Depart(ctx, "acme")
	require.NoError(t, err)
	require.Equal(t, []ledgerCall{
		{Op: "census", Tenant: "beta", Owner: OwnerEventSources, Routes: []Route{esMQTT}, Replica: es.Replica()},
		{Op: "depart", Tenant: "acme", Owner: OwnerEventSources, Replica: es.Replica()},
	}, r.ledger.recorded())
}

// A replica tracks its own lease per tenant: it has lapsed until a census succeeds, and again
// once ReplicaLease has passed since the last one began. A refused census does not renew it.
func TestAReplicaKnowsWhenItsCensusHasLapsed(t *testing.T) {
	r := newRig(t)
	es := r.client(t, OwnerEventSources)
	ctx := deadline(t, 5*time.Second)
	require.True(t, es.Lapsed("acme", time.Now()), "no census yet")
	before := time.Now()
	_, err := es.Census(ctx, "acme", []Route{esMQTT})
	require.NoError(t, err)
	last := es.LastCensus("acme")
	require.False(t, last.Before(before))
	require.False(t, es.Lapsed("acme", last.Add(ReplicaLease-time.Nanosecond)))
	require.True(t, es.Lapsed("acme", last.Add(ReplicaLease)))
	require.True(t, es.Lapsed("beta", time.Now()), "a lease is per tenant")

	// A census the ledger refuses renews nothing.
	r.deleted["acme"] = true
	_, err = es.Census(ctx, "acme", []Route{esMQTT})
	require.ErrorIs(t, err, ErrTenantGone)
	require.Equal(t, last, es.LastCensus("acme"))
}

// The replica is named by the pod's UID when the chart passes it, and by the hostname otherwise.
func TestTheReplicaIsNamedByThePodUID(t *testing.T) {
	r := newRig(t)
	t.Setenv(EnvPodUID, "6f1c2e0a-3b4d-4e5f-8a9b-0c1d2e3f4a5b")
	require.Equal(t, "6f1c2e0a-3b4d-4e5f-8a9b-0c1d2e3f4a5b", r.client(t, OwnerEventSources).Replica().Name)
	t.Setenv(EnvPodUID, "")
	host, err := os.Hostname()
	require.NoError(t, err)
	require.Equal(t, host, r.client(t, OwnerEventSources).Replica().Name)
	t.Setenv(EnvPodUID, "not a key")
	_, err = NewClient(r.server.URL, r.mount(t, r.ownerCA.issue(t, []string{identityURI(string(OwnerEventSources))})), testInstance)
	require.Error(t, err, "a malformed name fails at startup")
}
