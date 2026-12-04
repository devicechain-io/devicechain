// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/stretchr/testify/require"
)

// incarnationReads counts the statements the rig saw that read the incarnation row.
func incarnationReads(rig *resolveRig) int {
	n := 0
	for _, stmt := range rig.statements() {
		if strings.Contains(stmt, "device_token_incarnations") {
			n++
		}
	}
	return n
}

// The second event of a device does not read the incarnation row; the control is the same
// pair of events without the memo, which reads it twice. The memo is wired the way
// WithDeviceGenerationCheck wires it.
func TestTheIncarnationRowIsReadOncePerDeviceNotPerEvent(t *testing.T) {
	for _, memoized := range []bool{true, false} {
		rig := newCountingResolveRig(t, false, nil)
		require.NoError(t, rig.db.WithContext(rig.ctx).AutoMigrate(&model.DeviceTokenIncarnation{}))
		if memoized {
			var iproc InboundEventsProcessor
			WithDeviceGenerationCheck(rig.api.DeviceTokenGeneration, 16, time.Minute)(&iproc)
			rig.rez.deviceGeneration = iproc.deviceGeneration
		} else {
			rig.rez.deviceGeneration = rig.api.EventInDeviceGeneration
		}
		rig.resolve(tempEvent("21"))
		rig.resetCounters()
		rig.resolve(tempEvent("22"))
		if memoized {
			require.Zero(t, incarnationReads(rig), "a warm device must not read its incarnation row again")
		} else {
			require.Equal(t, 1, incarnationReads(rig), "control: the unmemoized check reads it per event")
		}
	}
}

type scriptedGenerations struct {
	answers map[string]model.DeviceGeneration
	reads   int
	err     error
}

func (s *scriptedGenerations) read(_ context.Context, d *model.Device) (model.DeviceGeneration, error) {
	s.reads++
	return s.answers[d.Token], s.err
}

func memoDevice(id uint, token string) *model.Device {
	d := &model.Device{}
	d.ID, d.TenantId, d.Token = id, "acme", token
	return d
}

// A settled answer still answers by the event's admission time: a generation opened at T
// admits after T and refuses before it, from the cache as from the row.
func TestTheMemoKeepsTheOpeningNotTheVerdict(t *testing.T) {
	opened := time.Now()
	reads := &scriptedGenerations{answers: map[string]model.DeviceGeneration{
		"tok": {Settled: true, OpenedAt: &opened},
	}}
	memo := newDeviceGenerationMemo(reads.read, 16, time.Minute)
	device := memoDevice(7, "tok")
	for i := 0; i < 2; i++ {
		ok, err := memo.check(context.Background(), device, opened.Add(time.Second))
		require.NoError(t, err)
		require.True(t, ok)
		ok, err = memo.check(context.Background(), device, opened.Add(-time.Second))
		require.NoError(t, err)
		require.False(t, ok, "an admission before the opening is refused from the cache too")
	}
	require.Equal(t, 1, reads.reads)
}

// Unsettled answers and failures are never kept, and the key separates a device's token and
// its ID, so neither a re-tokened device nor the successor of a token reads another's answer.
func TestTheMemoKeepsOnlySettledAnswersPerTokenAndDevice(t *testing.T) {
	reads := &scriptedGenerations{answers: map[string]model.DeviceGeneration{
		"refused": {Refused: true},
		"open":    {Settled: true},
	}}
	memo := newDeviceGenerationMemo(reads.read, 16, time.Minute)
	ctx, now := context.Background(), time.Now()

	for i := 0; i < 2; i++ {
		ok, err := memo.check(ctx, memoDevice(1, "refused"), now)
		require.NoError(t, err)
		require.False(t, ok)
	}
	require.Equal(t, 2, reads.reads, "a refusal is read every time")

	reads.reads = 0
	_, _ = memo.check(ctx, memoDevice(1, "open"), now)
	_, _ = memo.check(ctx, memoDevice(2, "open"), now)
	require.Equal(t, 2, reads.reads, "another device holding the token is another key")

	reads.reads, reads.err = 0, errors.New("store down")
	_, err := memo.check(ctx, memoDevice(3, "open"), now)
	require.Error(t, err)
	reads.err = nil
	_, err = memo.check(ctx, memoDevice(3, "open"), now)
	require.NoError(t, err)
	require.Equal(t, 2, reads.reads, "a failed read is not kept")
}

// The time to live bounds a kept answer.
func TestTheMemoReadsAgainAfterItsTimeToLive(t *testing.T) {
	reads := &scriptedGenerations{answers: map[string]model.DeviceGeneration{"tok": {Settled: true}}}
	memo := newDeviceGenerationMemo(reads.read, 16, time.Minute)
	clock := time.Now()
	memo.now = func() time.Time { return clock }
	_, _ = memo.check(context.Background(), memoDevice(1, "tok"), clock)
	clock = clock.Add(59 * time.Second)
	_, _ = memo.check(context.Background(), memoDevice(1, "tok"), clock)
	require.Equal(t, 1, reads.reads)
	clock = clock.Add(2 * time.Second)
	_, _ = memo.check(context.Background(), memoDevice(1, "tok"), clock)
	require.Equal(t, 2, reads.reads)
}

// BenchmarkGenerationCheckWarmResolve is a warm resolve with the incarnation check unmemoized
// (one statement per event, as #3542 shipped it) and memoized. sqlstmts/op counts the
// database statements per event; the database is an in-memory SQLite, so the saving here is
// a floor on what a PostgreSQL round trip costs.
func BenchmarkGenerationCheckWarmResolve(b *testing.B) {
	for _, memoized := range []bool{false, true} {
		name := "memo=off"
		if memoized {
			name = "memo=on"
		}
		b.Run(name, func(b *testing.B) {
			rig := newBenchResolveRig(b, 0, nil)
			if err := rig.db.WithContext(rig.ctx).AutoMigrate(&model.DeviceTokenIncarnation{}); err != nil {
				b.Fatal(err)
			}
			if memoized {
				rig.rez.deviceGeneration = newDeviceGenerationMemo(rig.api.DeviceTokenGeneration, 0, 0).check
			} else {
				rig.rez.deviceGeneration = rig.api.EventInDeviceGeneration
			}
			rig.resolve(tempEvent("21"))
			rig.resetCounters()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, _, err := rig.rez.ResolveEvent(rig.ctx, tempEvent("21")); err != nil {
					b.Fatal(err)
				}
			}
			b.StopTimer()
			b.ReportMetric(float64(len(rig.statements()))/float64(b.N), "sqlstmts/op")
		})
	}
}
