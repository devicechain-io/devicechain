// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/partition"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

type wireAPI struct {
	mirror   PlacementMirror
	boots    []ShadowBoot
	writes   atomic.Int32
	observed time.Time
	resume   <-chan struct{}
	refuse   error
	checked  []string
}

func (a *wireAPI) CheckRelease(ctx context.Context) error {
	tenant, _ := core.TenantFromContext(ctx)
	check, _ := ctx.Value(placementKey{}).(placementCheck)
	if !check.released {
		return ErrOwnerProof
	}
	a.checked = append(a.checked, tenant)
	return a.refuse
}

func (a *wireAPI) AnswerControlOperation(ctx context.Context, p *OwnerProcess, request []byte) ([]byte, error) {
	return p.Answer(request, func(o OwnerOperation) (time.Time, error) {
		if !o.Authenticated() || !a.observed.Before(o.Deadline) {
			return time.Time{}, ErrOwnerProof
		}
		if a.resume != nil {
			<-a.resume
		}
		a.writes.Add(1)
		return a.observed, nil
	})
}

func (a *wireAPI) AnswerControlFloor(ctx context.Context, p *OwnerProcess, raw []byte) ([]byte, error) {
	return p.AnswerFloor(ctx, DeviceManagement, raw, a.mirror, func(ctx context.Context, s Continuity, _ []byte) (rdb.TenantIncarnation, time.Time, error) {
		if tenant, ok := core.TenantFromContext(ctx); !ok || tenant != s.TenantId {
			return rdb.TenantIncarnation{}, time.Time{}, ErrOwnerProof
		}
		return rdb.TenantIncarnation{Known: true}, a.observed, nil
	})
}

func (a *wireAPI) AnswerDelivery(ctx context.Context, p *OwnerProcess, raw []byte) ([]byte, error) {
	return p.AnswerDelivery(raw, func(DeliveryOperation) (time.Time, error) { return a.observed, nil })
}

func (a *wireAPI) AnswerRegistered(ctx context.Context, p *OwnerProcess, raw []byte) ([]byte, error) {
	return p.AnswerRegistered(raw, func(OwnerOperation) ([]ShadowBoot, time.Time, error) { return a.boots, a.observed, nil })
}

type reviewAPI struct {
	*wireAPI
	review func(PublisherReview) (PublisherReviewed, error)
}

func (a reviewAPI) ReviewPublisher(_ context.Context, q PublisherReview) (PublisherReviewed, error) {
	return a.review(q)
}

func ownerStatus(h http.Handler, source int, action string, body io.Reader) int {
	r := httptest.NewRequest(http.MethodPost, ownerPrefix+action, body)
	r.RemoteAddr = fmt.Sprintf("192.0.2.%d:1234", source)
	r.Header.Set("Content-Type", ownerMedia)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code
}

func TestOwnerWorkerRefusalPreservesAllowance(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newOperationFixture(t)
		tr, renew := f.renewalFixture(t, time.Second)
		resume := make(chan struct{})
		tr.api = &wireAPI{observed: f.now, resume: resume}
		h := tr.newServer(t.Context()).Handler
		// The same UM source sends operations for a different tenant.
		tenant := f.op.TenantId
		f.op.TenantId = "other"
		f.op.Continuity = f.statement(t)
		op := f.authorize(t, f.op)
		done := make(chan int, 6)
		func() {
			defer close(resume)
			for source := 1; source <= 6; source++ {
				go func() { done <- ownerStatus(h, source, "operation", bytes.NewReader(op)) }()
				if source == 1 {
					synctest.Wait()
					for range 60 {
						require.Equal(t, 429, ownerStatus(h, 1, "operation", nil), "per-source worker reserve")
					}
				}
			}
			synctest.Wait()
			require.Empty(t, done, "all ordinary workers should be busy")
			require.Equal(t, 429, ownerStatus(h, 7, "identify", nil), "global worker reserve")
			require.Equal(t, 200, ownerStatus(h, 1, "renew", bytes.NewReader(renew)))
			_, err := tr.Released(core.WithTenant(t.Context(), tenant))
			require.NoError(t, err)
		}()
		for range 6 {
			require.Equal(t, 200, <-done)
		}
		require.Equal(t, 200, ownerStatus(h, 1, "operation", bytes.NewReader(op)), "worker refusals spent the allowance")
	})
}

func TestOwnerRenewalWorkerBounds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := NewOwnerTransport(nil, nil).newServer(t.Context()).Handler
		done := make(chan int, 8)
		for i := range 8 {
			reader, writer := io.Pipe()
			defer writer.Close()
			go func() { done <- ownerStatus(h, i/2+1, "renew", reader) }()
			if i == 1 {
				synctest.Wait()
				require.Equal(t, 429, ownerStatus(h, 1, "renew", nil), "per-source worker limit")
			}
		}
		synctest.Wait()
		require.Empty(t, done)
		// The renewal window is far from full. Only the places hold back an unsigned flood.
		for source := 5; source <= 200; source++ {
			require.Equal(t, 429, ownerStatus(h, source, "renew", untouchedBody{t}), "global worker limit")
		}
	})
}

func TestOwnerRenewalsHaveTheirOwnWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr, renew := newOperationFixture(t).renewalFixture(t, 20*time.Second)
		h := tr.newServer(t.Context()).Handler
		// Empty requests reach validation (400) only when admitted.
		spend := func(source, n int, action string) {
			t.Helper()
			for range n {
				require.Equal(t, 400, ownerStatus(h, source, action, nil))
			}
		}
		for source := 1; source <= 5; source++ {
			spend(source, 60, "operation")
			require.Equal(t, 429, ownerStatus(h, source, "operation", nil), "per-source rate limit")
		}
		require.Equal(t, 429, ownerStatus(h, 6, "floor", nil), "global rate limit")
		for source := 1; source <= 3; source++ {
			require.Equal(t, 200, ownerStatus(h, source, "renew", bytes.NewReader(renew)), "other routes spent the renewals")
			spend(source, 999, "renew")
			require.Equal(t, 429, ownerStatus(h, source, "renew", nil), "per-source renewal limit")
		}
		require.Equal(t, 429, ownerStatus(h, 4, "renew", nil), "global renewal limit")
		time.Sleep(10 * time.Second)
		spend(1, 1, "operation")
		require.Equal(t, 200, ownerStatus(h, 1, "renew", bytes.NewReader(renew)), "rate refusals must return places")
	})
}

type untouchedBody struct{ t *testing.T }

func (b untouchedBody) Read([]byte) (int, error) {
	b.t.Error("a refused request was read")
	return 0, io.EOF
}

func TestRegisteredTLS(t *testing.T) {
	f := newOperationFixture(t)
	f.op.Owner, f.op.Boot.Area, f.op.Action = CommandDelivery, CommandDelivery, ReceiptWritersIdle
	f.op.PlacementGroup = 0
	f.op.Continuity = f.statement(t)
	f.enrol(t, f.op.Boot, f.issuer)
	request := f.authorize(t, f.op)
	addr := serveWire(t, NewOwnerTransport(f.p, &wireAPI{observed: f.now, boots: []ShadowBoot{}}), nil)
	_, _, err := callOwner(t.Context(), addr, f.op.Boot, f.keys(), "registered", request)
	require.NoError(t, err)

	large := &wireAPI{observed: f.now}
	for i := range 1024 {
		large.boots = append(large.boots, ShadowBoot{BootID: fmt.Sprintf("%064x", i), PodName: "cd", PodUID: "uid"})
	}
	addr = serveWire(t, NewOwnerTransport(f.p, large), nil)
	client := http.Client{Transport: &http.Transport{TLSClientConfig: ownerTLS(f.op.Boot, f.keys().Live, new(OwnerBoot)), DisableCompression: true, DisableKeepAlives: true}, Timeout: 3 * time.Second}
	resp, err := client.Post("https://"+addr+ownerPrefix+"registered", ownerMedia, bytes.NewReader(request))
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusRequestEntityTooLarge, resp.StatusCode, "oversize registry")
}

type watchProbe struct {
	PlacementSource
	entered chan struct{}
	resume  chan struct{}
}

func (s *watchProbe) Conn() *nats.Conn {
	close(s.entered)
	<-s.resume
	return nil
}

func TestOwnerTransportCompiledOff(t *testing.T) {
	// Stop here on an enforced build: the watcher started below would panic and end the whole binary.
	require.False(t, control.Enforced)
	f := newOperationFixture(t)
	f.p.instance, f.p.hello.PodName = f.op.Boot.Instance, f.op.Boot.PodName
	key := bytes.Clone(f.p.key)
	api := &wireAPI{observed: f.now}
	tr := NewOwnerTransport(f.p, api)
	source := &watchProbe{entered: make(chan struct{}), resume: make(chan struct{})}
	close(source.resume)
	listened := false
	tr.listen = func(string, string) (net.Listener, error) {
		listened = true
		return net.Listen("tcp", "127.0.0.1:0")
	}
	tr.Start(t.Context(), source)
	if tr.cancel != nil {
		select {
		case <-source.entered:
		case <-time.After(time.Second):
		}
	}
	require.NoError(t, tr.Stop(t.Context()))
	select {
	case <-source.entered:
		t.Error("placement watch contacted the manager while compiled off")
	default:
	}
	if listened {
		t.Error("owner listener started while compiled off")
	}
	require.Nil(t, tr.server)
	require.Nil(t, tr.cancel)
	require.Empty(t, tr.releases)
	var dials atomic.Int32
	ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{ConnectStart: func(_, _ string) { dials.Add(1) }})
	_, _, err := CallOwner(ctx, "127.0.0.1", f.op.Boot, f.keys(), "operation", f.authorize(t, f.op))
	require.Zero(t, dials.Load(), "owner dial attempted while compiled off")
	require.ErrorIs(t, err, ErrOwnerProof)
	require.Zero(t, api.writes.Load())
	require.True(t, bytes.Equal(key, f.p.key))
	require.Nil(t, f.p.task)
}

func TestOwnerStopBoundsWatchSetup(t *testing.T) {
	tr := NewOwnerTransport(newOperationFixture(t).p, nil)
	source := &watchProbe{entered: make(chan struct{}), resume: make(chan struct{})}
	defer close(source.resume)
	tr.start(t.Context(), source, func(string, string) (net.Listener, error) {
		return net.Listen("tcp", "127.0.0.1:0")
	})
	require.NotNil(t, tr.server)
	<-source.entered
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	require.NoError(t, tr.Stop(ctx), "the listener does not wait for the placement watch")
	tr.StopPlacement(ctx)
	require.NoError(t, ctx.Err(), "owner shutdown consumed the service teardown budget")
}

// Stop must not report success while a request can still use the database, even when the
// request ignores its cancelled context and its connection is already closed.
func TestOwnerStopJoinsRequests(t *testing.T) {
	tr := NewOwnerTransport(newOperationFixture(t).p, nil)
	entered, release := make(chan struct{}), make(chan struct{})
	tr.start(t.Context(), noBroker{}, func(string, string) (net.Listener, error) {
		return net.Listen("tcp", "127.0.0.1:0")
	})
	tr.requests.RLock()
	go func() { close(entered); <-release; tr.requests.RUnlock() }()
	<-entered
	short, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	server := tr.server
	require.ErrorIs(t, tr.Stop(short), context.DeadlineExceeded)
	w := httptest.NewRecorder()
	server.Handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, ownerRenewPath, nil))
	require.Equal(t, http.StatusServiceUnavailable, w.Code, "a request was accepted during the stop")
	close(release)
	require.Eventually(t, func() bool { return !tr.requests.TryRLock() }, time.Second, time.Millisecond)
	tr.StopPlacement(t.Context())
}

type noBroker struct{ PlacementSource }

func (noBroker) Conn() *nats.Conn { return nil }

// Shutdown cancels the context the transport was started with, then stops the listener. The
// writers it is still draining read the mirror until StopPlacement.
func TestPlacementOutlivesTheListener(t *testing.T) {
	tr := NewOwnerTransport(newOperationFixture(t).p, nil)
	ctx, cancel := context.WithCancel(t.Context())
	tr.start(ctx, noBroker{}, func(string, string) (net.Listener, error) {
		return net.Listen("tcp", "127.0.0.1:0")
	})
	require.True(t, tr.Serving())
	cancel()
	require.NoError(t, tr.Stop(t.Context()))
	select {
	case <-tr.done:
		t.Fatal("the placement watch ended with the listener")
	case <-time.After(50 * time.Millisecond):
	}
	tr.StopPlacement(t.Context())
	select {
	case <-tr.done:
	default:
		t.Fatal("StopPlacement returned with the watch running")
	}
	require.False(t, tr.Serving())
}

func serveWire(t *testing.T, tr *OwnerTransport, override http.Handler) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	srv := tr.newServer(t.Context())
	if override != nil {
		srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// As the real handler does. Answering first can close the connection
			// while the client still writes, which it reports as a broken pipe.
			_, _ = io.Copy(io.Discard, r.Body)
			override.ServeHTTP(w, r)
		})
	}
	done := make(chan error, 1)
	go func() { done <- srv.ServeTLS(LimitOwnerConnections(l), "", "") }()
	t.Cleanup(func() { _ = srv.Close(); require.ErrorIs(t, <-done, http.ErrServerClosed) })
	return l.Addr().String()
}

func TestRouteOperationTLS(t *testing.T) {
	f := newOperationFixture(t)
	m := manifestFixture()
	q := routeRequest(t, f, m)
	payload, err := q.Encode(m.RoutePin, f.keys().Live, f.now)
	require.NoError(t, err)
	request := signed(t, PurposeActivationBinding, f.issuer, payload)
	tr := NewOwnerTransport(f.p, &wireAPI{observed: f.now})
	closed := serveWire(t, tr, nil)
	_, _, err = callOwner(t.Context(), closed, q.Operation.Boot, f.keys(), "route-operation", request)
	require.ErrorIs(t, err, ErrOwnerProof, "the route has no production manifest handler")

	tr = NewOwnerTransport(f.p, nil)
	tr.RouteOperation = func(_ context.Context, p *OwnerProcess, raw []byte) ([]byte, error) {
		return p.AnswerRouteOperation(raw, m.RoutePin, q.ManifestHash, func(got RouteOperation, _ RouteContinuity) (time.Time, error) {
			if got.Operation.Authenticated() {
				return time.Time{}, ErrOwnerProof
			}
			return f.now, nil
		})
	}
	addr := serveWire(t, tr, nil)
	answer, peer, err := callOwner(t.Context(), addr, q.Operation.Boot, f.keys(), "route-operation", request)
	require.NoError(t, err)
	require.Equal(t, q.Operation.Boot, peer)
	_, err = q.VerifyReceipt(request, answer, f.keys(), m.RoutePin, f.now)
	require.NoError(t, err)

	// The same peer replays its answer to an earlier request.
	next := routeRequest(t, f, m)
	payload, err = next.Encode(m.RoutePin, f.keys().Live, f.now)
	require.NoError(t, err)
	replay := serveWire(t, tr, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", ownerMedia)
		_, _ = w.Write(answer)
	}))
	_, _, err = callOwner(t.Context(), replay, q.Operation.Boot, f.keys(), "route-operation", signed(t, PurposeActivationBinding, f.issuer, payload))
	require.ErrorIs(t, err, ErrOwnerProof, "an answer to another request left the transport")

	// The owner applies nothing for a manifest it does not hold, and signs
	// nothing when apply fails or commits too late.
	applied := 0
	answerWith := func(hash []byte, at time.Time, failure error) error {
		_, err := f.p.AnswerRouteOperation(request, m.RoutePin, hash, func(RouteOperation, RouteContinuity) (time.Time, error) {
			applied++
			return at, failure
		})
		return err
	}
	require.ErrorIs(t, answerWith(make([]byte, 32), f.now, nil), ErrOwnerProof)
	require.Zero(t, applied)
	require.ErrorIs(t, answerWith(q.ManifestHash, f.now, ErrStoreUnavailable), ErrStoreUnavailable)
	require.ErrorIs(t, answerWith(q.ManifestHash, q.Operation.Deadline, nil), ErrOwnerProof)
	require.Equal(t, 2, applied)

	// A new key on the same pod cannot take over the original boot's slot.
	f.p = NewOwner(nil, q.Operation.Owner)
	boot := q.Operation.Boot
	boot.KeyID = f.p.KeyID()
	f.enrol(t, boot, f.issuer)
	var reached atomic.Bool
	addr = serveWire(t, NewOwnerTransport(f.p, nil), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached.Store(true)
		w.WriteHeader(http.StatusConflict)
	}))
	_, _, err = callOwner(t.Context(), addr, q.Operation.Boot, f.keys(), "route-operation", request)
	require.Error(t, err)
	require.False(t, reached.Load(), "a restart under the same pod was accepted by TLS")
}

func TestOwnerPublisherBrokerLook(t *testing.T) {
	f := newOperationFixture(t)
	tr := NewOwnerTransport(f.p, nil)
	b := f.op.Boot
	b.KeyID = ""
	q := PublisherBrokerLook{Look: ShadowLook{ShadowBoot: ShadowBoot{BootID: "cd-key", PodName: "cd", PodUID: "cd-pod"}, LookID: "look"},
		Pods: map[string]string{"dc-nats-0": "broker"}}
	observed := ShadowBrokerObservation{BootID: q.Look.BootID, LookID: q.Look.LookID, Direct: true,
		Servers: map[string]ShadowServerObservation{"dc-nats-0": {ID: "server", PodUID: q.Pods["dc-nats-0"]}}}
	var calls atomic.Int32
	tr.PublisherBrokers = func(ctx context.Context, got PublisherBrokerLook) (ShadowBrokerObservation, error) {
		calls.Add(1)
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > time.Second || got.Look != q.Look || got.Pods["dc-nats-0"] != q.Pods["dc-nats-0"] {
			return ShadowBrokerObservation{}, ErrOwnerProof
		}
		return observed, nil
	}
	addr := serveWire(t, tr, nil)
	request := func() []byte {
		data, err := NewPublisherBrokerChallenge(b, time.Now().UTC().Add(time.Second), q)
		require.NoError(t, err)
		return signed(t, PurposeIdentify, f.issuer, data)
	}
	first := request()
	answer, peer, err := callOwner(t.Context(), addr, b, f.keys(), "identify", first)
	require.NoError(t, err)
	look, err := VerifyPublisherBrokerLook(peer, first, answer, f.keys().Live, time.Now())
	require.NoError(t, err)
	require.Equal(t, observed, look)
	require.EqualValues(t, 1, calls.Load())

	replay := serveWire(t, tr, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", ownerMedia)
		_, _ = w.Write(answer)
	}))
	_, _, err = callOwner(t.Context(), replay, b, f.keys(), "identify", request())
	require.ErrorIs(t, err, ErrOwnerProof, "the same look still requires a fresh signed challenge")
}

func TestOwnerPublisherReview(t *testing.T) {
	f := newOperationFixture(t)
	b := f.op.Boot
	b.Area = CommandDelivery
	f.enrol(t, b, f.issuer)
	seen := ShadowCensusObservation{ShadowLook: ShadowLook{ShadowBoot: ShadowBoot{BootID: "b", PodName: "cd", PodUID: "u"}, LookID: "look"}}
	list, begin, finish := PublisherReview{After: "a"}, PublisherReview{Begin: "b"}, PublisherReview{Finish: &seen}
	boots := PublisherReviewed{Boots: []ShadowBoot{seen.ShadowBoot}}
	look := PublisherReviewed{Look: &seen.ShadowLook}
	other := PublisherReviewed{Look: &ShadowLook{ShadowBoot: ShadowBoot{BootID: "peer"}, LookID: "look"}}
	call := func(q PublisherReview, reply PublisherReviewed) (PublisherReviewed, error) {
		addr := serveWire(t, NewOwnerTransport(f.p, reviewAPI{&wireAPI{}, func(got PublisherReview) (PublisherReviewed, error) {
			q.Instance = b.Instance
			require.Equal(t, q, got)
			return reply, nil
		}}), nil)
		data, err := NewPublisherReviewChallenge(b, time.Now().UTC().Add(time.Second), q)
		require.NoError(t, err)
		request := signed(t, PurposeIdentify, f.issuer, data)
		answer, peer, err := callOwner(t.Context(), addr, b, f.keys(), "identify", request)
		if err != nil {
			return PublisherReviewed{}, err
		}
		return VerifyPublisherReview(peer, request, answer, f.keys().Live, time.Now())
	}
	for name, c := range map[string]struct {
		q     PublisherReview
		reply PublisherReviewed
		ok    bool
	}{
		"list":                    {list, boots, true},
		"empty list":              {list, PublisherReviewed{}, true},
		"list from before cursor": {PublisherReview{After: "b"}, boots, false},
		"list with a look":        {list, look, false},
		"begin":                   {begin, look, true},
		"begin of a cleared boot": {begin, PublisherReviewed{}, true},
		"look at another boot":    {begin, other, false},
		"begin with boots":        {begin, boots, false},
		"finish":                  {finish, PublisherReviewed{}, true},
		"finish with a look":      {finish, look, false},
		"two steps":               {PublisherReview{Begin: "b", Finish: &seen}, PublisherReviewed{}, false},
		"finish without a look":   {PublisherReview{Finish: &ShadowCensusObservation{}}, PublisherReviewed{}, false},
		"inspect":                 {PublisherReview{Inspect: "b"}, PublisherReviewed{Blocked: &BlockedPublisher{ShadowBoot: seen.ShadowBoot}}, true},
		"inspect of another boot": {PublisherReview{Inspect: "a"}, PublisherReviewed{Blocked: &BlockedPublisher{ShadowBoot: seen.ShadowBoot}}, false},
		"inspect with a list":     {PublisherReview{Inspect: "b"}, boots, false},
		"inspect and begin":       {PublisherReview{Inspect: "b", Begin: "b"}, PublisherReviewed{}, false},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := call(c.q, c.reply)
			if !c.ok {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, c.reply, got)
		})
	}

	// An ordinary identify cannot be read as the answer to a review.
	data, err := NewOwnerChallenge(b, time.Now().UTC().Add(time.Second), nil)
	require.NoError(t, err)
	request := signed(t, PurposeIdentify, f.issuer, data)
	answer, peer, err := callOwner(t.Context(), serveWire(t, NewOwnerTransport(f.p, &wireAPI{}), nil), b, f.keys(), "identify", request)
	require.NoError(t, err)
	_, err = VerifyPublisherReview(peer, request, answer, f.keys().Live, time.Now())
	require.ErrorIs(t, err, ErrOwnerProof)

	// Device-management never answers one, even when the request is signed.
	b.Area = DeviceManagement
	f.enrol(t, b, f.issuer)
	_, err = call(finish, PublisherReviewed{})
	require.Error(t, err)
}

func TestOwnerTLS(t *testing.T) {
	f := newOperationFixture(t)
	b, live := f.op.Boot, f.keys().Live
	f.op.PlacementGroup = 0
	f.op.Continuity = f.statement(t)
	api := &wireAPI{observed: f.now}
	tr := NewOwnerTransport(f.p, api)
	table := partition.NewTable(1)
	table.Generation = 2
	tr.snapshot.Store(&placementSnapshot{table, func() bool { return true }})
	api.mirror = tr.Mirror
	addr := serveWire(t, tr, nil)
	unknown := b
	unknown.KeyID = ""
	id, err := NewOwnerChallenge(unknown, f.now.Add(10*time.Second), nil)
	require.NoError(t, err)
	_, peer, err := callOwner(t.Context(), addr, unknown, f.keys(), "identify", signed(t, PurposeIdentify, f.issuer, id))
	require.NoError(t, err)
	require.Equal(t, b, peer)
	call := func(action string, request []byte) ([]byte, error) {
		raw, peer, err := callOwner(t.Context(), addr, b, f.keys(), action, request)
		if err == nil {
			require.Equal(t, b, peer)
		}
		return raw, err
	}
	for _, renew := range []bool{false, true} {
		action, statement := "identify", []byte(nil)
		if renew {
			leased, err := NewOwnerChallenge(b, f.now.Add(10*time.Second), f.op.Continuity)
			require.NoError(t, err)
			_, err = call("renew", signed(t, PurposeRenew, f.issuer, leased))
			require.Error(t, err, "a leased ENFORCE statement cannot renew a release")
			_, err = tr.Released(core.WithTenant(t.Context(), f.op.TenantId))
			require.Error(t, err, "owner installed a leased statement before the client rejected it")
			action, statement = "renew", signed(t, PurposeReleasedContinuity, f.issuer, f.op.Continuity[activationEvidenceHeader:])
		}
		payload, err := NewOwnerChallenge(b, f.now.Add(10*time.Second), statement)
		require.NoError(t, err)
		purpose, _ := challengePurposes(renew)
		request := signed(t, purpose, f.issuer, payload)
		raw, err := call(action, request)
		require.NoError(t, err)
		_, err = VerifyOwnerChallenge(b, renew, request, raw, live, time.Now())
		require.NoError(t, err)
		_, err = call(action, signed(t, PurposeStoredReceipt, f.issuer, payload))
		require.Error(t, err)
	}
	s, err := openContinuity(f.op.Continuity, live, f.now)
	require.NoError(t, err)
	s.Floors = nil
	data, err := s.Encode()
	require.NoError(t, err)
	floor, err := NewFloorChallenge(b, signed(t, PurposeContinuity, f.issuer, data), nil)
	require.NoError(t, err)
	query := signed(t, PurposeFloorChallenge, f.issuer, floor)
	_, err = call("floor", query)
	require.NoError(t, err)
	for _, conflict := range []context.Context{core.WithTenant(t.Context(), "other"), core.WithSystemContext(t.Context())} {
		_, err = api.AnswerControlFloor(conflict, f.p, query)
		require.Error(t, err)
	}
	delivery, err := (DeliveryOperation{Continuity: f.op.Continuity, Held: f.op.ActivationBinding, Boot: b, Deadline: f.op.Deadline}).Encode()
	require.NoError(t, err)
	_, err = call("delivery", signed(t, PurposeActivationBinding, f.issuer, delivery))
	require.NoError(t, err)
	ctx, err := tr.Released(core.WithTenant(t.Context(), "acme"))
	require.NoError(t, err)
	_, err = RequirePlacement(ctx, DeviceManagement, f.op.ActivationBinding, rdb.EvidencePlacement{Known: true}, time.Now())
	require.NoError(t, err)
	auth := f.authorize(t, f.op)
	result, err := call("operation", auth)
	require.NoError(t, err)
	_, err = f.op.VerifyReceipt(auth, result, f.keys(), time.Now())
	require.NoError(t, err)
	bad := b
	bad.ContainerID += "restart"
	_, peer, err = callOwner(t.Context(), addr, bad, f.keys(), "operation", auth)
	require.Error(t, err)
	require.Zero(t, peer, "wrong container must fail during TLS, before the handler")
	require.ErrorIs(t, err, ErrOwnerProof, "a renewal pass tells a replaced process by this")
	require.EqualValues(t, 1, api.writes.Load())
	topic := func(action string, raw []byte, status int) {
		client := http.Client{Transport: &http.Transport{TLSClientConfig: ownerTLS(b, live, new(OwnerBoot)), DisableCompression: true, DisableKeepAlives: true}, Timeout: 3 * time.Second}
		resp, err := client.Post("https://"+addr+ownerPrefix+action, ownerMedia, bytes.NewReader(raw))
		require.NoError(t, err)
		resp.Body.Close()
		require.Equal(t, status, resp.StatusCode)
	}
	// Refused before the body is read, so over a socket the close can reset the
	// client before it reads the answer.
	ignored := httptest.NewRequest(http.MethodPost, ownerPrefix+"operation?ignored", bytes.NewReader(auth))
	ignored.Header.Set("Content-Type", ownerMedia)
	_, status := tr.handle(t.Context(), httptest.NewRecorder(), ignored)
	require.Equal(t, 400, status)
	topic("operation", bytes.Replace(auth, []byte("STAGED"), []byte("ACK"), 1), 403)
	topic("operation", signed(t, PurposeActivationBinding, f.issuer, append([]byte(`{"Action":"STAGED",`), auth[activationEvidenceHeader+1:]...)), 400)
	topic("operation", make([]byte, MaxOwnerBytes+1), 413)
	topic("registered", auth, 404)
	require.EqualValues(t, 1, api.writes.Load())
	for _, status := range []int{200, 307} {
		server := serveWire(t, tr, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "https://"+addr+ownerPrefix+"operation")
			w.Header().Set("Content-Type", ownerMedia)
			w.WriteHeader(status)
			_, _ = w.Write(make([]byte, MaxOwnerBytes+1))
		}))
		_, _, err = callOwner(t.Context(), server, b, f.keys(), "operation", auth)
		if status == 200 {
			require.ErrorIs(t, err, errOwnerResponseTooLarge)
		} else {
			require.ErrorIs(t, err, ErrOwnerProof)
		}
	}
	require.EqualValues(t, 1, api.writes.Load())
	f.enrol(t, b, f.rotated)
	_, err = call("operation", auth)
	require.Error(t, err)
}
