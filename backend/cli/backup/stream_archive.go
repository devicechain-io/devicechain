// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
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
	bounds        streamBounds
	expired       uint64
	messageDigest [sha256.Size]byte
	consumers     map[string][sha256.Size]byte
}

// Read the native v2 archive without accumulating payloads or gaps in memory.
// Message entries include their subject, original timestamp, sequence and header
// length in the digest. Consumer entries are compared by name because their
// traversal order and archive entry timestamps can vary between snapshots.
func readStreamArchive(ctx context.Context, r io.Reader, maxAge time.Duration) (streamArchiveEvidence, error) {
	tr := archive.NewReader(s2.NewReader(r))
	evidence := streamArchiveEvidence{consumers: map[string][sha256.Size]byte{}}
	header, err := tr.Next()
	if err != nil {
		return evidence, fmt.Errorf("read native stream state: %w", err)
	}
	if header.Name != "state.json" || header.Sequence != 0 || header.HeaderSize != 0 {
		return evidence, fmt.Errorf("native archive must begin with stream state")
	}
	var state struct {
		Messages  uint64 `json:"messages"`
		First     uint64 `json:"first_seq"`
		Last      uint64 `json:"last_seq"`
		Consumers int    `json:"consumer_count"`
	}
	if err := decodeRestoreJSON(tr, &state); err != nil {
		return evidence, fmt.Errorf("decode native stream state: %w", err)
	}
	if state.Consumers < 0 {
		return evidence, fmt.Errorf("invalid native consumer count: %d", state.Consumers)
	}
	evidence.bounds = streamBounds{state.First, state.Last, state.Messages}
	for range state.Consumers {
		if err := ctx.Err(); err != nil {
			return evidence, err
		}
		h, err := tr.Next()
		if err != nil {
			return evidence, fmt.Errorf("read native consumer: %w", err)
		}
		name, ok := strings.CutPrefix(h.Name, "consumers/")
		_, duplicate := evidence.consumers[name]
		if !ok || !restoreSubjectToken(name) || duplicate || h.Sequence != 0 || h.HeaderSize != 0 {
			return evidence, fmt.Errorf("invalid native consumer entry %q", h.Name)
		}
		var consumer struct {
			Config json.RawMessage `json:"config"`
			State  json.RawMessage `json:"state"`
		}
		if err := decodeRestoreJSON(tr, &consumer); err != nil {
			return evidence, fmt.Errorf("decode native consumer %q: %w", name, err)
		}
		if len(consumer.Config) == 0 || consumer.Config[0] != '{' || len(consumer.State) == 0 || consumer.State[0] != '{' {
			return evidence, fmt.Errorf("native consumer %q lacks configuration or progress", name)
		}
		data, err := json.Marshal(consumer)
		if err != nil {
			return evidence, err
		}
		evidence.consumers[name] = sha256.Sum256(data)
	}

	digest := sha256.New()
	records := archive.NewWriter(digest)
	var count, previous uint64
	now := time.Now()
	for {
		if err := ctx.Err(); err != nil {
			return evidence, err
		}
		h, err := tr.Next()
		if err != nil {
			return evidence, fmt.Errorf("read native archive before completion: %w", err)
		}
		if *h == (archive.Header{}) {
			break
		}
		if h.Sequence <= previous || h.Sequence < state.First || h.Sequence > state.Last || h.Name == "" {
			return evidence, fmt.Errorf("invalid native message sequence %d", h.Sequence)
		}
		// JetStream caps even a full message at 64 MiB. Bound allocation on
		// malformed input while allowing a header as large as a valid message.
		if h.HeaderSize > 64<<20 {
			return evidence, fmt.Errorf("native message %d header is too large", h.Sequence)
		}
		if err := records.WriteHeader(h); err != nil {
			return evidence, err
		}
		headers := make([]byte, int(h.HeaderSize))
		if _, err := io.ReadFull(tr, headers); err != nil {
			return evidence, err
		}
		if _, err := records.Write(headers); err != nil {
			return evidence, err
		}
		if _, err := io.CopyN(records, tr, h.PayloadSize); err != nil {
			return evidence, err
		}
		ttl, err := archivedMessageTTL(headers)
		if err != nil {
			return evidence, fmt.Errorf("native message %d: %w", h.Sequence, err)
		}
		age := now.Sub(time.Unix(0, h.Timestamp))
		if maxAge > 0 && age >= maxAge || ttl > 0 && age >= ttl {
			evidence.expired++
		}
		count++
		previous = h.Sequence
	}
	if _, err := tr.Next(); err != io.EOF {
		return evidence, fmt.Errorf("trailing or invalid bytes after native archive sentinel: %v", err)
	}
	if count != state.Messages {
		return evidence, fmt.Errorf("native archive has %d messages, expected %d", count, state.Messages)
	}
	copy(evidence.messageDigest[:], digest.Sum(nil))
	return evidence, nil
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
