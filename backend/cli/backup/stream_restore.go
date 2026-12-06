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
	want, err := readStreamArchive(ctx, io.TeeReader(native, digest))
	native.Close()
	if err != nil {
		return prepared, fmt.Errorf("stream %q archive: %w", name, err)
	}
	if want.bounds != request.bounds {
		return prepared, fmt.Errorf("stream %q archive and metadata disagree on sequence bounds or message count", name)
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
	native, err := b.native.Open()
	if err != nil {
		return err
	}
	defer native.Close()
	digest := sha256.New()
	if err := verifyRestoredStream(ctx, nc, name, b.request, io.TeeReader(native, digest)); err != nil {
		return err
	}
	if !bytes.Equal(digest.Sum(nil), b.digest) {
		return fmt.Errorf("stream %q archive changed after preflight", name)
	}
	return nil
}

type streamRestoreRequest struct {
	Config json.RawMessage `json:"config"`
	State  json.RawMessage `json:"state"`
	MaxAge time.Duration   `json:"-"`

	bounds      streamBounds
	replicas    int
	allowMsgTTL bool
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
	request.allowMsgTTL = config.AllowMsgTTL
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
			ack, err := requestRestoreChunk(ctx, nc, start.Deliver, buf[:n])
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
	reply, err = requestRestoreChunk(ctx, nc, start.Deliver, nil)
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

const (
	consumerReadyBudget  = 60 * time.Second
	consumerProbeTimeout = 2 * time.Second
	restoreInterestWait  = 10 * time.Second
)

// requestRestoreChunk sends one request to a restore delivery subject. In a
// cluster the subscription is created on the stream leader's server a moment
// before the server this client is connected to learns of its interest, so
// the first request can get "no responders". That reply means the request was
// never delivered, so sending it again cannot apply a chunk twice; it is
// retried within a short window, after which the error stands.
func requestRestoreChunk(ctx context.Context, nc *nats.Conn, subject string, data []byte) (*nats.Msg, error) {
	deadline := time.Now().Add(restoreInterestWait)
	for {
		reply, err := requestRestore(ctx, nc, subject, data)
		if !errors.Is(err, nats.ErrNoResponders) || !time.Now().Before(deadline) {
			return reply, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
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
	//
	// The budget is a ceiling on a broker that never converges, not a
	// pace: a clustered consumer leader election under load (the race
	// detector, a busy CI runner) can outlast a short fixed window. Each
	// probe has its own short deadline so one unanswered request (no leader
	// yet, so nobody replies) is retried instead of spending the whole
	// budget and surfacing as a bare "context deadline exceeded".
	ctx, cancel := context.WithTimeout(ctx, consumerReadyBudget)
	defer cancel()
	for name := range want.consumers {
		for {
			probe, probeCancel := context.WithTimeout(ctx, consumerProbeTimeout)
			info, err := js.ConsumerInfo(stream, name, nats.Context(probe))
			probeCancel()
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
				probeExpired := errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil
				if !probeExpired && !errors.Is(err, nats.ErrConsumerNotFound) && !(errors.As(err, &apiErr) && apiErr.Code == 503) {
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

func verifyRestoredStream(ctx context.Context, nc *nats.Conn, name string, request streamRestoreRequest, original io.Reader) error {
	want, err := openStreamArchive(ctx, original)
	if err != nil {
		return fmt.Errorf("read archived stream %q: %w", name, err)
	}
	// Use one cutoff before requesting the broker snapshot. A record that
	// expires during the read can be re-verified on the next attempt.
	snapshotAt := time.Now()
	reader, writer := io.Pipe()
	done := make(chan error, 1)
	var metadata []byte
	go func() {
		err := snapshot(ctx, nc, name, writer, &metadata)
		writer.CloseWithError(err)
		done <- err
	}()
	got, err := openStreamArchive(ctx, reader)
	if err == nil {
		err = compareRestoredMessages(ctx, want, got, request, snapshotAt)
	}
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
	if !sameRestoredBounds(live.bounds, got.bounds) {
		return fmt.Errorf("read back stream %q: snapshot archive and metadata disagree on sequence bounds or message count", name)
	}
	if !maps.Equal(got.consumers, want.consumers) {
		return fmt.Errorf("read back stream %q: restored consumer configuration or progress differs", name)
	}
	return nil
}

func compareRestoredMessages(ctx context.Context, want, got *streamArchiveReader, request streamRestoreRequest, snapshotAt time.Time) error {
	mismatch := func() error {
		return fmt.Errorf("archived messages or sequences differ (saved %d, restored %d; check retention and expiry)", want.bounds.messages, got.bounds.messages)
	}
	if got.bounds.last != want.bounds.last {
		return mismatch()
	}
	// Match every live message against its original bytes. A missing record
	// is acceptable only if its archived timestamp and retention permit it.
	actual, actualErr := got.next(ctx)
	first := actual.sequence
	for {
		if actualErr != nil && actualErr != io.EOF {
			return actualErr
		}
		expected, err := want.next(ctx)
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if actualErr == nil && actual.sequence == expected.sequence {
			if actual.digest != expected.digest {
				return mismatch()
			}
			actual, actualErr = got.next(ctx)
			continue
		}
		if (actualErr == nil && actual.sequence < expected.sequence) || !expected.expiredAt(snapshotAt, request) {
			return mismatch()
		}
	}
	if actualErr != io.EOF {
		return mismatch()
	}
	if want.bounds.messages == got.bounds.messages {
		first = want.bounds.first
	} else if first == 0 {
		first = want.bounds.last + 1
	}
	if !sameRestoredBounds(got.bounds, streamBounds{first, want.bounds.last, got.bounds.messages}) {
		return mismatch()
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
