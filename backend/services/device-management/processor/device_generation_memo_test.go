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
			WithDeviceGenerationCheck(rig.api, 16, time.Minute)(&iproc)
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

func TestResolveRefusesAWithdrawnDeviceWithAWarmGeneration(t *testing.T) {
	// An eviction that is lost altogether is TestADeviceByTokenEvictionRefusesTheWithdrawnDeviceInsideTheWindow's
	// window, which TestTheCurrentWindowIsShorterThanTheTokenQuarantine keeps shorter than any reuse.
	for _, scenario := range []string{"resolver already holds the device"} {
		t.Run(scenario, func(t *testing.T) {
			rig := newCountingResolveRig(t, false, nil)
			db := rig.db.WithContext(rig.ctx)
			require.NoError(t, db.AutoMigrate(&model.DeviceTokenIncarnation{}))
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

			rig.rez.deviceGeneration = func(ctx context.Context, device *model.Device, admitted time.Time) (bool, error) {
				require.Equal(t, old[0].ID, device.ID, "the resolver holds the predecessor")
				withdraw()
				rig.capi.EvictDeviceByToken(ctx, device.Token)
				current, err := rig.capi.DevicesByToken(ctx, []string{device.Token})
				require.NoError(t, err)
				require.Len(t, current, 1)
				require.NotEqual(t, device.ID, current[0].ID, "the lookup eviction succeeded")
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

func alwaysCurrent(context.Context, *model.Device) (bool, error) {
	return true, nil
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
	memo := newDeviceGenerationMemo(reads.read, alwaysCurrent, 16, time.Minute)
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
		got, err := memo.check(context.Background(), device, admitted)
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
	_, _ = memo.check(context.Background(), memoDevice(1, "tok"), clock)
	clock = clock.Add(59 * time.Second)
	_, _ = memo.check(context.Background(), memoDevice(1, "tok"), clock)
	require.Equal(t, 1, reads.reads)
	clock = clock.Add(2 * time.Second)
	_, _ = memo.check(context.Background(), memoDevice(1, "tok"), clock)
	require.Equal(t, 2, reads.reads)
}

// BenchmarkGenerationCheckWarmResolve measures one warm device's events through the resolver
// with: no generation check; the incarnation read per event (memo=off); the memo with the
// device's hold on its token checked per event, as v1.12 shipped it (memo=per-event-current);
// and the memo as it runs now, both with every event inside one window and with the device
// reporting at r40's rate (1,080 events in 15 minutes, one every 833 ms, on a clock the memo
// reads). sqlstmts/op is the statements per event. The database is
// in-memory SQLite, so the time is a floor: in production each statement is a network round
// trip and the database's CPU.
func BenchmarkGenerationCheckWarmResolve(b *testing.B) {
	for _, arm := range []string{"check=none", "memo=off", "memo=per-event-current", "memo=on", "memo=on@r40-rate"} {
		b.Run(arm, func(b *testing.B) {
			rig := newBenchResolveRig(b, 0, nil)
			if err := rig.db.WithContext(rig.ctx).AutoMigrate(&model.DeviceTokenIncarnation{}); err != nil {
				b.Fatal(err)
			}
			switch arm {
			case "memo=off":
				rig.rez.deviceGeneration = rig.api.EventInDeviceGeneration
			case "memo=per-event-current", "memo=on", "memo=on@r40-rate":
				memo := installDeviceGenerationMemo(rig.api, 0, 0)
				switch arm {
				case "memo=per-event-current":
					memo.window = 0
				case "memo=on@r40-rate":
					clock := time.Now()
					memo.now = func() time.Time {
						clock = clock.Add(time.Second * 15 * 60 / 1080)
						return clock
					}
				}
				rig.rez.deviceGeneration = memo.check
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

// countingCurrent is a scripted "does the device still hold its token" check that counts its
// calls. during, when set, runs inside the call, before it answers.
type countingCurrent struct {
	calls  int
	answer bool
	err    error
	during func()
}

func (c *countingCurrent) current(context.Context, *model.Device) (bool, error) {
	c.calls++
	if c.during != nil {
		c.during()
	}
	return c.answer, c.err
}

func settledReads() *scriptedGenerations {
	return &scriptedGenerations{answers: map[string]model.DeviceGeneration{"tok": {Settled: true}}}
}

// 🔴 THE R40 REGRESSION, BY COUNT: N events of one warm device cost no statement each. Every
// event used to verify its device with a primary-key read (DeviceTokenIsCurrent), which was
// half of device-management's CPU at 14k events/s and doubled the relational database's. The
// memo is wired as WithDeviceGenerationCheck wires it, over the real cached decorator.
func TestAWarmDeviceCostsNoStatementPerEvent(t *testing.T) {
	const events = 50
	rig := newCountingResolveRig(t, false, nil)
	require.NoError(t, rig.db.WithContext(rig.ctx).AutoMigrate(&model.DeviceTokenIncarnation{}))
	var iproc InboundEventsProcessor
	WithDeviceGenerationCheck(rig.api, 16, time.Minute)(&iproc)
	rig.rez.deviceGeneration = iproc.deviceGeneration
	rig.resolve(tempEvent("21"))
	rig.resetCounters()
	for i := 0; i < events; i++ {
		rig.resolve(tempEvent("22"))
	}
	require.Empty(t, rig.statements(), "%d warm events of one device issued statements", events)
}

// The device's hold on its token is kept for deviceCurrentWindow and no longer: the check is
// asked again once the window has passed, measured from when the kept answer's read STARTED.
func TestTheCurrentAnswerIsKeptForItsWindowOnly(t *testing.T) {
	reads, current := settledReads(), &countingCurrent{answer: true}
	memo := newDeviceGenerationMemo(reads.read, current.current, 16, time.Hour)
	clock := time.Now()
	memo.now = func() time.Time { return clock }
	check := func() {
		t.Helper()
		ok, err := memo.check(context.Background(), memoDevice(1, "tok"), clock)
		require.NoError(t, err)
		require.True(t, ok)
	}
	check()
	require.Equal(t, 1, current.calls)
	clock = clock.Add(deviceCurrentWindow - time.Nanosecond)
	check()
	require.Equal(t, 1, current.calls, "inside the window the kept answer is used")
	clock = clock.Add(time.Nanosecond)
	check()
	require.Equal(t, 2, current.calls, "at the window the device is checked again")
	require.Equal(t, 1, reads.reads, "the incarnation row is kept on its own time to live")
}

// A device that no longer holds its token, or a check that failed, is asked again on the next
// event: only a "still current" is kept.
func TestOnlyAStillCurrentAnswerIsKept(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer bool
		err    error
	}{{"not current", false, nil}, {"failed", true, errors.New("store down")}} {
		t.Run(tc.name, func(t *testing.T) {
			current := &countingCurrent{answer: tc.answer, err: tc.err}
			memo := newDeviceGenerationMemo(settledReads().read, current.current, 16, time.Hour)
			for i := 0; i < 2; i++ {
				ok, err := memo.check(context.Background(), memoDevice(1, "tok"), time.Now())
				require.False(t, ok && err == nil)
			}
			require.Equal(t, 2, current.calls)
		})
	}
}

// An unsettled incarnation is never kept, so neither is the check made beside it.
func TestACurrentAnswerBesideAnUnsettledGenerationIsNotKept(t *testing.T) {
	opened := time.Now()
	reads := &scriptedGenerations{answers: map[string]model.DeviceGeneration{"tok": {OpenedAt: &opened}}}
	current := &countingCurrent{answer: true}
	memo := newDeviceGenerationMemo(reads.read, current.current, 16, time.Hour)
	for i := 0; i < 2; i++ {
		ok, err := memo.check(context.Background(), memoDevice(1, "tok"), opened.Add(time.Second))
		require.NoError(t, err)
		require.True(t, ok)
	}
	require.Equal(t, 2, current.calls)
	require.Equal(t, 2, reads.reads)
}

// 🔴 A READ THAT OVERLAPPED AN EVICTION IS NOT KEPT. The check that started before a delete
// committed can answer "current" after the delete's eviction ran; keeping it would serve the
// deleted device for the whole window on an eviction that had already been delivered.
func TestACurrentAnswerOverlappingAnEvictionIsNotKept(t *testing.T) {
	for _, evict := range []string{"this token", "everything"} {
		t.Run(evict, func(t *testing.T) {
			current := &countingCurrent{answer: true}
			reads := settledReads()
			memo := newDeviceGenerationMemo(reads.read, current.current, 16, time.Hour)
			current.during = func() {
				current.during = nil
				if evict == "this token" {
					memo.evict("acme", "tok")
				} else {
					memo.clear()
				}
			}
			for i := 0; i < 2; i++ {
				ok, err := memo.check(context.Background(), memoDevice(1, "tok"), time.Now())
				require.NoError(t, err)
				require.True(t, ok)
			}
			require.Equal(t, 2, current.calls, "the overlapped answer was kept")
			require.Equal(t, 2, reads.reads, "the overlapped incarnation read was kept")
			_, _ = memo.check(context.Background(), memoDevice(1, "tok"), time.Now())
			require.Equal(t, 2, current.calls, "an answer read with no eviction across it is kept")
		})
	}
}

// An eviction drops the kept answer at once: the token's own, or everything (a reconnect, a
// tenant's erasure). Another token's eviction leaves it.
func TestAnEvictionDropsTheKeptAnswer(t *testing.T) {
	current := &countingCurrent{answer: true}
	memo := newDeviceGenerationMemo(settledReads().read, current.current, 16, time.Hour)
	check := func() {
		t.Helper()
		_, err := memo.check(context.Background(), memoDevice(1, "tok"), time.Now())
		require.NoError(t, err)
	}
	check()
	memo.evict("acme", "other")
	check()
	require.Equal(t, 1, current.calls)
	memo.evict("acme", "tok")
	check()
	require.Equal(t, 2, current.calls)
	memo.clear()
	check()
	require.Equal(t, 3, current.calls)
}

// 🔴 THE WINDOW IS SHORTER THAN THE QUARANTINE CAN EVER BE, on an instance that ends device
// sessions. A deleted device's token is not reusable until at least TokenReuseSweepFloor after
// its deletion committed, and a kept answer was read before that commit. So even with every
// eviction lost, no answer kept for a deleted device outlives the deletion by enough to admit
// anything for the token's next holder.
func TestTheCurrentWindowIsShorterThanTheTokenQuarantine(t *testing.T) {
	require.Positive(t, deviceCurrentWindow)
	require.Less(t, deviceCurrentWindow, model.TokenReuseSweepFloor)
}

// 🔴 THE EVICTIONS REACH THE MEMO THROUGH THE DEVICE-BY-TOKEN CACHE, with nothing else
// wired: a delete of the device's cached entry (here, and by broadcast on every replica)
// drops the kept answer, so the next event of the withdrawn device is checked again and
// refused inside the window. Planted control: the same withdrawal with the memo's clock held
// and NO eviction is still accepted inside the window, which is the bound this test relies
// on the eviction to beat; and it is refused once the window has passed.
func TestADeviceByTokenEvictionRefusesTheWithdrawnDeviceInsideTheWindow(t *testing.T) {
	for _, scenario := range []string{"evicted", "no eviction, inside the window", "no eviction, window passed"} {
		t.Run(scenario, func(t *testing.T) {
			rig := newCountingResolveRig(t, false, nil)
			db := rig.db.WithContext(rig.ctx)
			require.NoError(t, db.AutoMigrate(&model.DeviceTokenIncarnation{}))
			memo := installDeviceGenerationMemo(rig.api, 16, time.Hour)
			clock := time.Now()
			memo.now = func() time.Time { return clock }
			rig.rez.deviceGeneration = memo.check
			rig.resolve(tempEvent("21"))

			old, err := rig.capi.DevicesByToken(rig.ctx, []string{"dev"})
			require.NoError(t, err)
			require.Len(t, old, 1)
			// Withdrawn behind every cache's back: the device row is gone and nothing told the
			// memo, as when the delete was made on another replica.
			require.NoError(t, db.Unscoped().Delete(&model.Device{}, old[0].ID).Error)

			rig.rez.deviceGeneration = func(ctx context.Context, device *model.Device, admitted time.Time) (bool, error) {
				require.Equal(t, old[0].ID, device.ID, "the resolver holds the withdrawn device")
				switch scenario {
				case "evicted":
					require.NoError(t, rig.caches.DeviceByToken.Delete(ctx, "acme|dev"))
				case "no eviction, window passed":
					clock = clock.Add(deviceCurrentWindow)
				}
				return memo.check(ctx, device, admitted)
			}
			_, _, err = rig.rez.ResolveEvent(rig.ctx, tempEvent("22"))
			if scenario == "no eviction, inside the window" {
				require.NoError(t, err, "control: inside the window with no eviction the kept answer stands")
				return
			}
			require.ErrorIs(t, err, errStaleDeviceIncarnation)
		})
	}
}
