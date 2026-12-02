// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package loadtest is the ADR-064 correctness-under-load harness: a driver +
// oracle layered on the sim subsystem (ADR-035/050), not a second sim and not a
// backdoor. The driver reuses the sim's seeded-deterministic populations, real
// device-plane ingress, and per-tenant governance; the oracle reads back
// resolved/persisted platform truth over the same tenant-scoped GraphQL a real
// client uses (the fidelity rule) and asserts feature invariants still hold at
// load.
//
// This is L1 — the aggregate-reconciliation base layer of the execution spec
// (research/load-test-harness.md §4.1): drive a known, counted volume of events
// and assert `persisted == accepted` after quiesce, the whole-fleet completeness
// pre-check, then reconcile every stored event against the emit ledger by identity
// (identity.go) — equal totals alone can hide a lost event offset by a duplicate —
// which catches the at-most-once dropped-event class (ADR-030) and the duplicate
// class at O(events) read cost. Planted probes (alarm/command/detection/isolation), the safety-continuous
// live monitor, and the tiered ADR-063 contention profile layer on top of it in
// later slices.
package loadtest

import (
	"fmt"
	"time"

	"github.com/devicechain-io/dc-simulator/sim"
)

// Default quiesce parameters. After the driver stops emitting, persisted rows
// keep landing as the pipeline drains its lag; the oracle polls the windowed
// event count until it reaches the accepted target, then reconciles.
// QuiesceTimeout backstops a count that never reaches the target — a drop, or
// lag that never drained; itself a finding, not a pass (research/load-test-harness.md §4).
const (
	DefaultQuiescePoll    = 2 * time.Second
	DefaultQuiesceTimeout = 2 * time.Minute
	// DefaultQuiesceSettle is how long the oracle keeps watching the count after it
	// first reaches the accepted target, to catch a PROMPT over-persist (e.g. a
	// resolve/detect/dispatch path that double-writes within a few seconds) that
	// exit-on-first-reach would otherwise miss as a false completeness pass. It is
	// deliberately NOT sized to the redelivery window: a redelivery double-persist
	// lands up to ackWait (60s, core/messaging) after the lost ack, and that
	// induced-redelivery exactly-once class is owned by the durability rig
	// (ADR-030, core/messaging lifecycle_durability_test) which deliberately forces
	// the restart/gap — paying a flat 60s settle on every run to re-prove it here
	// would only duplicate that coverage. 5s matches the alarm/command settle and
	// keeps local iteration cheap; a longer watch is available via --quiesce-settle.
	// (BOUNDED OBSERVATION: an over-persist beyond this window is out of scope.)
	DefaultQuiesceSettle = 5 * time.Second
	// DefaultHold is the steady-state emit window for a modest CI-tier run.
	DefaultHold = 30 * time.Second
	// DefaultMinAccepted is the floor of accepted events a run must apply before
	// its verdict counts — a release GATE must exercise real load, so a job that
	// lost its load flags and drove a handful of events fails rather than
	// certifying "correctness under load" it never tested.
	DefaultMinAccepted = 1000
	// DefaultStateTimeout is how long after the drive the live device state may take to
	// reach every device's last accepted event (the state-caught-up invariant). It is the
	// command line's default rather than withDefaults', because 0 is meaningful: it turns
	// the check off.
	DefaultStateTimeout = 5 * time.Minute
)

// Profile is one load-test run's configuration. Manifest/Seed/Devices/
// EmitInterval/Concurrency size the driver (reusing sim.Load's knobs — the #457
// configurable-load work); Hold is how long to emit at that load; the Quiesce*
// fields tune the oracle's settle detection.
//
// Determinism is a hard ADR-064 requirement: (Manifest, Seed, Devices,
// EmitInterval) fully determine which tokens emit what, so a correctness failure
// is reproducible. Hold and the Quiesce* fields affect how much load is applied
// and how long the oracle waits, not what is emitted.
type Profile struct {
	// Manifest is the sim scenario id (e.g. "buildingpulse"); Seed makes its
	// population deterministic (ADR-050).
	Manifest string
	Seed     int64

	// Devices overrides the scenario's population size (0 = the scenario's own
	// count). EmitInterval overrides the tick cadence (0 = the 5s demo cadence).
	// Concurrency bounds in-flight emits (0 = derived from device count).
	Devices      int
	EmitInterval time.Duration
	Concurrency  int

	// Hold is how long to emit at steady state before stopping and reconciling.
	Hold time.Duration

	// MinAccepted is the floor of accepted events the run must apply for its
	// verdict to count (0 = DefaultMinAccepted). Below it the run fails as a
	// trivial smoke rather than certifying load it never applied.
	MinAccepted int64

	// QuiescePoll/QuiesceTimeout tune the oracle's read-back cadence and the
	// backstop for a count that never reaches the accepted target; QuiesceSettle is
	// how long the oracle keeps watching after first-reach to catch a late
	// over-persist (see the Default* constants).
	QuiescePoll    time.Duration
	QuiesceTimeout time.Duration
	QuiesceSettle  time.Duration

	// StateTimeout is how long after the drive the live device state may take to reach
	// every device's last accepted event (InvStateCaughtUp). 0 does not check it: it is NOT
	// defaulted here, so a harness that builds a Profile without it runs as it always has,
	// and cmd/loadtest supplies DefaultStateTimeout unless told otherwise.
	StateTimeout time.Duration

	// Steady, when set, writes the steady-state marker for this drive (see SteadyMarker).
	Steady *SteadyMarker

	// AggregateLedger, when set, is where the run writes its expected per-device aggregates (see
	// AggregateLedger) for the aggregate identity oracle to check against the store. A run that
	// cannot write it fails: a requested artifact is not best-effort.
	AggregateLedger string

	// StartAt, when set, holds the drive until that instant (after provisioning). N harnesses
	// given the same instant start their steady windows together; see the multi-harness driver.
	StartAt time.Time
}

// Load returns the sim load profile this run drives with.
func (p Profile) Load() sim.Load {
	return sim.Load{
		DeviceCount:  p.Devices,
		EmitInterval: p.EmitInterval,
		Concurrency:  p.Concurrency,
	}
}

// withDefaults fills unset optional fields with their defaults. It does not
// touch the deterministic emission inputs (Manifest/Seed/Devices/EmitInterval).
func (p Profile) withDefaults() Profile {
	if p.Hold <= 0 {
		p.Hold = DefaultHold
	}
	if p.MinAccepted <= 0 {
		p.MinAccepted = DefaultMinAccepted
	}
	if p.QuiescePoll <= 0 {
		p.QuiescePoll = DefaultQuiescePoll
	}
	if p.QuiesceTimeout <= 0 {
		p.QuiesceTimeout = DefaultQuiesceTimeout
	}
	if p.QuiesceSettle <= 0 {
		p.QuiesceSettle = DefaultQuiesceSettle
	}
	return p
}

// Validate rejects a profile that cannot be run as asked rather than silently
// substituting a value — the same house rule as sim.Load.Validate. It also
// enforces that the sim load profile is itself legal.
func (p Profile) Validate() error {
	if p.Manifest == "" {
		return fmt.Errorf("manifest is required")
	}
	if err := p.Steady.Validate(p.Hold); err != nil {
		return err
	}
	// 🔴 REFUSE A SCENARIO THAT GENERATES NOTHING, UP FRONT — before Run provisions a
	// topology, before NewRuntime opens a session, and above all before the hold window.
	//
	// Without this the run is not merely wasted, it MISREPORTS ITS OWN FAILURE: the
	// driver emits nothing, the oracle reconciles 0 persisted against 0 accepted (which
	// passes), and the verdict turns on the MinAccepted floor, whose message is about a
	// job that lost its load flags. An operator reading it goes looking for a missing
	// --devices. Nothing downstream can name the real cause, because by then the only
	// evidence left is a zero.
	//
	// It lives HERE rather than in Run because Validate is the one gate every harness
	// shares — Run, RunMonitored, RunSelftest and the contention config all call it —
	// so a harness added later inherits the refusal instead of having to remember it.
	//
	// An UNREGISTERED id is deliberately not this check's business: it falls through to
	// sim.NewSim, which already reports it with the known-ids list. Reporting it twice
	// in two voices is how a caller learns to read neither.
	if m, ok := sim.ScenarioManifest(p.Manifest); ok && m.DevicesPublishTheirOwnTelemetry {
		return fmt.Errorf("scenario %q publishes its telemetry from its own devices, not from "+
			"Sim.Tick, so a load run would drive it for the whole hold and accept zero events — "+
			"failing the min-accepted floor as though its load flags had been lost, rather than "+
			"reporting the scenario that emits nothing by design. Load-drivable scenarios: %v",
			p.Manifest, sim.LoadDrivableManifestIds())
	}
	// Refused for the same reason, before anything is provisioned: the reconciliation
	// counts and keys Measurements only, while the driver counts every event it posts as
	// accepted, so a scenario that also posts Locations would report a healthy run as
	// having lost one event in every few. Per-type reconciliation would lift this.
	if m, ok := sim.ScenarioManifest(p.Manifest); ok && m.TickEmitsNonMeasurementEvents {
		return fmt.Errorf("scenario %q emits events other than Measurements each tick, and a load "+
			"run reconciles Measurements only, so it would report every other accepted event as "+
			"lost; choose a scenario that emits only Measurements", p.Manifest)
	}
	if p.Hold < 0 {
		return fmt.Errorf("hold %s is negative", p.Hold)
	}
	if !p.StartAt.IsZero() && time.Until(p.StartAt) > MaxStartDelay {
		return fmt.Errorf("start-at %s is more than %s away", p.StartAt.UTC().Format(time.RFC3339), MaxStartDelay)
	}
	if p.QuiescePoll < 0 || p.QuiesceTimeout < 0 || p.QuiesceSettle < 0 {
		return fmt.Errorf("quiesce poll/timeout/settle must not be negative")
	}
	if p.StateTimeout < 0 {
		return fmt.Errorf("state timeout %s is negative (0 turns the live-state check off)", p.StateTimeout)
	}
	if p.MinAccepted < 0 {
		return fmt.Errorf("min accepted %d is negative", p.MinAccepted)
	}
	return p.Load().Validate()
}
