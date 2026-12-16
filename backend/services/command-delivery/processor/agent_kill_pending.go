// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"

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

// A progress notification extends AckWait, not stream retention. Save the
// newest failed generation independently. A newer kill subsumes an older one
// under the same generation check used by ApplyKillEvent. A conflicting write
// is retried on the next failed attempt, while the delivery is still held.
func (c *AgentKillConsumer) remember(ev actiongate.KillEvent, body []byte) uint64 {
	key := messaging.TenantKVKey(ev.Tenant)
	entry, err := c.pending.LeaderGet(key)
	var rev uint64
	switch {
	case errors.Is(err, nats.ErrKeyNotFound):
		rev, err = c.pending.Create(key, body)
	case err == nil:
		var current actiongate.KillEvent
		current, err = actiongate.DecodeKillEvent(entry.Value())
		if err == nil {
			if current.ActuationGeneration > ev.ActuationGeneration {
				return 0
			}
			if current.ActuationGeneration == ev.ActuationGeneration {
				return entry.Revision()
			}
			rev, err = c.pending.Update(key, body, entry.Revision())
		}
	}
	if err != nil {
		log.Error().Err(err).Str("tenant", ev.Tenant).Msg("Could not persist failed agent kill beyond stream retention")
		return 0
	}
	return rev
}

func (c *AgentKillConsumer) forget(ev actiongate.KillEvent, revision uint64) {
	// An older worker must never remove a newer generation.
	if err := c.pending.Purge(messaging.TenantKVKey(ev.Tenant), nats.LastRevision(revision)); err != nil {
		log.Warn().Err(err).Str("tenant", ev.Tenant).Msg("Pending agent kill will be checked again on the next idle poll")
	}
}

// Once the durable is idle, a failed kill can still be pending after eviction
// or a lost acknowledgement. Replay one per poll through the same idempotent
// application path. Only a complete, empty snapshot permits a fresh vote.
func (c *AgentKillConsumer) reconciled(ctx, probe context.Context) bool {
	if c.pending == nil {
		return true // injected readers without a broker
	}
	w, err := c.pending.WatchAll(nats.IgnoreDeletes(), nats.Context(probe))
	if err != nil {
		return false
	}
	defer w.Stop()
	select {
	case <-probe.Done():
		return false
	case entry, ok := <-w.Updates():
		if !ok {
			return false
		}
		if entry == nil {
			return true
		}
		c.Feed.Invalidate()
		ev, err := actiongate.DecodeKillEvent(entry.Value())
		if err != nil || entry.Key() != messaging.TenantKVKey(ev.Tenant) {
			log.Error().Err(err).Msg("Invalid pending agent kill")
			return false
		}
		err = c.apply(core.WithTenant(ctx, ev.Tenant), ev)
		if err == nil || errors.Is(err, rdb.ErrTenantPurged) {
			c.forget(ev, entry.Revision())
		}
		return false
	}
}
