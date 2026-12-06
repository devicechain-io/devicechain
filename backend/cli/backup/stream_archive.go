// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"hash"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/klauspost/compress/s2"
	"github.com/nats-io/nats-server/v2/server/archive"
)

type streamBounds struct {
	first, last, messages uint64
}

type streamArchiveEvidence struct {
	bounds    streamBounds
	consumers map[string][sha256.Size]byte
	progress  map[string]CheckpointDurable
}

type streamArchiveMessage struct {
	sequence  uint64
	timestamp int64
	ttl       time.Duration
	digest    [sha256.Size]byte
}

func (m streamArchiveMessage) expiredAt(at time.Time, request streamRestoreRequest) bool {
	age := at.Sub(time.Unix(0, m.timestamp))
	return request.MaxAge > 0 && age >= request.MaxAge ||
		request.allowMsgTTL && m.ttl > 0 && age >= m.ttl
}

// A reader validates the native v2 archive in sequence order while keeping
// just one message digest at a time. Consumer evidence is keyed by name
// because snapshots can differ in consumer order and entry timestamps.
type streamArchiveReader struct {
	streamArchiveEvidence
	reader   *archive.Reader
	digest   hash.Hash
	count    uint64
	previous uint64
}

func openStreamArchive(ctx context.Context, r io.Reader) (*streamArchiveReader, error) {
	tr := archive.NewReader(s2.NewReader(r))
	header, err := tr.Next()
	if err != nil {
		return nil, fmt.Errorf("read native stream state: %w", err)
	}
	if header.Name != "state.json" || header.Sequence != 0 || header.HeaderSize != 0 {
		return nil, fmt.Errorf("native archive must begin with stream state")
	}
	var state struct {
		Messages  uint64 `json:"messages"`
		First     uint64 `json:"first_seq"`
		Last      uint64 `json:"last_seq"`
		Consumers int    `json:"consumer_count"`
	}
	if err := decodeRestoreJSON(tr, &state); err != nil {
		return nil, fmt.Errorf("decode native stream state: %w", err)
	}
	if state.Consumers < 0 {
		return nil, fmt.Errorf("invalid native consumer count: %d", state.Consumers)
	}
	evidence := streamArchiveEvidence{
		bounds:    streamBounds{state.First, state.Last, state.Messages},
		consumers: make(map[string][sha256.Size]byte),
		progress:  make(map[string]CheckpointDurable),
	}
	for range state.Consumers {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		h, err := tr.Next()
		if err != nil {
			return nil, fmt.Errorf("read native consumer: %w", err)
		}
		name, ok := strings.CutPrefix(h.Name, "consumers/")
		_, duplicate := evidence.consumers[name]
		if !ok || !restoreSubjectToken(name) || duplicate || h.Sequence != 0 || h.HeaderSize != 0 {
			return nil, fmt.Errorf("invalid native consumer entry %q", h.Name)
		}
		var consumer struct {
			Config json.RawMessage `json:"config"`
			State  json.RawMessage `json:"state"`
		}
		if err := decodeRestoreJSON(tr, &consumer); err != nil {
			return nil, fmt.Errorf("decode native consumer %q: %w", name, err)
		}
		if len(consumer.Config) == 0 || consumer.Config[0] != '{' || len(consumer.State) == 0 || consumer.State[0] != '{' {
			return nil, fmt.Errorf("native consumer %q lacks configuration or progress", name)
		}
		data, err := json.Marshal(consumer)
		if err != nil {
			return nil, err
		}
		evidence.consumers[name] = sha256.Sum256(data)
		var state struct {
			Floor struct {
				Consumer uint64 `json:"consumer_seq"`
				Stream   uint64 `json:"stream_seq"`
			} `json:"ack_floor"`
			Pending map[string]json.RawMessage `json:"pending"`
		}
		if err := json.Unmarshal(consumer.State, &state); err != nil {
			return nil, fmt.Errorf("decode native consumer %q progress: %w", name, err)
		}
		evidence.progress[name] = CheckpointDurable{state.Floor.Consumer, state.Floor.Stream, len(state.Pending)}
	}

	digest := sha256.New()
	return &streamArchiveReader{
		streamArchiveEvidence: evidence,
		reader:                tr,
		digest:                digest,
	}, nil
}

func readStreamArchive(ctx context.Context, r io.Reader) (streamArchiveEvidence, error) {
	a, err := openStreamArchive(ctx, r)
	if err != nil {
		return streamArchiveEvidence{}, err
	}
	for {
		_, err := a.next(ctx)
		if err == io.EOF {
			return a.streamArchiveEvidence, nil
		}
		if err != nil {
			return streamArchiveEvidence{}, err
		}
	}
}

// next returns io.EOF only after checking the sentinel, trailing bytes and count.
func (a *streamArchiveReader) next(ctx context.Context) (streamArchiveMessage, error) {
	var message streamArchiveMessage
	if err := ctx.Err(); err != nil {
		return message, err
	}
	h, err := a.reader.Next()
	if err != nil {
		return message, fmt.Errorf("read native archive before completion: %w", err)
	}
	if *h == (archive.Header{}) {
		if _, err := a.reader.Next(); err != io.EOF {
			return message, fmt.Errorf("trailing or invalid bytes after native archive sentinel: %v", err)
		}
		if a.count != a.bounds.messages {
			return message, fmt.Errorf("native archive has %d messages, expected %d", a.count, a.bounds.messages)
		}
		return message, io.EOF
	}
	if h.Sequence <= a.previous || h.Sequence < a.bounds.first || h.Sequence > a.bounds.last || h.Name == "" {
		return message, fmt.Errorf("invalid native message sequence %d", h.Sequence)
	}
	// JetStream caps even a full message at 64 MiB. Bound allocation on
	// malformed input while allowing a header as large as a valid message.
	if h.HeaderSize > 64<<20 {
		return message, fmt.Errorf("native message %d header is too large", h.Sequence)
	}
	a.digest.Reset()
	// The writer emits its format marker once. Start a fresh writer so
	// the digest stays the same when earlier messages have expired.
	records := archive.NewWriter(a.digest)
	if err := records.WriteHeader(h); err != nil {
		return message, fmt.Errorf("write native message %d evidence: %w", h.Sequence, err)
	}
	headers := make([]byte, int(h.HeaderSize))
	if _, err := io.ReadFull(a.reader, headers); err != nil {
		return message, fmt.Errorf("read native message %d headers: %w", h.Sequence, err)
	}
	if _, err := records.Write(headers); err != nil {
		return message, fmt.Errorf("write native message %d header evidence: %w", h.Sequence, err)
	}
	if _, err := io.CopyN(records, a.reader, h.PayloadSize); err != nil {
		return message, fmt.Errorf("read native message %d payload: %w", h.Sequence, err)
	}
	ttl, err := archivedMessageTTL(headers)
	if err != nil {
		return message, fmt.Errorf("native message %d: %w", h.Sequence, err)
	}
	a.count++
	a.previous = h.Sequence
	message = streamArchiveMessage{sequence: h.Sequence, timestamp: h.Timestamp, ttl: ttl}
	a.digest.Sum(message.digest[:0])
	return message, nil
}

func decodeRestoreJSON(r io.Reader, v any) error {
	const maxMetadata = 4 << 20
	bounded := &io.LimitedReader{R: r, N: maxMetadata + 1}
	decoder := json.NewDecoder(bounded)
	if err := decoder.Decode(v); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF || bounded.N == 0 {
		return fmt.Errorf("invalid, oversized, or trailing snapshot metadata")
	}
	return nil
}

func archivedMessageTTL(headers []byte) (time.Duration, error) {
	for line := range bytes.Lines(headers) {
		key, value, ok := bytes.Cut(line, []byte(":"))
		if !ok || !bytes.EqualFold(key, []byte("Nats-TTL")) {
			continue
		}
		text := string(bytes.TrimSpace(value))
		if strings.EqualFold(text, "never") {
			return 0, nil
		}
		if d, err := time.ParseDuration(text); err == nil && d >= time.Second {
			return d.Truncate(time.Second), nil
		}
		const maxTTLSeconds = int64(1<<63-1) / int64(time.Second)
		if seconds, err := strconv.ParseInt(text, 10, 64); err == nil && seconds >= 0 && seconds <= maxTTLSeconds {
			return time.Duration(seconds) * time.Second, nil
		}
		return 0, fmt.Errorf("invalid Nats-TTL %q", text)
	}
	return 0, nil
}
