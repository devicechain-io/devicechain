// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package coverage is event-sources' side of failed-event replay's coverage ledger: the routes
// this area serves for every tenant, and the calls it makes to the ledger before anything that
// would change them.
//
// WHERE EVENT-SOURCES CAN CHANGE A ROUTE. Every ingest route here is built from the area's
// mounted configuration (its event sources, the HTTP ingest settings, the instance's broker
// settings) and the reading-quota capability mount, once, at startup. Nothing in the process
// creates, rebinds or removes a route while it runs; a route changes only when a rollout replaces
// the configuration and the process starts again. So the hooks are:
//
//   - a CENSUS of the complete route set for every tenant, before any source starts. Every route
//     is declared bypassable, because the change that matters (a new configuration) happened
//     before this process could call anything: the ledger drops their proofs at the census, so
//     they are proven again against this process.
//   - the same census for a tenant that appears while the process runs (every route here serves
//     every tenant). Until then the tenant has no event-sources census and is not covered.
//   - an INVALIDATION of a stream, for every tenant, before this process recreates it (the one
//     stream it ever recreates is the capture stream's move to a work queue). The broker
//     administrator can make the same move without this process, which is one more reason the
//     routes over that stream stay bypassable.
//
// The credential bindings that decide whether a device may publish (the device's credentials, the
// broker grant, inbound integrations, payload decoders) are device-management's records, changed
// through its API; invalidating them is its hook, not this one.
//
// No call here is on the ingest path: the hooks run at startup, on a tenant pass and before a
// stream migration, never per message.
package coverage

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	rc "github.com/devicechain-io/dc-microservice/replaycoverage"
	"github.com/rs/zerolog/log"
)

// CallTimeout bounds one call to the ledger. The client retries an unavailable ledger until it.
const CallTimeout = 30 * time.Second

// DefaultInterval is how often Run looks for tenants that have no census from this process.
const DefaultInterval = 5 * time.Minute

// Route keys. Each names one route of one configured event source; the source id is the
// operator's, from the area configuration.
const (
	// KeyCapture is the platform broker's capture stream, read by the gateway source.
	KeyCapture = "capture/"
	// KeyMqttStore is the MQTT gateway's message store, read by the same source.
	KeyMqttStore = "mqtt-store/"
	// KeyCaptureUplink is a device's raw payload over the platform broker.
	KeyCaptureUplink = "capture-uplink/"
	// KeyExternalMqtt is a source subscribed to a broker that is not the platform's.
	KeyExternalMqtt = "external-mqtt/"
	// KeyHttp is an HTTP source's device ingest.
	KeyHttp = "http/"
	// KeyHttpIntegration is an HTTP source's inbound integration route.
	KeyHttpIntegration = "http-integration/"
	// KeyHttpUplink is an HTTP source's device raw-payload route.
	KeyHttpUplink = "http-uplink/"
)

// Inventory collects the routes this process serves, as it wires them.
type Inventory struct {
	capability bool
	routes     []rc.Route
}

// NewInventory starts an inventory. capability is whether the process holds a reading-quota
// source capability, without which no route of it charges the shared reading budget.
func NewInventory(capability bool) *Inventory {
	return &Inventory{capability: capability}
}

// Declare records a route of the given class. A provable class is declared as
// no-source-capability when the process holds no capability; every route is bypassable.
func (i *Inventory) Declare(key string, class rc.Class) {
	if class.Provable() && !i.capability {
		class = rc.ClassNoSourceCapability
	}
	i.routes = append(i.routes, rc.Route{Owner: rc.OwnerEventSources, Key: key, Class: class, Bypassable: true})
}

// Routes returns the declared routes, in the order they were declared.
func (i *Inventory) Routes() []rc.Route {
	if i == nil {
		return nil
	}
	return slices.Clone(i.routes)
}

// Ledger is the part of the coverage client the hooks call (*replaycoverage.Client).
type Ledger interface {
	Census(ctx context.Context, tenant string, routes []rc.Route) (int64, error)
	InvalidateStream(ctx context.Context, tenant, stream string) (int64, error)
}

// Tenants lists every tenant on the instance.
type Tenants interface {
	TenantTokens(ctx context.Context) ([]string, error)
}

// Hooks makes the ledger calls. A nil *Hooks, which is what New returns while replay is locked
// off, does nothing and never fails.
type Hooks struct {
	ledger  Ledger
	tenants Tenants
	routes  []rc.Route

	mu       sync.Mutex
	censused map[string]bool
}

// New returns the hooks for client, or nil when client is nil (replay locked off, or no ledger
// provisioned): then there is nothing to call and every method is a no-op.
func New(client *rc.Client, tenants Tenants, routes []rc.Route) *Hooks {
	if client == nil {
		return nil
	}
	return newHooks(client, tenants, routes)
}

// NewWithLedger is New over any Ledger. It never returns nil: pass a ledger only when there is
// one (a nil *replaycoverage.Client in a Ledger is not a nil Ledger; use New for that).
func NewWithLedger(ledger Ledger, tenants Tenants, routes []rc.Route) *Hooks {
	return newHooks(ledger, tenants, routes)
}

func newHooks(ledger Ledger, tenants Tenants, routes []rc.Route) *Hooks {
	return &Hooks{ledger: ledger, tenants: tenants, routes: slices.Clone(routes), censused: map[string]bool{}}
}

func (h *Hooks) list(ctx context.Context) ([]string, error) {
	lctx, cancel := context.WithTimeout(ctx, CallTimeout)
	defer cancel()
	tenants, err := h.tenants.TenantTokens(lctx)
	if err != nil {
		return nil, fmt.Errorf("replay coverage: listing tenants: %w", err)
	}
	return tenants, nil
}

// CensusNew censuses every tenant this process has not yet censused. It returns the first error
// after trying every tenant; a tenant whose census failed is tried again on the next call. A
// tenant deleted meanwhile is skipped.
func (h *Hooks) CensusNew(ctx context.Context) error {
	if h == nil {
		return nil
	}
	tenants, err := h.list(ctx)
	if err != nil {
		return err
	}
	var first error
	for _, tenant := range tenants {
		h.mu.Lock()
		done := h.censused[tenant]
		h.mu.Unlock()
		if done {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, CallTimeout)
		_, err := h.ledger.Census(cctx, tenant, h.routes)
		cancel()
		if err != nil && !errors.Is(err, rc.ErrTenantGone) {
			if first == nil {
				first = fmt.Errorf("replay coverage: census of tenant %s: %w", tenant, err)
			}
			continue
		}
		h.mu.Lock()
		h.censused[tenant] = true
		h.mu.Unlock()
	}
	return first
}

// BeforeStreamRecreate drops every tenant's proofs on stream. Call it BEFORE the stream is
// recreated; any error means the stream must not be.
func (h *Hooks) BeforeStreamRecreate(ctx context.Context, stream string) error {
	if h == nil {
		return nil
	}
	tenants, err := h.list(ctx)
	if err != nil {
		return err
	}
	for _, tenant := range tenants {
		cctx, cancel := context.WithTimeout(ctx, CallTimeout)
		_, err := h.ledger.InvalidateStream(cctx, tenant, stream)
		cancel()
		if err != nil && !errors.Is(err, rc.ErrTenantGone) {
			return fmt.Errorf("replay coverage: invalidating stream %s for tenant %s: %w", stream, tenant, err)
		}
	}
	return nil
}

// RecreateHook is BeforeStreamRecreate as a messaging.RecreateHook, or nil for nil Hooks, so a
// locked instance installs no hook at all.
func (h *Hooks) RecreateHook() func(ctx context.Context, stream string) error {
	if h == nil {
		return nil
	}
	return h.BeforeStreamRecreate
}

// Run censuses new tenants every interval until ctx ends. A failure is logged and retried on
// the next pass; until it succeeds the tenant is not covered.
func (h *Hooks) Run(ctx context.Context, interval time.Duration) {
	if h == nil {
		return
	}
	if interval <= 0 {
		interval = DefaultInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := h.CensusNew(ctx); err != nil && ctx.Err() == nil {
				log.Warn().Err(err).Msg("A tenant's replay coverage census failed; it stays uncovered until a later pass succeeds")
			}
		}
	}
}
