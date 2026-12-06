// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/durability"
	"github.com/devicechain-io/dc-microservice/messaging"
)

const checkpointRecord = "stream-checkpoint.json"

// DatabasePoint identifies the source archive and the PITR timestamp accepted
// by dcctl's restore flags. WALThrough is the archived segment containing the
// transaction past the target that permits time-based recovery to stop.
type DatabasePoint struct {
	Archive     string    `json:"archive"`
	Destination string    `json:"destination"`
	Endpoint    string    `json:"endpoint,omitempty"`
	At          time.Time `json:"at"`
	LSN         string    `json:"lsn,omitempty"`
	WALThrough  string    `json:"wal_through,omitempty"`
}

type RecoveryPoints struct {
	Relational DatabasePoint `json:"relational"`
	EventStore DatabasePoint `json:"event_store"`
}

// CheckpointCut is kept in the journal after applying the set.
type CheckpointCut struct {
	ID        string         `json:"id"`
	At        time.Time      `json:"at"`
	Databases RecoveryPoints `json:"databases"`
	SetDigest string         `json:"set_digest"`
}

type Checkpoint struct {
	CheckpointCut
	Streams map[string]CheckpointStream `json:"streams"`
}

type CheckpointStream struct {
	First       uint64                        `json:"first_sequence"`
	Last        uint64                        `json:"last_sequence"`
	Messages    uint64                        `json:"messages"`
	Durables    map[string]CheckpointDurable  `json:"durables"`
	Incarnation *time.Time                    `json:"mqtt_incarnation,omitempty"`
	Epochs      []messaging.MqttRestoredEpoch `json:"mqtt_epochs,omitempty"`
}

type CheckpointDurable struct {
	ConsumerFloor uint64 `json:"consumer_ack_floor"`
	StreamFloor   uint64 `json:"stream_ack_floor"`
	AckPending    int    `json:"outstanding_acks"`
}

func (e Entry) isCheckpoint() bool {
	return e.Kind == "bucket" && e.Name == checkpointRecord &&
		e.Class == durability.BackupCheckpoint && e.Snapshot == checkpointRecord
}

// The v1 inspector rejects unknown manifest fields. Use an opaque, verified
// entry for the record. It is excluded from the payload digest to avoid a
// circular hash; the manifest's own entry digest covers the record.
func (m Manifest) payloadDigest() (string, error) {
	m.Entries = slices.DeleteFunc(slices.Clone(m.Entries), Entry.isCheckpoint)
	data, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

func writeCheckpoint(dir string, m *Manifest, cp *Checkpoint) error {
	var err error
	cp.SetDigest, err = m.payloadDigest()
	if err != nil {
		return err
	}
	if err := m.validateCheckpoint(cp); err != nil {
		return err
	}
	raw, err := json.Marshal(cp)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, checkpointRecord), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	size := int64(len(raw))
	m.Entries = append(m.Entries, Entry{Kind: "bucket", Name: checkpointRecord, Snapshot: checkpointRecord,
		Class: durability.BackupCheckpoint, SizeBytes: &size, SHA256: fmt.Sprintf("%x", sha256.Sum256(raw))})
	m.Checkpoint = cp
	return nil
}

func (m Manifest) validateCheckpoint(cp *Checkpoint) error {
	digest, err := m.payloadDigest()
	if err != nil {
		return err
	}
	if cp.ID == "" || cp.At.IsZero() || cp.SetDigest != digest || len(cp.Streams) == 0 {
		return fmt.Errorf("invalid stream checkpoint identity, set digest or inventory")
	}
	for _, point := range []DatabasePoint{cp.Databases.Relational, cp.Databases.EventStore} {
		wal, err := hex.DecodeString(point.WALThrough)
		if point.At.IsZero() || point.Archive == "" || point.Destination == "" || err != nil || len(wal) != 12 {
			return fmt.Errorf("stream checkpoint lacks database archive coordinates or verified WAL")
		}
	}
	count := 0
	for _, e := range m.Entries {
		if e.Kind != "stream" {
			continue
		}
		count++
		stream, ok := cp.Streams[e.Name]
		if !ok {
			return fmt.Errorf("stream checkpoint omits %q", e.Name)
		}
		for name, durable := range stream.Durables {
			if durable.AckPending != 0 {
				return fmt.Errorf("stream %q durable %q has outstanding acknowledgments", e.Name, name)
			}
		}
	}
	if count != len(cp.Streams) {
		return fmt.Errorf("unexpected stream checkpoint inventory")
	}
	return nil
}

func readCheckpoint(root *os.Root, m *Manifest, e Entry) error {
	f, err := root.Open(e.Snapshot)
	if err != nil {
		return err
	}
	defer f.Close()
	const maxCheckpoint = 16 << 20
	if *e.SizeBytes > maxCheckpoint {
		return fmt.Errorf("stream checkpoint record is too large")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxCheckpoint+1))
	if err != nil {
		return err
	}
	if int64(len(data)) != *e.SizeBytes || fmt.Sprintf("%x", sha256.Sum256(data)) != e.SHA256 {
		return fmt.Errorf("stream checkpoint record size or SHA-256 mismatch")
	}
	if err := uniqueKeys(json.NewDecoder(bytes.NewReader(data))); err != nil {
		return err
	}
	var cp Checkpoint
	if err := decodeRestoreJSON(bytes.NewReader(data), &cp); err != nil {
		return err
	}
	if err := m.validateCheckpoint(&cp); err != nil {
		return err
	}
	m.Checkpoint = &cp
	return nil
}

func (cp CheckpointCut) CheckRecovered(points RecoveryPoints) error {
	for _, store := range []struct {
		name string
		want DatabasePoint
		got  DatabasePoint
	}{
		{"dc-rdb", cp.Databases.Relational, points.Relational},
		{"dc-tsdb", cp.Databases.EventStore, points.EventStore},
	} {
		w, g := store.want, store.got
		if w.At.IsZero() || !w.At.Equal(g.At) || w.Archive != g.Archive || w.Destination != g.Destination || w.Endpoint != g.Endpoint {
			return fmt.Errorf("checkpoint cutoff mismatch for %s at checkpoint %s: set %s (%s %s), recovered %s (%s %s)",
				store.name, cp.ID, w.At.Format(time.RFC3339Nano), w.Destination, w.Archive,
				g.At.Format(time.RFC3339Nano), g.Destination, g.Archive)
		}
	}
	return nil
}

func (p *RestorePlan) checkStreamCheckpoint(ctx context.Context, apply bool, read func(context.Context) (RecoveryPoints, error)) error {
	cp := p.manifest.Checkpoint
	if cp == nil {
		if apply {
			return fmt.Errorf("stream evidence missing: backup has no usable checkpoint")
		}
		return nil
	}
	if read == nil {
		return fmt.Errorf("stream evidence missing: no recovered database reader")
	}
	points, err := read(ctx)
	if err != nil {
		return fmt.Errorf("read recovered database cutoffs: %w", err)
	}
	return cp.CheckRecovered(points)
}

func (b preparedStreamBundle) checkpointStream(name string) (CheckpointStream, error) {
	bounds := b.want.bounds
	stream := CheckpointStream{First: bounds.first, Last: bounds.last, Messages: bounds.messages, Durables: b.want.progress}
	for consumer, progress := range stream.Durables {
		if progress.AckPending != 0 {
			return CheckpointStream{}, fmt.Errorf("stream %q durable %q has outstanding acknowledgments", name, consumer)
		}
	}
	return stream, nil
}

func (b preparedStreamBundle) checkCheckpointStream(name string, want CheckpointStream) error {
	got, err := b.checkpointStream(name)
	if err != nil {
		return err
	}
	if got.First != want.First || got.Last != want.Last || got.Messages != want.Messages || !maps.Equal(got.Durables, want.Durables) {
		return fmt.Errorf("stream %q inventory disagrees with checkpoint", name)
	}
	return nil
}
