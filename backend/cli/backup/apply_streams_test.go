// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/klauspost/compress/s2"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats-server/v2/server/archive"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func TestRestoreStreamsPreflightAndRetry(t *testing.T) {
	const first = "sample_inbound-events"
	const last = "$MQTT_msgs"
	const owner = "io.devicechain.mqtt-fail-closed.owner"
	const from = "io.devicechain.mqtt-fail-closed.from.device-events-capture"
	areas := restoreTestAreas(t)
	p := &RestorePlan{
		instance: "sample", dir: t.TempDir(),
		manifest: &Manifest{Instance: "sample", Tenant: "*", EnabledAreas: areas},
	}
	source := restoreTestBroker(t, 1)
	const inbox = "_INBOX_STREAM_RESTORE"
	permissions, err := StreamRestorePermissions("sample", nil, inbox)
	require.NoError(t, err)
	admin := restoreTestBroker(t, 1, func(opts *server.Options) {
		opts.NoAuthUser = "seed"
		opts.Users = []*server.User{
			{Username: "seed", Password: "seed"},
			{Username: "restore", Password: "restore", Permissions: &server.Permissions{
				Publish:   &server.SubjectPermission{Allow: permissions.Publish.Allow},
				Subscribe: &server.SubjectPermission{Allow: permissions.Subscribe.Allow},
			}},
		}
	})
	target, err := nats.Connect(admin.ConnectedUrl(), nats.UserInfo("restore", "restore"), nats.CustomInboxPrefix(inbox), nats.NoReconnect())
	require.NoError(t, err)
	t.Cleanup(target.Close)
	js, err := source.JetStream()
	require.NoError(t, err)
	live, err := admin.JetStream()
	require.NoError(t, err)
	var lastBytes []byte
	var mqttAtSource CheckpointStream
	var originalID string
	for i, name := range []string{first, last} {
		subject := fmt.Sprintf("input.%d", i)
		cfg := nats.StreamConfig{Name: name, Subjects: []string{subject}}
		if name == last {
			cfg.Metadata = map[string]string{owner: "sample", from: "3"}
		}
		_, err := js.AddStream(&cfg)
		require.NoError(t, err)
		_, err = js.Publish(subject, []byte("checkpoint payload"))
		require.NoError(t, err)
		var buf bytes.Buffer
		require.NoError(t, streamBundle(t.Context(), source, name, &buf))
		p.manifest.Entries = append(p.manifest.Entries, writeStreamEntry(t, p.dir, name, buf.Bytes()))
		lastBytes = buf.Bytes()
		if name == last {
			info, err := js.StreamInfo(last)
			require.NoError(t, err)
			mqttAtSource, err = captureCheckpointStream(t.Context(), js, info)
			require.NoError(t, err)
			originalID = messaging.MqttMessageStoreDedupID("tenant", info.Created, 1)
		}
	}
	fixtureCheckpoint(t, p)
	var journal StreamJournal
	writes := 0
	p.manifest.Checkpoint.Streams[last] = mqttAtSource
	crash := false
	save := func(next StreamJournal) error {
		writes++
		raw, err := json.Marshal(next)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, &journal))
		if crash && next.Streams[first] != "" {
			return fmt.Errorf("interrupted after recording first stream")
		}
		return nil
	}

	plan, err := p.RestoreStreams(t.Context(), target, nil, areas, "broker-generation", journal, nil, fixtureReadPoints)
	require.NoError(t, err)
	require.Len(t, plan, 2)
	require.Equal(t, "create", plan[0].Action)
	_, err = live.StreamInfo(first)
	require.ErrorIs(t, err, nats.ErrStreamNotFound)

	p.manifest.Entries[1] = writeStreamEntry(t, p.dir, last, []byte("invalid archive with a valid digest"))
	_, err = p.RestoreStreams(t.Context(), target, nil, areas, "broker-generation", journal, save, fixtureReadPoints)
	require.ErrorContains(t, err, "preflight stream")
	require.Zero(t, writes)
	_, err = live.StreamInfo(first)
	require.ErrorIs(t, err, nats.ErrStreamNotFound)
	p.manifest.Entries[1] = writeStreamEntry(t, p.dir, last, lastBytes)

	_, err = live.AddStream(&nats.StreamConfig{Name: last})
	require.NoError(t, err)
	_, err = p.RestoreStreams(t.Context(), target, nil, areas, "broker-generation", journal, save, fixtureReadPoints)
	require.ErrorContains(t, err, "without verified restore evidence")
	require.Zero(t, writes)
	_, err = live.StreamInfo(first)
	require.ErrorIs(t, err, nats.ErrStreamNotFound)
	require.NoError(t, live.DeleteStream(last))

	crash = true
	_, err = p.RestoreStreams(t.Context(), target, nil, areas, "broker-generation", journal, save, fixtureReadPoints)
	require.ErrorContains(t, err, "interrupted after recording first stream")
	require.False(t, journal.Complete)
	require.NotEmpty(t, journal.Streams[first])
	_, err = live.StreamInfo(last)
	require.ErrorIs(t, err, nats.ErrStreamNotFound)
	crash = false
	_, err = p.RestoreStreams(t.Context(), target, nil, areas, "other-generation", journal, save, fixtureReadPoints)
	require.ErrorContains(t, err, "different backup or broker generation")

	actions, err := p.RestoreStreams(t.Context(), target, nil, areas, "broker-generation", journal, save, fixtureReadPoints)
	require.NoError(t, err)
	require.Equal(t, "skip", actions[0].Action)
	require.Equal(t, "create", actions[1].Action)
	require.True(t, journal.Complete)
	msg, err := live.GetMsg(last, 1)
	require.NoError(t, err)
	require.Equal(t, "checkpoint payload", string(msg.Data))
	info, err := live.StreamInfo(last)
	require.NoError(t, err)
	require.NotEqual(t, *mqttAtSource.Incarnation, info.Created)
	require.Equal(t, "sample", info.Config.Metadata[owner])
	require.Equal(t, "3", info.Config.Metadata[from])
	epochs, err := messaging.MqttRestoredEpochs(info)
	require.NoError(t, err)
	require.Len(t, epochs, 1)
	require.True(t, epochs[0].Contains(msg.Time, msg.Sequence))
	require.Equal(t, originalID, messaging.MqttMessageStoreDedupID("tenant", epochs[0].Created, msg.Sequence))
	require.NoError(t, live.PurgeStream(first))
	_, err = p.RestoreStreams(t.Context(), target, nil, areas, "broker-generation", journal, save, fixtureReadPoints)
	require.ErrorContains(t, err, "archived messages or sequences differ")
}

func TestRestoreStreamsAllowsMessagesAgedOutSinceBackup(t *testing.T) {
	const name = "sample_device-roster"
	source, target := restoreTestBroker(t, 1), restoreTestBroker(t, 1)
	js, err := source.JetStream()
	require.NoError(t, err)
	_, err = js.AddStream(&nats.StreamConfig{Name: name, MaxAge: streams.StreamMaxAge})
	require.NoError(t, err)
	for _, data := range []string{"aged out during recovery", "still within retention"} {
		_, err = js.Publish(name, []byte(data))
		require.NoError(t, err)
	}
	newer, err := js.GetMsg(name, 2)
	require.NoError(t, err)
	// Model a backup taken two hours before restore, when the oldest
	// message was still inside the platform's seven-day retention window.
	bundle := ageFirstStreamMessage(t, source, name, time.Now().Add(-streams.StreamMaxAge-time.Hour))
	areas := restoreTestAreas(t)
	p := &RestorePlan{instance: "sample", dir: t.TempDir(), manifest: &Manifest{
		Instance: "sample", Tenant: "*", EnabledAreas: areas,
	}}
	p.manifest.Entries = []Entry{writeStreamEntry(t, p.dir, name, bundle)}
	fixtureCheckpoint(t, p)
	var journal StreamJournal
	save := func(next StreamJournal) error {
		journal = next
		return nil
	}

	_, err = p.RestoreStreams(t.Context(), target, nil, areas, "broker-generation", journal, save, fixtureReadPoints)
	require.NoError(t, err)
	require.True(t, journal.Complete)
	live, err := target.JetStream()
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		_, err := live.GetMsg(name, 1)
		return errors.Is(err, nats.ErrMsgNotFound)
	}, 5*time.Second, 20*time.Millisecond)
	got, err := live.GetMsg(name, 2)
	require.NoError(t, err)
	require.Equal(t, newer, got)

	actions, err := p.RestoreStreams(t.Context(), target, nil, areas, "broker-generation", journal, save, fixtureReadPoints)
	require.NoError(t, err)
	require.Equal(t, "skip", actions[0].Action)
	require.NoError(t, live.DeleteMsg(name, 2))
	_, err = p.RestoreStreams(t.Context(), target, nil, areas, "broker-generation", journal, nil, fixtureReadPoints)
	require.ErrorContains(t, err, "archived messages or sequences differ")
}

func ageFirstStreamMessage(t *testing.T, nc *nats.Conn, name string, at time.Time) []byte {
	t.Helper()
	var native, bundle bytes.Buffer
	var metadata []byte
	require.NoError(t, snapshot(t.Context(), nc, name, &native, &metadata))
	z := zip.NewWriter(&bundle)
	entry, err := z.Create("metadata.json")
	require.NoError(t, err)
	_, err = entry.Write(metadata)
	require.NoError(t, err)
	entry, err = z.Create("snapshot.s2")
	require.NoError(t, err)
	compressed := s2.NewWriter(entry)
	writer := archive.NewWriter(compressed)
	reader := archive.NewReader(s2.NewReader(&native))
	for {
		h, err := reader.Next()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		if h.Sequence == 1 {
			h.Timestamp = at.UnixNano()
		}
		require.NoError(t, writer.WriteHeader(h))
		_, err = io.Copy(writer, reader)
		require.NoError(t, err)
	}
	require.NoError(t, writer.Close())
	require.NoError(t, compressed.Close())
	require.NoError(t, z.Close())
	return bundle.Bytes()
}

func TestRestoreStreamsReverifiesLiveStreamAfterJournalSaveFailure(t *testing.T) {
	const name = "sample_inbound-events"
	source, target := restoreTestBroker(t, 3), restoreTestBroker(t, 3)
	js, err := source.JetStream(nats.MaxWait(10 * time.Second))
	require.NoError(t, err)
	_, err = js.AddStream(&nats.StreamConfig{Name: name, Replicas: 3})
	require.NoError(t, err)
	for _, durable := range []string{"worker-a", "worker-b", "worker-c"} {
		_, err = js.AddConsumer(name, &nats.ConsumerConfig{Durable: durable, AckPolicy: nats.AckExplicitPolicy})
		require.NoError(t, err)
	}
	_, err = js.Publish(name, []byte("checkpoint payload"))
	require.NoError(t, err)
	areas := restoreTestAreas(t)
	p := &RestorePlan{instance: "sample", dir: t.TempDir(), manifest: &Manifest{
		Instance: "sample", Tenant: "*", EnabledAreas: areas,
	}}
	var bundle bytes.Buffer
	require.NoError(t, streamBundle(t.Context(), source, name, &bundle))
	p.manifest.Entries = []Entry{writeStreamEntry(t, p.dir, name, bundle.Bytes())}
	fixtureCheckpoint(t, p)
	var journal StreamJournal
	writes := 0
	failVerificationSave := true
	save := func(next StreamJournal) error {
		writes++
		if failVerificationSave && next.Streams[name] != "" {
			return fmt.Errorf("transient journal save failure")
		}
		raw, err := json.Marshal(next)
		require.NoError(t, err)
		var persisted StreamJournal
		require.NoError(t, json.Unmarshal(raw, &persisted))
		journal = persisted
		return nil
	}
	_, err = p.RestoreStreams(t.Context(), target, nil, areas, "broker-generation", journal, save, fixtureReadPoints)
	require.ErrorContains(t, err, "transient journal save failure")
	require.Equal(t, map[string]string{name: ""}, journal.Streams)
	require.False(t, journal.Complete)
	require.Equal(t, 2, writes)
	live, err := target.JetStream(nats.MaxWait(10 * time.Second))
	require.NoError(t, err)
	info, err := live.StreamInfo(name)
	require.NoError(t, err)
	failVerificationSave = false

	actions, err := p.RestoreStreams(t.Context(), target, nil, areas, "broker-generation", journal, nil, fixtureReadPoints)
	require.NoError(t, err)
	require.Equal(t, "skip", actions[0].Action)
	require.Equal(t, map[string]string{name: ""}, journal.Streams)
	require.Equal(t, 2, writes)

	drifted := info.Config
	drifted.Description = "changed after failed save"
	_, err = live.UpdateStream(&drifted)
	require.NoError(t, err)
	_, err = p.RestoreStreams(t.Context(), target, nil, areas, "broker-generation", journal, save, fixtureReadPoints)
	require.ErrorContains(t, err, "restored configuration differs")
	require.Equal(t, 2, writes)
	require.Equal(t, map[string]string{name: ""}, journal.Streams)
	_, err = live.UpdateStream(&info.Config)
	require.NoError(t, err)

	actions, err = p.RestoreStreams(t.Context(), target, nil, areas, "broker-generation", journal, save, fixtureReadPoints)
	require.NoError(t, err)
	require.Equal(t, "skip", actions[0].Action)
	require.Equal(t, streamIncarnation(info), journal.Streams[name])
	require.True(t, journal.Complete)
	require.Equal(t, 4, writes)
}

func TestStreamRestorePermissionsAreScoped(t *testing.T) {
	permissions, err := StreamRestorePermissions("sample", nil, "_INBOX_STREAM_RESTORE")
	require.NoError(t, err)
	require.Equal(t, []string{"_INBOX_STREAM_RESTORE.>"}, permissions.Subscribe.Allow)
	require.Contains(t, permissions.Publish.Allow, "$JS.API.STREAM.RESTORE.sample_inbound-events")
	require.Contains(t, permissions.Publish.Allow, "$JS.API.STREAM.RESTORE.$MQTT_msgs")
	require.Contains(t, permissions.Publish.Allow, "$JS.SNAPSHOT.RESTORE.sample_inbound-events.*")
	require.Contains(t, permissions.Publish.Allow, "$JS.API.STREAM.SNAPSHOT.sample_inbound-events")
	for _, grant := range permissions.Publish.Allow {
		require.NotContains(t, grant, ".other_")
		require.NotContains(t, grant, "$MQTT_sess")
		require.NotContains(t, grant, ".DELETE.")
		require.NotContains(t, grant, ".PURGE.")
		require.NotContains(t, grant, ".RESTORE.>")
		require.NotContains(t, grant, ".RESTORE.*")
	}
}

func restoreTestAreas(t *testing.T) []string {
	t.Helper()
	resolved, err := functionalarea.ResolveAndValidate("default", nil)
	require.NoError(t, err)
	var names []string
	for _, area := range resolved {
		names = append(names, string(area))
	}
	return names
}

func writeStreamEntry(t *testing.T, dir, name string, data []byte) Entry {
	t.Helper()
	path := name + ".zip"
	require.NoError(t, os.WriteFile(filepath.Join(dir, path), data, 0o600))
	sum, size := sha256.Sum256(data), int64(len(data))
	return Entry{Kind: "stream", Name: name, Snapshot: path, SizeBytes: &size, SHA256: hex.EncodeToString(sum[:])}
}

func fixtureReadPoints(context.Context) (RecoveryPoints, error) {
	return fixtureRecoveryPoints(), nil
}
