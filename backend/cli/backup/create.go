// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/backupset"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/durability"
	"github.com/nats-io/nats.go"
)

// Create exports declared checkpoint-preserved streams (including consumers) and
// the instance blob store. Callers must freeze writers for a consistent cut.
// Destination must not exist. A failed export never publishes manifest.json.
// shards is the deployed shardGroups block (nil when the instance shards nothing):
// every group stream it declares is exported like its base stream, a missing or
// unreadable one fails the export, and a group stream on the broker that it does
// not declare fails it too. enabledAreas, when supplied, is the resolved
// installation set. Omission keeps the legacy behavior of requiring every
// declared checkpoint stream.
func Create(ctx context.Context, nc *nats.Conn, instance, destination string, blobs func(context.Context, io.Writer) error, shards *config.NatsShardGroupsConfiguration, enabledAreas ...[]string) error {
	return create(ctx, nc, instance, destination, blobs, shards, nil, nil, enabledAreas...)
}

// CreateCheckpoint exports the same set as Create and publishes checkpoint
// evidence only after both databases and the broker passed verification.
// If evidence failed, evidenceErr explains why the exported set is uncoordinated.
func CreateCheckpoint(ctx context.Context, nc *nats.Conn, instance, destination string, blobs func(context.Context, io.Writer) error,
	shards *config.NatsShardGroupsConfiguration, areas []string,
	begin func(context.Context) (CheckpointCut, func(context.Context) error, error),
) (checkpoint *Checkpoint, evidenceErr, exportErr error) {
	streams, evidenceErr := checkpointInventory(ctx, nc, instance, shards)
	var verifyHold func(context.Context) error
	if evidenceErr == nil {
		var cut CheckpointCut
		cut, verifyHold, evidenceErr = begin(ctx)
		if evidenceErr == nil {
			checkpoint = &Checkpoint{CheckpointCut: cut, Streams: streams}
		}
	}
	verify := func(ctx context.Context, root *os.Root, js nats.JetStreamContext, m *Manifest) error {
		checkpoint.SetDigest, evidenceErr = m.payloadDigest()
		if evidenceErr == nil {
			evidenceErr = m.validateCheckpoint(checkpoint)
		}
		if evidenceErr != nil {
			return nil
		}
		evidenceErr = verifyCheckpointStreams(ctx, root, js, *m, checkpoint)
		if evidenceErr == nil {
			evidenceErr = verifyHold(ctx)
		}
		if evidenceErr != nil {
			return nil
		}
		return writeCheckpoint(destination, m, checkpoint)
	}
	exportErr = create(ctx, nc, instance, destination, blobs, shards, checkpoint, verify, areas)
	if evidenceErr != nil || exportErr != nil {
		checkpoint = nil
	}
	return
}

func create(ctx context.Context, nc *nats.Conn, instance, destination string, blobs func(context.Context, io.Writer) error,
	shards *config.NatsShardGroupsConfiguration, checkpoint *Checkpoint,
	verifyCheckpoint func(context.Context, *os.Root, nats.JetStreamContext, *Manifest) error, enabledAreas ...[]string,
) error {
	if instance == "" || filepath.Base(instance) != instance || instance == "." || instance == ".." || destination == "" || blobs == nil {
		return fmt.Errorf("instance, new destination and blob exporter are required")
	}
	if err := backupset.ValidateBackupPolicy(); err != nil {
		return err
	}
	recorded, err := recordShards(shards)
	if err != nil {
		return err
	}
	if err := os.Mkdir(destination, 0o700); err != nil {
		return err
	}
	m := Manifest{Version: ManifestVersion, Instance: instance, Tenant: "*", ShardGroups: recorded}
	if len(enabledAreas) > 1 {
		return fmt.Errorf("one enabled area set required")
	}
	if len(enabledAreas) == 1 {
		if err := validateAreas(enabledAreas[0]); err != nil {
			return err
		}
		m.EnabledAreas = append([]string{}, enabledAreas[0]...)
	}
	write := func(kind, name string, class durability.BackupClass, export func(io.Writer) error) error {
		path := fmt.Sprintf("%06d.snapshot", len(m.Entries))
		f, err := os.OpenFile(filepath.Join(destination, path), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		h := sha256.New()
		err = export(io.MultiWriter(f, h))
		if err == nil {
			err = f.Sync()
		}
		info, statErr := f.Stat()
		closeErr := f.Close()
		if err != nil {
			return fmt.Errorf("%s %q: %w", kind, name, err)
		}
		if statErr != nil {
			return statErr
		}
		if closeErr != nil {
			return closeErr
		}
		size := info.Size()
		m.Entries = append(m.Entries, Entry{Kind: kind, Name: name, Class: class, Snapshot: path, SizeBytes: &size, SHA256: hex.EncodeToString(h.Sum(nil))})
		return nil
	}
	js, err := nc.JetStream()
	if err != nil {
		return err
	}
	expected := map[string]bool{}
	for _, t := range inventory(recorded) {
		item := t.item
		if item.BackupClass != durability.BackupRequired && item.BackupClass != durability.BackupCheckpoint {
			continue
		}
		if item.Kind == backupset.KindObjectStore {
			continue
		}
		if item.Kind != backupset.KindStream && item.Kind != backupset.KindGatewayStream {
			return fmt.Errorf("unsupported preserved kind %q", item.Kind)
		}
		_, name := t.resource(instance)
		expected[name] = true
		_, err := js.StreamInfo(name, nats.Context(ctx))
		if err == nats.ErrStreamNotFound && item.Kind == backupset.KindStream && m.EnabledAreas != nil && !streamEnabled(item.Name, m.EnabledAreas) {
			m.DisabledStreams = append(m.DisabledStreams, name)
			continue
		}
		// Gateway state is absent when MQTT has never been enabled. Required
		// platform streams must exist, including empty streams.
		if err == nats.ErrStreamNotFound && item.Kind == backupset.KindGatewayStream {
			m.AbsentGatewayStreams = append(m.AbsentGatewayStreams, name)
			continue
		}
		if err != nil {
			return fmt.Errorf("required stream %q: %w", name, err)
		}
		if err := write("stream", name, item.BackupClass, func(w io.Writer) error { return streamBundle(ctx, nc, name, w) }); err != nil {
			return err
		}
	}
	if err := refuseUndeclaredGroups(ctx, nc, instance, expected); err != nil {
		return err
	}
	if err := write("object-store", backupset.ObjectStoreName, durability.BackupRequired, func(w io.Writer) error { return blobs(ctx, w) }); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := m.validate(); err != nil {
		return err
	}
	root, err := os.OpenRoot(destination)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, entry := range m.Entries {
		if err := verify(root, entry); err != nil {
			return fmt.Errorf("verify exported %q: %w", entry.Name, err)
		}
	}
	if checkpoint != nil {
		if err := verifyCheckpoint(ctx, root, js, &m); err != nil {
			return err
		}
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(destination, "manifest.pending")
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp, filepath.Join(destination, "manifest.json"))
}

// The v2 native archive carries messages and consumer state; its restore request
// also needs the API response's stream configuration. Keep both in a ZIP envelope
// so the v1 manifest covers every byte, without changing the native archive.
func streamBundle(ctx context.Context, nc *nats.Conn, name string, w io.Writer) error {
	z := zip.NewWriter(w)
	native, err := z.CreateHeader(&zip.FileHeader{Name: "snapshot.s2", Method: zip.Store})
	if err != nil {
		return err
	}
	var metadata []byte
	if err := snapshot(ctx, nc, name, native, &metadata); err != nil {
		return err
	}
	meta, err := z.Create("metadata.json")
	if err != nil {
		return err
	}
	if _, err := meta.Write(metadata); err != nil {
		return err
	}
	return z.Close()
}

// snapshotAssignmentPending is the reason a clustered nats-server gives, as a
// 500 status on the snapshot's delivery subject, when the stream leader
// answers a snapshot before its stream assignment is attached. A restored
// stream has exactly that window: the server acknowledges the restore's
// completion request first and attaches the assignment a moment later, on
// the stream's own goroutine. Nothing has been streamed when it is sent, so
// asking again cannot duplicate archive bytes.
const snapshotAssignmentPending = "stream assignment not present in clustered mode"

// snapshotConsumerStateUnreachable begins the reason a clustered nats-server
// gives, as a 500 status on the snapshot's delivery subject, when the stream
// leader asked a consumer's leader for its state and had no answer within the
// server's own two-second bound. It asks once, so a consumer with no leader —
// one mid-election while a broker pod rolls — or a leader elected a moment ago,
// whose interest has not reached the stream leader yet, fails the whole
// snapshot. The consumers are archived before any message, so the only bytes
// sent ahead of this refusal are the archive's buffered start, as the server's
// final unacknowledged chunk, which snapshotOnce holds rather than writes;
// asking again starts the archive from nothing.
const snapshotConsumerStateUnreachable = "failed to get consumer state for '"

// snapshotAssignmentWait bounds how long a transient refusal is asked about
// again; a variable only so a test can shorten it.
var snapshotAssignmentWait = 10 * time.Second

// snapshotStatusError is a status the server sent on the delivery subject in
// place of an archive chunk.
type snapshotStatusError struct {
	status, description string
	received            int64
}

func (e *snapshotStatusError) Error() string {
	if e.description == "" {
		return "snapshot status: " + e.status
	}
	return "snapshot status: " + e.status + " " + e.description
}

// transient reports the two statuses that are transient by construction, and
// only when no archive byte was received before them: the restored stream's
// assignment is not attached yet, or a consumer's leader did not answer the
// stream leader in time.
func (e *snapshotStatusError) transient() bool {
	if e.status != "500" || e.received != 0 {
		return false
	}
	return e.description == snapshotAssignmentPending ||
		strings.HasPrefix(e.description, snapshotConsumerStateUnreachable)
}

// nats.go v1.55.0 has no snapshot helper. Use the server's public
// $JS.API.STREAM.SNAPSHOT API: jsck checks stored messages, consumers are
// included, each chunk is acknowledged only after writing, and empty data is EOF.
//
// A snapshot refused because the stream's assignment is not attached yet, or
// because a consumer's leader did not answer, is requested again within
// snapshotAssignmentWait; every other failure, and those once anything has been
// written, stands. No attempt starts after snapshotAssignmentWait: a refusal
// with no more of it left than the pause before the next attempt stands too.
func snapshot(ctx context.Context, nc *nats.Conn, name string, w io.Writer, metadata *[]byte) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	const pause = 50 * time.Millisecond
	deadline := time.Now().Add(snapshotAssignmentWait)
	for {
		err := snapshotOnce(ctx, nc, name, w, metadata)
		var status *snapshotStatusError
		if !errors.As(err, &status) || !status.transient() || time.Until(deadline) <= pause {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pause):
		}
	}
}

func snapshotOnce(ctx context.Context, nc *nats.Conn, name string, w io.Writer, metadata *[]byte) error {
	inbox := nc.NewInbox()
	sub, err := nc.SubscribeSync(inbox)
	if err != nil {
		return err
	}
	defer sub.Unsubscribe()
	// Confirm the server registered the inbox subscription before the snapshot
	// request: core NATS drops a chunk that arrives with no subscriber.
	if err := nc.FlushWithContext(ctx); err != nil {
		return err
	}
	if err := sub.SetPendingLimits(1024, 32<<20); err != nil {
		return err
	}
	req, _ := json.Marshal(map[string]any{"deliver_subject": inbox, "chunk_size": 128 << 10, "jsck": true})
	requestCtx, requestCancel := context.WithTimeout(ctx, 10*time.Second)
	msg, err := nc.RequestWithContext(requestCtx, "$JS.API.STREAM.SNAPSHOT."+name, req)
	requestCancel()
	if err != nil {
		return err
	}
	var response struct {
		Error *struct {
			Description string `json:"description"`
		} `json:"error"`
		Config json.RawMessage `json:"config"`
	}
	if err := json.Unmarshal(msg.Data, &response); err != nil {
		return err
	}
	if response.Error != nil {
		return fmt.Errorf("snapshot: %s", response.Error.Description)
	}
	if len(response.Config) == 0 {
		return fmt.Errorf("snapshot response has no configuration")
	}
	*metadata = append([]byte(nil), msg.Data...)
	// received counts the bytes written to w. A chunk without an
	// acknowledgement subject is the server's last, partial one, and it is held
	// until the end marker confirms it: a snapshot that fails sends whatever its
	// archive had buffered as that chunk and its 500 straight after, so writing
	// it at once would leave w holding the start of an archive that never
	// finished, and make a transient refusal look as if bytes had been streamed.
	var received int64
	var held []byte
	write := func(data []byte) error {
		if _, err := w.Write(data); err != nil {
			return err
		}
		received += int64(len(data))
		return nil
	}
	for {
		chunkCtx, chunkCancel := context.WithTimeout(ctx, 30*time.Second)
		msg, err := sub.NextMsgWithContext(chunkCtx)
		chunkCancel()
		if err != nil {
			return err
		}
		if status := msg.Header.Get("Status"); status != "" && status != "204" {
			return &snapshotStatusError{status: status, description: msg.Header.Get("Description"), received: received}
		}
		if held != nil {
			if err := write(held); err != nil {
				return err
			}
			held = nil
		}
		if len(msg.Data) == 0 {
			if received == 0 {
				return fmt.Errorf("empty snapshot archive")
			}
			return nil
		}
		if msg.Reply == "" {
			held = append([]byte(nil), msg.Data...)
			continue
		}
		if err := write(msg.Data); err != nil {
			return err
		}
		if err := msg.Respond(nil); err != nil {
			return err
		}
	}
}
