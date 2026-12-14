// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

const snapshotTestMetadata = `{"config":{"name":"test"}}`

// subscribeGuarded subscribes handler on subject. Handlers run on the
// connection's goroutine, so they must never call t.* themselves: one still
// running when the test returns would panic with "Fail in goroutine after Test
// has completed". They report through fail instead; the reports are replayed
// from a cleanup, after the subscription is removed and any in-flight handler
// has finished (cleanups run before the connection's own, which protocolServer
// registered first).
func subscribeGuarded(t *testing.T, nc *nats.Conn, subject string, handler func(m *nats.Msg, fail func(format string, args ...any))) {
	t.Helper()
	var (
		mu      sync.Mutex
		stopped bool
		errs    []string
		wg      sync.WaitGroup
	)
	fail := func(format string, args ...any) {
		mu.Lock()
		errs = append(errs, fmt.Sprintf(format, args...))
		mu.Unlock()
	}
	sub, err := nc.Subscribe(subject, func(m *nats.Msg) {
		mu.Lock()
		if stopped {
			mu.Unlock()
			return
		}
		wg.Add(1)
		mu.Unlock()
		defer wg.Done()
		handler(m, fail)
	})
	require.NoError(t, err)
	require.NoError(t, nc.Flush())
	t.Cleanup(func() {
		_ = sub.Unsubscribe()
		mu.Lock()
		stopped = true
		mu.Unlock()
		wg.Wait()
		mu.Lock()
		defer mu.Unlock()
		for _, e := range errs {
			t.Error(e)
		}
	})
}

func serveSnapshotDelivery(t *testing.T, nc *nats.Conn, metadata []byte, deliver func(string) error) {
	t.Helper()
	subscribeGuarded(t, nc, "$JS.API.STREAM.SNAPSHOT.test", func(m *nats.Msg, fail func(string, ...any)) {
		var req struct {
			Deliver string `json:"deliver_subject"`
		}
		if err := json.Unmarshal(m.Data, &req); err != nil {
			fail("%v", err)
			return
		}
		if err := m.Respond(metadata); err != nil {
			fail("%v", err)
			return
		}
		if err := deliver(req.Deliver); err != nil {
			fail("%v", err)
		}
	})
	require.NoError(t, nc.Flush())
}

func TestSnapshotRetriesOnlyStatus500WithTheConsumerStatePrefix(t *testing.T) {
	const reason = "failed to get consumer state for 'test > worker-a'"
	for _, tc := range []struct {
		name, status, description string
	}{
		{name: "different status", status: "409", description: reason},
		{name: "reason appears only within the description", status: "500", description: "disk failure: " + reason},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nc := protocolServer(t)
			var requests atomic.Int32
			serveSnapshotDelivery(t, nc, []byte(snapshotTestMetadata), func(inbox string) error {
				if requests.Add(1) > 1 {
					return nc.Publish(inbox, nil)
				}
				return nc.PublishMsg(&nats.Msg{Subject: inbox, Header: nats.Header{
					"Status": {tc.status}, "Description": {tc.description},
				}})
			})
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			var out bytes.Buffer
			var metadata []byte
			var refusal *snapshotStatusError
			err := snapshot(ctx, nc, "test", &out, &metadata)
			require.ErrorAs(t, err, &refusal)
			require.Equal(t, tc.status, refusal.status)
			require.Equal(t, tc.description, refusal.description)
			require.EqualValues(t, 1, requests.Load())
			require.Zero(t, out.Len())
		})
	}
}

type snapshotWriteObserver struct {
	io.Writer
	beforeWrite func()
}

func (w snapshotWriteObserver) Write(p []byte) (int, error) {
	w.beforeWrite()
	return w.Writer.Write(p)
}

func TestSnapshotAcknowledgesChunksOnlyAfterWriting(t *testing.T) {
	for _, name := range []string{"success", "writer error"} {
		t.Run(name, func(t *testing.T) {
			nc := protocolServer(t)
			ack, err := nc.SubscribeSync(nc.NewInbox())
			require.NoError(t, err)
			require.NoError(t, nc.Flush())
			serveSnapshotDelivery(t, nc, []byte(snapshotTestMetadata), func(inbox string) error {
				if err := nc.PublishRequest(inbox, ack.Subject, []byte("archive chunk")); err != nil {
					return err
				}
				return nc.Publish(inbox, nil)
			})
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			acks := func() int {
				// An ACK already sent on this connection reaches the subscription before PONG.
				require.NoError(t, nc.FlushWithContext(ctx))
				n, _, err := ack.Pending()
				require.NoError(t, err)
				return n
			}
			var out bytes.Buffer
			var writer io.Writer = &out
			if name == "writer error" {
				writer = brokenWriter{}
			}
			observed := snapshotWriteObserver{Writer: writer, beforeWrite: func() {
				require.Zero(t, acks(), "the server must still be waiting for the chunk's ACK")
			}}
			var metadata []byte
			err = snapshot(ctx, nc, "test", observed, &metadata)
			if name == "writer error" {
				require.EqualError(t, err, "disk full")
				require.Zero(t, acks(), "a failed write must never be acknowledged")
			} else {
				require.NoError(t, err)
				require.Equal(t, "archive chunk", out.String())
				require.Equal(t, 1, acks())
			}
		})
	}
}

func TestBackupAndRestoreReadBackRetryWhenConsumerStateIsUnreachable(t *testing.T) {
	source := restoreTestBroker(t, 1)
	js, err := source.JetStream()
	require.NoError(t, err)
	_, err = js.AddStream(&nats.StreamConfig{Name: "test"})
	require.NoError(t, err)
	_, err = js.Publish("test", []byte("device event"))
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var archive bytes.Buffer
	var metadata []byte
	require.NoError(t, snapshot(ctx, source, "test", &archive, &metadata))
	request, err := readRestoreMetadata(bytes.NewReader(metadata), "test")
	require.NoError(t, err)

	for _, name := range []string{"backup", "restore read-back"} {
		t.Run(name, func(t *testing.T) {
			nc := protocolServer(t)
			var requests atomic.Int32
			serveSnapshotDelivery(t, nc, metadata, func(inbox string) error {
				if requests.Add(1) == 1 {
					if err := nc.Publish(inbox, []byte("discarded archive start")); err != nil {
						return err
					}
					return nc.PublishMsg(&nats.Msg{Subject: inbox, Header: nats.Header{
						"Status": {"500"}, "Description": {"failed to get consumer state for 'test > worker-a'"},
					}})
				}
				if err := nc.Publish(inbox, archive.Bytes()); err != nil {
					return err
				}
				return nc.Publish(inbox, nil)
			})
			if name == "backup" {
				var bundle bytes.Buffer
				require.NoError(t, streamBundle(ctx, nc, "test", &bundle))
				_, err := prepareStreamBundle(ctx, "test", bytes.NewReader(bundle.Bytes()), int64(bundle.Len()))
				require.NoError(t, err)
			} else {
				require.NoError(t, verifyRestoredStream(ctx, nc, "test", request, bytes.NewReader(archive.Bytes())))
			}
			require.EqualValues(t, 2, requests.Load())
		})
	}
}
