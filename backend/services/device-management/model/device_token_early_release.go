// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"sync"
	"time"
)

// TokenDownstreamDrain captures each stage's cut and returns a check of that fixed cut.
// A broker without this capability leaves quarantine governed by retention.
type TokenDownstreamDrain interface {
	DownstreamStages() int
	DownstreamCut(ctx context.Context, stage int) (func(context.Context) (bool, error), error)
}

const (
	// Let in-flight admissions settle after the delete and MQTT drain before taking a cut.
	tokenDownstreamSettle = 30 * time.Second
	// Drop progress for tombstones removed by another replica.
	tokenDownstreamForgetAfter = 10 * time.Minute
)

type tokenDownstreamProgress struct {
	mu      sync.Mutex
	entries map[string]*tokenDownstreamEntry
}

type tokenDownstreamEntry struct {
	generation int64
	checks     []func(context.Context) (bool, error)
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

func (api *Api) tokenQuarantineRolloutFenceRaised() bool {
	if api.tokenQuarantineFenceForTest {
		return true
	}
	// TODO: Read the shared rollout fence in D:/dc-lanes/plan-premise/v113-design-rollout-fence.md.
	return false
}

// downstreamDrainedEarly probes outside the per-token transaction. The caller must still lock
// the token and verify that the tombstone describes the same settled deletion before releasing it.
func (api *Api) downstreamDrainedEarly(ctx context.Context, row *DeviceTokenTombstone) bool {
	drain, ok := api.TokenQuarantine.(TokenDownstreamDrain)
	now := api.deletionNow()
	if !ok || now.Before(row.reuseDeadline(tokenDownstreamSettle)) {
		return false
	}
	stages := drain.DownstreamStages()
	if stages <= 0 {
		return false
	}
	p := &api.tokenDownstream
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.entries == nil {
		p.entries = make(map[string]*tokenDownstreamEntry)
	}
	key := row.TenantId + "\x00" + row.Token
	entry := p.entries[key]
	if entry == nil || entry.generation != row.Generation {
		entry = &tokenDownstreamEntry{generation: row.Generation}
		p.entries[key] = entry
	}
	entry.seen = now
	// Recheck earlier cuts on every pass. An epoch change discards downstream cuts too, since
	// their boundaries relied on the earlier stage having drained.
	for stage := range stages {
		if len(entry.checks) == stage {
			check, err := drain.DownstreamCut(ctx, stage)
			if err != nil || check == nil {
				return false
			}
			entry.checks = append(entry.checks, check)
		}
		drained, err := entry.checks[stage](ctx)
		if err != nil {
			delete(p.entries, key)
			return false
		}
		if !drained {
			return false
		}
	}
	delete(p.entries, key)
	return true
}
