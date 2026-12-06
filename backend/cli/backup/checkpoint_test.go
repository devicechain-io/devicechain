// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/durability"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func fixtureRecoveryPoints() RecoveryPoints {
	cut := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	return RecoveryPoints{
		Relational: DatabasePoint{Archive: "dc-rdb", Destination: "s3://rdb/", At: cut},
		EventStore: DatabasePoint{Archive: "dc-tsdb-sample", Destination: "s3://tsdb/", At: cut},
	}
}

func fixtureCheckpoint(t *testing.T, p *RestorePlan) {
	t.Helper()
	points := fixtureRecoveryPoints()
	cp := &Checkpoint{CheckpointCut: CheckpointCut{ID: "fixture-cut", At: points.Relational.At, Databases: points}, Streams: map[string]CheckpointStream{}}
	cp.Databases.Relational.WALThrough = "000000010000000000000002"
	cp.Databases.EventStore.WALThrough = "000000010000000000000003"
	for _, e := range p.manifest.Entries {
		if e.Kind != "stream" {
			continue
		}
		f, err := os.Open(filepath.Join(p.dir, e.Snapshot))
		require.NoError(t, err)
		archive, err := prepareStreamBundle(t.Context(), e.Name, f, *e.SizeBytes)
		require.NoError(t, err)
		require.NoError(t, f.Close())
		cp.Streams[e.Name], err = archive.checkpointStream(e.Name)
		require.NoError(t, err)
	}
	p.manifest.Checkpoint = cp
	var err error
	cp.SetDigest, err = p.manifest.payloadDigest()
	require.NoError(t, err)
}

func TestRestoreStreamsChecksBothRecoveredCutoffsBeforeRequest(t *testing.T) {
	const name = "sample_inbound-events"
	areas := restoreTestAreas(t)
	p := &RestorePlan{instance: "sample", dir: t.TempDir(), manifest: &Manifest{
		Instance: "sample", Tenant: "*", EnabledAreas: areas,
	}}
	source, target := restoreTestBroker(t, 1), restoreTestBroker(t, 1)
	js, err := source.JetStream()
	require.NoError(t, err)
	_, err = js.AddStream(&nats.StreamConfig{Name: name})
	require.NoError(t, err)
	var buf bytes.Buffer
	require.NoError(t, streamBundle(t.Context(), source, name, &buf))
	p.manifest.Entries = []Entry{writeStreamEntry(t, p.dir, name, buf.Bytes())}

	save := func(StreamJournal) error { return nil }
	read := func(points RecoveryPoints) func(context.Context) (RecoveryPoints, error) {
		return func(context.Context) (RecoveryPoints, error) { return points, nil }
	}
	aligned := fixtureRecoveryPoints()
	_, err = p.RestoreStreams(t.Context(), target, nil, areas, "broker", StreamJournal{}, save, read(aligned))
	require.ErrorContains(t, err, "stream evidence missing")
	fixtureCheckpoint(t, p)
	live, err := target.JetStream()
	require.NoError(t, err)
	requests, err := target.SubscribeSync("$JS.API.STREAM.RESTORE." + name)
	require.NoError(t, err)
	require.NoError(t, target.Flush())
	for _, store := range []string{"dc-rdb", "dc-tsdb"} {
		for _, delta := range []time.Duration{-time.Second, time.Second} {
			drift := aligned
			point := &drift.Relational
			if store == "dc-tsdb" {
				point = &drift.EventStore
			}
			point.At = point.At.Add(delta)
			_, err := p.RestoreStreams(t.Context(), target, nil, areas, "broker", StreamJournal{}, save, read(drift))
			require.ErrorContains(t, err, "checkpoint cutoff mismatch")
			require.ErrorContains(t, err, store)
			require.ErrorContains(t, err, aligned.Relational.At.Format(time.RFC3339Nano))
			require.ErrorContains(t, err, point.At.Format(time.RFC3339Nano))
			_, err = live.StreamInfo(name)
			require.ErrorIs(t, err, nats.ErrStreamNotFound)
			pending, _, err := requests.Pending()
			require.NoError(t, err)
			require.Zero(t, pending)
		}
	}
	_, err = p.RestoreStreams(t.Context(), target, nil, areas, "broker", StreamJournal{}, nil, read(aligned))
	require.NoError(t, err)
	_, err = p.RestoreStreams(t.Context(), target, nil, areas, "broker", StreamJournal{}, save, read(aligned))
	require.NoError(t, err)
	_, err = live.StreamInfo(name)
	require.NoError(t, err)
}

func TestInspectCheckpointManifestCompatibility(t *testing.T) {
	p := &RestorePlan{instance: "sample", dir: t.TempDir(), manifest: &Manifest{
		Version: 1, Instance: "sample", Tenant: "*",
	}}
	const fixture = "fixture"
	entry := writeStreamEntry(t, p.dir, fixture, []byte("fixture snapshot"))
	entry.Class = durability.BackupCheckpoint
	p.manifest.Entries = []Entry{entry}
	path := filepath.Join(p.dir, "manifest.json")
	old := fmt.Appendf(nil, `{"version":1,"instance":"sample","tenant":"*","entries":[
		{"kind":"stream","name":"fixture","backup_class":%q,"snapshot":"fixture.zip","size_bytes":16,"sha256":%q}]}`,
		entry.Class, entry.SHA256)
	require.NoError(t, os.WriteFile(path, old, 0o600))
	m, err := Inspect(p.dir)
	require.NoError(t, err)
	require.Nil(t, m.Checkpoint)

	cp := &Checkpoint{CheckpointCut: CheckpointCut{ID: "fixture-cut", At: fixtureRecoveryPoints().Relational.At,
		Databases: fixtureRecoveryPoints()}, Streams: map[string]CheckpointStream{fixture: {}}}
	cp.Databases.Relational.WALThrough = "000000010000000000000002"
	cp.Databases.EventStore.WALThrough = "000000010000000000000003"
	require.NoError(t, writeCheckpoint(p.dir, p.manifest, cp))
	raw, err := json.Marshal(p.manifest)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, raw, 0o600))
	// Freeze the v1.12 manifest's strict decoder shape for this unsharded fixture.
	var legacy struct {
		Version  int     `json:"version"`
		Instance string  `json:"instance"`
		Tenant   string  `json:"tenant"`
		Entries  []Entry `json:"entries"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	require.NoError(t, dec.Decode(&legacy))
	root, err := os.OpenRoot(p.dir)
	require.NoError(t, err)
	defer root.Close()
	for _, e := range legacy.Entries {
		require.NoError(t, verify(root, e))
	}
	m, err = Inspect(p.dir)
	require.NoError(t, err)
	require.Equal(t, cp, m.Checkpoint)
}

func TestCreateCheckpointRequiresWALFromBothStores(t *testing.T) {
	seed, nc := fixture(t)
	dir := t.TempDir()
	points := fixtureRecoveryPoints()
	points.Relational.WALThrough = "000000010000000000000002"
	points.EventStore.WALThrough = "000000010000000000000003"
	export, areas := blobFixture(t), restoreTestAreas(t)
	begin := func(points RecoveryPoints) func(context.Context) (CheckpointCut, func(context.Context) error, error) {
		return func(context.Context) (CheckpointCut, func(context.Context) error, error) {
			return CheckpointCut{ID: "fixture-cut", At: points.Relational.At, Databases: points},
				func(context.Context) error { return nil }, nil
		}
	}
	positive := filepath.Join(dir, "positive")
	checkpoint, evidenceErr, err := CreateCheckpoint(t.Context(), nc, "sample", positive, export, nil, areas, begin(points))
	require.NoError(t, err)
	require.NoError(t, evidenceErr)
	require.NotNil(t, checkpoint)
	verified, err := PrepareRestore(positive, "sample", false)
	require.NoError(t, err)
	require.Equal(t, checkpoint, verified.manifest.Checkpoint)
	for _, store := range []string{"rdb", "tsdb"} {
		negative := filepath.Join(dir, store)
		missing := points
		if store == "rdb" {
			missing.Relational.WALThrough = ""
		} else {
			missing.EventStore.WALThrough = ""
		}
		checkpoint, evidenceErr, err := CreateCheckpoint(t.Context(), nc, "sample", negative, export, nil, areas, begin(missing))
		require.NoError(t, err)
		require.ErrorContains(t, evidenceErr, "verified WAL")
		require.Nil(t, checkpoint)
		uncoordinated, err := Inspect(negative)
		require.NoError(t, err)
		require.Nil(t, uncoordinated.Checkpoint)
	}
	js, err := seed.JetStream()
	require.NoError(t, err)
	drifted := filepath.Join(dir, "broker-drift")
	checkpoint, evidenceErr, err = CreateCheckpoint(t.Context(), nc, "sample", drifted, export, nil, areas,
		func(ctx context.Context) (CheckpointCut, func(context.Context) error, error) {
			_, err := js.Publish("seed.sample_inbound-events", []byte("post-observation"))
			require.NoError(t, err)
			return begin(points)(ctx)
		})
	require.NoError(t, err)
	require.ErrorContains(t, evidenceErr, "changed during the checkpoint")
	require.Nil(t, checkpoint)
}
