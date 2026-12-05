// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"strings"
	"time"
	"unicode"

	"github.com/nats-io/nats.go"
)

const (
	restoreResponseType = "io.nats.jetstream.api.v1.stream_restore_response"
	restoreCompleteType = "io.nats.jetstream.api.v1.stream_create_response"
)

// streamRecoveryCut is optional checkpoint evidence supplied to this internal
// engine. It is separate from the legacy backup envelope. The cutoff check
// only rules out newer stream checkpoints. A live restore also needs the
// verified database archive identities, actual recovered points and held target.
type streamRecoveryCut struct {
	StreamAt time.Time `json:"stream_checkpoint_at"`
	RDBAt    time.Time `json:"rdb_recovery_at"`
	TSDBAt   time.Time `json:"tsdb_recovery_at"`
}

// restoreStreamBundle is the native v2 transport for one stream on a held
// broker. Its caller supplies the verified backup entry. It does not clean up
// an ambiguous attempt: JetStream can create a partial stream before EOF.
func restoreStreamBundle(ctx context.Context, nc *nats.Conn, name string, src io.ReaderAt, size int64, cut *streamRecoveryCut) error {
	if cut != nil {
		if cut.StreamAt.IsZero() || cut.RDBAt.IsZero() || cut.TSDBAt.IsZero() {
			return fmt.Errorf("stream checkpoint and both database recovery points are required")
		}
		if cut.StreamAt.After(cut.RDBAt) {
			return fmt.Errorf("stream checkpoint is newer than the relational recovery point")
		}
		if cut.StreamAt.After(cut.TSDBAt) {
			return fmt.Errorf("stream checkpoint is newer than the timescale recovery point")
		}
	}
	if !restoreSubjectToken(name) {
		return fmt.Errorf("invalid restore stream name %q", name)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()

	archive, err := prepareStreamBundle(ctx, name, src, size)
	if err != nil {
		return err
	}
	return archive.restore(ctx, nc, name)
}

type preparedStreamBundle struct {
	native  *zip.File
	request streamRestoreRequest
	want    streamArchiveEvidence
	digest  []byte
}

func prepareStreamBundle(ctx context.Context, name string, src io.ReaderAt, size int64) (preparedStreamBundle, error) {
	var prepared preparedStreamBundle
	bundle, err := zip.NewReader(src, size)
	if err != nil {
		return prepared, err
	}
	if len(bundle.File) != 2 {
		return prepared, fmt.Errorf("stream bundle must contain metadata and one native archive")
	}
	metadata, err := bundle.Open("metadata.json")
	if err != nil {
		return prepared, err
	}
	request, err := readRestoreMetadata(metadata, name)
	metadata.Close()
	if err != nil {
		return prepared, err
	}

	nativeFile := bundle.File[0]
	if nativeFile.Name != "snapshot.s2" {
		nativeFile = bundle.File[1]
	}
	if nativeFile.Name != "snapshot.s2" {
		return prepared, fmt.Errorf("stream bundle is missing its native archive")
	}
	native, err := nativeFile.Open()
	if err != nil {
		return prepared, err
	}
	digest := sha256.New()
	want, err := readStreamArchive(ctx, io.TeeReader(native, digest), request.MaxAge)
	native.Close()
	if err != nil {
		return prepared, fmt.Errorf("stream %q archive: %w", name, err)
	}
	if want.bounds != request.bounds {
		return prepared, fmt.Errorf("stream %q archive and metadata disagree on sequence bounds or message count", name)
	}
	if want.expired != 0 {
		return prepared, fmt.Errorf("stream %q: %d archived message(s) expired under its retention settings", name, want.expired)
	}
	return preparedStreamBundle{native: nativeFile, request: request, want: want, digest: digest.Sum(nil)}, nil
}

func (b preparedStreamBundle) restore(ctx context.Context, nc *nats.Conn, name string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	native, err := b.native.Open()
	if err != nil {
		return err
	}
	defer native.Close()
	if err := uploadStreamArchive(ctx, nc, name, b.request, native, b.digest); err != nil {
		return fmt.Errorf("restore stream %q: %w", name, err)
	}
	return b.verify(ctx, nc, name)
}

func (b preparedStreamBundle) verify(ctx context.Context, nc *nats.Conn, name string) error {
	if err := waitForRestoredConsumers(ctx, nc, name, b.request.replicas, b.want); err != nil {
		return fmt.Errorf("read back stream %q: %w", name, err)
	}
	return verifyRestoredStream(ctx, nc, name, b.request, b.want)
}

type streamRestoreRequest struct {
	Config json.RawMessage `json:"config"`
	State  json.RawMessage `json:"state"`
	MaxAge time.Duration   `json:"-"`

	bounds   streamBounds
	replicas int
}

func readRestoreMetadata(r io.Reader, name string) (streamRestoreRequest, error) {
	var request streamRestoreRequest
	var metadata struct {
		streamRestoreRequest
		Error *nats.APIError `json:"error"`
	}
	if err := decodeRestoreJSON(r, &metadata); err != nil {
		return request, fmt.Errorf("stream %q metadata: %w", name, err)
	}
	if metadata.Error != nil {
		return request, metadata.Error
	}
	request = metadata.streamRestoreRequest
	var config nats.StreamConfig
	var state *nats.StreamState
	if err := json.Unmarshal(request.Config, &config); err != nil {
		return request, err
	}
	if err := json.Unmarshal(request.State, &state); err != nil {
		return request, err
	}
	if config.Name != name || state == nil {
		return request, fmt.Errorf("invalid stream metadata for %q", name)
	}
	var configFields any
	decoder := json.NewDecoder(bytes.NewReader(request.Config))
	decoder.UseNumber()
	if err := decoder.Decode(&configFields); err != nil {
		return request, err
	}
	configJSON, err := json.Marshal(configFields)
	if err != nil {
		return request, err
	}
	request.Config = configJSON
	request.MaxAge = config.MaxAge
	request.bounds = streamBounds{state.FirstSeq, state.LastSeq, state.Msgs}
	request.replicas = config.Replicas
	return request, nil
}

func uploadStreamArchive(ctx context.Context, nc *nats.Conn, name string, request streamRestoreRequest, src io.Reader, wantDigest []byte) error {
	body, err := json.Marshal(request)
	if err != nil {
		return err
	}
	reply, err := requestRestore(ctx, nc, "$JS.API.STREAM.RESTORE."+name, body)
	if err != nil {
		return err
	}
	var start struct {
		Type    string         `json:"type"`
		Deliver string         `json:"deliver_subject"`
		Error   *nats.APIError `json:"error"`
	}
	if err := json.Unmarshal(reply.Data, &start); err != nil {
		return err
	}
	if start.Error != nil {
		return start.Error
	}
	suffix, ok := strings.CutPrefix(start.Deliver, "$JS.SNAPSHOT.RESTORE."+name+".")
	if start.Type != restoreResponseType || !ok || !restoreSubjectToken(suffix) {
		return fmt.Errorf("invalid restore delivery subject %q", start.Deliver)
	}

	digest := sha256.New()
	src = io.TeeReader(src, digest)
	chunkSize := min(nc.MaxPayload(), 128<<10)
	if chunkSize <= 0 {
		return fmt.Errorf("broker has no usable payload limit")
	}
	buf := make([]byte, int(chunkSize))
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := io.ReadFull(src, buf)
		if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
			return fmt.Errorf("read restore chunk: %w", err)
		}
		if n != 0 {
			ack, err := requestRestore(ctx, nc, start.Deliver, buf[:n])
			if err != nil {
				return fmt.Errorf("restore chunk: %w", err)
			}
			if len(ack.Data) != 0 {
				var failure struct {
					Error *nats.APIError `json:"error"`
				}
				if json.Unmarshal(ack.Data, &failure) == nil && failure.Error != nil {
					return failure.Error
				}
				return fmt.Errorf("invalid restore chunk acknowledgement")
			}
		}
		if err != nil {
			break
		}
	}
	if !bytes.Equal(digest.Sum(nil), wantDigest) {
		return fmt.Errorf("stream archive changed during restore")
	}
	// Only a verified input EOF may send the zero-byte completion request.
	reply, err = requestRestore(ctx, nc, start.Deliver, nil)
	if err != nil {
		return fmt.Errorf("restore completion: %w", err)
	}
	var result struct {
		Type   string             `json:"type"`
		Error  *nats.APIError     `json:"error"`
		Config *nats.StreamConfig `json:"config"`
		State  *nats.StreamState  `json:"state"`
	}
	if err := json.Unmarshal(reply.Data, &result); err != nil {
		return fmt.Errorf("invalid restore completion: %w", err)
	}
	if result.Error != nil {
		return result.Error
	}
	if result.Type != restoreCompleteType || result.Config == nil || result.Config.Name != name || result.State == nil {
		return fmt.Errorf("invalid restore completion for %q", name)
	}
	return nil
}

func restoreSubjectToken(value string) bool {
	return value != "" && !strings.ContainsAny(value, ".*>/\\") &&
		strings.IndexFunc(value, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) < 0
}

func requestRestore(ctx context.Context, nc *nats.Conn, subject string, data []byte) (*nats.Msg, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	reply, err := nc.RequestWithContext(ctx, subject, data)
	if err == nil && reply.Header.Get("Status") != "" {
		return nil, fmt.Errorf("unexpected restore status %s", reply.Header.Get("Status"))
	}
	return reply, err
}

func waitForRestoredConsumers(ctx context.Context, nc *nats.Conn, stream string, streamReplicas int, want streamArchiveEvidence) error {
	if len(want.consumers) == 0 {
		return nil
	}
	js, err := nc.JetStream()
	if err != nil {
		return err
	}
	// JetStream can acknowledge a clustered restore before assigning its
	// consumers. The snapshot requests state from each consumer leader, so
	// an assignment alone does not make a replicated consumer ready.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for name := range want.consumers {
		for {
			info, err := js.ConsumerInfo(stream, name, nats.Context(ctx))
			if err == nil {
				replicas := info.Config.Replicas
				if replicas == 0 {
					replicas = streamReplicas
				}
				if replicas <= 1 || (info.Cluster != nil && info.Cluster.Leader != "") {
					break
				}
			} else {
				var apiErr *nats.APIError
				if !errors.Is(err, nats.ErrConsumerNotFound) && !(errors.As(err, &apiErr) && apiErr.Code == 503) {
					return fmt.Errorf("consumer %q: %w", name, err)
				}
			}
			select {
			case <-ctx.Done():
				return fmt.Errorf("wait for consumer %q: %w", name, ctx.Err())
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
	return nil
}

func verifyRestoredStream(ctx context.Context, nc *nats.Conn, name string, request streamRestoreRequest, want streamArchiveEvidence) error {
	// A fresh broker snapshot verifies sequence gaps and original message
	// bytes in one streaming read.
	reader, writer := io.Pipe()
	done := make(chan error, 1)
	var metadata []byte
	go func() {
		err := snapshot(ctx, nc, name, writer, &metadata)
		writer.CloseWithError(err)
		done <- err
	}()
	got, err := readStreamArchive(ctx, reader, request.MaxAge)
	reader.CloseWithError(err)
	snapshotErr := <-done
	if err != nil {
		return fmt.Errorf("read back stream %q: %w", name, err)
	}
	if snapshotErr != nil {
		return fmt.Errorf("read back stream %q: %w", name, snapshotErr)
	}
	live, err := readRestoreMetadata(bytes.NewReader(metadata), name)
	if err != nil {
		return fmt.Errorf("read back stream %q: %w", name, err)
	}
	if !bytes.Equal(request.Config, live.Config) {
		return fmt.Errorf("read back stream %q: restored configuration differs", name)
	}
	if !sameRestoredBounds(got.bounds, want.bounds) || !sameRestoredBounds(live.bounds, got.bounds) || got.messageDigest != want.messageDigest || got.expired != 0 {
		return fmt.Errorf("read back stream %q: archived messages or sequences differ (saved %d, restored %d; check retention and expiry)", name, want.bounds.messages, got.bounds.messages)
	}
	if !maps.Equal(got.consumers, want.consumers) {
		return fmt.Errorf("read back stream %q: restored consumer configuration or progress differs", name)
	}
	return nil
}

func sameRestoredBounds(a, b streamBounds) bool {
	// A never-written stream may report FirstSeq=0 before native restore
	// and FirstSeq=1 afterwards. Advanced streams retain their exact bounds.
	if a.messages == 0 && b.messages == 0 && a.last == 0 && b.last == 0 {
		return true
	}
	return a == b
}
