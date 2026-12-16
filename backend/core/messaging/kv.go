// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/kv"
	nats "github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"
)

// kvStreamPrefix is what JetStream prepends to a bucket name to form the stream
// that backs it. nats.go keeps its own copy of this unexported, and the KeyValue
// handle does not expose the underlying stream, so reconciling a bucket's ceiling
// means naming that stream ourselves.
const kvStreamPrefix = "KV_"

// kvKey encodes an arbitrary caller key into the NATS KV key charset. Caller
// keys (e.g. "tenant|token" cache keys or a lock name) are not guaranteed to
// fall within the restricted KV key charset, so they are base64url-encoded,
// which yields only [-_A-Za-z0-9] — all valid KV key characters. Shared by both
// the Cache and the DistributedLock built on this KV layer.
func kvKey(key string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(key))
}

// TenantKVKey encodes a bare tenant for a bucket scanned by PurgeTenantKv.
func TenantKVKey(tenant string) string { return kvKey(tenant) }

// KeyValueStore returns a JetStream KV bucket, creating it with the given
// per-entry TTL, the manager's configured replica count, and the byte ceiling its
// declared tier calls for (kv.All, resolved via NatsConfiguration.KvMaxBytesFor)
// if it does not yet exist. It backs the server-side refresh-token store
// (ADR-008), the OAuth authorization-code store (ADR-047), the distributed lock,
// and every device-management cache.
//
// logical is the bucket's entry in the kv inventory — the unprefixed name that
// selects the ceiling. bucket is the concrete, instance-scoped name. They differ
// for caches and locks, which are prefixed per instance and functional area so
// two instances sharing a broker do not collide, and coincide for the buckets
// whose names are already global.
//
// A bucket is a JetStream stream, so its ceiling is reserved UP FRONT exactly
// like a message stream's and belongs in the same disk budget (ADR-023). Leaving
// it unbounded does not save that disk so much as make it unaccountable: the
// budget could only leave headroom and hope, which is what
// NatsConfiguration.KvReservation now replaces with arithmetic.
//
// Note the failure mode a ceiling buys here is better than the one message
// streams get. nats.go creates every KV bucket with DiscardNew, so a full bucket
// REFUSES the write rather than evicting an older entry — nothing already stored
// is lost. Whether the refusal is survivable is a property of the call site, and
// that is exactly what the tier in kv.All records.
func (nmgr *NatsManager) KeyValueStore(logical, bucket string, ttl time.Duration) (nats.KeyValue, error) {
	if err := nmgr.requireBucket(logical); err != nil {
		return nil, err
	}
	js, tracked, err := nmgr.kvContext(logical)
	if err != nil {
		return nil, err
	}
	maxBytes := nmgr.Microservice.InstanceConfiguration.Infrastructure.Nats.KvMaxBytesFor(logical)
	if maxBytes <= 0 {
		// Unreachable today: KvMaxBytesFor returns a positive constant on every path,
		// whether or not ApplyDefaults has run. It is kept because it is the last
		// gate before a MaxBytes reaches JetStream, which reads 0 as UNLIMITED — so
		// the day KvMaxBytesFor grows a path that can return 0, this fails loudly
		// instead of silently creating an unbounded bucket (ADR-023 never-unlimited).
		return nil, fmt.Errorf("messaging: non-positive ceiling %d for KV bucket %q", maxBytes, bucket)
	}
	if !nmgr.mayReconcileBucket(logical) {
		// Verify-only: the lifetime is not checked. An opener's ttl may legitimately differ from
		// the bucket's (the lock bucket's openers ask for 5s and 30s; a cache's comes from the
		// area's own config), and a refusal here would stop the pod.
		return nmgr.verifyKvBucket(js, logical, bucket, tracked)
	}
	if existing, err := js.KeyValue(bucket); err == nil {
		nmgr.reconcileKvBucketOn(js, bucket, maxBytes, kv.TierFor(logical), nmgr.reconcilableTTL(logical, ttl))
		nmgr.noteReconciled("bucket", bucket, "present")
		tracked(bucket)
		return existing, nil
	} else if !errors.Is(err, nats.ErrBucketNotFound) {
		return nil, err
	}
	created, err := js.CreateKeyValue(&nats.KeyValueConfig{
		Bucket:   bucket,
		TTL:      ttl,
		MaxBytes: maxBytes,
		Replicas: nmgr.effectiveStreamReplicas(),
	})
	if err != nil {
		return nil, err
	}
	nmgr.noteReconciled("bucket", bucket, "created")
	tracked(bucket)
	return created, nil
}

// reconcileKvBucket applies the ceiling to a bucket that already exists.
//
// This is the whole reason KeyValueStore does not simply pass MaxBytes to
// CreateKeyValue and stop. The create path runs only when the bucket is absent,
// so on any cluster that has run before, a newly introduced ceiling would reach
// the create call on a FRESH install and nothing else — every existing install
// would keep its unbounded bucket and look perfectly healthy while being exactly
// as exposed as before. That is not hypothetical: the same shape shipped here
// once already, when ensureStream reconciled a stream's bounds but never its
// subjects, so fresh clusters got the new subject and existing ones silently did
// not.
//
// Failure is logged, not returned. An unbounded bucket is the status quo this
// change improves on, so a transient JetStream error during startup must not be
// worse than never having tried — failing service startup over it would turn a
// disk-safety improvement into an availability regression. The next restart
// retries. The warning is the signal that the budget is running ahead of reality.
//
// The tier is what decides whether a SHRINK is safe, and it has to, because
// JetStream will not decide for us: applying a ceiling below a bucket's current
// size succeeds, truncates NOTHING, and simply starts refusing writes — reads
// keep working, so the bucket looks healthy while every write fails. That state
// persists until MaxAge drains the bucket under the new ceiling.
//
// For a Cache bucket that is harmless and self-healing: a refused write is a
// miss, and a ~60s entry TTL clears the overage in about a minute. For a State
// bucket it is an outage measured in the entry TTL — a refresh-token bucket with
// a multi-day TTL would refuse every login for DAYS, while logging that it had
// successfully bounded the bucket. So a State bucket that is already over the
// ceiling is left alone and reported loudly instead. It stays unbounded, which is
// exactly where it was before this ran; the disk budget is optimistic by that
// bucket's ceiling until an operator raises the bound or the bucket drains.
func (nmgr *NatsManager) reconcileKvBucket(bucket string, maxBytes int64, tier kv.Tier) {
	nmgr.reconcileKvBucketOn(nmgr.js, bucket, maxBytes, tier, 0)
}

// reconcilableTTL is the lifetime an existing bucket is brought to on this open, or zero to
// leave its lifetime alone. Only a value that is the bucket's ONE lifetime is applied:
//   - the lease bucket's is the fencing window, which lease.go refuses to disagree with rather
//     than change under a running holder;
//   - the lock bucket is opened with per-call lifetimes (5s, 30s) by different callers, so
//     anything but the administrator's declared value would flap it, and a lowered MaxAge
//     expires locks that are held;
//   - an identity-account bucket's lifetime belongs to user-management's configuration (the
//     refresh lifetime is configurable), so the administrator, which declares only the
//     default, never shortens one and ends live sessions.
func (nmgr *NatsManager) reconcilableTTL(logical string, ttl time.Duration) time.Duration {
	switch {
	case logical == kv.BucketLeases:
		return 0
	case logical == kv.BucketLocks && !nmgr.admin:
		return 0
	case nmgr.admin && kv.AccountFor(logical) == kv.Identity:
		return 0
	}
	return ttl
}

// reconcileKvBucketOn is reconcileKvBucket against the JetStream context of the account the
// bucket lives in. A positive ttl also reconciles expiration; zero preserves it,
// since applying zero MaxAge would make a previously expiring bucket unlimited.
func (nmgr *NatsManager) reconcileKvBucketOn(js nats.JetStreamContext, bucket string, maxBytes int64, tier kv.Tier, ttl time.Duration) {
	stream := kvStreamPrefix + bucket
	info, err := js.StreamInfo(stream)
	if err != nil {
		log.Warn().Err(err).Str("bucket", bucket).
			Msg("Could not read KV bucket config to apply its TTL and disk ceiling; it stays as-is until the next startup")
		return
	}
	// The replica factor is reconciled UPWARD, and it is why this function matters
	// beyond disk. A bucket's replication is otherwise set once, at creation, and
	// never revisited — so an instance that turns on HA replicates the buckets it
	// creates AFTERWARDS and silently leaves every existing one single-replica.
	// dc_leases is the acute case: it is the ADR-070 fence substrate, so an unlifted
	// dc_leases means the lease deciding which pod may write lives on exactly one
	// node. Losing that node does not merely lose the lease, it blocks every
	// standby's Acquire — the failover the fence exists to make safe cannot happen.
	//
	// It runs FIRST, and that ordering is load-bearing rather than incidental. The
	// State-tier shrink refusal below returns early, and dc_leases is a State bucket
	// — so reconciling replicas after that guard would make an over-ceiling
	// dc_leases permanently unreplicable, which is exactly the bucket that can least
	// afford it. A bucket being too full to safely bound says nothing about whether
	// it should be replicated. It is also a separate UpdateStream for the reasons
	// given in reconcileStreamReplicas, which both paths now share.
	nmgr.reconcileStreamReplicasOn(js, stream, info.Config)

	// Re-read: the replica reconcile above may have updated the stream, and applying
	// a TTL or ceiling from a stale config would revert it.
	info, err = js.StreamInfo(stream)
	if err != nil {
		log.Warn().Err(err).Str("bucket", bucket).
			Msg("Could not re-read KV bucket config after the replica reconcile; its TTL and disk ceiling " +
				"stays as-is until the next startup")
		return
	}
	if ttl > 0 && info.Config.MaxAge != ttl {
		cfg := info.Config
		previous := cfg.MaxAge
		cfg.MaxAge = ttl
		if cfg.Duplicates > ttl {
			// JetStream refuses a duplicate window longer than MaxAge; CreateKeyValue caps it
			// at the TTL the same way.
			cfg.Duplicates = ttl
		}
		updated, err := js.UpdateStream(&cfg)
		if err != nil {
			log.Warn().Err(err).Str("bucket", bucket).Dur("ttl", ttl).Dur("previous", previous).
				Msg("Could not apply the TTL to an existing KV bucket; it stays as-is until the next startup")
		} else {
			log.Info().Str("bucket", bucket).Dur("ttl", ttl).Dur("previous", previous).
				Msg("Updated the TTL of an existing KV bucket")
			// The ceiling update must retain the TTL that just landed.
			info = updated
		}
	}
	if info.Config.MaxBytes == maxBytes {
		return
	}
	if tier == kv.State && int64(info.State.Bytes) > maxBytes {
		log.Warn().Str("bucket", bucket).Int64("maxBytes", maxBytes).Uint64("currentBytes", info.State.Bytes).
			Msg("KV bucket already exceeds the ceiling it would be given; leaving it UNBOUNDED rather than " +
				"applying it. JetStream does not truncate on shrink — it would refuse every write to this " +
				"bucket until its entries age out, which for a state bucket means failed logins, token " +
				"exchanges or lock acquisitions for the length of its TTL. Raise the ceiling for this " +
				"instance, or let the bucket drain. The disk budget is optimistic by this bucket's ceiling " +
				"until then.")
		return
	}
	cfg := info.Config
	previous := cfg.MaxBytes
	cfg.MaxBytes = maxBytes
	if _, err := js.UpdateStream(&cfg); err != nil {
		log.Warn().Err(err).Str("bucket", bucket).Int64("maxBytes", maxBytes).Int64("previous", previous).
			Msg("Could not apply the disk ceiling to an existing KV bucket; it stays as-is until the next startup")
		return
	}
	log.Info().Str("bucket", bucket).Int64("maxBytes", maxBytes).Int64("previous", previous).
		Msg("Bounded KV bucket so it cannot consume the JetStream disk budget's headroom")
}
