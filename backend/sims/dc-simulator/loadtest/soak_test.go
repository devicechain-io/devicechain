// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package loadtest

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-simulator/loadtest/monitor"
	"github.com/devicechain-io/dc-simulator/sim"
)

// fakeClock is a stepped clock: SleepUntil moves time forward to its target at once, and a
// tick may move it further to stand for a tick that takes time.
type fakeClock struct{ now time.Time }

func (c *fakeClock) Now() time.Time { return c.now }

func (c *fakeClock) SleepUntil(ctx context.Context, t time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if t.After(c.now) {
		c.now = t
	}
	return nil
}

var soakEpoch = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

// testPhases: base 1s. baseline 10s at 2s (5 ticks), sustained 60s at 1s (60), spike 10s at
// 250ms (40), recovery 20s at 1s (20).
func testPhases() []SoakPhase {
	return []SoakPhase{
		{Name: SoakBaseline, Duration: 10 * time.Second, Multiplier: 0.5},
		{Name: SoakSustained, Duration: 60 * time.Second, Multiplier: 1},
		{Name: SoakSpike, Duration: 10 * time.Second, Multiplier: 4},
		{Name: SoakRecovery, Duration: 20 * time.Second, Multiplier: 1},
	}
}

func testSchedule(t *testing.T) soakSchedule {
	t.Helper()
	s, err := validateSoakPhases(testPhases(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// soakRig is a fake platform: each tick accepts one event per device, filed in the driver's
// counters and the identity ledger under a distinct instant, as the real emitter does.
type soakRig struct {
	clock   *fakeClock
	stats   sim.Stats
	ledger  *sim.IdentityLedger
	devices []string
	// tickAt records every tick's instant, for the schedule assertions.
	tickAt []time.Time
	// cost is how far one tick moves the clock, for a phase whose name is costly.
	costly SoakPhaseName
	cost   time.Duration
	// onTick runs after each tick with its 1-based number.
	onTick func(n int)
	phase  func() SoakPhaseName
	seq    int64
}

func newSoakRig(devices ...string) *soakRig {
	return &soakRig{clock: &fakeClock{now: soakEpoch}, ledger: sim.NewIdentityLedger(), devices: devices}
}

func (r *soakRig) deps() soakDriveDeps {
	return soakDriveDeps{
		clock: r.clock, stats: &r.stats, devices: len(r.devices),
		tick: func(ctx context.Context) {
			r.tickAt = append(r.tickAt, r.clock.now)
			for _, d := range r.devices {
				r.seq++
				at := r.clock.now.Add(time.Duration(r.seq) * time.Microsecond)
				r.ledger.Record(sim.OutcomeAccepted, d, "Measurement", at.Format(time.RFC3339Nano))
				r.stats.Emitted.Add(1)
			}
			if r.cost > 0 && r.phase != nil && r.phase() == r.costly {
				r.clock.now = r.clock.now.Add(r.cost)
			}
			if r.onTick != nil {
				r.onTick(len(r.tickAt))
			}
		},
		// The monitor sees one event per tick on a healthy run.
		observe: func() (int, int) { return len(r.tickAt), 0 },
	}
}

// store returns a fake event store holding exactly what the ledger accepted.
func (r *soakRig) store() *storeFake {
	rows := map[string][]int64{}
	for dev, ids := range r.ledger.Snapshot().Devices {
		rows[dev] = append([]int64(nil), ids.Accepted...)
	}
	return &storeFake{rows: rows}
}

func cleanSafety(observed int) monitor.Report {
	return monitor.Report{Cohort: 2, Observed: observed, ByDevice: map[string]int{}}
}

func soakTestProfile() SoakProfile {
	return SoakProfile{
		Profile: Profile{Manifest: "devicepulse", MinAccepted: 1, StateTimeout: time.Second,
			QuiescePoll: time.Millisecond, QuiesceTimeout: 50 * time.Millisecond},
		Phases: testPhases(), LoadFloor: DefaultSoakLoadFloor,
	}
}

// lockedClock is a stepped clock the live-state wait and the reconciliation share across
// goroutines: SleepUntil moves time forward to its target at once.
type lockedClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *lockedClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *lockedClock) SleepUntil(ctx context.Context, t time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.advanceTo(t)
	return nil
}

func (c *lockedClock) advanceTo(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if t.After(c.now) {
		c.now = t
	}
}

// liveStates is a scripted device-state read: each read takes cost on the clock, and every
// device reads as caught up once the clock, at the read's end, is at or past caughtUpAt.
// done is closed by the first read that ends the wait — one that sees the state caught up,
// or one that ends at or past deadline.
type liveStates struct {
	clock      *lockedClock
	cost       time.Duration
	caughtUpAt time.Time
	deadline   time.Time
	done       chan struct{}
	once       sync.Once
}

func (l *liveStates) states(_ context.Context, tokens []string) (map[string]deviceStateObs, error) {
	l.clock.advanceTo(l.clock.Now().Add(l.cost))
	now := l.clock.Now()
	out := map[string]deviceStateObs{}
	caught := !now.Before(l.caughtUpAt)
	if caught {
		for _, tok := range tokens {
			out[tok] = deviceStateObs{Present: true, LastActivity: now}
		}
	}
	if l.done != nil && (caught || !now.Before(l.deadline)) {
		l.once.Do(func() { close(l.done) })
	}
	return out, nil
}

// caughtUpStates reads every device as caught up at once.
func caughtUpStates(start time.Time) (stateReader, soakClock) {
	c := &lockedClock{now: start}
	return &liveStates{clock: c, caughtUpAt: start}, c
}

// settleFor is the verdict's read-backs over a store, with the live state caught up.
func settleFor(rig *soakRig, d soakDrive, store *storeFake) soakSettle {
	states, clock := caughtUpStates(d.End)
	return soakSettle{counter: store, reader: store, ledger: rig.ledger, devices: rig.devices, states: states, clock: clock}
}

// ---- parsing and validation ---------------------------------------------------------

func TestParseSoakPhasesDefaultIsValid(t *testing.T) {
	ph, err := ParseSoakPhases(DefaultSoakPhases)
	if err != nil {
		t.Fatal(err)
	}
	s, err := validateSoakPhases(ph, sim.DefaultEmitInterval)
	if err != nil {
		t.Fatalf("the default schedule is refused: %v", err)
	}
	if s.total() != 15*time.Minute {
		t.Errorf("default schedule lasts %s, want 15m", s.total())
	}
	for _, bad := range []string{"", "baseline", "baseline=1m", "baseline=x@1", "baseline=1m@x"} {
		if _, err := ParseSoakPhases(bad); err == nil {
			t.Errorf("ParseSoakPhases(%q) accepted a malformed schedule", bad)
		}
	}
}

func TestValidateSoakPhasesRefusesUnjudgeableSchedules(t *testing.T) {
	mod := func(f func(p []SoakPhase) []SoakPhase) []SoakPhase { return f(testPhases()) }
	cases := map[string][]SoakPhase{
		"spike omitted": mod(func(p []SoakPhase) []SoakPhase { return []SoakPhase{p[0], p[1], p[3]} }),
		"out of order":  mod(func(p []SoakPhase) []SoakPhase { p[2], p[3] = p[3], p[2]; return p }),
		"spike not above sustained": mod(func(p []SoakPhase) []SoakPhase {
			p[2].Multiplier = 1
			return p
		}),
		"spike not above recovery": mod(func(p []SoakPhase) []SoakPhase { p[3].Multiplier = 4; return p }),
		"baseline above sustained": mod(func(p []SoakPhase) []SoakPhase { p[0].Multiplier = 2; return p }),
		"zero duration":            mod(func(p []SoakPhase) []SoakPhase { p[1].Duration = 0; return p }),
		"shorter than an interval": mod(func(p []SoakPhase) []SoakPhase { p[0].Duration = time.Second; return p }),
		"zero multiplier":          mod(func(p []SoakPhase) []SoakPhase { p[0].Multiplier = 0; return p }),
		"interval below 1ms":       mod(func(p []SoakPhase) []SoakPhase { p[2].Multiplier = 5000; return p }),
	}
	for name, ph := range cases {
		if _, err := validateSoakPhases(ph, time.Second); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestSoakProfileRefusesWhatItCannotJudge(t *testing.T) {
	cases := map[string]func(*SoakProfile){
		"hold set":           func(p *SoakProfile) { p.Hold = time.Minute },
		"state check off":    func(p *SoakProfile) { p.StateTimeout = 0 },
		"floor above one":    func(p *SoakProfile) { p.LoadFloor = 1.5 },
		"aggregate ledger":   func(p *SoakProfile) { p.AggregateLedger = "x.json" },
		"steady marker":      func(p *SoakProfile) { p.Steady = &SteadyMarker{Path: "m.json"} },
		"negative min floor": func(p *SoakProfile) { p.MinAccepted = -1 },
	}
	for name, f := range cases {
		p := soakTestProfile()
		f(&p)
		if _, err := p.schedule(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := soakTestProfile().schedule(); err != nil {
		t.Errorf("the valid profile is refused: %v", err)
	}
}

// ---- the drive ----------------------------------------------------------------------

// The schedule is placed by the clock, not by the work: every tick lands at its declared
// offset and every phase starts and ends at its boundary.
func TestDriveSoakSchedulesPhasesDeterministically(t *testing.T) {
	sched := testSchedule(t)
	rig := newSoakRig("d1", "d2", "d3")
	d, err := driveSoak(context.Background(), sched, rig.deps())
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Phases) != 4 {
		t.Fatalf("%d phases recorded", len(d.Phases))
	}
	var want []time.Time
	for i, ph := range d.Phases {
		if ph.Name != soakPhaseOrder[i] || !ph.Completed {
			t.Errorf("phase %d = %s completed %v", i, ph.Name, ph.Completed)
		}
		if !ph.StartedAt.Equal(soakEpoch.Add(sched.startOffset(i))) || !ph.EndedAt.Equal(soakEpoch.Add(sched.endOffset(i))) {
			t.Errorf("%s ran %s..%s, scheduled %s..%s", ph.Name, ph.StartedAt, ph.EndedAt,
				soakEpoch.Add(sched.startOffset(i)), soakEpoch.Add(sched.endOffset(i)))
		}
		if ph.Ticks != ph.PlannedTicks || ph.MissedTicks != 0 || ph.Accepted != ph.PlannedEvents {
			t.Errorf("%s: ticks %d/%d missed %d accepted %d/%d", ph.Name, ph.Ticks, ph.PlannedTicks, ph.MissedTicks, ph.Accepted, ph.PlannedEvents)
		}
		for k := int64(0); k < sched.plannedTicks(i); k++ {
			want = append(want, soakEpoch.Add(sched.startOffset(i)+time.Duration(k)*sched.interval(i)))
		}
	}
	if got := []int64{d.Phases[0].PlannedTicks, d.Phases[1].PlannedTicks, d.Phases[2].PlannedTicks, d.Phases[3].PlannedTicks}; got[0] != 5 || got[1] != 60 || got[2] != 40 || got[3] != 20 {
		t.Errorf("planned ticks %v, want [5 60 40 20]", got)
	}
	if len(rig.tickAt) != len(want) {
		t.Fatalf("%d ticks, want %d", len(rig.tickAt), len(want))
	}
	for i := range want {
		if !rig.tickAt[i].Equal(want[i]) {
			t.Fatalf("tick %d at %s, want %s", i, rig.tickAt[i], want[i])
		}
	}
	if !d.End.Equal(soakEpoch.Add(sched.total())) || d.Total.Emitted != 125*3 {
		t.Errorf("drive ended %s with %d accepted", d.End, d.Total.Emitted)
	}
	// The spike's rate is the declared one: 3 devices every 250ms.
	if sp := d.Phases[2]; sp.TargetRatePS != 12 || sp.AchievedRatePS != 12 {
		t.Errorf("spike target %.1f achieved %.1f, want 12", sp.TargetRatePS, sp.AchievedRatePS)
	}
}

// A tick that overruns does not make the driver catch up in a burst: the ticks it crowded
// out are counted missed, and the floor then fails the phase.
func TestDriveSoakCountsOverrunTicksAsMissed(t *testing.T) {
	sched := testSchedule(t)
	rig := newSoakRig("d1", "d2")
	rig.costly, rig.cost = SoakSpike, 600*time.Millisecond
	rig.phase = func() SoakPhaseName {
		off := rig.clock.now.Sub(soakEpoch)
		for i := range sched.phases {
			if off < sched.endOffset(i) {
				return sched.phases[i].Name
			}
		}
		return ""
	}
	d, err := driveSoak(context.Background(), sched, rig.deps())
	if err != nil {
		t.Fatal(err)
	}
	sp := d.Phases[2]
	if sp.MissedTicks == 0 || sp.Ticks+sp.MissedTicks != sp.PlannedTicks {
		t.Fatalf("spike ticks %d + missed %d, planned %d", sp.Ticks, sp.MissedTicks, sp.PlannedTicks)
	}
	invs := judgeSoak(sched, d, rig.ledger.Totals().Accepted, cleanSafety(len(rig.tickAt)), DefaultSoakLoadFloor)
	if inv := invByName(t, invs, InvSoakLoadFloor); inv.Passed {
		t.Errorf("a spike that missed %d of %d ticks met the floor: %s", sp.MissedTicks, sp.PlannedTicks, inv.Detail)
	}
	if inv := invByName(t, invs, InvSoakSchedule); !inv.Passed {
		t.Errorf("missed ticks are accounted for, so the schedule completed: %s", inv.Detail)
	}
}

// Cancelling mid-phase stops between ticks, marks the phase not completed, freezes the
// counters and returns ctx's error: no verdict.
func TestDriveSoakCancelMidPhase(t *testing.T) {
	sched := testSchedule(t)
	rig := newSoakRig("d1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Tick 5+60+7 is the 7th tick of the spike.
	rig.onTick = func(n int) {
		if n == 72 {
			cancel()
		}
	}
	d, err := driveSoak(ctx, sched, rig.deps())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if len(d.Phases) != 3 || d.Phases[2].Name != SoakSpike || d.Phases[2].Completed || !d.Phases[1].Completed {
		t.Fatalf("phases after the abort: %+v", d.Phases)
	}
	if got := abortedPhase(d); got != "spike" {
		t.Errorf("aborted phase %q", got)
	}
	if len(rig.tickAt) != 72 || d.Total.Emitted != 72 || d.Phases[2].Accepted != 7 {
		t.Errorf("%d ticks, %d accepted (spike %d) after cancelling on tick 72", len(rig.tickAt), d.Total.Emitted, d.Phases[2].Accepted)
	}
	s1 := rig.stats.Snapshot(soakEpoch.Add(time.Hour))
	s2 := rig.stats.Snapshot(soakEpoch.Add(2 * time.Hour))
	if s1.Seconds != s2.Seconds {
		t.Errorf("counters not frozen at the abort: %v then %v", s1.Seconds, s2.Seconds)
	}
	if invs := judgeSoak(sched, d, rig.ledger.Totals().Accepted, cleanSafety(72), DefaultSoakLoadFloor); invByName(t, invs, InvSoakSchedule).Passed {
		t.Error("an aborted drive judged its schedule complete")
	}
	// Cancelled before the drive starts: nothing is ticked.
	rig2 := newSoakRig("d1")
	ctx2, cancel2 := context.WithCancel(context.Background())
	cancel2()
	if _, err := driveSoak(ctx2, sched, rig2.deps()); !errors.Is(err, context.Canceled) || len(rig2.tickAt) != 0 {
		t.Errorf("a cancelled context drove %d ticks (err %v)", len(rig2.tickAt), err)
	}
}

// What the drive keeps is fixed by the schedule, never by how long it runs: a 48-hour soak
// allocates exactly what a one-hour one does, and the schedule arithmetic allocates nothing.
func TestDriveSoakResourceUseIsBounded(t *testing.T) {
	sched := func(sustained time.Duration) soakSchedule {
		ph := testPhases()
		ph[1].Duration = sustained
		s, err := validateSoakPhases(ph, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	run := func(s soakSchedule) func() {
		return func() {
			var stats sim.Stats
			clock := &fakeClock{now: soakEpoch}
			d, err := driveSoak(context.Background(), s, soakDriveDeps{
				clock: clock, stats: &stats, devices: 1,
				tick:    func(context.Context) { stats.Emitted.Add(1) },
				observe: func() (int, int) { return 1, 0 },
			})
			if err != nil || len(d.Phases) != 4 || cap(d.Phases) != 4 {
				t.Fatalf("drive: %v, %d phases (cap %d)", err, len(d.Phases), cap(d.Phases))
			}
		}
	}
	short, long := sched(time.Hour), sched(48*time.Hour)
	if long.plannedTicks(1) != 48*3600 {
		t.Fatalf("long schedule plans %d sustained ticks", long.plannedTicks(1))
	}
	a := testing.AllocsPerRun(3, run(short))
	b := testing.AllocsPerRun(3, run(long))
	if b != a {
		t.Errorf("a 48h soak allocated %.0f times, a 1h soak %.0f: the drive keeps something per tick", b, a)
	}
	if n := testing.AllocsPerRun(100, func() { _ = long.plannedEvents(1000) + int64(long.total()) }); n != 0 {
		t.Errorf("planning allocates %.0f times", n)
	}
}

// ---- the verdict --------------------------------------------------------------------

func healthySoak(t *testing.T) (soakSchedule, *soakRig, soakDrive) {
	t.Helper()
	sched := testSchedule(t)
	rig := newSoakRig("d1", "d2")
	d, err := driveSoak(context.Background(), sched, rig.deps())
	if err != nil {
		t.Fatal(err)
	}
	return sched, rig, d
}

func soakVerdict(t *testing.T, sched soakSchedule, rig *soakRig, d soakDrive, store *storeFake, safety monitor.Report) *SoakReport {
	t.Helper()
	s := settleFor(rig, d, store)
	rep, err := s.verdict(context.Background(), sched, d, safety, soakTestProfile())
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

// The counterweight every mutant below is measured against: a healthy soak, stored
// exactly, passes every invariant — the five soak invariants AND the post-recovery
// reconciliation.
func TestSoakHealthyRunPasses(t *testing.T) {
	sched, rig, d := healthySoak(t)
	rep := soakVerdict(t, sched, rig, d, rig.store(), cleanSafety(len(rig.tickAt)))
	if !rep.Passed() {
		t.Fatalf("a healthy soak failed: %v\n%s", failedNames(rep.Invariants), rep.Human())
	}
	for _, name := range soakRequired {
		if invariantByName(rep.Invariants, name) == nil {
			t.Errorf("report lacks %s", name)
		}
	}
	var names []string
	for _, ph := range rep.Phases {
		names = append(names, string(ph.Name))
	}
	if got := strings.Join(names, ","); got != "baseline,sustained,spike,recovery" {
		t.Errorf("phases %s", got)
	}
	if rep.Drive.Accepted != 250 || rep.Identity == nil || rep.Identity.Accepted != 250 {
		t.Errorf("drive accepted %d", rep.Drive.Accepted)
	}
	if _, err := rep.JSON(); err != nil {
		t.Fatal(err)
	}
}

// Mutant class: the spike is omitted. A record without it fails the schedule, the spike
// and the safety invariants; one whose spike applied nothing fails the floor and the spike.
func TestSoakSpikeOmittedFails(t *testing.T) {
	sched, rig, d := healthySoak(t)
	d.Phases = append(append([]SoakPhaseResult(nil), d.Phases[:2]...), d.Phases[3])
	invs := judgeSoak(sched, d, rig.ledger.Totals().Accepted, cleanSafety(len(rig.tickAt)), DefaultSoakLoadFloor)
	for _, name := range []string{InvSoakSchedule, InvSoakSpike, InvSoakSafety} {
		if invByName(t, invs, name).Passed {
			t.Errorf("%s passed a soak with no spike", name)
		}
	}

	_, _, d = healthySoak(t)
	d.Phases[2].Accepted, d.Phases[2].AchievedRatePS = 0, 0
	invs = judgeSoak(sched, d, d.Total.Emitted, cleanSafety(len(rig.tickAt)), DefaultSoakLoadFloor)
	for _, name := range []string{InvSoakLoadFloor, InvSoakSpike} {
		if invByName(t, invs, name).Passed {
			t.Errorf("%s passed a spike that applied nothing", name)
		}
	}

	// A "spike" no faster than sustained is not one.
	_, _, d = healthySoak(t)
	d.Phases[2].AchievedRatePS = d.Phases[1].AchievedRatePS
	if judgeSpike(d).Passed {
		t.Error("a spike at the sustained rate passed")
	}
}

// Mutant class: accepted events lost between phases. The driver's counters reset at a
// boundary, or a phase's events missing from the ledger, break the phases' accounting and
// the identity reconciliation.
func TestSoakEventsLostBetweenPhasesFail(t *testing.T) {
	sched, rig, d := healthySoak(t)
	store := rig.store()

	// The counters lost the first two phases (a reset at the spike's start).
	lost := d
	lost.Phases = append([]SoakPhaseResult(nil), d.Phases...)
	lost.Total.Emitted -= d.Phases[0].Accepted + d.Phases[1].Accepted
	if invByName(t, judgeSoak(sched, lost, rig.ledger.Totals().Accepted, cleanSafety(1), 0.95), InvSoakContinuity).Passed {
		t.Error("continuity passed a drive whose total lost two phases")
	}
	rep := soakVerdict(t, sched, rig, lost, store, cleanSafety(len(rig.tickAt)))
	if rep.Passed() {
		t.Errorf("a soak that lost two phases' accounting passed:\n%s", rep.Human())
	}

	// The ledger and the counters agree with each other but the store lost the boundary
	// tick between sustained and spike: identity names it.
	_, rig, d = healthySoak(t)
	store = rig.store()
	from, to := rig.tickAt[5+60].UnixMicro(), rig.tickAt[5+60+1].UnixMicro()
	removed := 0
	for dev, rows := range store.rows {
		var kept []int64
		for _, us := range rows {
			if us >= from && us < to {
				removed++
				continue
			}
			kept = append(kept, us)
		}
		store.rows[dev] = kept
	}
	if removed != len(rig.devices) {
		t.Fatalf("removed %d rows, want the %d of the first spike tick", removed, len(rig.devices))
	}
	rep = soakVerdict(t, sched, rig, d, store, cleanSafety(len(rig.tickAt)))
	if rep.Passed() || invariantByName(rep.Invariants, InvIdentity).Passed {
		t.Errorf("a store missing the first spike tick passed:\n%s", rep.Human())
	}
}

// Mutant class: the post-recovery reconciliation is skipped. The verdict must carry the
// reconciliation's invariants, and a report without them cannot pass.
func TestSoakRecoveryReconciliationIsRequired(t *testing.T) {
	sched, rig, d := healthySoak(t)
	rep := soakVerdict(t, sched, rig, d, rig.store(), cleanSafety(len(rig.tickAt)))
	for _, name := range []string{InvLoadApplied, InvCleanDrive, InvCompleteness, InvIdentity, InvStateCaughtUp} {
		if invariantByName(rep.Invariants, name) == nil {
			t.Errorf("the verdict did not reconcile: %s missing", name)
		}
	}
	// A report whose soak invariants all pass but which carries no reconciliation fails.
	bare := &SoakReport{Identity: rep.Identity, Invariants: rep.Invariants[:5]}
	if bare.Passed() {
		t.Error("a soak report with no post-recovery reconciliation passed")
	}
	noIdentity := *rep
	noIdentity.Identity = nil
	if noIdentity.Passed() {
		t.Error("a soak report with no identity section passed")
	}
	// A store that lost an event recovery emitted fails it.
	store := rig.store()
	store.rows["d2"] = store.rows["d2"][:len(store.rows["d2"])-1]
	if rep := soakVerdict(t, sched, rig, d, store, cleanSafety(len(rig.tickAt))); rep.Passed() {
		t.Errorf("a store missing recovery's last event passed:\n%s", rep.Human())
	}
	// Final state that never caught up fails it.
	never := &lockedClock{now: d.End}
	s := soakSettle{counter: rig.store(), reader: rig.store(), ledger: rig.ledger, devices: rig.devices,
		states: &liveStates{clock: never, cost: time.Second, caughtUpAt: d.End.Add(time.Hour)}, clock: never}
	rep, err := s.verdict(context.Background(), sched, d, cleanSafety(len(rig.tickAt)), soakTestProfile())
	if err != nil {
		t.Fatal(err)
	}
	if rep.Passed() {
		t.Error("a soak whose final state never caught up passed")
	}
}

// Mutant class: an under-floor run passes. Below the floor by one event fails; exactly at
// it passes; and the overall MinAccepted still applies.
func TestSoakUnderFloorFails(t *testing.T) {
	sched, rig, d := healthySoak(t)
	ph := &d.Phases[3] // recovery: 20 ticks x 2 devices = 40 planned, floor ceil(38) = 38
	if need := phaseFloor(ph.PlannedEvents, DefaultSoakLoadFloor); need != 38 {
		t.Fatalf("recovery floor %d, want 38", need)
	}
	ph.Accepted = 37
	if inv := judgeFloor(d, DefaultSoakLoadFloor); inv.Passed {
		t.Errorf("a recovery one event under its floor passed: %s", inv.Detail)
	}
	ph.Accepted = 38
	if inv := judgeFloor(d, DefaultSoakLoadFloor); !inv.Passed {
		t.Errorf("a recovery exactly at its floor failed: %s", inv.Detail)
	}
	ph.Accepted = 0
	if inv := judgeFloor(d, 0.01); inv.Passed {
		t.Errorf("a phase that accepted nothing passed a 1%% floor: %s", inv.Detail)
	}

	// Through the whole verdict: a drive that delivered half the declared load fails even
	// though everything it accepted was stored.
	sched2 := testSchedule(t)
	half := newSoakRig("d1", "d2")
	deps := half.deps()
	inner := deps.tick
	n := 0
	deps.tick = func(ctx context.Context) {
		n++
		if n%2 == 0 {
			half.tickAt = append(half.tickAt, half.clock.now) // ticked, but accepted nothing
			return
		}
		inner(ctx)
	}
	d2, err := driveSoak(context.Background(), sched2, deps)
	if err != nil {
		t.Fatal(err)
	}
	rep := soakVerdict(t, sched2, half, d2, half.store(), cleanSafety(len(half.tickAt)))
	if rep.Passed() || invariantByName(rep.Invariants, InvSoakLoadFloor).Passed {
		t.Errorf("a half-load soak passed:\n%s", rep.Human())
	}

	// The overall floor: MinAccepted above what the run applied fails load-applied.
	p := soakTestProfile()
	p.MinAccepted = 1_000_000
	s := settleFor(rig, d, rig.store())
	rep, err = s.verdict(context.Background(), sched, d, cleanSafety(len(rig.tickAt)), p)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Passed() {
		t.Error("a soak under its MinAccepted floor passed")
	}
}

// The live monitor must watch through every phase and stay clean.
func TestSoakSafetyIsContinuous(t *testing.T) {
	sched, rig, d := healthySoak(t)
	ok := cleanSafety(len(rig.tickAt))
	if !invByName(t, judgeSoak(sched, d, d.Total.Emitted, ok, 0.95), InvSoakSafety).Passed {
		t.Fatal("a clean, continuous monitor failed")
	}
	blind := d
	blind.Phases = append([]SoakPhaseResult(nil), d.Phases...)
	blind.Phases[3].MonitorObserved = 0
	if inv := invByName(t, judgeSoak(sched, blind, d.Total.Emitted, ok, 0.95), InvSoakSafety); inv.Passed {
		t.Errorf("a monitor blind during recovery passed: %s", inv.Detail)
	}
	bad := ok
	bad.Violations = []monitor.Violation{{Kind: monitor.ViolMonotonicity, DeviceToken: "d1"}}
	if invByName(t, judgeSoak(sched, d, d.Total.Emitted, bad, 0.95), InvSoakSafety).Passed {
		t.Error("a monitor violation passed")
	}
	dropped := ok
	dropped.ViolationsDropped = 3
	if invByName(t, judgeSoak(sched, d, d.Total.Emitted, dropped, 0.95), InvSoakSafety).Passed {
		t.Error("violations counted past the retained bound passed")
	}
}

// ---- refused scenarios and the live-state deadline -------------------------------------

// A scenario whose tick also posts Locations is refused before anything is provisioned:
// the reconciliation counts Measurements only, so a healthy run would report every
// Location it accepted as a lost event.
func TestSoakRefusesAMixedEventScenario(t *testing.T) {
	for _, id := range []string{"fleetpulse", "harborpulse"} {
		p := soakTestProfile()
		p.Manifest = id
		_, err := p.schedule()
		if err == nil {
			t.Errorf("%s: a soak of a scenario that also emits Locations was accepted", id)
			continue
		}
		for _, want := range []string{id, "Measurements only"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: the refusal %q does not name %q", id, err, want)
			}
		}
		// The L1 run reconciles the same way, and is refused by the same gate.
		if err := (Profile{Manifest: id}).withDefaults().Validate(); err == nil {
			t.Errorf("%s: an L1 run of a scenario that also emits Locations was accepted", id)
		}
	}
	// The counterweight: a Measurement-only scenario still validates.
	if _, err := soakTestProfile().schedule(); err != nil {
		t.Errorf("devicepulse was refused: %v", err)
	}
}

// slowReconcile is a store whose storage reconciliation takes until `until` on the clock:
// its first count waits (briefly, in real time) for the live-state wait to finish, then
// moves the clock on — so a verdict that looks at the state only AFTER reconciling looks
// at it late.
//
// "Finish" means the wait has TAKEN ITS CLOCK READING for the read that ended it, not merely
// that the read closed liveStates.done: the read closes done from inside states(), and the
// wait reads the clock only after states() returns. Releasing the gate on done alone let
// this goroutine jump the shared clock to `until` in that gap, so a state that caught up in
// time was stamped 480s and judged LATE (a rare flake under load). gate is therefore closed
// by observedClock, which fires after the reading it hands the wait.
type slowReconcile struct {
	*storeFake
	clock *lockedClock
	gate  <-chan struct{}
	until time.Time
	once  sync.Once
}

// observedClock is the clock the live-state wait times itself by. Once the live state's
// done channel is closed, the next Now it serves — the wait's reading for the ending read —
// is handed back first and only then closes observed, releasing slowReconcile.
type observedClock struct {
	*lockedClock
	done     <-chan struct{}
	observed chan struct{}
	once     sync.Once
}

func (c *observedClock) Now() time.Time {
	now := c.lockedClock.Now()
	select {
	case <-c.done:
		c.once.Do(func() { close(c.observed) })
	default:
	}
	return now
}

func (s *slowReconcile) Count(ctx context.Context, w Window) (int64, error) {
	s.once.Do(func() {
		select {
		case <-s.gate:
		case <-time.After(2 * time.Second):
		}
		s.clock.advanceTo(s.until)
	})
	return s.storeFake.Count(ctx, w)
}

// The live state is judged against the deadline the invariant advertises — StateTimeout
// after the DRIVE ended — and is watched while the storage reconciliation runs, not after
// it. Reconciliation here ends three minutes past that deadline in every case.
//
//   - caught up in time (4m27s after the drive): passes, however long reconciliation took;
//   - caught up late (seen 5m2s after, deadline 5m): fails as LATE — a fresh timeout from
//     the start of the wait, or a read accepted without asking when it completed, passes it;
//   - never caught up: fails as BEHIND.
func TestSoakStateIsJudgedByTheDeadlineAfterTheDrive(t *testing.T) {
	sched, rig, d := healthySoak(t)
	p := soakTestProfile()
	p.StateTimeout = 5 * time.Minute
	p.QuiescePoll = 0
	deadline := d.End.Add(p.StateTimeout)

	run := func(t *testing.T, caughtUpAfterDrive time.Duration) Invariant {
		t.Helper()
		// The wait starts after the monitor drain: two minutes of the five already gone.
		clock := &lockedClock{now: d.End.Add(2 * time.Minute)}
		states := &liveStates{clock: clock, cost: 7 * time.Second, caughtUpAt: d.End.Add(caughtUpAfterDrive),
			deadline: deadline, done: make(chan struct{})}
		store := rig.store()
		waitClock := &observedClock{lockedClock: clock, done: states.done, observed: make(chan struct{})}
		slow := &slowReconcile{storeFake: store, clock: clock, gate: waitClock.observed, until: d.End.Add(8 * time.Minute)}
		s := soakSettle{counter: slow, reader: store, ledger: rig.ledger, devices: rig.devices, states: states, clock: waitClock}
		rep, err := s.verdict(context.Background(), sched, d, cleanSafety(len(rig.tickAt)), p)
		if err != nil {
			t.Fatal(err)
		}
		if !clock.Now().After(deadline) {
			t.Fatalf("reconciliation ended at %s, not after the deadline: the case proves nothing", clock.Now().Sub(d.End))
		}
		inv := invariantByName(rep.Invariants, InvStateCaughtUp)
		if inv == nil {
			t.Fatal("no state invariant")
		}
		// Every other invariant holds, so the state verdict is the whole verdict.
		if rep.Passed() != inv.Passed {
			t.Fatalf("the report passed=%v but the state invariant passed=%v:\n%s", rep.Passed(), inv.Passed, rep.Human())
		}
		return *inv
	}

	t.Run("in time", func(t *testing.T) {
		if inv := run(t, 4*time.Minute+25*time.Second); !inv.Passed {
			t.Errorf("a state caught up before the deadline failed because reconciliation outlasted it: %s", inv.Detail)
		}
	})
	t.Run("late", func(t *testing.T) {
		inv := run(t, 5*time.Minute+time.Second)
		if inv.Passed {
			t.Fatalf("a state that caught up only after the deadline passed: %s", inv.Detail)
		}
		if !strings.Contains(inv.Detail, "LATE") {
			t.Errorf("the late state is not reported as late: %s", inv.Detail)
		}
	})
	t.Run("never", func(t *testing.T) {
		inv := run(t, time.Hour)
		if inv.Passed || !strings.Contains(inv.Detail, "BEHIND") {
			t.Errorf("a state that never caught up: %+v", inv)
		}
	})
}
