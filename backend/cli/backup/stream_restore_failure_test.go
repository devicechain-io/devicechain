// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/klauspost/compress/s2"
	"github.com/nats-io/nats-server/v2/server/archive"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func TestNativeStreamRestoreRejectsExpired(t *testing.T) {
	source, target := restoreTestBroker(t, 1), restoreTestBroker(t, 1)
	js, err := source.JetStream()
	require.NoError(t, err)
	restored, err := target.JetStream()
	require.NoError(t, err)
	for _, tc := range []string{"max age", "message TTL"} {
		t.Run(tc, func(t *testing.T) {
			config := &nats.StreamConfig{Name: "aging", AllowMsgTTL: true}
			msg := nats.NewMsg("aging")
			msg.Data = []byte("expired payload")
			if tc == "max age" {
				config.MaxAge = time.Second
			} else {
				msg.Header.Set("Nats-TTL", "1s")
			}
			_, err := js.AddStream(config)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, js.DeleteStream("aging")) })
			_, err = js.PublishMsg(msg)
			require.NoError(t, err)
			var bundle bytes.Buffer
			require.NoError(t, streamBundle(t.Context(), source, "aging", &bundle))
			require.Eventually(t, func() bool {
				info, err := js.StreamInfo("aging")
				return err == nil && info.State.Msgs == 0
			}, 5*time.Second, 20*time.Millisecond)
			err = restoreStreamBundle(t.Context(), target, "aging", bytes.NewReader(bundle.Bytes()), int64(bundle.Len()), nil)
			require.ErrorContains(t, err, "1 archived message(s) expired")
			_, err = restored.StreamInfo("aging")
			require.ErrorIs(t, err, nats.ErrStreamNotFound)
		})
	}
}

func TestNativeStreamRestoreRejectsCheckpointAheadOfEitherDatabase(t *testing.T) {
	for _, tc := range []struct {
		name string
		cut  string
	}{
		{"relational", `{"stream_checkpoint_at":"2026-12-04T12:00:01Z","rdb_recovery_at":"2026-12-04T12:00:00Z","tsdb_recovery_at":"2026-12-04T12:00:02Z"}`},
		{"timescale", `{"stream_checkpoint_at":"2026-12-04T12:00:01Z","rdb_recovery_at":"2026-12-04T12:00:02Z","tsdb_recovery_at":"2026-12-04T12:00:00Z"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var cut streamRecoveryCut
			require.NoError(t, json.Unmarshal([]byte(tc.cut), &cut))
			err := restoreStreamBundle(t.Context(), nil, "events", bytes.NewReader(nil), 0, &cut)
			require.ErrorContains(t, err, "stream checkpoint is newer than the "+tc.name+" recovery point")
		})
	}
}

func TestNativeStreamRestoreRequiresAcknowledgementsAndReadBack(t *testing.T) {
	source := restoreTestBroker(t, 1)
	js, err := source.JetStream()
	require.NoError(t, err)
	_, err = js.AddStream(&nats.StreamConfig{Name: "events"})
	require.NoError(t, err)
	_, err = js.Publish("events", []byte("data"))
	require.NoError(t, err)
	var bundle bytes.Buffer
	require.NoError(t, streamBundle(t.Context(), source, "events", &bundle))
	for _, tc := range []struct {
		name, want string
		wantEOF    int32
	}{
		{"interrupted chunk", "restore chunk", 0},
		{"rejected chunk", "chunk rejected", 0},
		{"rejected completion", "completion rejected", 1},
		{"empty completion", "invalid restore completion", 1},
		{"no read-back", "read back", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := protocolServer(t)
			var eof atomic.Int32
			const deliver = "$JS.SNAPSHOT.RESTORE.events.test"
			_, err := target.Subscribe("$JS.API.STREAM.RESTORE.events", func(msg *nats.Msg) {
				msg.Respond([]byte(`{"type":"io.nats.jetstream.api.v1.stream_restore_response","deliver_subject":"` + deliver + `"}`))
			})
			require.NoError(t, err)
			_, err = target.Subscribe(deliver, func(msg *nats.Msg) {
				if len(msg.Data) != 0 {
					switch tc.name {
					case "interrupted chunk":
						return
					case "rejected chunk":
						msg.Respond([]byte(`{"error":{"code":500,"description":"chunk rejected"}}`))
					default:
						msg.Respond(nil)
					}
					return
				}
				eof.Add(1)
				switch tc.name {
				case "rejected completion":
					msg.Respond([]byte(`{"error":{"code":500,"description":"completion rejected"}}`))
				case "empty completion":
					msg.Respond(nil)
				default:
					msg.Respond([]byte(`{"type":"io.nats.jetstream.api.v1.stream_create_response","config":{"name":"events"},"state":{}}`))
				}
			})
			require.NoError(t, err)
			_, err = target.Subscribe("$JS.API.STREAM.SNAPSHOT.events", func(msg *nats.Msg) {
				msg.Respond([]byte(`{"error":{"description":"restore is not visible"}}`))
			})
			require.NoError(t, err)
			require.NoError(t, target.Flush())
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			err = restoreStreamBundle(ctx, target, "events", bytes.NewReader(bundle.Bytes()), int64(bundle.Len()), nil)
			require.ErrorContains(t, err, tc.want)
			require.Equal(t, tc.wantEOF, eof.Load(), "an interrupted upload must leave the transfer open for the server timeout")
		})
	}
}

func TestNativeStreamReadBackRejectsDifferences(t *testing.T) {
	makeArchive := func(t *testing.T, tc string) []byte {
		t.Helper()
		var out bytes.Buffer
		encoder := s2.NewWriter(&out)
		records := archive.NewWriter(encoder)
		write := func(name string, seq uint64, body string) {
			t.Helper()
			require.NoError(t, records.WriteHeader(&archive.Header{
				Name: name, Sequence: seq, PayloadSize: int64(len(body)),
			}))
			if body != "" {
				_, err := records.Write([]byte(body))
				require.NoError(t, err)
			}
		}
		write("state.json", 0, `{"first_seq":1,"last_seq":3,"messages":2,"consumer_count":1}`)
		consumer := `{"config":{"durable_name":"worker"},"state":{"ack_floor":{"stream_seq":1}}}`
		if tc == "durable ack floor" {
			consumer = `{"config":{"durable_name":"worker"},"state":{"ack_floor":{"stream_seq":0}}}`
		}
		write("consumers/worker", 0, consumer)
		write("events", 1, "payload")
		switch tc {
		case "same-size payload":
			write("events", 3, "PAYLOAD")
		case "sequence gap":
			write("events", 2, "payload")
		default:
			write("events", 3, "payload")
		}
		write("", 0, "")
		require.NoError(t, records.Close())
		require.NoError(t, encoder.Close())
		return out.Bytes()
	}
	sourceMetadata := []byte(`{"config":{"name":"events","subjects":["events"]},"state":{"first_seq":1,"last_seq":3,"messages":2}}`)
	request, err := readRestoreMetadata(bytes.NewReader(sourceMetadata), "events")
	require.NoError(t, err)
	want, err := readStreamArchive(t.Context(), bytes.NewReader(makeArchive(t, "matching")), 0)
	require.NoError(t, err)
	for _, tc := range []struct {
		name, wantError string
	}{
		{"matching", ""},
		{"stream configuration", "restored configuration differs"},
		{"same-size payload", "archived messages or sequences differ"},
		{"sequence gap", "archived messages or sequences differ"},
		{"durable ack floor", "restored consumer configuration or progress differs"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := protocolServer(t)
			metadata := sourceMetadata
			if tc.name == "stream configuration" {
				metadata = []byte(`{"config":{"name":"events","subjects":["other"]},"state":{"first_seq":1,"last_seq":3,"messages":2}}`)
			}
			native := makeArchive(t, tc.name)
			_, err := target.Subscribe("$JS.API.STREAM.SNAPSHOT.events", func(msg *nats.Msg) {
				var req struct {
					Deliver string `json:"deliver_subject"`
				}
				if err := json.Unmarshal(msg.Data, &req); err != nil {
					t.Error(err)
					return
				}
				msg.Respond(metadata)
				target.Publish(req.Deliver, native)
				target.Publish(req.Deliver, nil)
			})
			require.NoError(t, err)
			require.NoError(t, target.Flush())
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			err = verifyRestoredStream(ctx, target, "events", request, want)
			if tc.wantError == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.wantError)
			}
		})
	}
}
