// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// psGood is a cell that ran as asked, carried its load and stored what it accepted.
func psGood(name, role, profile string, pool, pods int, cpus float64) psResult {
	eff := make([]int, pods)
	for i := range eff {
		eff[i] = pool
	}
	return psResult{
		Cell:           psCell{Name: name, Role: role, Profile: profile, Pool: pool, Pods: pods, Writers: 4, Rate: 1000, ReadRate: 100, DBCPUs: cpus},
		EffectivePools: eff, EffectiveDBCPUs: cpus, Seconds: 10,
		OfferedEvents: 10000, AchievedEvents: 10000, OfferedReads: 1000, AchievedReads: 1000,
		WriteP50: 2 * time.Millisecond, WriteP99: 10 * time.Millisecond, WriteMax: 20 * time.Millisecond,
		ReadP50: time.Millisecond, ReadP99: 4 * time.Millisecond, ReadMax: 9 * time.Millisecond,
		Correct: true,
	}
}

func TestPoolSizingReportRefusesAPoolSettingThePoolDidNotTake(t *testing.T) {
	r := psGood("nominal/pool5", psRoleMatrix, psProfileNominal, 5, 1, 8)
	ok, _ := r.settingsHonoured()
	require.True(t, ok, "the fixture: a cell at its requested settings is honoured")

	r.EffectivePools = []int{20}
	ok, why := r.settingsHonoured()
	assert.False(t, ok)
	assert.Contains(t, why, "pool of 20, 5 requested")
	assert.False(t, r.trusted())
	assert.Empty(t, psRecommend([]psResult{r}), "a cell that ran another pool size must not be read as its own")
	assert.Contains(t, psRender(nil, []psResult{r}, nil, nil), "SETTINGS NOT HONOURED")
	assert.Contains(t, psRender(nil, []psResult{r}, nil, nil), "| 5 / 20 |", "requested and effective pool, side by side")

	// One pod of two missing, and a database at another CPU limit, are the same failure.
	two := psGood("x", psRoleMatrix, psProfileNominal, 5, 2, 8)
	two.EffectivePools = []int{5}
	ok, _ = two.settingsHonoured()
	assert.False(t, ok)
	cpu := psGood("x", psRoleMatrix, psProfileNominal, 5, 1, 1)
	cpu.EffectiveDBCPUs = 8
	ok, why = cpu.settingsHonoured()
	assert.False(t, ok)
	assert.Contains(t, why, "8.00 CPUs, 1.00 requested")
}

func TestPoolSizingReportCarriesTheWaits(t *testing.T) {
	r := psGood("nominal/pool5", psRoleMatrix, psProfileNominal, 5, 1, 8)
	r.WaitCount = 4321
	r.WaitDuration = 2500 * time.Millisecond
	r.InUseMean, r.InUseMax, r.SaturatedShare = 4.5, 5, 0.75
	r.ServerBackendsMax, r.ServerActiveMean = 6, 3.5
	r.DBCPUCores, r.ThrottledSeconds = 1.25, 7.5
	assert.InDelta(t, 0.25, r.waitShare(), 1e-9)
	out := psRender(nil, []psResult{r}, nil, nil)
	assert.Contains(t, out, "| nominal/pool5 | 4321 | 2500 | 0.25 | 4.5 / 5 | 75% | 6 | 3.5 | 1.25 | 7.5 |")
}

func TestPoolSizingReportDoesNotAcceptAnUnmetLoad(t *testing.T) {
	short := psGood("nominal/pool5", psRoleMatrix, psProfileNominal, 5, 1, 8)
	short.AchievedEvents = 9000
	assert.False(t, short.loadMet())
	assert.Contains(t, psRender(nil, []psResult{short}, nil, nil), "LOAD UNMET")

	atFloor := psGood("x", psRoleMatrix, psProfileNominal, 5, 1, 8)
	atFloor.AchievedEvents = 9800
	assert.True(t, atFloor.loadMet(), "exactly the floor carries the load")
	atFloor.AchievedEvents = 9799
	assert.False(t, atFloor.loadMet())

	for name, mutate := range map[string]func(*psResult){
		"reads short":     func(r *psResult) { r.AchievedReads = 900 },
		"an error":        func(r *psResult) { r.Errors = 1 },
		"a shed read":     func(r *psResult) { r.ShedReads = 1 },
		"nothing offered": func(r *psResult) { r.OfferedEvents, r.AchievedEvents = 0, 0 },
		"no reads":        func(r *psResult) { r.OfferedReads, r.AchievedReads = 0, 0 },
	} {
		r := psGood("x", psRoleMatrix, psProfileNominal, 5, 1, 8)
		mutate(&r)
		assert.False(t, r.loadMet(), name)
	}

	// The smallest pool is the one that fell short, so it must not be the answer.
	ok := psGood("nominal/pool10", psRoleMatrix, psProfileNominal, 10, 1, 8)
	v := psRecommend([]psResult{short, ok})
	require.Len(t, v, 1)
	assert.Equal(t, 10, v[0].Smallest)
	assert.Equal(t, []int{5, 10}, v[0].Considered)
	assert.Equal(t, []int{10}, v[0].Carried)

	// And when nothing carried the load there is no answer, rather than the best loser.
	v = psRecommend([]psResult{short})
	require.Len(t, v, 1)
	assert.Zero(t, v[0].Smallest)
	assert.Contains(t, psRender(nil, nil, nil, v), "none: no pool size carried the load")
}

func TestPoolSizingRecommendationReadsWaitsAndTails(t *testing.T) {
	queued := psGood("nominal/pool5", psRoleMatrix, psProfileNominal, 5, 1, 8)
	queued.WaitCount, queued.WaitDuration = 900, time.Second // 0.10 callers queued over 10 s
	slow := psGood("nominal/pool10", psRoleMatrix, psProfileNominal, 10, 1, 8)
	slow.ReadP99 = 40 * time.Millisecond
	fine := psGood("nominal/pool20", psRoleMatrix, psProfileNominal, 20, 1, 8)
	bigger := psGood("nominal/pool40", psRoleMatrix, psProfileNominal, 40, 1, 8)
	// Out of order on purpose: the answer is the smallest pool, not the first one listed.
	v := psRecommend([]psResult{bigger, fine, slow, queued})
	require.Len(t, v, 1)
	assert.Equal(t, 20, v[0].Smallest)

	// Controls and untrusted or other-group cells are not matrix evidence.
	under := psGood("undersized", psRoleUndersized, psProfileNominal, 2, 1, 8)
	wrong := psGood("nominal/pool3", psRoleMatrix, psProfileNominal, 3, 1, 8)
	wrong.Correct = false
	heavy := psGood("heavy/pool5", psRoleMatrix, psProfileHeavy, 5, 1, 8)
	pods := psGood("nominal/pool5/pods2", psRoleMatrix, psProfileNominal, 5, 2, 8)
	v = psRecommend([]psResult{under, wrong, fine, heavy, pods})
	require.Len(t, v, 3)
	assert.Equal(t, []int{20}, v[0].Considered)
	assert.Equal(t, 20, v[0].Smallest)
	assert.Equal(t, psProfileHeavy, v[1].Profile)
	assert.Equal(t, 5, v[1].Smallest)
	assert.Equal(t, 2, v[2].Pods)

	// A tail within the tolerance of the best is not a reason to grow the pool.
	near := psGood("nominal/pool10", psRoleMatrix, psProfileNominal, 10, 1, 8)
	near.ReadP99 = 14 * time.Millisecond
	v = psRecommend([]psResult{near, fine})
	assert.Equal(t, 10, v[0].Smallest)
	near.ReadP99 = 15 * time.Millisecond
	v = psRecommend([]psResult{near, fine})
	assert.Equal(t, 20, v[0].Smallest)
	// The write tail is the server's commit stalls, not the pool: it does not rank pools.
	near.ReadP99, near.WriteP99 = 4*time.Millisecond, 500*time.Millisecond
	v = psRecommend([]psResult{near, fine})
	assert.Equal(t, 10, v[0].Smallest)
	assert.Equal(t, 20*time.Millisecond, psTolerance(10*time.Millisecond))
	assert.Equal(t, 12*time.Millisecond, psTolerance(2*time.Millisecond))
	assert.Equal(t, 200*time.Millisecond, psTolerance(100*time.Millisecond))
}

func psControlNamed(t *testing.T, cs []psControl, name string) psControl {
	t.Helper()
	for _, c := range cs {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no control %q", name)
	return psControl{}
}

func TestPoolSizingControls(t *testing.T) {
	const under, cpu, rep = "an undersized pool exposes contention", "a CPU-constrained database exposes contention", "the reference cell repeats"
	plan := psPlan{Reference: "ref", Undersized: "under", Constrained: "cpu", Repeat: "rep"}
	ref := psGood("ref", psRoleMatrix, psProfileNominal, 20, 1, 8)
	u := psGood("under", psRoleUndersized, psProfileNominal, 2, 1, 8)
	u.WaitCount, u.WaitDuration = 5000, 30*time.Second
	c := psGood("cpu", psRoleMatrix, psProfileNominal, 20, 1, 1)
	c.ThrottledSeconds, c.ReadP99 = 6, 80*time.Millisecond
	r := psGood("rep", psRoleRepeat, psProfileNominal, 20, 1, 8)

	all := psJudgeControls([]psResult{ref, u, c, r}, plan)
	for _, name := range []string{under, cpu, rep} {
		got := psControlNamed(t, all, name)
		assert.True(t, got.Judged && got.Holds, "%s: %s", name, got.Detail)
	}

	// A control whose cell did not run is not judged, which is not a pass.
	none := psJudgeControls([]psResult{ref}, plan)
	for _, name := range []string{under, cpu, rep} {
		got := psControlNamed(t, none, name)
		assert.False(t, got.Judged, name)
		assert.False(t, got.Holds, name)
	}
	assert.Contains(t, psRender(nil, nil, none, nil), "no number in this report is to be trusted")
	assert.NotContains(t, psRender(nil, nil, all, nil), "no number in this report is to be trusted")

	judge := func(mutate func(ref, u, c, r *psResult)) []psControl {
		ref, u, c, r := ref, u, c, r
		mutate(&ref, &u, &c, &r)
		return psJudgeControls([]psResult{ref, u, c, r}, plan)
	}
	fails := func(name string, cs []psControl) {
		t.Helper()
		got := psControlNamed(t, cs, name)
		assert.True(t, got.Judged, name)
		assert.False(t, got.Holds, "%s: %s", name, got.Detail)
	}

	// Undersized: no waits, or waits nobody could see, expose nothing.
	fails(under, judge(func(_, u, _, _ *psResult) { u.WaitCount, u.WaitDuration = 0, 0 }))
	// A tail that moved with no wait behind it moved for some other reason.
	fails(under, judge(func(_, u, _, _ *psResult) { u.WaitCount, u.WaitDuration, u.ReadP99 = 0, 0, 80*time.Millisecond }))
	fails(under, judge(func(_, u, _, _ *psResult) { u.WaitCount, u.WaitDuration = 3, time.Millisecond }))
	fails(under, judge(func(_, u, _, _ *psResult) { u.EffectivePools = []int{20} }))
	// ...but a moved tail or a lost load with waits does.
	moved := judge(func(_, u, _, _ *psResult) {
		u.WaitCount, u.WaitDuration, u.ReadP99 = 3, time.Millisecond, 8*time.Millisecond
	})
	assert.True(t, psControlNamed(t, moved, under).Holds)
	lost := judge(func(_, u, _, _ *psResult) { u.WaitCount, u.WaitDuration, u.AchievedEvents = 3, time.Millisecond, 5000 })
	assert.True(t, psControlNamed(t, lost, under).Holds)

	// Constrained: it must have been throttled, at a lower limit, and have shown it.
	fails(cpu, judge(func(_, _, c, _ *psResult) { c.ThrottledSeconds = 0 }))
	fails(cpu, judge(func(_, _, c, _ *psResult) { c.ReadP99 = 5 * time.Millisecond }))
	fails(cpu, judge(func(_, _, c, _ *psResult) { c.ReadP99, c.WriteP99 = 5*time.Millisecond, time.Second }))
	slowWrites := judge(func(_, _, c, _ *psResult) { c.ReadP99, c.WriteP50 = 5*time.Millisecond, 4*time.Millisecond })
	assert.True(t, psControlNamed(t, slowWrites, cpu).Holds)
	fails(cpu, judge(func(_, _, c, _ *psResult) { c.Cell.DBCPUs, c.EffectiveDBCPUs = 8, 8 }))
	fails(cpu, judge(func(_, _, c, _ *psResult) { c.Correct = false }))
	unmet := judge(func(_, _, c, _ *psResult) { c.ReadP99, c.AchievedReads = 5*time.Millisecond, 100 })
	assert.True(t, psControlNamed(t, unmet, cpu).Holds)

	// Repeat: drift in either direction, or a repeat that fell short.
	fails(rep, judge(func(_, _, _, r *psResult) { r.WriteP50 = 5 * time.Millisecond }))
	stalled := judge(func(_, _, _, r *psResult) { r.WriteP99 = 300 * time.Millisecond })
	assert.True(t, psControlNamed(t, stalled, rep).Holds, "one more commit stall is not drift")
	fails(rep, judge(func(_, _, _, r *psResult) { r.ReadP99 = time.Millisecond }))
	fails(rep, judge(func(_, _, _, r *psResult) { r.AchievedEvents = 100 }))

	// Nothing is exposed against a reference that was itself in trouble.
	for _, cs := range [][]psControl{
		judge(func(ref, _, _, _ *psResult) { ref.AchievedEvents = 100 }),
		judge(func(ref, _, _, _ *psResult) { ref.Correct = false }),
	} {
		fails(under, cs)
		fails(cpu, cs)
		fails(rep, cs)
	}
}

func TestPoolSizingPercentile(t *testing.T) {
	assert.Zero(t, psPercentile(nil, 0.99))
	var s []time.Duration
	for i := 1; i <= 100; i++ {
		s = append(s, time.Duration(i)*time.Millisecond)
	}
	assert.Equal(t, 50*time.Millisecond, psPercentile(s, 0.50))
	assert.Equal(t, 99*time.Millisecond, psPercentile(s, 0.99))
	assert.Equal(t, 100*time.Millisecond, psPercentile(s, 1))
	assert.Equal(t, 7*time.Millisecond, psPercentile([]time.Duration{7 * time.Millisecond}, 0.99))
}

func TestPoolSizingCellStartable(t *testing.T) {
	assert.True(t, psCell{Writers: 10, Pool: 20}.startable())
	assert.False(t, psCell{Writers: 10, Pool: 10}.startable(), "CheckWriterCount refuses writers at the pool size")
	r := psGood("x", psRoleMatrix, psProfileNominal, 4, 1, 8)
	assert.Contains(t, psFlags(r), "writers >= pool")
}

func TestPoolSizingRecommendationOnlyNamesAStartablePool(t *testing.T) {
	// Every cell is lightly loaded and quiet; ten writers on pool 5 or pool 10 would
	// qualify on their numbers, but a service with those settings refuses to start.
	cell := func(name string, pool int) psResult {
		r := psGood(name, psRoleMatrix, psProfileNominal, pool, 1, 8)
		r.Cell.Writers = 10
		return r
	}
	small, equal, big := cell("nominal/pool5", 5), cell("nominal/pool10", 10), cell("nominal/pool20", 20)
	require.False(t, small.Cell.startable())
	require.False(t, equal.Cell.startable())
	require.True(t, big.Cell.startable())
	v := psRecommend([]psResult{small, equal, big})
	require.Len(t, v, 1)
	assert.Equal(t, 20, v[0].Smallest)
	// They stay measurement data: considered, and carried.
	assert.Equal(t, []int{5, 10, 20}, v[0].Considered)
	assert.Equal(t, []int{5, 10, 20}, v[0].Carried)

	// With no startable pool in the group there is no answer.
	v = psRecommend([]psResult{small, equal})
	require.Len(t, v, 1)
	assert.Zero(t, v[0].Smallest)
	assert.Contains(t, v[0].Detail, "writers")
}
