// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/nats-io/nuid"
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

// The ledger's original one-sequence format is still readable on an existing
// broker. A pending entry names a sequence observed on the tenant's subject.
type projectionPurgeRecord struct {
	Tenant string `json:"tenant"`
	First  uint64 `json:"first"`
	Last   uint64 `json:"last"`
	Erased bool   `json:"erased"`
}

const (
	projectionProofWidth = 4096
	projectionScanBatch  = 1024
	// ProjectionPurgeScanConsumer is reserved exclusively for the eraser.
	ProjectionPurgeScanConsumer = "state-projection-purge-scan-v1"
)

type projectionProof [projectionProofWidth / 8]byte

func projectionProofLocation(source ProjectionFeed, created time.Time, seq uint64) (string, string) {
	instance, _, _ := strings.Cut(source.Filter, ".")
	stream, filter := ProjectionPurgeLedger(instance)
	return stream, fmt.Sprintf("%s%s.%d.block.%d", strings.TrimSuffix(filter, ">"), source.Stream,
		created.UnixNano(), (seq-1)/projectionProofWidth)
}

func (p *projectionProof) add(seq uint64) {
	index := (seq - 1) % projectionProofWidth
	p[index/8] |= 1 << (index % 8)
}

func (p *projectionProof) contains(seq uint64) bool {
	index := (seq - 1) % projectionProofWidth
	return p[index/8]&(1<<(index%8)) != 0
}

func readProjectionProof(ctx context.Context, js nats.JetStreamContext, ledger, subject string) (projectionProof, uint64, error) {
	var proof projectionProof
	msg, err := js.GetLastMsg(ledger, subject, nats.Context(ctx))
	if errors.Is(err, nats.ErrMsgNotFound) {
		return proof, 0, nil
	}
	if err != nil {
		return proof, 0, err
	}
	if len(msg.Data) != len(proof) {
		return proof, 0, fmt.Errorf("invalid projection purge proof %s", subject)
	}
	copy(proof[:], msg.Data)
	return proof, msg.Sequence, nil
}

func legacyProjectionProof(ctx context.Context, js nats.JetStreamContext, source ProjectionFeed, created time.Time, seq uint64) (bool, error) {
	ledger, subject := projectionPurgeLocation(source, created, seq)
	msg, err := js.GetLastMsg(ledger, subject, nats.Context(ctx))
	if errors.Is(err, nats.ErrMsgNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var record projectionPurgeRecord
	if err := json.Unmarshal(msg.Data, &record); err != nil {
		return false, fmt.Errorf("read projection purge proof %s: %w", subject, err)
	}
	if core.ValidateToken(record.Tenant) != nil || record.First != seq || record.Last != seq {
		return false, fmt.Errorf("invalid projection purge proof %s", subject)
	}
	return true, nil
}

// ProjectionSourcePurged reports whether erasure authorized removal of this
// exact source sequence and the sequence is gone. The authorization precedes
// the destructive request, so it can be used after a lost reply or crash.
// Retention alone cannot authorize skipping a sequence.
func ProjectionSourcePurged(ctx context.Context, js nats.JetStreamContext, source ProjectionFeed, created time.Time, seq uint64) (bool, error) {
	if seq == 0 {
		return false, errors.New("projection purge proof requires a nonzero sequence")
	}
	ledger, subject := projectionProofLocation(source, created, seq)
	proof, _, err := readProjectionProof(ctx, js, ledger, subject)
	if err != nil {
		return false, err
	}
	if !proof.contains(seq) {
		legacy, err := legacyProjectionProof(ctx, js, source, created, seq)
		if err != nil || !legacy {
			return false, err
		}
	}
	if err := verifyProjectionPurgeSource(ctx, js, source.Stream, created); err != nil {
		return false, err
	}
	_, err = js.GetMsg(source.Stream, seq, nats.Context(ctx))
	if errors.Is(err, nats.ErrMsgNotFound) {
		return true, nil
	}
	return false, err
}

func verifyProjectionPurgeSource(ctx context.Context, js nats.JetStreamContext, stream string, created time.Time) error {
	info, err := js.StreamInfo(stream, nats.Context(ctx))
	if err != nil {
		return err
	}
	if created.IsZero() || !created.Equal(info.Created) {
		return fmt.Errorf("projection purge source %s changed incarnation", stream)
	}
	return nil
}

func saveProjectionProof(ctx context.Context, js nats.JetStreamContext, source ProjectionFeed, created time.Time, sequences []uint64) error {
	for len(sequences) > 0 {
		ledger, subject := projectionProofLocation(source, created, sequences[0])
		proof, revision, err := readProjectionProof(ctx, js, ledger, subject)
		if err != nil {
			return err
		}
		block := (sequences[0] - 1) / projectionProofWidth
		end := 0
		for end < len(sequences) && (sequences[end]-1)/projectionProofWidth == block {
			proof.add(sequences[end])
			end++
		}
		if _, err := js.Publish(subject, proof[:], nats.Context(ctx), nats.ExpectStream(ledger),
			nats.ExpectLastSequencePerSubject(revision)); err != nil {
			return fmt.Errorf("record projection purge proof %s: %w", subject, err)
		}
		sequences = sequences[end:]
	}
	return nil
}

func purgeProjectionSource(ctx context.Context, nc *nats.Conn, js nats.JetStreamContext, source ProjectionFeed, filter string) (int64, error) {
	return purgeProjectionFeed(ctx, nc, js, source, filter, false)
}

func purgeProjectionFeed(ctx context.Context, nc *nats.Conn, js nats.JetStreamContext, source ProjectionFeed, filter string, bucket bool) (int64, error) {
	info, err := verifyProjectionStream(ctx, js, source, bucket)
	if !bucket && errors.Is(err, nats.ErrStreamNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if info.Config.MaxAge <= 0 {
		return 0, fmt.Errorf("projection purge source %s has no finite retention", source.Stream)
	}
	if err := verifyProjectionPurgeLedger(ctx, js, source, info.Config.MaxAge); err != nil {
		return 0, err
	}
	last, err := js.GetLastMsg(source.Stream, filter, nats.Context(ctx))
	if errors.Is(err, nats.ErrMsgNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if last.Subject != filter || last.Sequence == 0 || last.Sequence == math.MaxUint64 {
		return 0, fmt.Errorf("invalid projection purge endpoint for %s", filter)
	}
	// Reserve a private cursor without granting the eraser access to any
	// serving durable. Each attempt has distinct metadata, so create-only
	// cannot join another attempt's cursor, including after a lost reply.
	scanner, err := jetstream.New(nc)
	if err != nil {
		return 0, err
	}
	const name = ProjectionPurgeScanConsumer
	_, err = scanner.CreateConsumer(ctx, source.Stream, jetstream.ConsumerConfig{
		Name: name, FilterSubject: filter, AckPolicy: jetstream.AckNonePolicy,
		DeliverPolicy: jetstream.DeliverAllPolicy, HeadersOnly: true, InactiveThreshold: time.Minute,
		Metadata: map[string]string{"devicechain.purge.attempt": nuid.Next()},
	})
	if err != nil {
		return 0, fmt.Errorf("open projection purge scan on %s: %w", source.Stream, err)
	}
	defer func() { _ = js.DeleteConsumer(source.Stream, name, nats.Context(ctx)) }()
	sub, err := js.PullSubscribe(filter, "", nats.Bind(source.Stream, name))
	if err != nil {
		return 0, err
	}
	defer func() { _ = sub.Unsubscribe() }()

	var count int64
	var scanned uint64
	for scanned < last.Sequence {
		cursor, err := js.ConsumerInfo(source.Stream, name, nats.Context(ctx))
		if err != nil {
			return count, err
		}
		if cursor.NumPending == 0 {
			break
		}
		pull, cancel := context.WithTimeout(ctx, time.Second)
		batch, err := sub.Fetch(int(min(cursor.NumPending, projectionScanBatch)), nats.Context(pull))
		cancel()
		if err != nil {
			if errors.Is(err, nats.ErrTimeout) || errors.Is(err, context.DeadlineExceeded) {
				break
			}
			return count, err
		}
		sequences := make([]uint64, 0, len(batch))
		for _, msg := range batch {
			meta, err := msg.Metadata()
			if err != nil {
				return count, err
			}
			seq := meta.Sequence.Stream
			if msg.Subject != filter || meta.Stream != source.Stream || meta.Consumer != name || seq <= scanned {
				return count, fmt.Errorf("invalid projection purge scan position on %s/%d", source.Stream, seq)
			}
			scanned = seq
			if seq > last.Sequence {
				break
			}
			sequences = append(sequences, seq)
		}
		if len(sequences) == 0 {
			break
		}
		if err := verifyProjectionPurgeSource(ctx, js, source.Stream, info.Created); err != nil {
			return count, err
		}
		if err := saveProjectionProof(ctx, js, source, info.Created, sequences); err != nil {
			return count, err
		}
		removed, err := purgeSubjectBefore(ctx, nc, source.Stream, filter, sequences[len(sequences)-1]+1)
		if err != nil {
			return count, err
		}
		count += removed
		if removed > int64(len(sequences)) {
			return count, fmt.Errorf("projection purge removed unrecorded sequences on %s", source.Stream)
		}
	}
	if err := verifyProjectionPurgeSource(ctx, js, source.Stream, info.Created); err != nil {
		return count, err
	}
	remaining, err := js.GetLastMsg(source.Stream, filter, nats.Context(ctx))
	switch {
	case errors.Is(err, nats.ErrMsgNotFound):
		return count, nil
	case err != nil:
		return count, err
	case remaining.Sequence > last.Sequence:
		// A late append leaves another pass for the tenant erasure coordinator.
		return count, fmt.Errorf("new projection purge work appeared on %s", source.Stream)
	default:
		return count, fmt.Errorf("projection purge scan ended before erasing %s/%d", source.Stream, remaining.Sequence)
	}
}
