// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"crypto/sha256"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/stretchr/testify/require"
)

func TestReplayReplyRequiresDedicatedInbox(t *testing.T) {
	prefix := InboxPrefix(config.NatsReplayRequester)
	require.True(t, ReplayReply(prefix+".random.token"))
	for _, reply := range []string{"inst.foreign.resolved-events", prefix, prefix + "suffix.token",
		prefix + ".*", prefix + ".>", prefix + "..token"} {
		require.False(t, ReplayReply(reply), reply)
	}
}

func TestReplayCapabilityBindsStoredArchiveAndVerifiedTenant(t *testing.T) {
	at := time.Now().UTC()
	record := StoredMessage{Sequence: 24, Time: at, Value: []byte("retained-record")}
	ref := ReplayArchiveRef{Sequence: 24, TimeNanos: at.UnixNano(), Digest: sha256.Sum256(record.Value),
		Mode: "resolve", ExpiresNanos: at.Add(time.Second).UnixNano()}
	capability := SignReplayCapability(ref, "tenant-a", "replay-key")
	require.True(t, capability.Valid(record, "tenant-a", "replay-key", at))
	require.False(t, capability.Valid(record, "tenant-b", "replay-key", at))
	require.False(t, capability.Valid(record, "tenant-a", "foreign-key", at))
	require.False(t, capability.Valid(record, "tenant-a", "replay-key", at.Add(2*time.Second)))
	changed := record
	changed.Value = []byte("other-record")
	require.False(t, capability.Valid(changed, "tenant-a", "replay-key", at))
	changed = record
	changed.Sequence++
	require.False(t, capability.Valid(changed, "tenant-a", "replay-key", at))
	changed = record
	changed.Time = changed.Time.Add(time.Nanosecond)
	require.False(t, capability.Valid(changed, "tenant-a", "replay-key", at))
}

func TestRecoverySourceSurvivesAnEnvelopeSplitAndNamesItsGeneration(t *testing.T) {
	gen := time.Unix(100, 0)
	original := Message{StreamSeq: 5, StreamGeneration: gen, member: &memberInfo{index: 7}}
	source := ReplaySource(original, streams.InboundEvents)
	copy := Message{StreamSeq: 15, StreamGeneration: gen.Add(time.Second), Headers: map[string]string{
		HeaderRetry: RetryHeader(5, 7, 2), HeaderReplaySource: source,
	}}
	ApplyRetryHeader(&copy)
	require.Equal(t, source, ReplaySource(copy, streams.InboundEvents))
	require.Empty(t, ReplaySource(copy, streams.IntegrationUplinks))
	delete(copy.Headers, HeaderReplaySource)
	require.Empty(t, ReplaySource(copy, streams.InboundEvents))
	original.StreamGeneration = gen.Add(time.Second)
	require.NotEqual(t, source, ReplaySource(original, streams.InboundEvents))
}

func TestRecoveryBatchSurvivesTemporaryMetadataFailure(t *testing.T) {
	generation := time.Unix(13, 0)
	for _, observed := range []time.Time{generation, generation.Add(time.Second)} {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		calls, progress := 0, 0
		ok := confirmRecoveryGeneration(ctx, generation, func(context.Context) (time.Time, error) {
			calls++
			if calls == 1 {
				return time.Time{}, context.DeadlineExceeded
			}
			return observed, nil
		}, func() { progress++ })
		cancel()
		require.Equal(t, observed == generation, ok)
		require.Equal(t, 2, calls)
		require.Equal(t, 1, progress, "the fetched batch keeps its delivery while metadata recovers")
	}
}
