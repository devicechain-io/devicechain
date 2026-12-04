// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/rs/zerolog/log"
)

// TokenDownstreamDrain proves, stage by stage, that a deleted token's messages have left the
// streams below the MQTT store (messaging.TokenReuseDrainStages), so its quarantine can end when
// the backlog has drained rather than when the worst-case retention says it must have. A broker
// that does not implement it leaves the retention bound as the only end.
type TokenDownstreamDrain interface {
	DownstreamStages() int
	DownstreamCut(ctx context.Context, stage int) (messaging.TokenReuseCut, error)
	DownstreamDrained(ctx context.Context, cut messaging.TokenReuseCut) (bool, error)
}

const (
	// tokenDownstreamSettle is how long after the later of the deletion and the MQTT drain the
	// first cut waits: a request a transport authenticated before the deletion may still be
	// publishing into capture, and the database's and the broker's clocks need not agree.
	tokenDownstreamSettle = 30 * time.Second
	// tokenDownstreamForgetAfter drops progress for a tombstone the prune pass has stopped seeing
	// (another replica or a create removed it).
	tokenDownstreamForgetAfter = 10 * time.Minute
)

// tokenDownstreamProgress is one replica's progress per tombstone. It lives in memory: a cut is
// a fact about the broker that any replica can take, so a restart only starts the proof again,
// and the replica that completes it ends the quarantine by deleting the tombstone.
type tokenDownstreamProgress struct {
	mu      sync.Mutex
	entries map[string]*tokenDownstreamEntry
}

type tokenDownstreamEntry struct {
	generation int64
	stage      int
	cut        messaging.TokenReuseCut
	seen       time.Time
}

func (p *tokenDownstreamProgress) forgetUnseen(before time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for key, entry := range p.entries {
		if entry.seen.Before(before) {
			delete(p.entries, key)
		}
	}
}

// downstreamDrainedEarly reports whether the streams below the MQTT store are proved to hold
// nothing of the deleted token while the retention bound is still running. It only ever ends a
// refusal that is waiting on that bound: one still draining the MQTT store or the token's
// sessions is never ended here. Every failure answers false, which leaves the bound in force.
func (api *Api) downstreamDrainedEarly(ctx context.Context, row *DeviceTokenTombstone, refusal *TokenQuarantinedError) bool {
	if refusal.Draining || refusal.AvailableAt.IsZero() {
		return false
	}
	drain, ok := api.TokenQuarantine.(TokenDownstreamDrain)
	if !ok {
		return false
	}
	start := row.DeletedAt
	if row.DrainedAt != nil && row.DrainedAt.After(start) {
		start = *row.DrainedAt
	}
	now := api.deletionNow()
	if now.Before(start.Add(tokenDownstreamSettle)) {
		return false
	}
	p := &api.tokenDownstream
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.entries == nil {
		p.entries = map[string]*tokenDownstreamEntry{}
	}
	key := row.TenantId + "\x00" + row.Token
	entry := p.entries[key]
	if entry == nil || entry.generation != row.Generation {
		entry = &tokenDownstreamEntry{generation: row.Generation}
		p.entries[key] = entry
	}
	entry.seen = now
	for entry.stage < drain.DownstreamStages() {
		if entry.cut == nil {
			cut, err := drain.DownstreamCut(ctx, entry.stage)
			if err != nil {
				log.Debug().Err(err).Str("token", row.Token).Msg("Could not cut a stream to prove a deleted token drained; the retention bound stays in force.")
				return false
			}
			entry.cut = cut
		}
		drained, err := drain.DownstreamDrained(ctx, entry.cut)
		if errors.Is(err, messaging.ErrTokenReuseCutReplaced) {
			entry.stage, entry.cut = 0, nil
			return false
		}
		if err != nil || !drained {
			return false
		}
		entry.stage, entry.cut = entry.stage+1, nil
	}
	delete(p.entries, key)
	return true
}
