// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package affinity

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"gorm.io/gorm"
)

var (
	ErrRelayGap             = errors.New("projection relay source gap")
	ErrRelayBusy            = errors.New("projection relay source is owned by another worker")
	ErrRelaySourceRecreated = errors.New("ProjectionRelaySourceRecreated")
	ErrRelaySourceDataLoss  = errors.New("ProjectionRelaySourceDataLoss")
)

var relaySourceDataLoss = promauto.NewCounterVec(prometheus.CounterOpts{
	// Namespace and subsystem as core.Microservice.NewCounterVec would set them, so the series is
	// devicechain_devicestate_projection_relay_source_data_loss_total, under the device-state area.
	Namespace: "devicechain",
	Subsystem: "devicestate",
	Name:      "projection_relay_source_data_loss_total",
	Help:      "Projection relay source gaps with no recorded tenant erasure, by physical source stream.",
}, []string{"stream"})

const (
	relaySourceHeader   = "Dc-Relay-Source"
	relaySequenceHeader = "Dc-Relay-Sequence"
	relayIndexHeader    = "Dc-Relay-Index"
	relayPurgeBatch     = 128
)

// RelayMember identifies a member of a source delivery.
type RelayMember struct {
	Source string
	Seq    uint64
	Index  uint32
}

type relayProgress struct {
	Source    string `gorm:"column:source_stream"`
	First     uint64 `gorm:"column:window_first_seq"`
	Last      uint64 `gorm:"column:window_last_seq"`
	Committed uint64 `gorm:"column:committed_seq"`
}

type relayTx interface {
	progress(physical, identity string) (relayProgress, error)
	reserve(identity string, first, last uint64) error
	dispose(member RelayMember, tenant, reason string) error
	commit(identity string, seq uint64) error
}

// Relay advances a bounded window of one resolved delivery per Step. Only the
// relay's durable is settled. Device rows and legacy durables are untouched.
type Relay struct {
	topology  RelayTopology
	js        nats.JetStreamContext
	sources   []*nats.Subscription
	pinned    map[string]relaySourcePosition
	placement func(string) (int, error)
	transact  func(context.Context, string, func(relayTx) error) error
}

// OpenRelay verifies the owner-written topology and broker feeds before binding
// any durable. For sharded sources placement must resolve the provisioned
// placement and return an error if that placement is no longer current.
func OpenRelay(ctx context.Context, db *gorm.DB, instance, legacy string, topology RelayTopology, js nats.JetStreamContext,
	placement func(string) (int, error)) (*Relay, error) {
	if db == nil {
		return nil, errors.New("projection relay requires a verified runtime database")
	}
	if _, err := rdb.VerifyRuntimePrivileges(ctx, db, Schema, RuntimeGrants); err != nil {
		return nil, err
	}
	if err := VerifyStartup(ctx, db, instance, legacy); err != nil {
		return nil, err
	}
	live, err := topology.FreshMarker(ctx, instance, js)
	if err != nil {
		return nil, err
	}
	pinned, err := readRelayMarker(ctx, db, live)
	if err != nil {
		return nil, err
	}
	store := relayStore{db: db, owner: rand.Text()}
	return openRelay(ctx, topology, js, pinned, placement, store.transact)
}

func relayDeviceToken(payload []byte) (string, error) {
	event, err := resolvedevent.UnmarshalResolvedEvent(payload)
	if err != nil {
		return "", err
	}
	if event.EventType == eventtype.StateChange {
		presence, ok := event.Payload.(*resolvedevent.ResolvedStateChangePayload)
		if !ok {
			return "", errors.New("invalid state-change payload")
		}
		if _, ok := presence.Claim(); !ok {
			return "", errors.New("invalid presence state")
		}
	}
	return event.SourceDeviceToken, nil
}

func openRelay(ctx context.Context, topology RelayTopology, js nats.JetStreamContext, pinned map[string]relaySourcePosition, placement func(string) (int, error),
	transact func(context.Context, string, func(relayTx) error) error) (*Relay, error) {
	if len(topology.Sources) == 0 || len(topology.Buckets) != BucketCount || js == nil ||
		(len(topology.Sources) > 1 && placement == nil) {
		return nil, errors.New("projection relay requires verified feeds and source placement")
	}
	if err := messaging.VerifyProjectionFeeds(ctx, js, topology.Sources, topology.Buckets); err != nil {
		return nil, err
	}
	r := &Relay{topology: topology, js: js, pinned: pinned, placement: placement, transact: transact}
	for _, source := range topology.Sources {
		sub, err := js.PullSubscribe(source.Filter, source.Durable, nats.Bind(source.Stream, source.Durable))
		if err != nil {
			r.Close()
			return nil, fmt.Errorf("bind projection relay %s: %w", source.Stream, err)
		}
		r.sources = append(r.sources, sub)
	}
	return r, nil
}

// Close stops the local pulls while leaving the durable for a successor.
func (r *Relay) Close() {
	for _, sub := range r.sources {
		_ = sub.Unsubscribe()
	}
}

// Step returns an error before acknowledging any unsettled work. Retry on
// transient errors. Stop the affected feed on a gap or placement mismatch.
func (r *Relay) Step(ctx context.Context, group int) error {
	if group < 0 || group >= len(r.sources) {
		return fmt.Errorf("unknown projection relay source group %d", group)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	source := r.topology.Sources[group]
	var msg *nats.Msg
	var identity string
	var seq uint64
	var first uint64
	var committed bool
	var skipped bool
	err := r.transact(ctx, source.Stream, func(tx relayTx) error {
		info, err := r.sourceInfo(ctx, source.Stream)
		if err != nil {
			return err
		}
		identity = source.Stream + "@" + info.Created.UTC().Format(time.RFC3339Nano)
		progress, err := tx.progress(source.Stream, identity)
		if err != nil {
			return err
		}
		if progress.Source == "" {
			progress.Committed = r.pinned[source.Stream].Committed
		}
		expected := progress.Committed + 1
		if info.State.LastSeq < progress.Committed {
			return fmt.Errorf("%w: %s expected %d, stream range %d..%d", ErrRelayGap,
				source.Stream, expected, info.State.FirstSeq, info.State.LastSeq)
		}
		if expected < info.State.FirstSeq && (info.State.Msgs == 0 || info.State.FirstSeq-expected > relayPurgeBatch) {
			last := min(info.State.FirstSeq-1, expected+relayPurgeBatch-1)
			return r.commitPurgedRange(ctx, tx, source, identity, expected, last)
		}
		pull, stop := context.WithTimeout(ctx, time.Second)
		defer stop()
		msgs, err := r.sources[group].Fetch(1, nats.Context(pull))
		if err != nil {
			if expected <= info.State.LastSeq && (errors.Is(err, nats.ErrTimeout) || errors.Is(pull.Err(), context.DeadlineExceeded)) {
				_, readErr := r.js.GetMsg(source.Stream, expected, nats.Context(ctx))
				if errors.Is(readErr, nats.ErrMsgNotFound) {
					return r.commitPurgedRange(ctx, tx, source, identity, expected, expected)
				}
				if readErr != nil {
					return readErr
				}
			}
			return err
		}
		if len(msgs) != 1 {
			return fmt.Errorf("projection relay %s: expected one delivery, received %d", source.Stream, len(msgs))
		}
		msg = msgs[0]
		meta, err := msg.Metadata()
		if err != nil {
			return err
		}
		seq = meta.Sequence.Stream
		if meta.Stream != source.Stream || meta.Consumer != source.Durable || seq == 0 ||
			seq > uint64(math.MaxInt64) {
			return fmt.Errorf("%w: %s expected %d, got %s/%d", ErrRelayGap, source.Stream, expected, meta.Stream, seq)
		}
		committed = seq <= progress.Committed
		if committed {
			return nil
		}
		if seq > expected {
			if seq-expected > relayPurgeBatch {
				skipped = true
				return r.commitPurgedRange(ctx, tx, source, identity, expected, expected+relayPurgeBatch-1)
			}
			if err := r.verifyDeletedRange(ctx, source, expected, seq); err != nil {
				return err
			}
		}
		first = expected
		return tx.reserve(identity, first, seq)
	})
	if err != nil {
		return err
	}
	if msg == nil {
		return nil // The transaction advanced over a recorded purge without a delivery.
	}
	if skipped {
		return msg.Nak(nats.Context(ctx))
	}
	if !committed {
		err = r.transact(ctx, source.Stream, func(tx relayTx) error {
			if _, err := r.sourceInfo(ctx, source.Stream); err != nil {
				return err
			}
			progress, err := tx.progress(source.Stream, identity)
			if err != nil {
				return err
			}
			if progress.Committed >= seq {
				return nil
			}
			if progress.First != first || progress.Last != seq || progress.Committed+1 != first {
				return fmt.Errorf("%w: missing reserved window for %s/%d", ErrRelayGap, identity, seq)
			}
			if err := r.relayDelivery(ctx, tx, group, identity, seq, msg); err != nil {
				return err
			}
			return tx.commit(identity, seq)
		})
		if err != nil {
			return err
		}
	}
	return msg.AckSync(nats.Context(ctx))
}

func (r *Relay) sourceInfo(ctx context.Context, stream string) (*nats.StreamInfo, error) {
	info, err := r.js.StreamInfo(stream, nats.Context(ctx))
	if err != nil {
		return nil, err
	}
	if !info.Created.Equal(r.pinned[stream].Created) {
		return nil, fmt.Errorf("%w: %s", ErrRelaySourceRecreated, stream)
	}
	return info, nil
}

// Verify the half-open range [first, next) against the tenant-erasure ledger.
// JetStream reports holes for both retention and erasure.
func (r *Relay) verifyDeletedRange(ctx context.Context, source messaging.ProjectionFeed, first, next uint64) error {
	for seq := first; seq < next; seq++ {
		purged, err := messaging.ProjectionSourcePurged(ctx, r.js, source, r.pinned[source.Stream].Created, seq)
		if err != nil {
			return err
		}
		if !purged {
			relaySourceDataLoss.WithLabelValues(source.Stream).Inc()
			return fmt.Errorf("%w: %w: %s/%d is missing without a recorded tenant erasure",
				ErrRelaySourceDataLoss, ErrRelayGap, source.Stream, seq)
		}
	}
	return nil
}

func (r *Relay) commitPurgedRange(ctx context.Context, tx relayTx, source messaging.ProjectionFeed, identity string, first, last uint64) error {
	if last > uint64(math.MaxInt64) {
		return fmt.Errorf("%w: %s has an invalid sequence %d", ErrRelayGap, source.Stream, last)
	}
	if err := r.verifyDeletedRange(ctx, source, first, last+1); err != nil {
		return err
	}
	if _, err := r.sourceInfo(ctx, source.Stream); err != nil {
		return err
	}
	if err := tx.reserve(identity, first, last); err != nil {
		return err
	}
	return tx.commit(identity, last)
}

func (r *Relay) relayDelivery(ctx context.Context, tx relayTx, group int, identity string, seq uint64, msg *nats.Msg) error {
	source := r.topology.Sources[group]
	live, err := r.sourceDeliveryLive(ctx, source, seq, msg.Subject)
	if err != nil || !live {
		return err
	}
	tenant, ok := messaging.ParseTenantFromSubject(msg.Subject)
	if !ok || core.ValidateToken(tenant) != nil ||
		strings.Replace(source.Filter, ".*.", "."+tenant+".", 1) != msg.Subject {
		return fmt.Errorf("projection relay %s/%d has invalid subject %q", identity, seq, msg.Subject)
	}
	if r.placement != nil {
		placed, err := r.placement(tenant)
		if err != nil {
			return err
		}
		if placed != group {
			return fmt.Errorf("projection relay %s/%d: tenant %q is pinned to source group %d", identity, seq, tenant, placed)
		}
	}
	member := RelayMember{Source: identity, Seq: seq}
	headers := make(map[string]string, len(msg.Header))
	for name := range msg.Header {
		headers[name] = msg.Header.Get(name)
	}
	raw := messaging.NewConsumedMessage(msg.Subject, msg.Data, 1, headers, nil)
	units, marked, err := messaging.SplitEnvelope(raw, tenant, func(string) {}, nil)
	if err != nil {
		return tx.dispose(member, tenant, "invalid-envelope")
	}
	if !marked {
		return r.relayMember(ctx, tx, source, msg.Subject, tenant, member, raw.Value)
	}
	if len(units) == 0 {
		return tx.dispose(member, tenant, "empty-envelope")
	}
	for _, unit := range units {
		member.Index, _ = unit.Msg.MemberIndex()
		if err := r.relayMember(ctx, tx, source, msg.Subject, tenant, member, unit.Msg.Value); err != nil {
			return err
		}
	}
	return nil
}

func (r *Relay) sourceDeliveryLive(ctx context.Context, source messaging.ProjectionFeed, seq uint64, subject string) (bool, error) {
	current, err := r.js.GetMsg(source.Stream, seq, nats.Context(ctx))
	if errors.Is(err, nats.ErrMsgNotFound) {
		return false, r.verifyDeletedRange(ctx, source, seq, seq+1)
	}
	if err != nil {
		return false, err
	}
	if current.Subject != subject {
		return false, fmt.Errorf("projection relay %s/%d has changed subjects", source.Stream, seq)
	}
	return true, nil
}

func (r *Relay) relayMember(ctx context.Context, tx relayTx, source messaging.ProjectionFeed, sourceSubject, tenant string,
	member RelayMember, payload []byte) error {
	token, err := relayDeviceToken(payload)
	if err != nil || core.ValidateToken(token) != nil {
		return tx.dispose(member, tenant, "invalid-member")
	}
	bucket, err := Bucket(tenant, token)
	if err != nil {
		return err
	}
	feed := r.topology.Buckets[bucket]
	fenceSubject, fenceSequence, err := messaging.ProjectionBucketPublishFence(ctx, r.js, feed, tenant)
	if err != nil {
		return err
	}
	if fenceSequence != 0 {
		// If erasure advanced the fence after the delivery check, a later
		// source check prevents us from using the new fence for stale data.
		live, err := r.sourceDeliveryLive(ctx, source, member.Seq, sourceSubject)
		if err != nil || !live {
			return err
		}
	}
	subject := strings.Replace(feed.Filter, ".*.", "."+tenant+".", 1)
	stored, err := r.js.GetLastMsg(feed.Stream, subject, nats.Context(ctx))
	if err == nil {
		last, parseErr := RelayPosition(stored.Header)
		if parseErr != nil || last.Source != member.Source {
			return fmt.Errorf("projection relay %s: invalid stored source position for %s", feed.Stream, subject)
		}
		// A tenant is pinned to one source. Other tenants may append to this
		// bucket between attempts, so read the last record on this subject.
		if last.Seq > member.Seq || (last.Seq == member.Seq && last.Index >= member.Index) {
			return nil
		}
	} else if !errors.Is(err, nats.ErrMsgNotFound) {
		return err
	}
	msg := nats.NewMsg(subject)
	msg.Data = payload
	msg.Header.Set(relaySourceHeader, member.Source)
	msg.Header.Set(relaySequenceHeader, strconv.FormatUint(member.Seq, 10))
	msg.Header.Set(relayIndexHeader, strconv.FormatUint(uint64(member.Index), 10))
	id := member.Source + "/" + msg.Header.Get(relaySequenceHeader) + "/" + msg.Header.Get(relayIndexHeader)
	_, err = r.js.PublishMsg(msg, nats.Context(ctx), nats.ExpectStream(feed.Stream), nats.MsgId(id),
		messaging.WithProjectionBucketFence(msg, fenceSubject, fenceSequence))
	return err
}

// RelayPosition parses the source coordinates carried by a bucket delivery.
func RelayPosition(headers nats.Header) (RelayMember, error) {
	source := headers.Get(relaySourceHeader)
	seq, seqErr := strconv.ParseUint(headers.Get(relaySequenceHeader), 10, 64)
	index, indexErr := strconv.ParseUint(headers.Get(relayIndexHeader), 10, 32)
	if source == "" || seqErr != nil || seq == 0 || indexErr != nil {
		return RelayMember{}, errors.New("invalid projection relay position")
	}
	return RelayMember{Source: source, Seq: seq, Index: uint32(index)}, nil
}
