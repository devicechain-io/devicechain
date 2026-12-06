// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	nats "github.com/nats-io/nats.go"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"

	"github.com/devicechain-io/dc-microservice/streams"
)

// Erasing one tenant from the broker (ADR-077).
//
// This is the broker's half of the store-shaped erasure, and it sits here rather than in
// the service that runs the purge for the same reason the Postgres half sits in
// core/tenantpurge: the thing that has to be right is the SUBJECT ARITHMETIC, and the
// subject arithmetic is this package's. A caller reconstructing "{inst}.{tenant}.{suffix},
// unless it is per-device, and then also the capture shape" is writing a filter that does
// not fail when a shape changes — it silently matches nothing, and "purged 0 messages" is
// indistinguishable from "there was nothing to purge".
//
// # 🔴 An empty filter purges the WHOLE STREAM
//
// That is the one mistake in this file that cannot be walked back: a stream purge with no
// subject filter deletes every tenant's messages, and JetStream will do it without
// complaint. So the tenant is checked before anything is built, the filter is checked
// again immediately before it is sent, and both checks name what they are preventing.
// This is the broker twin of tenantpurge.checkSweepable's empty-token guard.

// Connection is the broker handle a tenant purge needs, narrowed to the one method it
// uses so the caller can hold a NatsManager without this package's consumers depending on
// the whole of it. *NatsManager satisfies it.
//
// Conn may return nil — the manager exposes it whether or not a connection has been
// established — so a caller must check rather than assume.
type Connection interface {
	Conn() *nats.Conn
}

// TenantPurgeResult is what one broker purge removed.
type TenantPurgeResult struct {
	// Messages is the total purged across every stream.
	Messages int64
	// PerStream is the count each stream contributed, keyed by stream name. Streams that
	// contributed nothing are omitted — a wall of zeroes buries the lines that matter.
	PerStream map[string]int64
	// Gateway is what the client-id-keyed sweep removed: MQTT sessions, their consumers
	// and their parked QoS 2 packets. Kept apart from Messages because those are counts of
	// different things, and Rows totals them.
	Gateway MqttGatewayPurgeResult
}

// Rows is every kind of thing removed, summed — see MqttGatewayPurgeResult.Total for why
// the sum rather than the message count is what the coordinator must be told.
func (r TenantPurgeResult) Rows() int64 { return r.Messages + r.Gateway.Total() }

// mqttTenantStreams are the gateway streams whose SUBJECTS carry the tenant, so a subject
// filter reaches them exactly the way it reaches a platform stream.
//
// Both wrap an original subject: nats-server publishes to "$MQTT.msgs.{subject}" and
// "$MQTT.rmsgs.{subject}", so a tenant's messages sit under a prefix of our own subject
// space. The other three gateway streams key on the MQTT CLIENT ID instead and are not
// reachable this way at all; they are erased by reading rather than by filtering, in
// tenant_purge_mqtt.go.
var mqttTenantStreams = []struct{ stream, prefix string }{
	{MqttMessageStore, "$MQTT.msgs."},
	{MqttRetainedStore, "$MQTT.rmsgs."},
}

// PurgeTenant removes every message belonging to tenant from every stream whose subjects
// name it.
//
// It is idempotent: a second call purges nothing and reports zero, which is what the
// Store contract requires of a pass that runs after the work is done.
//
// A stream that does not exist is not an error. Streams are created lazily — by
// ensureStream for a platform stream, by nats-server itself for a gateway one — so an
// instance that has never used MQTT has no gateway streams, and an area that has never
// started has no stream of its own. "Not there" and "there and empty" are the same fact
// for an erasure.
//
// Callers must pass the instance shard-group configuration (nil when disabled),
// or use NatsManager.PurgeTenant,
// which supplies its installed configuration automatically. Every configured group
// is swept, even if the tenant has since moved to another group.
func PurgeTenant(ctx context.Context, nc *nats.Conn, instanceId, tenant string, shardGroups *config.NatsShardGroupsConfiguration) (TenantPurgeResult, error) {
	res := TenantPurgeResult{PerStream: map[string]int64{}}
	suffixes := streams.Suffixes()
	if shardGroups != nil {
		cfg := shardGroups
		if err := cfg.Validate(); err != nil {
			return res, err
		}
		for _, base := range cfg.Suffixes {
			for g := 1; g < cfg.Count; g++ {
				suffixes = append(suffixes, GroupSuffix(base, g))
			}
		}
	}
	// 🔴 THE TOKEN IS VALIDATED HERE EVEN THOUGH IT CANNOT REACH STORAGE INVALID.
	// ADR-042's grammar callback rejects a NATS metacharacter at create/update, so this
	// should be unreachable — but "should be unreachable" is a claim about every write path
	// that has ever existed, and what it is guarding is not recoverable. A token carrying a
	// `>` or a `.` does not make this purge fail; it makes it match MORE, and a stream purge
	// has no undo. The same check already guards the publish path (nats.go), which is the
	// weaker consequence of the two. It also subsumes the empty case: an empty token is the
	// most direct way to end up with no filter at all.
	if err := core.ValidateToken(tenant); err != nil {
		return res, fmt.Errorf("refusing to purge the broker for tenant %q: %w — a token that is "+
			"not a plain identifier can widen the subject filter, and a widened purge deletes "+
			"other tenants' messages irrecoverably", tenant, err)
	}
	if strings.TrimSpace(instanceId) == "" {
		return res, fmt.Errorf("refusing to purge the broker with no instance id: every subject is " +
			"rooted at it, so the filter would match nothing and report a clean broker")
	}
	// 🔴 A DISCONNECTED CLIENT DOES NOT FAIL, IT WAITS. The manager connects with infinite
	// reconnects, so while the broker is down a request is buffered rather than refused and
	// the call blocks until the broker returns — which on the purge coordinator's single
	// goroutine stalls every store for every purging tenant, holding the advisory lock, with
	// no error and no log line. "Never reports clean" in its most invisible form, reachable
	// on the very first pass if the pod starts while the broker is down.
	//
	// THE DEADLINE IS THE GUARD, NOT THE IsConnected CHECK. A client does not learn it has
	// been disconnected until a ping fails, so asking first catches only an outage that has
	// already been noticed — worth having, because it turns the common case into an
	// immediate verdict, but it is not what makes the stall impossible.
	//
	// The deadline covers the WHOLE purge rather than each request. Per-request, an outage
	// costs one timeout per stream and the pass still stalls for minutes; here it costs one,
	// and the context the caller handed us has no deadline of its own (the coordinator's is
	// cancel-only, cancelled at service stop).
	if !nc.IsConnected() {
		return res, fmt.Errorf("the broker connection is down, so nothing can be purged for %q on "+
			"this pass", tenant)
	}
	ctx, cancel := context.WithTimeout(ctx, PurgeTimeout)
	defer cancel()

	js, err := nc.JetStream()
	if err != nil {
		return res, err
	}
	ledger, _ := ProjectionPurgeLedger(instanceId)
	_, err = js.StreamInfo(ledger, nats.Context(ctx))
	projectionSources := make(map[string]ProjectionFeed)
	projectionBuckets := make(map[string]ProjectionFeed)
	var bucketsToVerify []ProjectionFeed
	switch {
	case err == nil:
		sources, buckets := ProjectionFeeds(instanceId, shardGroups)
		bucketsToVerify = buckets
		if err := verifyProjectionPurgeLedger(ctx, js, sources[0], 0); err != nil {
			return res, err
		}
		for _, source := range sources {
			projectionSources[source.Stream] = source
		}
		for i, bucket := range buckets {
			projectionBuckets[bucket.Stream] = bucket
			suffixes = append(suffixes, projectionBucketSuffix(i))
		}
	case errors.Is(err, nats.ErrStreamNotFound) && os.Getenv(EnvProjectionFeeds) != "true":
		// A partially provisioned or damaged topology cannot prove erasure
		// through the ordinary sweep, which does not visit affinity buckets.
		_, buckets := ProjectionFeeds(instanceId, nil)
		for _, bucket := range buckets {
			_, err := js.StreamInfo(bucket.Stream, nats.Context(ctx))
			if err == nil {
				return res, fmt.Errorf("projection erasure ledger %s is missing while bucket feed %s exists", ledger, bucket.Stream)
			}
			if !errors.Is(err, nats.ErrStreamNotFound) {
				return res, fmt.Errorf("checking projection bucket %s without an erasure ledger: %w", bucket.Stream, err)
			}
		}
	default:
		return res, fmt.Errorf("determine projection erasure mode: %w", err)
	}

	// The declared suffixes already include dead-letter streams.
	for _, suffix := range suffixes {
		// The advisory capture holds the BROKER'S notices, whose subjects carry no tenant:
		// there is no tenant filter to purge it by, and nothing on it belongs to a tenant.
		// What a notice points at is purged from its own stream in this same loop.
		if streams.ShapeOf(suffix) == streams.ShapeAdvisory {
			continue
		}
		stream := StreamName(instanceId, suffix)
		for _, filter := range TenantSubjectFilters(instanceId, tenant, suffix) {
			var n int64
			var err error
			if source, found := projectionSources[stream]; found {
				n, err = purgeProjectionSource(ctx, nc, js, source, filter)
			} else if bucket, found := projectionBuckets[stream]; found {
				n, err = purgeProjectionBucket(ctx, nc, js, bucket, tenant, filter)
			} else {
				n, err = purgeSubject(ctx, nc, stream, filter)
			}
			if err != nil {
				return res, err
			}
			if n > 0 {
				res.PerStream[stream] += n
				res.Messages += n
			}
		}
	}

	for _, bucket := range bucketsToVerify {
		filter := strings.Replace(bucket.Filter, ".*.", "."+tenant+".", 1)
		_, err := js.GetLastMsg(bucket.Stream, filter, nats.Context(ctx))
		switch {
		case errors.Is(err, nats.ErrMsgNotFound):
		case err != nil:
			return res, fmt.Errorf("verifying projection erasure on %s: %w", bucket.Stream, err)
		default:
			return res, fmt.Errorf("projection erasure is incomplete: %s still contains tenant data", bucket.Stream)
		}
	}

	// The gateway's subject-carrying streams. Their filter is our own tenant filter under
	// the gateway's prefix — ">" rather than a per-suffix shape, because what lands here
	// is whatever a device published over MQTT, which is the device-events shape today and
	// need not stay that way.
	for _, m := range mqttTenantStreams {
		filter := m.prefix + instanceId + "." + tenant + ".>"
		n, err := purgeSubject(ctx, nc, m.stream, filter)
		if err != nil {
			return res, err
		}
		if n > 0 {
			res.PerStream[m.stream] += n
			res.Messages += n
		}
	}

	// The gateway's client-id-keyed state, which no subject filter reaches at all. It runs
	// LAST so a failure here does not cost the subject purge that already succeeded: the
	// caller retries the whole thing, and everything above is idempotent.
	gw, err := PurgeTenantMqttGateway(ctx, nc, instanceId, tenant)
	if err != nil {
		return res, err
	}
	res.Gateway = gw

	return res, nil
}

// purgeSubject purges one stream by subject filter and reports how many messages went.
//
// # Why this issues the API request instead of calling js.PurgeStream
//
// The library's wrapper returns only an error and discards the server's `purged` count —
// and that count is what the deletion record reports. Everything about the REQUEST still
// comes from the library: the payload is a marshalled nats.StreamPurgeRequest, so the
// filter's wire field name is the library's, not something spelled out here. That
// distinction matters more than it looks. `filter` misspelled in a hand-built payload is
// not a failed purge, it is a purge with NO filter — which JetStream executes happily,
// against every tenant on the stream.
func purgeSubject(ctx context.Context, nc *nats.Conn, stream, filter string) (int64, error) {
	return purgeSubjectBefore(ctx, nc, stream, filter, 0)
}

func purgeSubjectBefore(ctx context.Context, nc *nats.Conn, stream, filter string, before uint64) (int64, error) {
	if strings.TrimSpace(filter) == "" {
		return 0, fmt.Errorf("refusing to purge %s with an empty subject filter: JetStream would "+
			"delete every tenant's messages on that stream", stream)
	}

	payload, err := json.Marshal(&nats.StreamPurgeRequest{Subject: filter, Sequence: before})
	if err != nil {
		return 0, err
	}
	msg, err := nc.RequestWithContext(ctx, "$JS.API.STREAM.PURGE."+stream, payload)
	if err != nil {
		return 0, fmt.Errorf("purging %s for %q: %w", stream, filter, err)
	}

	var resp struct {
		Error  *jsAPIError `json:"error"`
		Purged int64       `json:"purged"`
	}
	if err := json.Unmarshal(msg.Data, &resp); err != nil {
		return 0, fmt.Errorf("reading the purge response for %s: %w", stream, err)
	}
	if resp.Error != nil {
		// 10059 is stream-not-found. A stream that does not exist holds nothing, and
		// streams here are created lazily — an instance that has never used MQTT has no
		// gateway streams at all.
		if resp.Error.ErrCode == streamNotFoundErrCode {
			return 0, nil
		}
		return 0, fmt.Errorf("purging %s for %q: %s", stream, filter, resp.Error.Description)
	}
	return resp.Purged, nil
}

// jsAPIError is the error envelope every JetStream API response carries, shared by the
// hand-issued requests in this package so the wire field names are written once.
type jsAPIError struct {
	ErrCode     uint16 `json:"err_code"`
	Description string `json:"description"`
}

// streamNotFoundErrCode is JetStream's API error code for a stream that does not exist.
// The consumer-list endpoint returns it too, which is what lets a sweep treat a gateway
// stream the server has not created yet as holding nothing.
const streamNotFoundErrCode = 10059

// PurgeTimeout bounds one whole broker purge, so a broker that goes away mid-pass costs
// the coordinator one wait rather than an unbounded one.
//
// It is deliberately short relative to the coordinator's tick. Getting it wrong in the
// SHORT direction is cheap: a timeout does not cancel the purge — the request has been
// delivered, and the server does the work and replies to nobody — so the cost is one pass
// reporting a failure over work that actually happened, which the next pass sees as
// already done. Getting it wrong in the LONG direction stalls every tenant's purge.
//
// Exported so a caller can reason about it against its own tick.
const PurgeTimeout = 20 * time.Second

// RetainedCacheWindow is how long nats-server may keep serving a retained message after it
// has been purged from JetStream, from its in-memory cache (`mqttRetainedCacheTTL`, a
// package constant in the server with no configuration knob).
//
// 🔴 IT IS EXPORTED SO A CALLER'S SETTLE WINDOW CAN BE CHECKED AGAINST IT RATHER THAN
// ASSUMED TO COVER IT. A purge that completes inside this window writes a record saying a
// tenant's data is gone while the broker is still handing its retained payloads to new
// subscribers — which is exactly the "swept AND FENCED" ack being false.
// user-management's config validation enforces that floor and refuses to start below it.
//
// # 🔑 Why this is no longer a deferral, in full, because the argument is the answer
//
// Three facts have to hold together, and each is checkable:
//
//   - A cache entry expires a fixed TTL after it was STAMPED, and a cache HIT does not
//     extend it — nats-server's lookup path deletes an expired entry and never restamps a
//     live one. So an entry's life is bounded from the moment it was filled.
//   - An entry is stamped by a JetStream read of the retained message OR by an inbound
//     retained PUBLISH. 🔴 THE SECOND HALF OF THAT SENTENCE IS A CORRECTION: an earlier
//     draft claimed a JetStream read was the only filler, which is false. It does not cost
//     the conclusion, and the reason is worth having rather than the tidier wrong one — a
//     retained PUBLISH that restamps the cache has also just written a MESSAGE to the
//     retained stream, so the next pass purges it, counts it, and restarts the window
//     below. A refill this purge cannot see is a refill that leaves evidence it can.
//   - A pass that erased anything restarts the settle window (Coordinator.eraseOne), and
//     completion requires the whole settle window to elapse after that. Since the settle
//     window is validated to exceed this one plus PurgeTimeout, the cache entry is expired
//     before the purge can complete.
//
// The PurgeTimeout term in that last line is not padding. The coordinator stamps a store's
// clean-since BEFORE calling it, so the purge that empties the retained stream can land up
// to a whole PurgeTimeout after the timestamp the settle window is measured from.
//
// 🔴 THE THIRD IS THE ONE THAT ROTS. It rests on the coordinator restarting the window on
// a non-zero row count, and on the config floor. Neither is visible from this file, and
// both would keep compiling if they changed. Each is pinned by a test on its own side, and
// this comment is the pointer between them:
//
//   - config: TestASettleWindowShorterThanTheBrokersRetainedCacheIsRefused and
//     TestTheSettleDefaultOutlastsTheBrokersRetainedCache;
//   - coordinator: TestRowsAppearingLateRestartTheSettleWindow.
const RetainedCacheWindow = 2 * time.Minute

// PurgeTenant erases all configured groups, regardless of the tenant's current placement.
func (nmgr *NatsManager) PurgeTenant(ctx context.Context, tenant string) (TenantPurgeResult, error) {
	var cfg *config.NatsShardGroupsConfiguration
	if s := nmgr.streamSharding(); s != nil {
		cfg = &s.cfg
	}
	return PurgeTenant(ctx, nmgr.nc, nmgr.Microservice.InstanceId, tenant, cfg)
}
