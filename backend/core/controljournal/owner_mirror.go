// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"context"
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
	process  *OwnerProcess
	listen   func(string, string) (net.Listener, error)
	api      OwnerAPI
	snapshot atomic.Pointer[placementSnapshot]
	mu       sync.RWMutex
	releases map[string]renewal
	server   *http.Server
	cancel   context.CancelFunc
	done     chan struct{}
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
	ctx, t.cancel = context.WithCancel(ctx)
	t.server = t.newServer(ctx)
	t.done = make(chan struct{})
	go func() { _ = t.server.ServeTLS(LimitOwnerConnections(l), "", "") }()
	go func() {
		defer close(t.done)
		router := partition.NewRouter(t.process.instance)
		for ctx.Err() == nil {
			t.watch(ctx, source, router)
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	}()
}

func (t *OwnerTransport) Stop(ctx context.Context) error {
	if t == nil || t.cancel == nil {
		return nil
	}
	t.cancel()
	err := t.server.Shutdown(ctx)
	if err != nil {
		_ = t.server.Close()
	}
	// The manager can still be opening a store without a context.
	select {
	case <-t.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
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
