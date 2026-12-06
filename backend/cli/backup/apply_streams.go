// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/nats-io/nats.go"
)

// StreamJournal is persisted by the held target under the cluster claim.
// Verified entries carry the restored stream's broker-assigned creation time.
// An empty entry means an attempt started and its result is ambiguous.
type StreamJournal struct {
	Checkpoint *CheckpointCut    `json:"checkpoint,omitempty"`
	Set        string            `json:"set"`
	Generation string            `json:"generation"`
	Streams    map[string]string `json:"streams"`
	Complete   bool              `json:"complete"`
}

// StreamRestorePermissions grants native restore and read-back only on names
// from the same platform inventory as the exporter. Listing is account-wide
// so preflight can refuse an unexpected stream.
func StreamRestorePermissions(instance string, shards *config.NatsShardGroupsConfiguration, inbox string) (natsauth.Permissions, error) {
	layout, err := recordShards(shards)
	if err != nil {
		return natsauth.Permissions{}, err
	}
	publish := []string{"$JS.API.STREAM.NAMES"}
	for _, t := range inventory(layout) {
		kind, name := t.resource(instance)
		if kind != "stream" || !preserved(t.item) {
			continue
		}
		if !restoreSubjectToken(name) {
			return natsauth.Permissions{}, fmt.Errorf("invalid restore stream name %q", name)
		}
		publish = append(publish,
			"$JS.API.STREAM.INFO."+name, "$JS.API.STREAM.RESTORE."+name,
			"$JS.API.STREAM.SNAPSHOT."+name, "$JS.API.CONSUMER.INFO."+name+".*",
			"$JS.SNAPSHOT.RESTORE."+name+".*", "$JS.SNAPSHOT.ACK."+name+".>")
	}
	slices.Sort(publish)
	return natsauth.Permissions{
		Publish:   &natsauth.Rules{Allow: publish},
		Subscribe: &natsauth.Rules{Allow: []string{inbox + ".>"}},
	}, nil
}

// RestoreStreams preflights the complete input and target before the first
// restore request. A nil save function selects the read-only plan.
// A retry rechecks archive evidence for each journaled live stream and
// requires the recorded incarnation whenever one was confirmed.
// Workload release requires independent database and tenant-erasure evidence.
func (p *RestorePlan) RestoreStreams(ctx context.Context, nc *nats.Conn, shards *config.NatsShardGroupsConfiguration, areas []string,
	generation string, journal StreamJournal, save func(StreamJournal) error, read func(context.Context) (RecoveryPoints, error)) ([]Action, error) {
	if p == nil || p.manifest == nil || p.manifest.Instance != p.instance || p.manifest.Tenant != "*" || generation == "" {
		return nil, fmt.Errorf("verified original instance and held broker generation required")
	}
	if err := p.checkStreamCheckpoint(ctx, save != nil, read); err != nil {
		return nil, err
	}
	if err := validateAreas(areas); err != nil {
		return nil, err
	}
	if !slices.Equal(canonicalAreas(p.manifest.EnabledAreas), canonicalAreas(areas)) {
		return nil, fmt.Errorf("backup enabled areas do not match the held instance")
	}
	layout, err := recordShards(shards)
	if err != nil {
		return nil, err
	}
	if !p.manifest.ShardGroups.equal(layout) {
		return nil, fmt.Errorf("backup shard groups do not match the held instance")
	}
	raw, err := json.Marshal(p.manifest)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	set := hex.EncodeToString(sum[:])
	if journal.Set == "" && journal.Generation == "" && len(journal.Streams) == 0 && !journal.Complete {
		journal = StreamJournal{Set: set, Generation: generation, Streams: map[string]string{}}
	}
	if journal.Set != set || journal.Generation != generation || journal.Streams == nil {
		return nil, fmt.Errorf("stream restore journal belongs to a different backup or broker generation")
	}
	if cp := p.manifest.Checkpoint; cp != nil {
		journal.Checkpoint = &cp.CheckpointCut
	}

	root, err := os.OpenRoot(p.dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	archives := make(map[string]preparedStreamBundle)
	for _, e := range p.manifest.Entries {
		if e.Kind != "stream" {
			continue
		}
		if !restoreSubjectToken(e.Name) {
			return nil, fmt.Errorf("invalid restore stream name %q", e.Name)
		}
		f, err := root.Open(e.Snapshot)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		if err := verifySnapshot(f, e); err != nil {
			return nil, fmt.Errorf("preflight stream %q: %w", e.Name, err)
		}
		archive, err := prepareStreamBundle(ctx, e.Name, f, *e.SizeBytes)
		if err != nil {
			return nil, fmt.Errorf("preflight stream %q: %w", e.Name, err)
		}
		if cp := p.manifest.Checkpoint; cp != nil {
			if err := archive.bindCheckpoint(ctx, e.Name, cp.Streams[e.Name]); err != nil {
				return nil, err
			}
		}
		archives[e.Name] = archive
	}
	if len(archives) == 0 {
		return nil, fmt.Errorf("backup contains no streams")
	}
	for name, incarnation := range journal.Streams {
		if _, ok := archives[name]; !ok || journal.Complete && incarnation == "" {
			return nil, fmt.Errorf("invalid stream restore journal entry %q", name)
		}
	}
	if journal.Complete && len(journal.Streams) != len(archives) {
		return nil, fmt.Errorf("invalid completed stream restore journal")
	}

	js, err := nc.JetStream()
	if err != nil {
		return nil, err
	}
	live, err := listStreamNames(ctx, nc)
	if err != nil {
		return nil, err
	}
	liveNames := make(map[string]struct{}, len(live))
	for _, name := range live {
		if _, attempted := journal.Streams[name]; !attempted {
			return nil, fmt.Errorf("held broker contains stream %q without verified restore evidence", name)
		}
		liveNames[name] = struct{}{}
	}
	var actions []Action
	promotions := make(map[string]string)
	for _, e := range p.manifest.Entries {
		archive, ok := archives[e.Name]
		if e.Kind != "stream" || !ok {
			continue
		}
		action := Action{Kind: "stream", Name: e.Name, Action: "create"}
		incarnation := journal.Streams[e.Name]
		if _, exists := liveNames[e.Name]; exists || incarnation != "" {
			info, err := js.StreamInfo(e.Name, nats.Context(ctx))
			if err != nil {
				return nil, fmt.Errorf("verify journaled stream %q: %w", e.Name, err)
			}
			if info.Created.IsZero() {
				return nil, fmt.Errorf("journaled stream %q has no incarnation", e.Name)
			}
			if incarnation != "" && streamIncarnation(info) != incarnation {
				return nil, fmt.Errorf("journaled stream %q has a different incarnation", e.Name)
			}
			if err := archive.verify(ctx, nc, e.Name); err != nil {
				return nil, err
			}
			action.Action, action.Reason = "skip", "verified against the journal and backup"
			if incarnation == "" {
				promotions[e.Name] = streamIncarnation(info)
				action.Reason = "verified against the backup after an interrupted restore"
			}
		}
		actions = append(actions, action)
	}
	if save == nil {
		return actions, nil
	}
	journal.Streams = maps.Clone(journal.Streams)
	if len(promotions) != 0 {
		maps.Copy(journal.Streams, promotions)
		if err := save(journal); err != nil {
			return nil, err
		}
	}
	for _, action := range actions {
		if action.Action == "skip" {
			continue
		}
		journal.Streams[action.Name] = ""
		if err := save(journal); err != nil {
			return nil, err
		}
		if err := archives[action.Name].restore(ctx, nc, action.Name); err != nil {
			return nil, err
		}
		info, err := js.StreamInfo(action.Name, nats.Context(ctx))
		if err != nil {
			return nil, err
		}
		if info.Created.IsZero() {
			return nil, fmt.Errorf("restored stream %q has no incarnation", action.Name)
		}
		journal.Streams[action.Name] = streamIncarnation(info)
		if err := save(journal); err != nil {
			return nil, err
		}
	}
	journal.Complete = true
	return actions, save(journal)
}

func canonicalAreas(areas []string) []string {
	names := slices.Clone(areas)
	slices.Sort(names)
	return names
}

func streamIncarnation(info *nats.StreamInfo) string {
	return info.Created.UTC().Format(time.RFC3339Nano)
}

func listStreamNames(ctx context.Context, nc *nats.Conn) ([]string, error) {
	var names []string
	for {
		body := fmt.Appendf(nil, `{"offset":%d}`, len(names))
		msg, err := requestRestore(ctx, nc, "$JS.API.STREAM.NAMES", body)
		if err != nil {
			return nil, err
		}
		var reply struct {
			Error   *nats.APIError `json:"error"`
			Total   *int           `json:"total"`
			Offset  int            `json:"offset"`
			Streams []string       `json:"streams"`
		}
		if err := json.Unmarshal(msg.Data, &reply); err != nil {
			return nil, err
		}
		if reply.Error != nil {
			return nil, reply.Error
		}
		if reply.Total == nil || reply.Offset != len(names) || *reply.Total < len(names)+len(reply.Streams) {
			return nil, fmt.Errorf("invalid held broker stream inventory")
		}
		names = append(names, reply.Streams...)
		if len(names) == *reply.Total {
			return names, nil
		}
		if len(reply.Streams) == 0 {
			return nil, fmt.Errorf("incomplete held broker stream inventory")
		}
	}
}
