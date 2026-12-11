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
//   - a CENSUS of the complete route set THIS REPLICA serves, for every tenant, before any source
//     starts (bounded: a ledger that cannot be reached does not hold the sources back). Every
//     route is declared bypassable, because the change that matters (a new configuration)
//     happened before this process could call anything: the ledger drops their proofs at a new
//     replica's census, so they are proven again against this process. The ledger keeps one
//     census per replica and serves their union, so a replica of another configuration during a
//     rolling upgrade keeps its own routes declared.
//   - the same census again for EVERY tenant, at least every replaycoverage.RenewEvery, which
//     renews this replica's lease (replaycoverage.ReplicaLease) and reaches tenants created
//     since; a tenant whose census failed is retried sooner.
//   - a DEPARTURE for every tenant at shutdown, after the sources have stopped, which withdraws
//     this replica's census so the routes only it declared leave the inventory.
//   - an INVALIDATION of a stream, for every tenant, before this process recreates it (the one
//     stream it ever recreates is the capture stream's move to a work queue). It is best effort:
//     the ledger compares every proof's stream generation with the broker's, so a stream
//     recreated by any path, this one or the broker administrator's, withdraws its proofs.
//
// None of them can stop or slow ingest: a call that fails leaves the tenant blocked for replay
// on this replica (see Hooks), never a source stopped.
//
// The credential bindings that decide whether a device may publish (the device's credentials, the
// broker grant, inbound integrations, payload decoders) are device-management's records, changed
// through its API; invalidating them is its hook, not this one.
//
// No call here is on the ingest path: the hooks run at startup, on the renewal pass, before a
// stream migration and at shutdown, never per message.
package coverage

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	rc "github.com/devicechain-io/dc-microservice/replaycoverage"
	"github.com/rs/zerolog/log"
)

// CallTimeout bounds one call to the ledger. The client retries an unavailable ledger until it.
const CallTimeout = 30 * time.Second

// RetryEvery is how often Run retries a tenant whose census the ledger has not confirmed.
const RetryEvery = 30 * time.Second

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
	asserted   bool
	routes     []rc.Route
}

// NewInventory starts an inventory. capability is whether the process holds a reading-quota
// source capability, without which no route of it charges the shared reading budget.
// brokerAsserted is whether the platform broker authenticates the devices that publish to it
// (the device auth callout): without it nothing confines a publisher to its own subjects, so a
// capture or message-store route carries readings whose publisher is not asserted.
func NewInventory(capability, brokerAsserted bool) *Inventory {
	return &Inventory{capability: capability, asserted: brokerAsserted}
}

// Declare records the route of the given class for one event source: prefix is one of the Key
// constants and source the operator's source id. A broker-confined class is declared
// unasserted-capture when the broker asserts no publisher, and a provable class
// no-source-capability when the process holds no capability; every route is bypassable.
func (i *Inventory) Declare(prefix, source string, class rc.Class) {
	if !i.asserted && (class == rc.ClassAssertedCapture || class == rc.ClassDeviceMQTT) {
		class = rc.ClassUnassertedCapture
	}
	if class.Provable() && !i.capability {
		class = rc.ClassNoSourceCapability
	}
	i.routes = append(i.routes, rc.Route{Owner: rc.OwnerEventSources, Key: RouteKey(prefix, source), Class: class, Bypassable: true})
}

// RouteKey is the ledger key for prefix and an event source id. A source id is the operator's
// free text ("plant west" is a valid one), and a ledger key admits only letters, digits and
// . _ / - :, so every other byte, and ":" itself, is written as ":" and two lowercase hex
// digits. The encoding is one to one: ":" never stands for itself, so two ids never share a
// key. An id whose encoding would not fit the key's length is keyed by its SHA-256 instead, after
// "::", which no encoding produces.
func RouteKey(prefix, source string) string {
	var b strings.Builder
	b.WriteString(prefix)
	for i := 0; i < len(source); i++ {
		c := source[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '_', c == '/', c == '-':
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, ":%02x", c)
		}
	}
	if b.Len() > rc.MaxKeyLen {
		return fmt.Sprintf("%s::%x", prefix, sha256.Sum256([]byte(source)))
	}
	return b.String()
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
	Depart(ctx context.Context, tenant string) (int64, error)
}

// Tenants lists every tenant on the instance.
type Tenants interface {
	TenantTokens(ctx context.Context) ([]string, error)
}

// tenantState is what this replica knows of its census for one tenant.
type tenantState struct {
	// censusAt is when the ledger last confirmed this replica's census; zero before it has.
	censusAt time.Time
	// final is set when this replica has departed the tenant: it is not censused again.
	final bool
	// refusedAt is when the ledger last refused the census as invalid. The refusal is not
	// final (the client reports every rejection that way, a listener of another version
	// included), but it is retried at the renewal cadence, not the failure cadence.
	refusedAt time.Time
	// blocked is what was last reported for the tenant, so a change is logged once.
	blocked bool
}

// Hooks makes the ledger calls. A nil *Hooks, which is what New returns while replay is locked
// off, does nothing and never fails.
//
// 🔴 NOTHING HERE MAY DROP OR STALL INGEST. The ledger is a coverage judgement about the
// failed-event replay feature; an ingest route serves devices whether or not the ledger can be
// reached. So a census that fails leaves the sources running and the tenant BLOCKED for this
// replica: its last confirmed census ages past rc.ReplicaLease, the ledger counts the replica as
// expired, and the tenant is not covered until a later census succeeds. A replica the ledger has
// never heard from cannot be counted by it at all; it reports the tenant blocked here (Blocked,
// and a log line) and keeps retrying.
type Hooks struct {
	ledger  Ledger
	tenants Tenants
	routes  []rc.Route
	now     func() time.Time
	// timeout bounds each ledger and tenant-listing call: CallTimeout, shorter in a test. A field
	// and not a package variable, so a test that shortens it cannot race a Run it started.
	timeout time.Duration

	mu      sync.Mutex
	state   map[string]*tenantState
	stopped bool // Depart has run: no census is taken after it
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
func NewWithLedger(ledger Ledger, tenants Tenants, routes []rc.Route, opts ...Option) *Hooks {
	h := newHooks(ledger, tenants, routes)
	for _, opt := range opts {
		opt(h)
	}
	return h
}

// Option customizes the hooks before any census runs.
type Option func(*Hooks)

// WithClock sets the clock used to age the last confirmed census.
func WithClock(now func() time.Time) Option {
	return func(h *Hooks) { h.now = now }
}

// clock is the wall clock with its monotonic reading stripped. The lease is the ledger's, counted
// by the database's wall clock; a monotonic reading does not advance while the host is suspended,
// so a lease that ran out during a suspend would still look live by it.
func (h *Hooks) clock() time.Time { return h.now().Round(0) }

func newHooks(ledger Ledger, tenants Tenants, routes []rc.Route) *Hooks {
	return &Hooks{ledger: ledger, tenants: tenants, routes: slices.Clone(routes), now: time.Now,
		timeout: CallTimeout, state: map[string]*tenantState{}}
}

func (h *Hooks) list(ctx context.Context) ([]string, error) {
	lctx, cancel := context.WithTimeout(ctx, h.timeout)
	defer cancel()
	tenants, err := h.tenants.TenantTokens(lctx)
	if err != nil {
		return nil, fmt.Errorf("replay coverage: listing tenants: %w", err)
	}
	return tenants, nil
}

func (h *Hooks) tenant(token string) *tenantState {
	st := h.state[token]
	if st == nil {
		st = &tenantState{}
		h.state[token] = st
	}
	return st
}

// CensusParallel is how many tenants a pass censuses at once, so tenants the ledger is slow to
// answer cannot hold the others past their lease.
const CensusParallel = 8

// Census restates this replica's route set for every tenant whose last confirmed census is older
// than renewAfter (zero: every tenant), CensusParallel at a time, the oldest census first. It
// returns every tenant's error, joined, after trying them all; a failed tenant is tried again on
// the next call (one the ledger refused, at the renewal cadence). Nothing is censused once Depart
// has run.
func (h *Hooks) Census(ctx context.Context, renewAfter time.Duration) error {
	if h == nil {
		return nil
	}
	tenants, err := h.list(ctx)
	if err != nil {
		return err
	}
	// The due tenants, the oldest confirmed census first (never confirmed first of all), so a
	// pass that runs long reaches the tenants nearest their lease's end before the others.
	type due struct {
		tenant string
		at     time.Time
	}
	var queue []due
	h.mu.Lock()
	now := h.clock()
	for _, tenant := range tenants {
		st := h.tenant(tenant)
		switch {
		case h.stopped || st.final:
			continue
		case !st.refusedAt.IsZero() && now.Sub(st.refusedAt) < rc.RenewEvery:
			continue
		case !st.censusAt.IsZero() && renewAfter > 0 && now.Sub(st.censusAt) < renewAfter:
			continue
		}
		queue = append(queue, due{tenant, st.censusAt})
	}
	h.mu.Unlock()
	slices.SortStableFunc(queue, func(a, b due) int { return a.at.Compare(b.at) })

	var (
		wg    sync.WaitGroup
		errMu sync.Mutex
		errs  []error
		next  = make(chan string)
	)
	for range min(CensusParallel, len(queue)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for tenant := range next {
				if err := h.censusOne(ctx, tenant); err != nil {
					errMu.Lock()
					errs = append(errs, err)
					errMu.Unlock()
				}
			}
		}()
	}
	for _, d := range queue {
		next <- d.tenant
	}
	close(next)
	wg.Wait()
	h.report()
	return errors.Join(errs...)
}

// censusOne censuses one tenant and records the answer. A confirmed census counts from when the
// call BEGAN, not when it returned: the ledger takes it somewhere in between, so the call's own
// duration must not lengthen the lease this replica believes it holds.
func (h *Hooks) censusOne(ctx context.Context, tenant string) error {
	started := h.clock()
	cctx, cancel := context.WithTimeout(ctx, h.timeout)
	_, err := h.ledger.Census(cctx, tenant, h.routes)
	cancel()
	h.mu.Lock()
	defer h.mu.Unlock()
	st := h.tenant(tenant)
	switch {
	case err == nil:
		st.censusAt = started
		st.refusedAt = time.Time{}
	case errors.Is(err, rc.ErrDeparted):
		// This replica withdrew from the tenant: no census of it counts again.
		st.final = true
	case errors.Is(err, rc.ErrTenantGone):
		// Nothing to cover now. Not remembered: a token can be released and reused by a new
		// tenant, which the next listing names and the next pass censuses.
	case errors.Is(err, rc.ErrInvalidRoute):
		st.refusedAt = h.clock()
		log.Warn().Err(err).Str("tenant", tenant).Msg("The replay coverage ledger refused this replica's census " +
			"for a tenant; it is tried again at the renewal cadence and the tenant stays blocked for replay meanwhile")
		return fmt.Errorf("replay coverage: census of tenant %s: %w", tenant, err)
	default:
		return fmt.Errorf("replay coverage: census of tenant %s: %w", tenant, err)
	}
	return nil
}

// Blocked reports whether this replica's coverage of tenant is blocked: it has no census the
// ledger confirmed within rc.ReplicaLease (never censused, or the ledger unreachable since), or
// the ledger will not count its census again.
func (h *Hooks) Blocked(tenant string) bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	st := h.state[tenant]
	return h.blockedLocked(st)
}

func (h *Hooks) blockedLocked(st *tenantState) bool {
	return st == nil || st.final || st.censusAt.IsZero() || h.clock().Sub(st.censusAt) >= rc.ReplicaLease
}

// report logs each tenant whose blocked state changed since the last pass.
func (h *Hooks) report() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for tenant, st := range h.state {
		blocked := h.blockedLocked(st)
		if blocked == st.blocked {
			continue
		}
		st.blocked = blocked
		if blocked {
			log.Warn().Str("tenant", tenant).Msg("Replay coverage is BLOCKED for a tenant on this replica: the ledger has " +
				"not confirmed its census within the replica lease. Ingest is unaffected; failed-event replay does not " +
				"count this tenant as covered until a census succeeds")
		} else {
			log.Info().Str("tenant", tenant).Msg("Replay coverage census confirmed for a tenant on this replica")
		}
	}
}

// BeforeStreamRecreate drops every tenant's proofs on stream, before the stream is recreated. It
// is best effort and never refuses the recreate: the ledger compares every proof's stream
// generation with the broker's at attestation and at every verdict, so a recreated stream
// withdraws its proofs whether or not this call reached the ledger, and refusing would turn a
// ledger outage into a migration that stops ingest. A failure is logged.
func (h *Hooks) BeforeStreamRecreate(ctx context.Context, stream string) error {
	if h == nil {
		return nil
	}
	tenants, err := h.list(ctx)
	if err != nil {
		log.Warn().Err(err).Str("stream", stream).Msg("Could not list tenants to invalidate a stream's replay coverage " +
			"before recreating it; the ledger's stream generation check withdraws the proofs instead")
		return nil
	}
	for _, tenant := range tenants {
		cctx, cancel := context.WithTimeout(ctx, h.timeout)
		_, err := h.ledger.InvalidateStream(cctx, tenant, stream)
		cancel()
		if err != nil && !errors.Is(err, rc.ErrTenantGone) {
			log.Warn().Err(err).Str("stream", stream).Str("tenant", tenant).Msg("Could not invalidate a stream's replay " +
				"coverage before recreating it; the ledger's stream generation check withdraws the proofs instead")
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

// Run renews this replica's census every interval (rc.RenewEvery when zero), and retries a
// tenant whose census has not been confirmed every retry, until ctx ends. A failure is logged and
// leaves ingest alone.
func (h *Hooks) Run(ctx context.Context, interval, retry time.Duration) {
	if h == nil {
		return
	}
	if interval <= 0 {
		interval = rc.RenewEvery
	}
	if retry <= 0 || retry > interval {
		retry = interval
	}
	ticker := time.NewTicker(retry)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// A tenant renews once its census is interval old; one never confirmed (zero) is
			// always due, so a failure is retried at the retry cadence.
			if err := h.Census(ctx, interval-retry/2); err != nil && ctx.Err() == nil {
				log.Warn().Err(err).Msg("A replay coverage census failed; that tenant is blocked for replay until a later pass succeeds. Ingest is unaffected")
			}
		}
	}
}

// Depart withdraws this replica's census for every tenant it censused. Call it only after every
// source has stopped (the routes it declared are no longer served) and after Run has returned;
// no census is taken after it. Failures are logged: a replica that cannot depart is held by the
// ledger until its lease runs out, which blocks coverage and never ingest.
func (h *Hooks) Depart(ctx context.Context) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.stopped = true
	var tenants []string
	for tenant, st := range h.state {
		if !st.censusAt.IsZero() && !st.final {
			tenants = append(tenants, tenant)
		}
	}
	h.mu.Unlock()
	slices.Sort(tenants)
	next := make(chan string)
	var wg sync.WaitGroup
	for range min(CensusParallel, len(tenants)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for tenant := range next {
				cctx, cancel := context.WithTimeout(ctx, h.timeout)
				_, err := h.ledger.Depart(cctx, tenant)
				cancel()
				if err != nil && !errors.Is(err, rc.ErrTenantGone) {
					log.Warn().Err(err).Str("tenant", tenant).Msg("Could not withdraw this replica's replay coverage census; " +
						"the ledger holds it until its lease runs out")
				}
			}
		}()
	}
	for _, tenant := range tenants {
		next <- tenant
	}
	close(next)
	wg.Wait()
}
