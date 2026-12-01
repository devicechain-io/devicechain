// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package loadtest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/graphqlws"
	"github.com/devicechain-io/dc-microservice/userclient"
	"github.com/devicechain-io/dc-simulator/loadtest/monitor"
	"github.com/devicechain-io/dc-simulator/sim"
)

// The L4 soak/spike endurance profile (research/load-test-harness.md, roadmap L4).
//
// L1 holds ONE steady rate and reconciles. A platform can pass that and still fail an
// endurance run: a backlog the spike builds may never drain, a buffer that grows with
// time may run out an hour in, a rate that was fine at minute one may be shed at minute
// forty. So this profile drives a FIXED, DETERMINISTIC schedule of four phases over one
// drive, with the live safety monitor subscribed across all of them:
//
//	baseline  -> a quiet reference rate
//	sustained -> the declared working rate, held for most of the run
//	spike     -> a short burst well above it
//	recovery  -> back down, to show the platform returns to its working rate
//
// and then, once recovery has ended, reconciles every accepted event by identity across
// the WHOLE drive (L1's reconcileDrive) and waits for the live device state to reach
// every device's last accepted event. Each phase records its own boundaries and the load
// it actually achieved, and a phase that applied less than its declared floor FAILS the
// run: an endurance verdict about a spike that never happened is the false green this
// profile exists to prevent.
//
// 🔴 THIS IS NOT A FAILOVER TEST, and must not be replaced by one. Nothing here restarts
// or kills a component: the question is whether the platform carries a changing load for
// a long time without losing, duplicating or falling behind, and a failover oracle
// answers a different question.

// SoakPhaseName names one phase of the schedule.
type SoakPhaseName string

const (
	SoakBaseline  SoakPhaseName = "baseline"
	SoakSustained SoakPhaseName = "sustained"
	SoakSpike     SoakPhaseName = "spike"
	SoakRecovery  SoakPhaseName = "recovery"
)

// soakPhaseOrder is the only schedule shape the profile accepts. It is fixed rather than
// free-form so the oracle can name what each phase must show (the spike above sustained,
// recovery back at its floor) instead of judging an arbitrary list of rates.
var soakPhaseOrder = [...]SoakPhaseName{SoakBaseline, SoakSustained, SoakSpike, SoakRecovery}

// SoakPhase is one phase: how long it lasts and its rate as a multiple of the base rate
// (every device once per base emit interval). Its tick interval is the base interval
// divided by the multiplier.
type SoakPhase struct {
	Name       SoakPhaseName
	Duration   time.Duration
	Multiplier float64
}

// DefaultSoakPhases is a fifteen-minute schedule: a minute at half rate, ten at the
// working rate, a minute at three times it, three to recover.
const DefaultSoakPhases = "baseline=1m@0.5,sustained=10m@1,spike=1m@3,recovery=3m@1"

// DefaultSoakLoadFloor is the share of each phase's planned events that must be accepted.
// The schedule is deterministic, so a healthy run accepts every planned event; the floor
// leaves room only for a few ticks the driver could not start on time.
const DefaultSoakLoadFloor = 0.95

// MaxSoakPlannedEvents bounds what a schedule may plan. The identity reconciliation keeps
// one 8-byte instant per accepted event for the whole drive (that is what lets it name a
// lost event), so it is the one structure that grows with the run; refusing a schedule
// that would plan more than this keeps a soak's memory bounded before it starts, rather
// than discovering the bound an hour in. 50M events is about 400 MB of ledger.
const MaxSoakPlannedEvents = 50_000_000

// minSoakInterval is the shortest tick interval a phase may ask for.
const minSoakInterval = time.Millisecond

// Soak invariant names.
const (
	// InvSoakSchedule: every declared phase ran, in order, to its end, and every planned
	// tick was either driven or counted missed.
	InvSoakSchedule = "soak-schedule-complete"
	// InvSoakLoadFloor: every phase accepted at least the floor share of its planned events.
	InvSoakLoadFloor = "soak-load-floor"
	// InvSoakSpike: the spike was accepted at a higher rate than the sustained phase.
	InvSoakSpike = "soak-spike-applied"
	// InvSoakContinuity: the phases' accepted events sum to the drive's total and to the
	// identity ledger's, so no phase's events were lost between phases.
	InvSoakContinuity = "soak-ledger-continuity"
	// InvSoakSafety: the live safety monitor stayed clean and saw events in every phase.
	InvSoakSafety = "soak-safety-continuous"
)

// soakRequired is every invariant a soak report must carry to pass. A report missing one
// was not fully judged, whichever step dropped it.
var soakRequired = [...]string{
	InvSoakSchedule, InvSoakLoadFloor, InvSoakSpike, InvSoakContinuity, InvSoakSafety,
	InvLoadApplied, InvCleanDrive, InvCompleteness, InvIdentity, InvStateCaughtUp,
}

// ParseSoakPhases reads "name=duration@multiplier,..." (DefaultSoakPhases is an example).
// It parses only; validateSoakPhases decides whether the schedule is one the oracle can judge.
func ParseSoakPhases(s string) ([]SoakPhase, error) {
	var out []SoakPhase
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		name, rest, ok := strings.Cut(part, "=")
		if !ok {
			return nil, fmt.Errorf("phase %q: want name=duration@multiplier", part)
		}
		durS, multS, ok := strings.Cut(rest, "@")
		if !ok {
			return nil, fmt.Errorf("phase %q: want name=duration@multiplier", part)
		}
		d, err := time.ParseDuration(strings.TrimSpace(durS))
		if err != nil {
			return nil, fmt.Errorf("phase %q: duration: %w", part, err)
		}
		m, err := strconv.ParseFloat(strings.TrimSpace(multS), 64)
		if err != nil {
			return nil, fmt.Errorf("phase %q: multiplier: %w", part, err)
		}
		out = append(out, SoakPhase{Name: SoakPhaseName(strings.TrimSpace(name)), Duration: d, Multiplier: m})
	}
	return out, nil
}

// soakSchedule is a validated phase list over a base interval. Every quantity it derives
// is computed, not stored per tick, so planning a month-long soak allocates nothing.
type soakSchedule struct {
	base   time.Duration
	phases []SoakPhase
}

func (s soakSchedule) interval(i int) time.Duration {
	return time.Duration(float64(s.base) / s.phases[i].Multiplier)
}

// plannedTicks is how many ticks phase i schedules: one at its start and one every
// interval while still inside it.
func (s soakSchedule) plannedTicks(i int) int64 {
	iv := s.interval(i)
	return int64((s.phases[i].Duration + iv - 1) / iv)
}

func (s soakSchedule) startOffset(i int) time.Duration {
	var off time.Duration
	for j := 0; j < i; j++ {
		off += s.phases[j].Duration
	}
	return off
}

func (s soakSchedule) endOffset(i int) time.Duration { return s.startOffset(i) + s.phases[i].Duration }

func (s soakSchedule) total() time.Duration { return s.startOffset(len(s.phases)) }

// plannedEvents is how many events the whole schedule plans for n devices.
func (s soakSchedule) plannedEvents(n int) int64 {
	var t int64
	for i := range s.phases {
		t += s.plannedTicks(i) * int64(n)
	}
	return t
}

// validateSoakPhases refuses a schedule the oracle could not judge.
func validateSoakPhases(phases []SoakPhase, base time.Duration) (soakSchedule, error) {
	if len(phases) != len(soakPhaseOrder) {
		return soakSchedule{}, fmt.Errorf("a soak schedule has exactly %d phases (%v), got %d", len(soakPhaseOrder), soakPhaseOrder, len(phases))
	}
	for i, ph := range phases {
		if ph.Name != soakPhaseOrder[i] {
			return soakSchedule{}, fmt.Errorf("phase %d is %q; the schedule is %v, in that order", i+1, ph.Name, soakPhaseOrder)
		}
		if ph.Duration <= 0 {
			return soakSchedule{}, fmt.Errorf("phase %s: duration %s must be positive", ph.Name, ph.Duration)
		}
		if !(ph.Multiplier > 0) || math.IsInf(ph.Multiplier, 0) {
			return soakSchedule{}, fmt.Errorf("phase %s: multiplier %v must be a positive number", ph.Name, ph.Multiplier)
		}
	}
	s := soakSchedule{base: base, phases: phases}
	for i, ph := range phases {
		iv := s.interval(i)
		if iv < minSoakInterval {
			return soakSchedule{}, fmt.Errorf("phase %s: interval %s (base %s / %v) is below %s", ph.Name, iv, base, ph.Multiplier, minSoakInterval)
		}
		if ph.Duration < iv {
			return soakSchedule{}, fmt.Errorf("phase %s: duration %s is shorter than one of its intervals (%s), so it never holds its rate", ph.Name, ph.Duration, iv)
		}
	}
	baseline, sustained, spike, recovery := phases[0], phases[1], phases[2], phases[3]
	if baseline.Multiplier > sustained.Multiplier {
		return soakSchedule{}, fmt.Errorf("baseline (x%v) is above sustained (x%v): a baseline is the quiet reference", baseline.Multiplier, sustained.Multiplier)
	}
	if spike.Multiplier <= math.Max(sustained.Multiplier, math.Max(baseline.Multiplier, recovery.Multiplier)) {
		return soakSchedule{}, fmt.Errorf("spike (x%v) is not above every other phase: a spike that is not one tests nothing a steady run does not", spike.Multiplier)
	}
	return s, nil
}

// SoakProfile is one soak run's configuration: the L1 Profile (scenario, seed, devices,
// the BASE emit interval, the quiesce and state settings, the overall MinAccepted floor)
// plus the phase schedule. Profile.Hold is not set by the caller; it is the schedule's length.
type SoakProfile struct {
	Profile
	Phases []SoakPhase
	// LoadFloor is the share (0,1] of each phase's planned events it must accept; 0 is
	// DefaultSoakLoadFloor.
	LoadFloor float64
	// MonitorCohort is how many devices the live safety monitor watches; 0 is
	// DefaultMonitorCohort.
	MonitorCohort int
}

func (p SoakProfile) withDefaults() SoakProfile {
	if p.LoadFloor == 0 {
		p.LoadFloor = DefaultSoakLoadFloor
	}
	if p.MonitorCohort <= 0 {
		p.MonitorCohort = DefaultMonitorCohort
	}
	return p
}

// schedule validates the profile and returns its schedule.
func (p SoakProfile) schedule() (soakSchedule, error) {
	if p.Hold != 0 {
		return soakSchedule{}, fmt.Errorf("a soak's length is its phase schedule; hold %s must not be set", p.Hold)
	}
	if p.Steady != nil && p.Steady.Path != "" {
		return soakSchedule{}, fmt.Errorf("the steady-state marker is not supported on a soak: its load is not steady by design")
	}
	if p.AggregateLedger != "" {
		return soakSchedule{}, fmt.Errorf("the aggregate ledger is not supported on a soak; it reconciles every event by identity")
	}
	if p.StateTimeout <= 0 {
		return soakSchedule{}, fmt.Errorf("a soak reconciles the final device state after recovery; state timeout must be positive")
	}
	if !(p.LoadFloor > 0 && p.LoadFloor <= 1) {
		return soakSchedule{}, fmt.Errorf("load floor %v must be in (0, 1]", p.LoadFloor)
	}
	s, err := validateSoakPhases(p.Phases, p.Load().Interval())
	if err != nil {
		return soakSchedule{}, err
	}
	// The L1 checks, with the schedule's length standing in for the hold.
	l1 := p.Profile
	l1.Hold = s.total()
	if err := l1.Validate(); err != nil {
		return soakSchedule{}, err
	}
	return s, nil
}

// soakClock is the drive's time source. The wall clock is production; tests step a fake.
type soakClock interface {
	Now() time.Time
	// SleepUntil returns at t, or with ctx's error once it is cancelled. A t already past
	// returns at once (still reporting a cancelled ctx).
	SleepUntil(ctx context.Context, t time.Time) error
}

type wallClock struct{}

func (wallClock) Now() time.Time { return time.Now() }

func (wallClock) SleepUntil(ctx context.Context, t time.Time) error {
	d := time.Until(t)
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// soakDriveDeps is what driveSoak drives: the clock, the driver's counters, one whole tick
// of the scenario, and the live monitor's running counts.
type soakDriveDeps struct {
	clock   soakClock
	stats   *sim.Stats
	devices int
	tick    func(ctx context.Context)
	// observe returns the monitor's running (observed, violations); nil reads zero.
	observe func() (observed, violations int)
}

// SoakPhaseResult is one phase's record: its scheduled and actual boundaries, what it
// planned, and what it applied (the embedded ledger is this phase's share of the drive's
// counters, its achieved rate over the phase's actual span).
type SoakPhaseResult struct {
	Name               SoakPhaseName `json:"name"`
	Multiplier         float64       `json:"multiplier"`
	IntervalSecs       float64       `json:"intervalSeconds"`
	ScheduledStartSecs float64       `json:"scheduledStartSeconds"`
	ScheduledEndSecs   float64       `json:"scheduledEndSeconds"`
	StartedAt          time.Time     `json:"startedAt"`
	EndedAt            time.Time     `json:"endedAt"`
	PlannedTicks       int64         `json:"plannedTicks"`
	// MissedTicks are ticks not started before the next one was due, because an earlier
	// tick overran. They are counted, never caught up in a burst: a burst would apply a
	// rate the schedule did not declare.
	MissedTicks   int64   `json:"missedTicks"`
	PlannedEvents int64   `json:"plannedEvents"`
	TargetRatePS  float64 `json:"targetRatePerSec"`
	EmitLedger
	MonitorObserved   int  `json:"monitorObserved"`
	MonitorViolations int  `json:"monitorViolations"`
	Completed         bool `json:"completed"`
}

// soakDrive is the drive's record. Its size is fixed by the schedule (one entry per
// phase), never by how long the soak ran.
type soakDrive struct {
	Start, End time.Time
	Phases     []SoakPhaseResult
	Total      sim.Snapshot
}

// driveSoak runs the schedule. Ticks are placed at fixed offsets from the drive's start —
// phase i's k-th tick at start + startOffset(i) + k*interval(i) — so the schedule is the
// same on every run whatever the clock does. A tick belongs to the phase that scheduled it,
// and each phase's ledger is the counter delta between its two boundaries; since a tick's
// emits all complete before it returns, the deltas are exact.
//
// A cancelled ctx stops between ticks and returns the record so far, the interrupted phase
// marked not completed, with ctx's error: no verdict, as for an aborted L1 drive.
func driveSoak(ctx context.Context, sched soakSchedule, deps soakDriveDeps) (soakDrive, error) {
	clock, stats := deps.clock, deps.stats
	observe := deps.observe
	if observe == nil {
		observe = func() (int, int) { return 0, 0 }
	}
	start := clock.Now()
	stats.Reset(start)
	d := soakDrive{Start: start, Phases: make([]SoakPhaseResult, 0, len(sched.phases))}
	prev := stats.Snapshot(start)
	prevObs, prevViol := observe()

	finish := func(err error) (soakDrive, error) {
		end := clock.Now()
		stats.Freeze(end)
		d.End = end
		d.Total = stats.Snapshot(end)
		return d, err
	}
	closePhase := func(res SoakPhaseResult, completed bool) {
		now := clock.Now()
		cur := stats.Snapshot(now)
		obs, viol := observe()
		res.EndedAt = now
		res.Completed = completed
		res.EmitLedger = EmitLedger{
			Accepted:       cur.Emitted - prev.Emitted,
			Shed:           cur.Shed - prev.Shed,
			Backpressured:  cur.Backpressured - prev.Backpressured,
			ConnectRefused: cur.ConnectRefused - prev.ConnectRefused,
			Failed:         cur.Failed - prev.Failed,
			Ticks:          cur.Ticks - prev.Ticks,
		}
		if span := now.Sub(res.StartedAt).Seconds(); span > 0 {
			res.AchievedRatePS = float64(res.Accepted) / span
		}
		res.MonitorObserved, res.MonitorViolations = obs-prevObs, viol-prevViol
		prev, prevObs, prevViol = cur, obs, viol
		d.Phases = append(d.Phases, res)
	}

	for i, ph := range sched.phases {
		iv := sched.interval(i)
		planned := sched.plannedTicks(i)
		phStart, phEnd := start.Add(sched.startOffset(i)), start.Add(sched.endOffset(i))
		res := SoakPhaseResult{
			Name: ph.Name, Multiplier: ph.Multiplier, IntervalSecs: iv.Seconds(),
			ScheduledStartSecs: sched.startOffset(i).Seconds(), ScheduledEndSecs: sched.endOffset(i).Seconds(),
			PlannedTicks: planned, PlannedEvents: planned * int64(deps.devices),
			TargetRatePS: float64(deps.devices) / iv.Seconds(),
		}
		if err := clock.SleepUntil(ctx, phStart); err != nil {
			res.StartedAt = clock.Now()
			closePhase(res, false)
			return finish(err)
		}
		res.StartedAt = clock.Now()
		for k := int64(0); k < planned; k++ {
			at := phStart.Add(time.Duration(k) * iv)
			if err := clock.SleepUntil(ctx, at); err != nil {
				closePhase(res, false)
				return finish(err)
			}
			next := at.Add(iv)
			if next.After(phEnd) {
				next = phEnd
			}
			if !clock.Now().Before(next) {
				res.MissedTicks++
				continue
			}
			stats.Ticks.Add(1)
			deps.tick(ctx)
			if err := ctx.Err(); err != nil {
				closePhase(res, false)
				return finish(err)
			}
		}
		if err := clock.SleepUntil(ctx, phEnd); err != nil {
			closePhase(res, false)
			return finish(err)
		}
		closePhase(res, true)
	}
	return finish(nil)
}

// judgeSoak is the soak's own verdict over a finished drive: the schedule ran, every phase
// met its floor, the spike was a spike, the phases account for every accepted event, and
// the monitor watched throughout. It is pure, so every branch is unit-tested.
func judgeSoak(sched soakSchedule, d soakDrive, ledgerAccepted int64, safety monitor.Report, floor float64) []Invariant {
	return []Invariant{
		judgeSchedule(sched, d),
		judgeFloor(d, floor),
		judgeSpike(d),
		judgeContinuity(d, ledgerAccepted),
		judgeSafety(sched, d, safety),
	}
}

func judgeSchedule(sched soakSchedule, d soakDrive) Invariant {
	inv := Invariant{Name: InvSoakSchedule}
	if len(d.Phases) != len(sched.phases) {
		inv.Detail = fmt.Sprintf("%d of %d phases ran", len(d.Phases), len(sched.phases))
		return inv
	}
	var parts []string
	for i, ph := range d.Phases {
		want := sched.phases[i]
		switch {
		case ph.Name != want.Name:
			inv.Detail = fmt.Sprintf("phase %d ran as %q, declared %q", i+1, ph.Name, want.Name)
			return inv
		case !ph.Completed:
			inv.Detail = fmt.Sprintf("phase %s did not run to its end", ph.Name)
			return inv
		case ph.PlannedTicks != sched.plannedTicks(i) || ph.Ticks+ph.MissedTicks != ph.PlannedTicks:
			inv.Detail = fmt.Sprintf("phase %s: %d ticks driven + %d missed != %d planned (declared %d)",
				ph.Name, ph.Ticks, ph.MissedTicks, ph.PlannedTicks, sched.plannedTicks(i))
			return inv
		}
		parts = append(parts, fmt.Sprintf("%s %.0fs-%.0fs", ph.Name, ph.ScheduledStartSecs, ph.ScheduledEndSecs))
	}
	inv.Passed = true
	inv.Detail = "every phase ran to its end, in order: " + strings.Join(parts, ", ")
	return inv
}

// phaseFloor is the accepted events a phase must reach: ceil(floor x planned).
func phaseFloor(planned int64, floor float64) int64 {
	return int64(math.Ceil(floor * float64(planned)))
}

func judgeFloor(d soakDrive, floor float64) Invariant {
	inv := Invariant{Name: InvSoakLoadFloor}
	if len(d.Phases) == 0 {
		inv.Detail = "no phase ran"
		return inv
	}
	var under, all []string
	for _, ph := range d.Phases {
		need := phaseFloor(ph.PlannedEvents, floor)
		line := fmt.Sprintf("%s accepted %d of %d planned (floor %d, %.1f/%.1f ev/s)",
			ph.Name, ph.Accepted, ph.PlannedEvents, need, ph.AchievedRatePS, ph.TargetRatePS)
		all = append(all, line)
		if ph.PlannedEvents <= 0 || ph.Accepted < need {
			under = append(under, line)
		}
	}
	if len(under) > 0 {
		inv.Detail = "BELOW THE LOAD FLOOR: " + strings.Join(under, "; ") + " — the run did not apply the load it declared"
		return inv
	}
	inv.Passed = true
	inv.Detail = strings.Join(all, "; ")
	return inv
}

func phaseByName(d soakDrive, n SoakPhaseName) *SoakPhaseResult {
	for i := range d.Phases {
		if d.Phases[i].Name == n {
			return &d.Phases[i]
		}
	}
	return nil
}

func judgeSpike(d soakDrive) Invariant {
	inv := Invariant{Name: InvSoakSpike}
	spike, sustained := phaseByName(d, SoakSpike), phaseByName(d, SoakSustained)
	switch {
	case spike == nil:
		inv.Detail = "no spike phase ran"
	case sustained == nil:
		inv.Detail = "no sustained phase ran to compare the spike with"
	case spike.Accepted <= 0 || spike.AchievedRatePS <= sustained.AchievedRatePS:
		inv.Detail = fmt.Sprintf("the spike accepted %.1f ev/s, not above sustained's %.1f ev/s: no spike was applied",
			spike.AchievedRatePS, sustained.AchievedRatePS)
	default:
		inv.Passed = true
		inv.Detail = fmt.Sprintf("spike accepted %.1f ev/s against sustained's %.1f ev/s", spike.AchievedRatePS, sustained.AchievedRatePS)
	}
	return inv
}

func judgeContinuity(d soakDrive, ledgerAccepted int64) Invariant {
	inv := Invariant{Name: InvSoakContinuity}
	var sum EmitLedger
	for _, ph := range d.Phases {
		sum.Accepted += ph.Accepted
		sum.Shed += ph.Shed
		sum.Backpressured += ph.Backpressured
		sum.ConnectRefused += ph.ConnectRefused
		sum.Failed += ph.Failed
	}
	t := d.Total
	if sum.Accepted != t.Emitted || sum.Accepted != ledgerAccepted ||
		sum.Shed != t.Shed || sum.Backpressured != t.Backpressured ||
		sum.ConnectRefused != t.ConnectRefused || sum.Failed != t.Failed {
		inv.Detail = fmt.Sprintf("the phases do not account for the drive: phases accepted %d, drive %d, identity ledger %d; "+
			"phases shed/backpressured/connect-refused/failed %d/%d/%d/%d, drive %d/%d/%d/%d",
			sum.Accepted, t.Emitted, ledgerAccepted, sum.Shed, sum.Backpressured, sum.ConnectRefused, sum.Failed,
			t.Shed, t.Backpressured, t.ConnectRefused, t.Failed)
		return inv
	}
	inv.Passed = true
	inv.Detail = fmt.Sprintf("the phases account for all %d accepted events, and so does the identity ledger", sum.Accepted)
	return inv
}

func judgeSafety(sched soakSchedule, d soakDrive, safety monitor.Report) Invariant {
	inv := Invariant{Name: InvSoakSafety}
	if len(d.Phases) != len(sched.phases) {
		inv.Detail = "inconclusive: not every phase ran"
		return inv
	}
	var blind []string
	for _, ph := range d.Phases {
		if ph.MonitorObserved <= 0 {
			blind = append(blind, string(ph.Name))
		}
	}
	violations := len(safety.Violations) + safety.ViolationsDropped
	switch {
	case len(blind) > 0:
		inv.Detail = fmt.Sprintf("the monitor observed nothing during %s: it was not watching across the whole soak", strings.Join(blind, ", "))
	case !safety.Passed():
		inv.Detail = fmt.Sprintf("the monitor recorded %d violation(s) over %d observed events", violations, safety.Observed)
	default:
		inv.Passed = true
		inv.Detail = fmt.Sprintf("cohort %d watched across every phase: %d events, 0 violations", safety.Cohort, safety.Observed)
	}
	return inv
}

// SoakReport is one soak run's result.
type SoakReport struct {
	Manifest         string            `json:"manifest"`
	Seed             int64             `json:"seed"`
	Tenant           string            `json:"tenant"`
	StartedAt        time.Time         `json:"startedAt"`
	FinishedAt       time.Time         `json:"finishedAt"`
	BaseIntervalSecs float64           `json:"baseIntervalSeconds"`
	LoadFloor        float64           `json:"loadFloor"`
	MinAccepted      int64             `json:"minAccepted"`
	Phases           []SoakPhaseResult `json:"phases"`
	Drive            DriveStats        `json:"drive"`
	PersistedSeen    int64             `json:"persistedEvents"`
	Reached          bool              `json:"reachedTarget"`
	QuiesceSecs      float64           `json:"quiesceSeconds"`
	StateCaughtUp    *bool             `json:"stateCaughtUp,omitempty"`
	StateLagSecs     float64           `json:"stateLagSeconds,omitempty"`
	Identity         *IdentityReport   `json:"identity,omitempty"`
	Safety           monitor.Report    `json:"safety"`
	Invariants       []Invariant       `json:"invariants"`
}

// Passed requires every soak invariant AND the post-recovery reconciliation (counts,
// identity, live state) to be present and to hold. A report missing one was not fully
// judged — a reconciliation skipped is a failure, not an absence.
func (r *SoakReport) Passed() bool {
	if r.Identity == nil {
		return false
	}
	for _, name := range soakRequired {
		if invariantByName(r.Invariants, name) == nil {
			return false
		}
	}
	for _, inv := range r.Invariants {
		if !inv.Passed {
			return false
		}
	}
	return true
}

// JSON renders the report for a CI artifact.
func (r *SoakReport) JSON() ([]byte, error) { return json.MarshalIndent(r, "", "  ") }

// Human renders an operator summary: one line per phase, then the invariants.
func (r *SoakReport) Human() string {
	var b strings.Builder
	verdict := "FAIL"
	if r.Passed() {
		verdict = "PASS"
	}
	fmt.Fprintf(&b, "soak %s — %s (seed %d, tenant %s)\n", verdict, r.Manifest, r.Seed, r.Tenant)
	for _, ph := range r.Phases {
		fmt.Fprintf(&b, "  %-9s %5.0fs-%5.0fs x%-4g target %.1f ev/s, achieved %.1f ev/s — %s, ticks %d/%d (missed %d), monitor %d events\n",
			ph.Name, ph.ScheduledStartSecs, ph.ScheduledEndSecs, ph.Multiplier, ph.TargetRatePS, ph.AchievedRatePS,
			ph.outcome(), ph.Ticks, ph.PlannedTicks, ph.MissedTicks, ph.MonitorObserved)
	}
	fmt.Fprintf(&b, "  oracle: persisted %d, reached-target %v in %.0fs\n", r.PersistedSeen, r.Reached, r.QuiesceSecs)
	for _, inv := range r.Invariants {
		mark := "FAIL"
		if inv.Passed {
			mark = "ok"
		}
		fmt.Fprintf(&b, "  [%-4s] %s — %s\n", mark, inv.Name, inv.Detail)
	}
	for _, name := range soakRequired {
		if invariantByName(r.Invariants, name) == nil {
			fmt.Fprintf(&b, "  [FAIL] %s — not checked\n", name)
		}
	}
	return b.String()
}

// soakSettle is the post-recovery half of a soak: the read-backs it reconciles against.
// Separate from RunSoak so the whole verdict is unit-tested with fakes.
type soakSettle struct {
	counter eventCounter
	reader  identityReader
	ledger  *sim.IdentityLedger
	devices []string
	// states reads the live device state; clock times the wait against its deadline.
	states stateReader
	clock  soakClock
}

// verdict judges the finished drive, then reconciles every accepted event by identity over
// the whole drive window while it watches the final device state, and assembles the report.
func (s soakSettle) verdict(ctx context.Context, sched soakSchedule, d soakDrive, safety monitor.Report, p SoakProfile) (*SoakReport, error) {
	invariants := judgeSoak(sched, d, s.ledger.Totals().Accepted, safety, p.LoadFloor)
	// The live state is watched from now, ALONGSIDE the storage reconciliation, against the
	// absolute deadline the invariant advertises: StateTimeout after the drive ended. Waited
	// for after the identity reads instead, a long reconciliation would either fail a healthy
	// run (looked at too late) or, given a fresh timeout, pass a state that caught up only
	// after the deadline.
	stateCtx, cancelState := context.WithCancel(ctx)
	defer cancelState()
	stateDone := make(chan soakStateOutcome, 1)
	go func() { stateDone <- s.awaitState(stateCtx, d.End, d.End.Add(p.StateTimeout), p.QuiescePoll) }()

	v, err := reconcileDrive(ctx, s.counter, s.reader, s.ledger, s.devices, d.Total, deriveWindow(d.Start, d.End), d.End, p.Profile)
	if err != nil {
		return nil, err
	}
	invariants = append(invariants, v.Invariants...)
	st := <-stateDone
	if st.err != nil {
		return nil, st.err
	}
	inv, caughtUp, lag := st.inv, st.caughtUp, st.lag
	invariants = append(invariants, inv)
	return &SoakReport{
		Seed:             p.Seed,
		Manifest:         p.Manifest,
		StartedAt:        d.Start.UTC(),
		FinishedAt:       time.Now().UTC(),
		BaseIntervalSecs: sched.base.Seconds(),
		LoadFloor:        p.LoadFloor,
		MinAccepted:      p.MinAccepted,
		Phases:           d.Phases,
		Drive:            newDriveStats(len(s.devices), float64(sched.plannedEvents(len(s.devices)))/sched.total().Seconds(), d.Total, d.Start, d.End),
		PersistedSeen:    v.Quiesce.Persisted,
		Reached:          v.Quiesce.Reached,
		QuiesceSecs:      v.Quiesce.Elapsed.Seconds(),
		StateCaughtUp:    &caughtUp,
		StateLagSecs:     lag.Seconds(),
		Identity:         &v.Identity,
		Safety:           safety,
		Invariants:       invariants,
	}, nil
}

// soakStateOutcome is the live-state wait's result, handed back from its goroutine.
type soakStateOutcome struct {
	inv      Invariant
	caughtUp bool
	lag      time.Duration
	err      error
}

// awaitState waits, by deadline, for the live state to reach every device's last accepted
// event in the ledger.
func (s soakSettle) awaitState(ctx context.Context, end, deadline time.Time, poll time.Duration) soakStateOutcome {
	want, unparsed := s.ledger.LatestAccepted()
	if unparsed > 0 {
		// The simulator formats every occurredTime itself, so this is a harness defect, and
		// the ledger cannot say what was accepted.
		return soakStateOutcome{inv: Invariant{Name: InvStateCaughtUp, Passed: false,
			Detail: fmt.Sprintf("inconclusive: %d accepted events' times could not be recorded, so the ledger cannot say what the live state should hold", unparsed)}}
	}
	res, lag, err := awaitStateBy(ctx, s.states, want, poll, end, deadline, s.clock)
	if err != nil {
		return soakStateOutcome{err: fmt.Errorf("live-state read-back: %w", err)}
	}
	return soakStateOutcome{inv: StateInvariant(res, lag), caughtUp: res.CaughtUp, lag: lag}
}

// RunSoak runs the soak profile end to end against the platform the handshake points at:
// provision, subscribe the live safety monitor, drive the four phases, let the tail land,
// stop the monitor, then reconcile every accepted event by identity and wait for the live
// state. An aborted drive returns an error and no verdict.
func RunSoak(ctx context.Context, hs *sim.Handshake, p SoakProfile) (*SoakReport, error) {
	p = p.withDefaults()
	p.Profile = p.Profile.withSoakDefaults()
	sched, err := p.schedule()
	if err != nil {
		return nil, err
	}
	eventEndpoint, err := httpGraphQLFromWS(hs.Endpoints.EventMgmtWS)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(hs.Endpoints.DeviceStateGraphQL) == "" {
		return nil, fmt.Errorf("handshake has no endpoints.deviceStateGraphQL — a soak reconciles the final device state over device-state's tenant API; re-create the sim record with a current dcctl")
	}
	driver, err := sim.NewSim(p.Manifest, p.Seed, p.Load())
	if err != nil {
		return nil, err
	}
	deviceCount := sim.DeviceCount(driver.Manifest())
	if n := sched.plannedEvents(deviceCount); n > MaxSoakPlannedEvents {
		return nil, fmt.Errorf("the schedule plans %d events for %d devices, above %d: the identity ledger keeps every accepted event for the whole drive; shorten the schedule or lower the rate", n, deviceCount, MaxSoakPlannedEvents)
	}
	rt, err := sim.NewRuntime(hs, p.Load(), deviceCount)
	if err != nil {
		return nil, err
	}
	rt.Identity = sim.NewIdentityLedger()

	need := monitorLifetimeFor(sched.total())
	monitorToken, err := pinnedToken(ctx, rt.Session, need)
	if err != nil {
		if errors.Is(err, userclient.ErrTokenLifetimeTooShort) {
			return nil, tokenLifetimeRefusal(need, err)
		}
		return nil, fmt.Errorf("fetching the monitor's access token: %w", err)
	}

	counter := newRetryingCounter(&graphqlEventCounter{session: rt.Session, endpoint: eventEndpoint})
	if err := requireCleanTenant(ctx, counter); err != nil {
		return nil, err
	}
	if err := driver.Bootstrap(ctx, rt); err != nil {
		return nil, fmt.Errorf("bootstrap: %w", err)
	}
	tokens := cohortTokens(rt, p.MonitorCohort)
	if len(tokens) == 0 {
		return nil, fmt.Errorf("no devices provisioned to monitor")
	}
	mon, err := monitor.Dial(ctx, hs.Endpoints.EventMgmtWS, monitorToken, graphqlws.WithHost(hs.HostHeader))
	if err != nil {
		return nil, err
	}
	if err := mon.Watch(ctx, tokens); err != nil {
		_ = mon.Stop()
		return nil, err
	}
	if err := awaitStart(ctx, p.StartAt); err != nil {
		_ = mon.Stop()
		return nil, fmt.Errorf("waiting for the start instant: %w", err)
	}

	d, err := driveSoak(ctx, sched, soakDriveDeps{
		clock: wallClock{}, stats: &rt.Stats, devices: len(rt.Devices),
		tick:    func(ctx context.Context) { _ = driver.Tick(ctx, rt) },
		observe: mon.Counts,
	})
	if err != nil {
		_ = mon.Stop()
		return nil, fmt.Errorf("soak aborted in phase %s: %w", abortedPhase(d), err)
	}
	// Let the tail land so the monitor covers the end of recovery, then stop it.
	select {
	case <-ctx.Done():
		_ = mon.Stop()
		return nil, fmt.Errorf("soak aborted after the drive: %w", ctx.Err())
	case <-time.After(monitorDrainWait):
	}
	_ = mon.Stop()

	settle := soakSettle{
		counter: counter,
		reader:  &graphqlIdentityReader{session: rt.Session, endpoint: eventEndpoint},
		ledger:  rt.Identity,
		devices: deviceTokens(rt.Devices),
		states:  &presenceOracle{session: rt.Session, endpoint: hs.Endpoints.DeviceStateGraphQL},
		clock:   wallClock{},
	}
	report, err := settle.verdict(ctx, sched, d, mon.Report(), p)
	if err != nil {
		return nil, err
	}
	report.Tenant = hs.Tenant
	return report, nil
}

// withSoakDefaults is withDefaults for the fields a soak uses, leaving Hold unset (the
// schedule is the soak's length).
func (p Profile) withSoakDefaults() Profile {
	hold := p.Hold
	p = p.withDefaults()
	p.Hold = hold
	return p
}

// abortedPhase names the phase a drive stopped in.
func abortedPhase(d soakDrive) string {
	if n := len(d.Phases); n > 0 && !d.Phases[n-1].Completed {
		return string(d.Phases[n-1].Name)
	}
	return "(between phases)"
}
