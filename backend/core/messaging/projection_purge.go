// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/nats-io/nats.go"
)

const (
	projectionPurgeSuffix = "state-projection-purge-v1"
	// ProjectionPurgeLedgerMaxBytes is the per-server reservation for erasure
	// evidence. DiscardNew fails a purge before an intent can evict older proofs.
	ProjectionPurgeLedgerMaxBytes = 64 << 20
)

// ProjectionPurgeLedger returns the affinity-only ledger's stream and subject filter.
func ProjectionPurgeLedger(instance string) (stream, filter string) {
	// Tenant streams wildcard their second token. Keep the ledger outside the
	// instance's tenant subject tree so the broker can provision both streams.
	return StreamName(instance, projectionPurgeSuffix), "$DC." + instance + "." + projectionPurgeSuffix + ".>"
}

func projectionPurgeLocation(source ProjectionFeed, created time.Time, seq uint64) (string, string) {
	instance, _, _ := strings.Cut(source.Filter, ".")
	stream, filter := ProjectionPurgeLedger(instance)
	return stream, fmt.Sprintf("%s%s.%d.%d", strings.TrimSuffix(filter, ">"), source.Stream, created.UnixNano(), seq)
}

func provisionProjectionPurgeLedger(ctx context.Context, js nats.JetStreamContext, source ProjectionFeed, maxAge time.Duration, replicas int) error {
	instance, _, _ := strings.Cut(source.Filter, ".")
	stream, filter := ProjectionPurgeLedger(instance)
	_, err := js.StreamInfo(stream, nats.Context(ctx))
	if errors.Is(err, nats.ErrStreamNotFound) {
		_, err = js.AddStream(&nats.StreamConfig{
			Name: stream, Subjects: []string{filter}, Retention: nats.LimitsPolicy,
			Storage: nats.FileStorage, Replicas: replicas, Discard: nats.DiscardNew,
			MaxAge: max(maxAge, streams.StreamMaxAge), MaxBytes: ProjectionPurgeLedgerMaxBytes,
			MaxMsgs: -1, MaxMsgsPerSubject: 1,
		}, nats.Context(ctx))
	}
	if err != nil {
		return fmt.Errorf("provision projection purge ledger %s: %w", stream, err)
	}
	return verifyProjectionPurgeLedger(ctx, js, source, maxAge)
}

func verifyProjectionPurgeLedger(ctx context.Context, js nats.JetStreamContext, source ProjectionFeed, maxAge time.Duration) error {
	instance, _, _ := strings.Cut(source.Filter, ".")
	stream, filter := ProjectionPurgeLedger(instance)
	info, err := js.StreamInfo(stream, nats.Context(ctx))
	if err != nil {
		return fmt.Errorf("verify projection purge ledger %s: %w", stream, err)
	}
	cfg := info.Config
	if !slices.Equal(cfg.Subjects, []string{filter}) || cfg.Retention != nats.LimitsPolicy ||
		cfg.MaxAge < max(maxAge, streams.StreamMaxAge) || !projectionStorageBoundsMatch(cfg, 1) ||
		cfg.MaxBytes != ProjectionPurgeLedgerMaxBytes ||
		cfg.Mirror != nil || len(cfg.Sources) != 0 {
		return fmt.Errorf("projection purge ledger %s has incompatible subjects or retention", stream)
	}
	return nil
}

// A ledger entry covers one positively identified source sequence. The subject
// binds the entry to the physical stream and its creation time.
type projectionPurgeRecord struct {
	Tenant string `json:"tenant"`
	First  uint64 `json:"first"`
	Last   uint64 `json:"last"`
	Erased bool   `json:"erased"`
}

func readProjectionPurge(ctx context.Context, js nats.JetStreamContext, stream, subject string, seq uint64) (projectionPurgeRecord, *nats.RawStreamMsg, error) {
	var record projectionPurgeRecord
	msg, err := js.GetLastMsg(stream, subject, nats.Context(ctx))
	if err != nil {
		return record, nil, err
	}
	if err := json.Unmarshal(msg.Data, &record); err != nil {
		return record, nil, fmt.Errorf("read projection purge proof %s: %w", subject, err)
	}
	if core.ValidateToken(record.Tenant) != nil || record.First != seq || record.Last != seq {
		return record, nil, fmt.Errorf("invalid projection purge proof %s", subject)
	}
	return record, msg, nil
}

// ProjectionSourcePurged reports whether tenant erasure proved it removed this
// sequence from this incarnation of the source. A concurrent erase can be retried.
func ProjectionSourcePurged(ctx context.Context, js nats.JetStreamContext, source ProjectionFeed, created time.Time, seq uint64) (bool, error) {
	stream, subject := projectionPurgeLocation(source, created, seq)
	record, msg, err := readProjectionPurge(ctx, js, stream, subject, seq)
	if errors.Is(err, nats.ErrMsgNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !record.Erased && time.Since(msg.Time) < PurgeTimeout {
		return false, fmt.Errorf("projection tenant erasure is pending for %s/%d", source.Stream, seq)
	}
	return record.Erased, nil
}

func writeProjectionPurge(ctx context.Context, js nats.JetStreamContext, stream, subject string, record projectionPurgeRecord, opts ...nats.PubOpt) error {
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	_, err = js.Publish(subject, raw, append(opts, nats.Context(ctx), nats.ExpectStream(stream))...)
	return err
}

func purgeProjectionSource(ctx context.Context, nc *nats.Conn, source ProjectionFeed, tenant, filter string) (int64, error) {
	js, err := nc.JetStream()
	if err != nil {
		return 0, err
	}
	info, err := js.StreamInfo(source.Stream, nats.Context(ctx))
	if errors.Is(err, nats.ErrStreamNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var count int64
	for {
		// Find the tenant's oldest surviving sequence and cap this filtered
		// purge immediately after it. A positive broker count proves this
		// exact sequence was erased even if retention runs concurrently.
		msg, err := nextProjectionPurgeMessage(ctx, nc, source.Stream, filter)
		if errors.Is(err, nats.ErrMsgNotFound) {
			return count, nil
		}
		if err != nil {
			return count, err
		}
		if msg.Subject != filter {
			return count, fmt.Errorf("unexpected projection purge subject %q, expected %q", msg.Subject, filter)
		}
		seq := msg.Sequence
		record := projectionPurgeRecord{Tenant: tenant, First: seq, Last: seq}
		ledger, subject := projectionPurgeLocation(source, info.Created, seq)
		if err := writeProjectionPurge(ctx, js, ledger, subject, record, nats.ExpectLastSequencePerSubject(0)); err != nil {
			prior, stored, readErr := readProjectionPurge(ctx, js, ledger, subject, seq)
			if readErr != nil || prior != record {
				return count, fmt.Errorf("record pending projection purge for %s/%d: %w", source.Stream, seq, err)
			}
			if err := writeProjectionPurge(ctx, js, ledger, subject, record, nats.ExpectLastSequencePerSubject(stored.Sequence)); err != nil {
				return count, fmt.Errorf("refresh pending projection purge for %s/%d: %w", source.Stream, seq, err)
			}
		}
		removed, err := purgeSubjectBefore(ctx, nc, source.Stream, filter, seq+1)
		if err != nil {
			return count, err
		}
		if removed == 0 {
			continue
		}
		count += removed
		current, err := js.StreamInfo(source.Stream, nats.Context(ctx))
		if err != nil {
			return count, err
		}
		if removed != 1 || !info.Created.Equal(current.Created) {
			return count, fmt.Errorf("cannot prove the projection purge of %s/%d", source.Stream, seq)
		}
		record.Erased = true
		if err := writeProjectionPurge(ctx, js, ledger, subject, record); err != nil {
			return count, fmt.Errorf("confirm projection purge for %s/%d: %w", source.Stream, seq, err)
		}
	}
}

// The legacy JetStream context has no subject-filtered scan from a sequence.
// Use the stream leader's message-get API and read only the routing metadata.
type projectionPurgeMessage struct {
	Subject  string `json:"subject"`
	Sequence uint64 `json:"seq"`
}

func nextProjectionPurgeMessage(ctx context.Context, nc *nats.Conn, stream, filter string) (projectionPurgeMessage, error) {
	payload, err := json.Marshal(struct {
		Sequence uint64 `json:"seq"`
		Next     string `json:"next_by_subj"`
	}{Sequence: 1, Next: filter})
	var resp struct {
		Error   *jsAPIError            `json:"error"`
		Message projectionPurgeMessage `json:"message"`
	}
	if err != nil {
		return resp.Message, err
	}
	msg, err := nc.RequestWithContext(ctx, "$JS.API.STREAM.MSG.GET."+stream, payload)
	if err != nil {
		return resp.Message, err
	}
	if err := json.Unmarshal(msg.Data, &resp); err != nil {
		return resp.Message, err
	}
	if resp.Error != nil {
		if resp.Error.ErrCode == jsErrNoMessageFound {
			return resp.Message, nats.ErrMsgNotFound
		}
		return resp.Message, fmt.Errorf("read tenant messages from %s: %s", stream, resp.Error.Description)
	}
	if resp.Message.Sequence == 0 {
		return resp.Message, fmt.Errorf("read tenant messages from %s: missing sequence", stream)
	}
	return resp.Message, nil
}
