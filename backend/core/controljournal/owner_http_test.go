// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptrace"
	"sync/atomic"
	"testing"
	"time"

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
}

func (a *wireAPI) AnswerControlOperation(ctx context.Context, p *OwnerProcess, request []byte) ([]byte, error) {
	return p.Answer(request, func(o OwnerOperation) (time.Time, error) {
		if !o.Authenticated() || !a.observed.Before(o.Deadline) {
			return time.Time{}, ErrOwnerProof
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
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	stopped := make(chan error, 1)
	go func() { stopped <- tr.Stop(ctx) }()
	select {
	case err := <-stopped:
		require.ErrorIs(t, err, context.DeadlineExceeded)
	case <-time.After(2 * time.Second):
		t.Fatal("Stop waited past its context for placement setup")
	}
}

func serveWire(t *testing.T, tr *OwnerTransport, override http.Handler) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	srv := tr.newServer(t.Context())
	if override != nil {
		srv.Handler = override
	}
	done := make(chan error, 1)
	go func() { done <- srv.ServeTLS(LimitOwnerConnections(l), "", "") }()
	t.Cleanup(func() { _ = srv.Close(); require.ErrorIs(t, <-done, http.ErrServerClosed) })
	return l.Addr().String()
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
	require.EqualValues(t, 1, api.writes.Load())
	topic := func(action string, raw []byte, status int) {
		client := http.Client{Transport: &http.Transport{TLSClientConfig: ownerTLS(b, live, new(OwnerBoot)), DisableCompression: true, DisableKeepAlives: true}, Timeout: 3 * time.Second}
		resp, err := client.Post("https://"+addr+ownerPrefix+action, ownerMedia, bytes.NewReader(raw))
		require.NoError(t, err)
		resp.Body.Close()
		require.Equal(t, status, resp.StatusCode)
	}
	topic("operation?ignored", auth, 400)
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
