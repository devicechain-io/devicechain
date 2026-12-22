// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"maps"
	"sync"

	"github.com/devicechain-io/dc-microservice/messaging"
)

// One owner for the lifetime of the process, including across writer or
// Api replacement. An empty successor cannot answer for this boot. Durable
// registration and collecting answers from every boot are still required
// before activation can rely on a settled route.
var processDesiredPublishes desiredPublishBoot

type desiredPublishBoot struct {
	mu      sync.Mutex
	tenants map[string]*desiredPublishes
}

type desiredPublishes struct {
	open     int
	sequence uint64
	pending  map[messaging.PublishBarrier]uint64
}

// Enter before taking the fence. Even if the transaction times out under
// a stalled writer, the local count still covers the entire handoff.
func (b *desiredPublishBoot) enter(tenant string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.tenants == nil {
		b.tenants = make(map[string]*desiredPublishes)
	}
	if b.tenants[tenant] == nil {
		b.tenants[tenant] = &desiredPublishes{}
	}
	b.tenants[tenant].open++
}

func (b *desiredPublishBoot) finish(tenant string, result DesiredPublishResult) {
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.tenants[tenant]
	p.open--
	switch result.Outcome {
	case DesiredNotSent, DesiredSentAndFlushed:
		if p.open == 0 && len(p.pending) == 0 {
			delete(b.tenants, tenant)
		}
	default:
		// Coalesce by socket, including the permanently unknown zero
		// barrier. A later success cannot discharge an earlier failure.
		if p.pending == nil {
			p.pending = make(map[messaging.PublishBarrier]uint64)
		}
		p.sequence++
		p.pending[result.Barrier] = p.sequence
	}
}

// checkDesiredSettlement is the local veto under the exclusive route
// lock. No broker call, including a flush, belongs in that transaction.
func (api *Api) checkDesiredSettlement(tenant string) error {
	b := api.desiredPublishes
	if b == nil {
		return errControlDeferred
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.tenants[tenant] != nil {
		return errControlDeferred
	}
	return nil
}

// probe runs separately, outside SQL and off the publish path. A PONG
// covers only the writes that preceded its PING. Never discard another
// failure on the same socket recorded while the probe was in progress.
func (b *desiredPublishBoot) probe(ctx context.Context, tenant string) {
	b.mu.Lock()
	p := b.tenants[tenant]
	if p == nil || p.open != 0 {
		b.mu.Unlock()
		return
	}
	pending := maps.Clone(p.pending)
	b.mu.Unlock()

	for barrier, sequence := range pending {
		if ctx.Err() != nil || !barrier.Clear(ctx) {
			continue
		}
		b.mu.Lock()
		if b.tenants[tenant] == p && p.pending[barrier] == sequence {
			delete(p.pending, barrier)
			if p.open == 0 && len(p.pending) == 0 {
				delete(b.tenants, tenant)
			}
		}
		b.mu.Unlock()
	}
}
