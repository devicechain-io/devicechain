// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/kv"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"
)

const maxKillHolds = 16

// NewKillReader binds both sources of outstanding work before allowing an idle vote.
// An older broker administrator may not have provisioned the bucket yet.
func (c *AgentKillConsumer) NewKillReader(nmgr *messaging.NatsManager) (messaging.MessageReader, error) {
	name := messaging.CacheBucketName(c.ms.InstanceId, c.ms.FunctionalArea, kv.BucketPendingAgentKills)
	bucket, err := nmgr.KeyValueStore(kv.BucketPendingAgentKills, name, 0)
	if err != nil {
		return nil, err
	}
	status, err := bucket.Status()
	if err != nil {
		return nil, err
	}
	if status.TTL() != 0 {
		return nil, fmt.Errorf("pending agent kills must not expire")
	}
	c.pending, err = nmgr.KeyValueLeaderReads(kv.BucketPendingAgentKills, bucket)
	if err != nil {
		return nil, err
	}
	return nmgr.NewReader(streams.AgentActuationKills, messaging.ReaderWithCapacity(maxKillHolds))
}

// rememberAttempts bounds how often remember re-reads the record after a
// conditional write loses to another replica.
const rememberAttempts = 3

// A progress notification extends AckWait, not stream retention, so a kill is
// recorded in the pending bucket independently. A newer kill subsumes an older
// one under the same generation check ApplyKillEvent uses. remember returns the
// revision this worker owns and may purge (zero when it owns none), and whether
// the tenant's kill is covered by a record at all: a newer generation covers an
// older one without giving its worker a revision to remove. A conditional
// write that loses to another replica is retried against the current record.
func (c *AgentKillConsumer) remember(ev actiongate.KillEvent, body []byte) (uint64, bool) {
	key := messaging.TenantKVKey(ev.Tenant)
	var err error
	for range rememberAttempts {
		var entry nats.KeyValueEntry
		entry, err = c.pending.LeaderGet(key)
		var rev uint64
		switch {
		case errors.Is(err, nats.ErrKeyNotFound):
			rev, err = c.pending.Create(key, body)
		case err == nil:
			var current actiongate.KillEvent
			current, err = actiongate.DecodeKillEvent(entry.Value())
			if err == nil {
				if current.ActuationGeneration > ev.ActuationGeneration {
					return 0, true
				}
				if current.ActuationGeneration == ev.ActuationGeneration {
					return entry.Revision(), true
				}
				rev, err = c.pending.Update(key, body, entry.Revision())
			}
		}
		if err == nil {
			return rev, true
		}
	}
	log.Error().Err(err).Str("tenant", ev.Tenant).Msg("Could not persist agent kill beyond stream retention")
	return 0, false
}

func (c *AgentKillConsumer) forget(ev actiongate.KillEvent, revision uint64) {
	// An older worker must never remove a newer generation.
	if err := c.pending.Purge(messaging.TenantKVKey(ev.Tenant), nats.LastRevision(revision)); err != nil {
		log.Warn().Err(err).Str("tenant", ev.Tenant).Msg("Pending agent kill will be checked again on the next idle poll")
	}
}

// Once the durable is idle, a recorded kill can still be pending after eviction
// or a lost acknowledgement. Replay one per poll through the same idempotent
// application path, rotating through the keys so one kill that keeps failing
// cannot starve the rest. Only a listing that reached its end-of-snapshot
// marker and found nothing permits a fresh vote: a watcher channel that closes
// first (its subscription ended) proves nothing.
func (c *AgentKillConsumer) reconciled(ctx, probe context.Context) bool {
	if c.pending == nil {
		return true // injected readers without a broker
	}
	keys, complete := c.pendingKeys(probe)
	if !complete {
		return false
	}
	if len(keys) == 0 {
		return true
	}
	c.Feed.Invalidate()
	key := keys[c.replayCursor%uint64(len(keys))]
	c.replayCursor++
	entry, err := c.pending.LeaderGet(key)
	if err != nil {
		return false // gone or unreadable; the next poll lists again
	}
	ev, err := actiongate.DecodeKillEvent(entry.Value())
	if err != nil || entry.Key() != messaging.TenantKVKey(ev.Tenant) {
		log.Error().Err(err).Str("key", key).Msg("Invalid pending agent kill")
		return false
	}
	err = c.apply(core.WithTenant(ctx, ev.Tenant), ev)
	if err == nil || errors.Is(err, rdb.ErrTenantPurged) {
		c.forget(ev, entry.Revision())
	}
	return false
}

// pendingDrainBound is how long a stopped listing's watcher is drained.
const pendingDrainBound = 5 * time.Second

// pendingKeys lists the bucket's live keys, in order, and reports whether the
// listing completed. The watcher is drained after it stops, so a live update
// arriving after the snapshot never leaves its callback blocked on a send.
func (c *AgentKillConsumer) pendingKeys(probe context.Context) ([]string, bool) {
	w, err := c.pending.WatchAll(nats.IgnoreDeletes(), nats.MetaOnly(), nats.Context(probe))
	if err != nil {
		return nil, false
	}
	defer func() {
		_ = w.Stop()
		// Unblock a callback still sending a message queued before Stop. The
		// drain is bounded: a Stop that races the watcher's setup may never
		// close the channel.
		go func() {
			bound := time.NewTimer(pendingDrainBound)
			defer bound.Stop()
			for {
				select {
				case _, ok := <-w.Updates():
					if !ok {
						return
					}
				case <-bound.C:
					return
				}
			}
		}()
	}()
	seen := map[string]struct{}{}
	for {
		select {
		case <-probe.Done():
			return nil, false
		case entry, ok := <-w.Updates():
			if !ok {
				return nil, false
			}
			if entry == nil {
				keys := make([]string, 0, len(seen))
				for k := range seen {
					keys = append(keys, k)
				}
				slices.Sort(keys)
				return keys, true
			}
			seen[entry.Key()] = struct{}{}
		}
	}
}
