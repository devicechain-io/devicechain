// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/svcclient"
)

// The never-held short-circuit uses a real generation-zero answer to stamp enqueue evidence for
// devices the validator has confirmed exist. The synthesized ADMITTED evidence cannot authorize
// dispatch. A first hold can be hidden by this cache for at most two seconds by default: every
// proof expires two seconds after its question was sent, regardless of response time or cache hits.
//
// Hits can start a bounded background refresh during the final quarter of the proof's lifetime.
// Expiry always allows a bounded foreground read, including while a refresh is finishing.
// Held tenants' verdicts are read per enqueue.
const (
	DefaultControlEvidenceNeverHeldTTL = 2 * time.Second
	neverHeldMaxTenants                = 4096
	neverHeldMaxOverflowReads          = 4
	neverHeldMaxRefreshes              = 4
	neverHeldRefreshBurst              = 4
	neverHeldRefreshInterval           = 25 * time.Millisecond
)

var errNeverHeldReadLimit = errors.New("control evidence cache is full and overflow reads are busy")

// neverHeldTenants owns the proof cache and the read limits for one replica.
type neverHeldTenants struct {
	mu            sync.Mutex
	entries       map[string]*neverHeldEntry
	overflowReads int

	refreshCtx    context.Context
	cancelRefresh context.CancelFunc
	refreshIdle   chan struct{}
	refreshes     int
	nextRefresh   time.Time
}

type neverHeldEntry struct {
	until           time.Time
	refreshAfter    time.Time
	epoch           uint64
	refreshDeadline time.Time
	refreshEpoch    uint64
	readers         int
	discovery       *neverHeldDiscovery
}

// The entry and epoch identify the proof across invalidation, and until bounds this particular
// observation even if a newer read has since extended the tenant's proof.
type neverHeldStamp struct {
	entry *neverHeldEntry
	epoch uint64
	until time.Time
}

type neverHeldDiscovery struct {
	done  chan struct{}
	err   error
	retry bool
}

type neverHeldRead struct {
	entry     *neverHeldEntry
	epoch     uint64
	discovery *neverHeldDiscovery
	overflow  bool
}

// StartControlEvidenceRefreshes binds background evidence reads to the running service.
func (api *Api) StartControlEvidenceRefreshes(ctx context.Context) {
	c := api.neverHeld
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.refreshes == 0 && (c.refreshCtx == nil || c.refreshCtx.Err() != nil) {
		c.refreshCtx, c.cancelRefresh = context.WithCancel(ctx)
	}
}

// StopControlEvidenceRefreshes closes admission, cancels reads, and joins the refresh workers
// within the shutdown deadline. Foreground reads still belong to their enqueue callers.
func (api *Api) StopControlEvidenceRefreshes(ctx context.Context) error {
	if api == nil || api.neverHeld == nil {
		return nil
	}
	c := api.neverHeld
	c.mu.Lock()
	if c.cancelRefresh != nil {
		c.cancelRefresh()
	}
	idle := c.refreshIdle
	c.mu.Unlock()
	if idle == nil {
		return nil
	}
	select {
	case <-idle:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// proofLocked checks and retires expired proof while the cache mutex is held.
func (api *Api) proofLocked(entry *neverHeldEntry, now time.Time) neverHeldStamp {
	if entry == nil || entry.until.IsZero() {
		return neverHeldStamp{}
	}
	if !now.Before(entry.until) {
		entry.until = time.Time{}
		if m := api.ControlEvidenceMetrics; m != nil {
			m.expiries.Inc()
		}
		return neverHeldStamp{}
	}
	return neverHeldStamp{entry: entry, epoch: entry.epoch, until: entry.until}
}

// Keep the entry and its epoch while a read is in flight so invalidation can fence off its result.
func (c *neverHeldTenants) discardIdleLocked(tenant string, entry *neverHeldEntry) {
	if entry != nil && entry.until.IsZero() && entry.readers == 0 && entry.refreshDeadline.IsZero() {
		delete(c.entries, tenant)
	}
}

func (api *Api) getOrAddNeverHeldLocked(tenant string, now time.Time) *neverHeldEntry {
	c := api.neverHeld
	if entry := c.entries[tenant]; entry != nil {
		return entry
	}
	if len(c.entries) >= neverHeldMaxTenants {
		for t, entry := range c.entries {
			api.proofLocked(entry, now)
			c.discardIdleLocked(t, entry)
		}
		if len(c.entries) >= neverHeldMaxTenants {
			return nil
		}
	}
	if c.entries == nil {
		c.entries = make(map[string]*neverHeldEntry)
	}
	entry := &neverHeldEntry{}
	c.entries[tenant] = entry
	return entry
}

// learnLocked keeps the newest proof and spreads the start of eligibility across the first
// half of the refresh window. The last eighth of the lifetime is available to every tenant.
func (entry *neverHeldEntry) learnLocked(now, sent time.Time, window time.Duration) bool {
	until := sent.Add(window)
	if !until.After(now) || !until.After(entry.until) {
		return false
	}
	entry.until = until
	entry.refreshAfter = until.Add(-window / 4)
	if spread := window / 8; spread > 0 {
		entry.refreshAfter = entry.refreshAfter.Add(time.Duration(rand.Int64N(int64(spread))) + time.Nanosecond)
	}
	return true
}

func (entry *neverHeldEntry) invalidateLocked() {
	entry.epoch++
	entry.until = time.Time{}
}

// beginNeverHeldRead either reuses a proof that arrived since the first lookup, joins a
// confirmed tenant's cold discovery, or reserves a slot for a fresh foreground read.
// At capacity, a small shared limit bounds reads for tenants without a cache entry.
func (api *Api) beginNeverHeldRead(tenant string, confirmed, coalesce bool) (neverHeldStamp, neverHeldRead, *neverHeldDiscovery) {
	c := api.neverHeld
	c.mu.Lock()
	defer c.mu.Unlock()
	now := api.evidenceNow()
	entry := api.getOrAddNeverHeldLocked(tenant, now)
	if entry == nil {
		if c.overflowReads < neverHeldMaxOverflowReads {
			c.overflowReads++
			return neverHeldStamp{}, neverHeldRead{overflow: true}, nil
		}
		return neverHeldStamp{}, neverHeldRead{}, nil
	}
	proof := api.proofLocked(entry, now)
	if confirmed && proof.entry != nil {
		return proof, neverHeldRead{}, nil
	}
	// A read sent after the refresh's deadline starts a new epoch. The old worker
	// may still be unwinding, and its answer applies only to the earlier epoch.
	if !entry.refreshDeadline.IsZero() && !now.Before(entry.refreshDeadline) && entry.epoch == entry.refreshEpoch {
		entry.invalidateLocked()
	}
	read := neverHeldRead{entry: entry, epoch: entry.epoch}
	if confirmed && coalesce {
		if entry.discovery != nil {
			return neverHeldStamp{}, neverHeldRead{}, entry.discovery
		}
		read.discovery = &neverHeldDiscovery{done: make(chan struct{})}
		entry.discovery = read.discovery
	}
	entry.readers++
	return neverHeldStamp{}, read, nil
}

func (api *Api) finishNeverHeldRead(tenant string, read neverHeldRead, sent time.Time, window time.Duration,
	clean bool, err error, retry bool) {
	c := api.neverHeld
	c.mu.Lock()
	defer c.mu.Unlock()
	if read.overflow {
		c.overflowReads--
		return
	}
	entry := read.entry
	if !clean {
		entry.invalidateLocked()
	} else if entry.epoch == read.epoch {
		entry.learnLocked(api.evidenceNow(), sent, window)
	}
	if read.discovery != nil {
		read.discovery.err = err
		read.discovery.retry = retry
		close(read.discovery.done)
		entry.discovery = nil
	}
	entry.readers--
	c.discardIdleLocked(tenant, entry)
}

func (c *neverHeldTenants) size() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

func (api *Api) cachedNeverHeld(tenant string, window time.Duration, chunk []string, pointKey string,
	effect ControlEffect) neverHeldStamp {
	c := api.neverHeld
	c.mu.Lock()
	defer c.mu.Unlock()
	now := api.evidenceNow()
	entry := c.entries[tenant]
	proof := api.proofLocked(entry, now)
	if proof.entry == nil {
		c.discardIdleLocked(tenant, entry)
		return proof
	}
	if c.refreshCtx == nil || c.refreshCtx.Err() != nil || !entry.refreshDeadline.IsZero() || now.Before(entry.refreshAfter) {
		return proof
	}
	metrics := api.ControlEvidenceMetrics
	if c.refreshes >= neverHeldMaxRefreshes {
		metrics.recordRefreshLimited("concurrency")
		return proof
	}
	// Rate limit starts across all tenants. An idle replica can spend a burst of four
	// starts, replenished at one per interval. A saturated request leaves no queued work.
	if c.nextRefresh.After(now.Add((neverHeldRefreshBurst - 1) * neverHeldRefreshInterval)) {
		metrics.recordRefreshLimited("rate")
		return proof
	}
	if c.nextRefresh.Before(now) {
		c.nextRefresh = now
	}
	c.nextRefresh = c.nextRefresh.Add(neverHeldRefreshInterval)
	if c.refreshes == 0 {
		c.refreshIdle = make(chan struct{})
	}
	c.refreshes++
	timeout := min(api.evidenceCallTimeout(), proof.until.Sub(now))
	entry.refreshDeadline = now.Add(timeout)
	entry.refreshEpoch = proof.epoch
	if metrics != nil {
		metrics.refreshAttempts.Inc()
		metrics.refreshInflight.Inc()
	}
	ctx, cancel := context.WithTimeout(core.WithTenant(svcclient.WithCachedTokenOnly(c.refreshCtx), tenant), timeout)
	go api.refreshNeverHeld(ctx, cancel, api.ControlEvidence, tenant, proof, now, window, chunk, pointKey, effect)
	return proof
}

func (api *Api) refreshNeverHeld(ctx context.Context, cancel context.CancelFunc, reader ControlEvidenceReader,
	tenant string, proof neverHeldStamp, sent time.Time, window time.Duration, chunk []string, pointKey string, effect ControlEffect) {
	var answer ControlEvidenceAnswer
	err := ctx.Err()
	if err == nil {
		answer, err = callControlEvidenceReader(ctx, reader, chunk, pointKey, effect, false)
	}
	clean := err == nil && neverHeldProof(chunk, answer)
	c := api.neverHeld
	c.mu.Lock()
	defer c.mu.Unlock()
	now := api.evidenceNow()
	entry := proof.entry
	api.proofLocked(entry, now)
	current := entry.epoch == proof.epoch
	outcome := "superseded"
	switch {
	case err != nil || ctx.Err() != nil || !now.Before(entry.refreshDeadline):
		if current {
			entry.invalidateLocked()
		}
		outcome = "failed"
	case current && !clean:
		entry.invalidateLocked()
		outcome = "invalidated"
	case current && entry.learnLocked(now, sent, window):
		outcome = "renewed"
	}
	cancel()
	entry.refreshDeadline = time.Time{}
	c.discardIdleLocked(tenant, entry)
	if m := api.ControlEvidenceMetrics; m != nil {
		m.refreshOutcomes.WithLabelValues(outcome).Inc()
		m.refreshInflight.Dec()
	}
	c.refreshes--
	if c.refreshes == 0 {
		close(c.refreshIdle)
		c.refreshIdle = nil
	}
}

// neverHeldEvidence is what the short-circuit stamps: what device-management answers for an
// existing device of a tenant with no claim head.
var neverHeldEvidence = ControlEvidence{WouldRefuse: string(control.OutcomeAdmitted), Generation: 0}

// neverHeldProof reports whether a real answer about chunk proves the tenant has no claim head:
// at least one device was judged, every device judged was ADMITTED at generation 0, and none was
// unavailable. Anything else proves nothing and the caller forgets the tenant.
func neverHeldProof(chunk []string, answer ControlEvidenceAnswer) bool {
	if answer.Unavailable != 0 {
		return false
	}
	judged := 0
	for _, device := range chunk {
		found, ok := answer.Evidence[device]
		if !ok {
			continue
		}
		if found != neverHeldEvidence {
			return false
		}
		judged++
	}
	return judged > 0
}

// neverHeldWindow is the hard age limit for never-held proof. It returns false when the short-circuit is
// off.
func (api *Api) neverHeldWindow() (time.Duration, bool) {
	switch {
	case api.ControlEvidenceNeverHeldTTL < 0:
		return 0, false
	case api.ControlEvidenceNeverHeldTTL > 0:
		return api.ControlEvidenceNeverHeldTTL, true
	}
	return DefaultControlEvidenceNeverHeldTTL, true
}

func (api *Api) evidenceNow() time.Time {
	if api.controlEvidenceNow != nil {
		return api.controlEvidenceNow()
	}
	return time.Now()
}
