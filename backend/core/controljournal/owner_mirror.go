// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"context"
	"fmt"
	"maps"
	"net"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/partition"
	"github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"
)

type PlacementSource interface {
	Conn() *nats.Conn
	PartitionPlacementStore() (nats.KeyValue, error)
}

type OwnerTransport struct {
	// PublisherBrokers is set before starting the DM listener.
	PublisherBrokers func(context.Context, PublisherBrokerLook) (ShadowBrokerObservation, error)
	// RouteOperation is the owner's AnswerRoute. The owner checks its own
	// parts of the manifest and applies the operation under its lock.
	RouteOperation func(context.Context, *OwnerProcess, []byte) ([]byte, error)

	// Routes is the owner's AnswerRoutes.
	Routes RouteControlFunc

	process  *OwnerProcess
	listen   func(string, string) (net.Listener, error)
	api      OwnerAPI
	snapshot atomic.Pointer[placementSnapshot]
	mu       sync.RWMutex
	releases map[string]renewal
	server   *http.Server
	requests sync.RWMutex // read-held by each owner request, taken by Stop
	cancel   context.CancelFunc
	// The placement watch outlives the listener. See StopPlacement.
	stopWatch context.CancelFunc
	done      chan struct{}
}

type placementSnapshot struct {
	table     partition.Table
	connected func() bool
}

func NewOwnerTransport(p *OwnerProcess, api OwnerAPI) *OwnerTransport {
	return &OwnerTransport{process: p, api: api, listen: net.Listen, releases: make(map[string]renewal)}
}

func (t *OwnerTransport) Mirror() partition.Table {
	s := t.snapshot.Load()
	if s == nil || !s.connected() {
		return partition.Table{}
	}
	table := s.table
	table.Groups = slices.Clone(table.Groups)
	table.Overrides = maps.Clone(table.Overrides)
	return table
}

// Start is the only entry to the listener and independent placement task.
// Failure to bind blocks owner work without stopping ordinary service.
func (t *OwnerTransport) Start(ctx context.Context, source PlacementSource) {
	if !control.Enforced || t.process == nil || t.process.hello.PodName == "" || t.process.instance == "" {
		return
	}
	t.start(ctx, source, t.listen)
}
func (t *OwnerTransport) start(ctx context.Context, source PlacementSource, listen func(string, string) (net.Listener, error)) {
	l, err := listen("tcp", ":"+OwnerRPCPort)
	if err != nil {
		log.Warn().Err(err).Msg("Claims owner listener unavailable")
		return
	}
	// Shutdown cancels ctx first. The writers it is still draining need the mirror.
	watchCtx, stopWatch := context.WithCancel(context.WithoutCancel(ctx))
	t.stopWatch = stopWatch
	ctx, t.cancel = context.WithCancel(ctx)
	t.server = t.newServer(ctx)
	t.done = make(chan struct{})
	go func() { _ = t.server.ServeTLS(LimitOwnerConnections(l), "", "") }()
	go func() {
		defer close(t.done)
		router := partition.NewRouter(t.process.instance)
		for watchCtx.Err() == nil {
			t.watch(watchCtx, source, router)
			select {
			case <-watchCtx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	}()
}

// Stop closes the listener and joins the owner requests it accepted, which use the
// database. An error means one is still running, so the caller must not close the database.
// The placement mirror stays up: the service's own writers still read it (StopPlacement).
func (t *OwnerTransport) Stop(ctx context.Context) error {
	if t == nil || t.cancel == nil {
		return nil
	}
	t.cancel()
	t.cancel = nil
	graceful, done := teardownShare(ctx)
	defer done()
	if t.server.Shutdown(graceful) != nil {
		_ = t.server.Close() // ends the connections, not the requests
	}
	joined := make(chan struct{})
	go func() {
		t.requests.Lock() // held from here on: a late request is refused
		close(joined)
	}()
	select {
	case <-joined:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("claims: an owner request is still running: %w", ctx.Err())
	}
}

// StopPlacement ends the placement watch. Call it once every writer, send and final
// observation has finished, and before the broker connection closes.
func (t *OwnerTransport) StopPlacement(ctx context.Context) {
	if t == nil || t.stopWatch == nil {
		return
	}
	t.stopWatch()
	t.stopWatch = nil
	ctx, cancel := teardownShare(ctx)
	defer cancel()
	// The manager can still be opening a store, which takes no context. It writes nothing.
	select {
	case <-t.done:
	case <-ctx.Done():
		log.Warn().Msg("Claims placement watch did not end in time")
	}
}

// Serving reports whether this process runs the owner listener and the placement watch.
func (t *OwnerTransport) Serving() bool { return t != nil && t.stopWatch != nil }

// teardownShare leaves most of the service teardown deadline to the rest of the service.
func teardownShare(ctx context.Context) (context.Context, context.CancelFunc) {
	budget := 2 * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		budget = min(budget, time.Until(deadline)/4)
	}
	return context.WithTimeout(ctx, budget)
}

// A fast disconnect/reconnect must invalidate even an already published
// snapshot. A fresh watch must finish its own snapshot before publishing.
func (t *OwnerTransport) watch(ctx context.Context, source PlacementSource, router *partition.Router) {
	nc := source.Conn()
	if nc == nil || !nc.IsConnected() {
		return
	}
	generation := nc.Stats().Reconnects
	connected := func() bool { return nc.IsConnected() && nc.Stats().Reconnects == generation }
	kv, err := source.PartitionPlacementStore()
	if err != nil || ctx.Err() != nil {
		return
	}
	w, err := kv.Watch(partition.TableKey, nats.Context(ctx))
	if err != nil {
		return
	}
	defer w.Stop()
	t.consume(ctx, w.Updates(), router, connected)
}

func (t *OwnerTransport) consume(ctx context.Context, updates <-chan nats.KeyValueEntry, router *partition.Router, connected func() bool) {
	defer t.snapshot.Store(nil)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	ready := false
	var next *placementSnapshot
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if !connected() {
				return
			}
		case e, ok := <-updates:
			if !ok || !connected() {
				return
			}
			if e == nil {
				ready = true
			} else {
				next = nil
				if e.Operation() == nats.KeyValuePut && e.Key() == partition.TableKey {
					if table, err := partition.Decode(e.Value()); err == nil && router.Update(table) == nil {
						next = &placementSnapshot{table, connected}
					}
				}
			}
			if ready {
				t.snapshot.Store(next)
			}
		}
	}
}
