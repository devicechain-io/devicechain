// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package replaycoverage

import (
	"crypto/x509"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

// UNVERIFIED TENANT. A tenant the directory cannot show to be active (one that never existed, or
// any tenant while the directory is cold or unreachable) is not written for, and it is not
// reported gone either: the owner sees an outage and retries, and the write lands once the tenant
// resolves.
func TestUnverifiedTenantIsNotWritten(t *testing.T) {
	r := newRig(t)
	es := r.client(t, OwnerEventSources)
	r.setUnverified("ghost", true)

	esCert := r.ownerCA.issue(t, []string{identityURI(string(OwnerEventSources))})
	require.Equal(t, http.StatusServiceUnavailable, r.raw(t, &esCert, PathRetireRoute, `{"tenant":"ghost","key":"listener/old"}`))
	_, err := es.Census(deadline(t, 400*time.Millisecond), "ghost", []Route{esMQTT})
	require.ErrorIs(t, err, ErrUnavailable)
	require.NotErrorIs(t, err, ErrTenantGone)
	require.Empty(t, r.ledger.recorded(), "nothing was written for an unverified tenant")

	// Control: once the directory shows it active, the same census lands.
	r.setUnverified("ghost", false)
	_, err = es.Census(deadline(t, 5*time.Second), "ghost", []Route{esMQTT})
	require.NoError(t, err)
	require.Equal(t, "ghost", r.ledger.recorded()[0].Tenant)
}

// ROTATION GAP. The owner's own identity, expired and awaiting its replacement, is an outage the
// call retries until its deadline, not a refusal: the replacement mounted inside the deadline is
// used. Another owner's identity is still refused at once, expired or not.
func TestExpiredIdentityAwaitingRotationIsRetried(t *testing.T) {
	r := newRig(t)
	uri := []string{identityURI(string(OwnerEventSources))}
	dir := r.mount(t, r.ownerCA.issue(t, uri))
	c, err := NewClient(r.server.URL, dir, testInstance)
	require.NoError(t, err)

	expired := func(leaf *x509.Certificate) {
		leaf.NotBefore, leaf.NotAfter = time.Now().Add(-2*time.Hour), time.Now().Add(-time.Second)
	}
	writeIdentity(t, dir, r.ownerCA.issue(t, uri, expired), r.ledgerCA.der, LedgerCAFile)
	rotated := make(chan struct{})
	go func() {
		defer close(rotated)
		time.Sleep(300 * time.Millisecond)
		writeIdentity(t, dir, r.ownerCA.issue(t, uri), r.ledgerCA.der, LedgerCAFile)
	}()
	_, err = c.InvalidateRoute(deadline(t, 5*time.Second), "acme", esMQTT)
	<-rotated
	require.NoError(t, err, "the replacement mounted inside the deadline was not used")
	require.Len(t, r.ledger.recorded(), 1)

	// With no replacement the call ends as an outage at its deadline.
	writeIdentity(t, dir, r.ownerCA.issue(t, uri, expired), r.ledgerCA.der, LedgerCAFile)
	_, err = c.InvalidateRoute(deadline(t, 300*time.Millisecond), "acme", esMQTT)
	require.ErrorIs(t, err, ErrUnavailable)

	// A process that starts on an expired identity fails its start, as an outage (its restart
	// will find the replacement), not as a refusal.
	_, err = NewClient(r.server.URL, dir, testInstance)
	require.ErrorIs(t, err, ErrUnavailable)

	// Another owner's identity is refused, expired or not.
	writeIdentity(t, dir, r.ownerCA.issue(t, []string{identityURI(string(OwnerDeviceManagement))}, expired), r.ledgerCA.der, LedgerCAFile)
	_, err = c.InvalidateRoute(deadline(t, 2*time.Second), "acme", esMQTT)
	require.ErrorIs(t, err, ErrPermission)
	require.Len(t, r.ledger.recorded(), 1)
}

// allClasses is every class a route may carry.
var allClasses = []Class{ClassDeviceMQTT, ClassBoundHTTP, ClassAssertedCapture, ClassDeviceAuth, ClassSparkplugHost,
	ClassLwM2MServer, ClassUnboundHTTP, ClassIntegration, ClassUnassertedCapture, ClassRawUplink, ClassExternalMQTT,
	ClassNoSourceCapability}

// The largest census a client may send (MaxCensusRoutes routes, every key and name at its longest,
// the longest class) fits the listener's census limit, and goes through end to end.
func TestLargestValidCensusFits(t *testing.T) {
	longest := allClasses[0]
	for _, c := range allClasses {
		if len(c) > len(longest) {
			longest = c
		}
	}
	key := func(i int) string {
		s := fmt.Sprintf("k%d", i)
		return s + strings.Repeat("x", MaxKeyLen-len(s))
	}
	req := CensusRequest{Tenant: strings.Repeat("t", core.MaxTokenLen), Replica: key(0), Incarnation: math.MaxInt64}
	for i := range MaxCensusRoutes {
		req.Routes = append(req.Routes, WireRoute{Key: key(i), Class: longest})
	}
	data, err := json.Marshal(req)
	require.NoError(t, err)
	require.LessOrEqual(t, int64(len(data)), requestLimit(PathCensus), "the largest valid census does not fit the listener's limit")

	r := newRig(t)
	es := r.client(t, OwnerEventSources)
	routes := make([]Route, 0, MaxCensusRoutes)
	for i := range MaxCensusRoutes {
		routes = append(routes, Route{Owner: OwnerEventSources, Key: key(i), Class: ClassNoSourceCapability})
	}
	_, err = es.Census(deadline(t, 10*time.Second), "acme", routes)
	require.NoError(t, err)
	require.Len(t, r.ledger.recorded(), 1)
}

// A request too large for the listener is refused by the client before it is sent.
func TestClientRefusesARequestTheListenerWouldNotRead(t *testing.T) {
	r := newRig(t)
	es := r.client(t, OwnerEventSources)
	// The listener is gone: a request that were sent would retry an outage to its deadline.
	r.server.Close()
	_, err := es.call(deadline(t, 2*time.Second), PathRetireRoute, "acme", RetireRouteRequest{Tenant: "acme", Key: strings.Repeat("k", maxRequestBytes)})
	require.ErrorIs(t, err, ErrInvalidRoute)
	require.Empty(t, r.ledger.recorded())
}

// ADMISSION. The listener holds at most maxConnections connections at once, however many are
// opened and whatever stage they are in (here none of them gets past the TCP accept); a connection
// that closes gives its place to the next one.
func TestListenerBoundsConnections(t *testing.T) {
	var open, peak, accepted atomic.Int64
	server := &http.Server{Addr: "127.0.0.1:0", Handler: http.NotFoundHandler(),
		ConnState: func(_ net.Conn, state http.ConnState) {
			switch state {
			case http.StateNew:
				accepted.Add(1)
				n := open.Add(1)
				for {
					p := peak.Load()
					if n <= p || peak.CompareAndSwap(p, n) {
						break
					}
				}
			case http.StateClosed, http.StateHijacked:
				open.Add(-1)
			}
		}}
	listener, err := Listen(server)
	require.NoError(t, err)
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = server.Serve(listener)
	}()

	var mu sync.Mutex
	var conns []net.Conn
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			_ = c.Close()
		}
	})
	for range 2 * maxConnections {
		c, err := net.Dial("tcp", listener.Addr().String())
		require.NoError(t, err)
		mu.Lock()
		conns = append(conns, c)
		mu.Unlock()
	}
	require.Eventually(t, func() bool { return accepted.Load() == maxConnections }, 5*time.Second, 10*time.Millisecond)
	time.Sleep(200 * time.Millisecond)
	require.EqualValues(t, maxConnections, accepted.Load(), "the listener took more connections than its bound")
	require.LessOrEqual(t, peak.Load(), int64(maxConnections))

	// One closes; one waiting connection takes its place, and no more.
	mu.Lock()
	_ = conns[0].Close()
	mu.Unlock()
	require.Eventually(t, func() bool { return accepted.Load() == maxConnections+1 }, 5*time.Second, 10*time.Millisecond)
	time.Sleep(200 * time.Millisecond)
	require.EqualValues(t, maxConnections+1, accepted.Load())
	require.LessOrEqual(t, peak.Load(), int64(maxConnections))

	// A server closed while connections wait for a place stops serving.
	require.NoError(t, server.Close())
	select {
	case <-served:
	case <-time.After(5 * time.Second):
		t.Fatal("the server did not stop while connections waited for the listener")
	}
}

// A listener closed while every place is taken ends an Accept waiting for one.
func TestLimitListenerCloseEndsAWaitingAccept(t *testing.T) {
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	l := newLimitListener(inner, 1)
	held, err := net.Dial("tcp", inner.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = held.Close() })
	first, err := l.Accept()
	require.NoError(t, err)
	t.Cleanup(func() { _ = first.Close() })

	waiting := make(chan error, 1)
	go func() {
		_, err := l.Accept()
		waiting <- err
	}()
	time.Sleep(100 * time.Millisecond)
	require.NoError(t, l.Close())
	select {
	case err := <-waiting:
		require.ErrorIs(t, err, net.ErrClosed)
	case <-time.After(5 * time.Second):
		t.Fatal("an Accept waiting for a place outlived the listener")
	}
}
