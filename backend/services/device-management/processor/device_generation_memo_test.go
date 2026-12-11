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
		if memoized {
			var iproc InboundEventsProcessor
			WithDeviceGenerationCheck(rig.api, 16, time.Minute)(&iproc)
			rig.rez.deviceGeneration = iproc.deviceGeneration
		} else {
			rig.rez.deviceGeneration = withoutScopeVersion(rig.api.EventInDeviceGeneration)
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

func TestResolveRefusesAWithdrawnDeviceWithAWarmGeneration(t *testing.T) {
	for _, scenario := range []string{"eviction lost", "resolver already holds the device"} {
		t.Run(scenario, func(t *testing.T) {
			rig := newCountingResolveRig(t, false, nil)
			db := rig.db.WithContext(rig.ctx)
			var iproc InboundEventsProcessor
			WithDeviceGenerationCheck(rig.api, 16, time.Minute)(&iproc)
			rig.rez.deviceGeneration = iproc.deviceGeneration
			rig.resolve(tempEvent("21"))

			old, err := rig.capi.DevicesByToken(rig.ctx, []string{"dev"})
			require.NoError(t, err)
			require.Len(t, old, 1)
			withdraw := func() {
				require.NoError(t, db.Unscoped().Delete(&model.Device{}, old[0].ID).Error)
				successor := &model.Device{DeviceTypeId: old[0].DeviceTypeId}
				successor.Token = old[0].Token
				mustCreate(t, db, successor, "successor")
				require.NotEqual(t, old[0].ID, successor.ID)
				opened := time.Now().Add(time.Hour)
				require.NoError(t, db.Create(&model.DeviceTokenIncarnation{
					TenantId: old[0].TenantId, Token: old[0].Token, Generation: 1,
					DeviceId: &successor.ID, OpenedAt: &opened,
				}).Error)
			}

			if scenario == "eviction lost" {
				withdraw()
			}
			rig.rez.deviceGeneration = func(ctx context.Context, device *model.Device, admitted time.Time) (bool, string, error) {
				require.Equal(t, old[0].ID, device.ID, "the resolver holds the predecessor")
				if scenario != "eviction lost" {
					withdraw()
					rig.capi.EvictDeviceByToken(ctx, device.Token)
					current, err := rig.capi.DevicesByToken(ctx, []string{device.Token})
					require.NoError(t, err)
					require.Len(t, current, 1)
					require.NotEqual(t, device.ID, current[0].ID, "the lookup eviction succeeded")
				}
				return iproc.deviceGeneration(ctx, device, admitted)
			}
			_, _, err = rig.rez.ResolveEvent(rig.ctx, tempEvent("22"))
			require.ErrorIs(t, err, errStaleDeviceIncarnation)
		})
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

func alwaysCurrent(context.Context, *model.Device) (bool, string, error) {
	return true, "initial", nil
}

func (m *deviceGenerationMemo) checkToken(ctx context.Context, d *model.Device, admitted time.Time) (bool, error) {
	current, _, err := m.check(ctx, d, admitted)
	return current, err
}

func withoutScopeVersion(check func(context.Context, *model.Device, time.Time) (bool, error)) deviceGenerationCheck {
	return func(ctx context.Context, d *model.Device, admitted time.Time) (bool, string, error) {
		current, err := check(ctx, d, admitted)
		return current, "", err
	}
}

// A settled answer still answers by the event's admission time: a generation opened at T
// admits after T and refuses before it, from the cache as from the row.
func TestTheMemoKeepsTheOpeningNotTheVerdict(t *testing.T) {
	opened := time.Now()
	reads := &scriptedGenerations{answers: map[string]model.DeviceGeneration{
		"tok": {Settled: true, OpenedAt: &opened},
	}}
	memo := newDeviceGenerationMemo(reads.read, alwaysCurrent, 16, time.Minute)
	device := memoDevice(7, "tok")
	for i := 0; i < 2; i++ {
		ok, err := memo.checkToken(context.Background(), device, opened.Add(time.Second))
		require.NoError(t, err)
		require.True(t, ok)
		ok, err = memo.checkToken(context.Background(), device, opened.Add(-time.Second))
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
	memo := newDeviceGenerationMemo(reads.read, alwaysCurrent, 16, time.Minute)
	ctx, now := context.Background(), time.Now()

	for i := 0; i < 2; i++ {
		ok, err := memo.checkToken(ctx, memoDevice(1, "refused"), now)
		require.NoError(t, err)
		require.False(t, ok)
	}
	require.Equal(t, 2, reads.reads, "a refusal is read every time")

	reads.reads = 0
	_, _ = memo.checkToken(ctx, memoDevice(1, "open"), now)
	_, _ = memo.checkToken(ctx, memoDevice(2, "open"), now)
	require.Equal(t, 2, reads.reads, "another device holding the token is another key")

	reads.reads, reads.err = 0, errors.New("store down")
	_, err := memo.checkToken(ctx, memoDevice(3, "open"), now)
	require.Error(t, err)
	reads.err = nil
	_, err = memo.checkToken(ctx, memoDevice(3, "open"), now)
	require.NoError(t, err)
	require.Equal(t, 2, reads.reads, "a failed read is not kept")
}

func TestTheMemoSeparatesTenantsAndTokensAndEvictsLocally(t *testing.T) {
	admitted := time.Now()
	older, newer := admitted.Add(-time.Second), admitted.Add(time.Second)
	reads := 0
	read := func(_ context.Context, device *model.Device) (model.DeviceGeneration, error) {
		reads++
		opened := &newer
		if device.TenantId == "acme" && device.Token == "a" {
			opened = &older
		}
		return model.DeviceGeneration{Settled: true, OpenedAt: opened}, nil
	}
	memo := newDeviceGenerationMemo(read, alwaysCurrent, 16, time.Minute)
	first, otherToken, otherTenant := memoDevice(1, "a"), memoDevice(1, "b"), memoDevice(1, "a")
	otherTenant.TenantId = "other"
	check := func(device *model.Device, want bool) {
		t.Helper()
		got, err := memo.checkToken(context.Background(), device, admitted)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	for range 2 {
		check(first, true)
		check(otherToken, false)
		check(otherTenant, false)
	}
	require.Equal(t, 3, reads)

	memo.evict(first.TenantId, first.Token)
	check(first, true)
	check(otherToken, false)
	check(otherTenant, false)
	require.Equal(t, 4, reads, "only the evicted token is reread")
}

// The time to live bounds a kept answer.
func TestTheMemoReadsAgainAfterItsTimeToLive(t *testing.T) {
	reads := &scriptedGenerations{answers: map[string]model.DeviceGeneration{"tok": {Settled: true}}}
	memo := newDeviceGenerationMemo(reads.read, alwaysCurrent, 16, time.Minute)
	clock := time.Now()
	memo.now = func() time.Time { return clock }
	_, _ = memo.checkToken(context.Background(), memoDevice(1, "tok"), clock)
	clock = clock.Add(59 * time.Second)
	_, _ = memo.checkToken(context.Background(), memoDevice(1, "tok"), clock)
	require.Equal(t, 1, reads.reads)
	clock = clock.Add(2 * time.Second)
	_, _ = memo.checkToken(context.Background(), memoDevice(1, "tok"), clock)
	require.Equal(t, 2, reads.reads)
}

// BenchmarkGenerationCheckWarmResolve measures one warm device's events through ONE resolver:
// no generation check; the full incarnation read per event (memo=off); the memo with the
// device's hold on its token read by its own statement per event, as v1.12 shipped it
// (memo=per-event-read); and the memo over the shared reads as wired now (memo=shared-reads).
// With one resolver no two checks ever wait together, so the shared reads cost what the
// per-event read did: one statement per event. That is the point of this arm — nothing is
// kept — and BenchmarkDeviceCurrentReadsPool measures what a pool saves. sqlstmts/op is the
// statements per event; the database is in-memory SQLite, so the time is a floor.
func BenchmarkGenerationCheckWarmResolve(b *testing.B) {
	for _, arm := range []string{"check=none", "memo=off", "memo=per-event-read", "memo=shared-reads"} {
		b.Run(arm, func(b *testing.B) {
			rig := newBenchResolveRig(b, 0, nil)
			switch arm {
			case "check=none":
				rig.rez.deviceGeneration = nil
				rig.ctx = model.WithEventScopeVersion(rig.ctx, "initial")
			case "memo=off":
				rig.rez.deviceGeneration = func(ctx context.Context, device *model.Device, admitted time.Time) (bool, string, error) {
					current, err := rig.api.EventInDeviceGeneration(ctx, device, admitted)
					return current, "initial", err
				}
			case "memo=per-event-read":
				rig.rez.deviceGeneration = newDeviceGenerationMemo(rig.api.DeviceTokenGeneration,
					perEventCurrentRead(rig.api), 0, 0).check
			case "memo=shared-reads":
				var iproc InboundEventsProcessor
				WithDeviceGenerationCheck(rig.api, 0, 0)(&iproc)
				rig.rez.deviceGeneration = iproc.deviceGeneration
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

// perEventCurrentRead is v1.12's check: its own statement for every event.
func perEventCurrentRead(api *model.Api) func(context.Context, *model.Device) (bool, string, error) {
	return func(ctx context.Context, d *model.Device) (bool, string, error) {
		tokens, err := api.CurrentDeviceTokens(ctx, d.TenantId, []uint{d.ID})
		if err != nil {
			return false, "", err
		}
		held, ok := tokens[d.ID]
		return ok && held.Token == d.Token, held.ScopeVersion, nil
	}
}
