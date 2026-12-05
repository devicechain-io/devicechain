// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func TestRestoreStreamsPreflightAndRetry(t *testing.T) {
	const first = "sample_inbound-events"
	const last = "$MQTT_msgs"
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
	for i, name := range []string{first, last} {
		subject := fmt.Sprintf("input.%d", i)
		_, err := js.AddStream(&nats.StreamConfig{Name: name, Subjects: []string{subject}})
		require.NoError(t, err)
		_, err = js.Publish(subject, []byte("checkpoint payload"))
		require.NoError(t, err)
		var buf bytes.Buffer
		require.NoError(t, streamBundle(t.Context(), source, name, &buf))
		p.manifest.Entries = append(p.manifest.Entries, writeStreamEntry(t, p.dir, name, buf.Bytes()))
		lastBytes = buf.Bytes()
	}
	var journal StreamJournal
	writes := 0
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

	plan, err := p.RestoreStreams(t.Context(), target, nil, areas, "broker-generation", journal, nil)
	require.NoError(t, err)
	require.Len(t, plan, 2)
	require.Equal(t, "create", plan[0].Action)
	_, err = live.StreamInfo(first)
	require.ErrorIs(t, err, nats.ErrStreamNotFound)

	p.manifest.Entries[1] = writeStreamEntry(t, p.dir, last, []byte("invalid archive with a valid digest"))
	_, err = p.RestoreStreams(t.Context(), target, nil, areas, "broker-generation", journal, save)
	require.ErrorContains(t, err, "preflight stream")
	require.Zero(t, writes)
	_, err = live.StreamInfo(first)
	require.ErrorIs(t, err, nats.ErrStreamNotFound)
	p.manifest.Entries[1] = writeStreamEntry(t, p.dir, last, lastBytes)

	_, err = live.AddStream(&nats.StreamConfig{Name: last})
	require.NoError(t, err)
	_, err = p.RestoreStreams(t.Context(), target, nil, areas, "broker-generation", journal, save)
	require.ErrorContains(t, err, "without verified restore evidence")
	require.Zero(t, writes)
	_, err = live.StreamInfo(first)
	require.ErrorIs(t, err, nats.ErrStreamNotFound)
	require.NoError(t, live.DeleteStream(last))

	crash = true
	_, err = p.RestoreStreams(t.Context(), target, nil, areas, "broker-generation", journal, save)
	require.ErrorContains(t, err, "interrupted after recording first stream")
	require.False(t, journal.Complete)
	require.NotEmpty(t, journal.Streams[first])
	_, err = live.StreamInfo(last)
	require.ErrorIs(t, err, nats.ErrStreamNotFound)
	crash = false
	_, err = p.RestoreStreams(t.Context(), target, nil, areas, "other-generation", journal, save)
	require.ErrorContains(t, err, "different backup or broker generation")

	actions, err := p.RestoreStreams(t.Context(), target, nil, areas, "broker-generation", journal, save)
	require.NoError(t, err)
	require.Equal(t, "skip", actions[0].Action)
	require.Equal(t, "create", actions[1].Action)
	require.True(t, journal.Complete)
	msg, err := live.GetMsg(last, 1)
	require.NoError(t, err)
	require.Equal(t, "checkpoint payload", string(msg.Data))
	require.NoError(t, live.PurgeStream(first))
	_, err = p.RestoreStreams(t.Context(), target, nil, areas, "broker-generation", journal, save)
	require.ErrorContains(t, err, "archived messages or sequences differ")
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
