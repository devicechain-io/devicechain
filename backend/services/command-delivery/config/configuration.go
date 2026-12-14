// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"fmt"
	"math"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/governance"
)

const (
	// DefaultSweepIntervalSeconds is the cadence of the expiry + redelivery sweep that
	// times out stale commands and dispatches still-queued ones.
	//
	// 🔑 IT IS THE ONE INTERVAL HERE WITH NO ARGUMENT BEHIND ITS VALUE. The two below
	// each defend theirs at length; this one arrived as a bare constant and stayed. It
	// is now a default rather than a law, because it is also the interval that decides
	// user-visible latency: nothing dispatches on enqueue, so QUEUED -> SENT is uniform
	// on [0, interval] and an operator watching a command sit for half a minute is
	// watching this number.
	//
	// 🔴 LOWERING IT IS NOT FREE, AND THE HALF THAT COSTS IS NOT THE HALF YOU WOULD
	// EXPECT. The DELIVERY read is cheap and stays cheap: it selects QUEUED alone against
	// a partial index keyed (status, id), so it is a direct seek into the QUEUED partition
	// with no sort and no HELD rows touched, and an idle fleet of any size reads nothing.
	//
	// But a TICK is not only that read. sweepLocked runs ExpireStale FIRST, and that query
	// is `status NOT IN (terminal) AND <expiry predicate> AND id > cursor` -- and NO INDEX
	// IN THIS TABLE CONTAINS expires_at, so it walks the whole non-terminal set, HELD rows
	// included. That is precisely the set an offline fleet's backlog accumulates in. So the
	// per-tick cost scales with the BACKLOG, and halving the interval doubles that walk.
	//
	// What that means for an operator: on an instance with a small backlog, turning this
	// down is close to free and buys latency directly. On one with a large withheld
	// backlog it is not, and the honest fix for latency there is a dispatch on enqueue
	// rather than a faster poll.
	DefaultSweepIntervalSeconds = 30

	// MinSweepIntervalSeconds floors the sweep cadence.
	//
	// 🔑 IT IS A GUARD AGAINST A PATHOLOGICAL VALUE, NOT A RECOMMENDATION. Two costs
	// compound below it: every tick is a TrySweepLock round trip per replica, and every
	// tick is the unindexed expiry walk described above. Five seconds bounds that
	// amplification to six times the default's while still allowing most of the latency
	// win an operator would come here for.
	//
	// It is deliberately above 1 so Validate also refuses positive values that would
	// make the sweep too frequent. ApplyDefaults replaces only unset (zero) values.
	MinSweepIntervalSeconds = 5

	// MaxSweepIntervalSeconds ceilings it. An over-long interval is refused rather than
	// accepted because this sweep is not only a delivery path: it is also what expires
	// stale commands, so stretching it delays every command's terminal state and not
	// just its dispatch.
	MaxSweepIntervalSeconds = 300

	// HoldReconcileInterval is the cadence (in seconds) of the pass that releases
	// WITHHELD commands whose devices have come back.
	//
	// 🔑 IT IS SLOW ON PURPOSE, AND IT IS NOT A LATENCY KNOB. The two passes ask
	// different questions: the sweep asks "is there new work?", where latency IS the
	// product, while this asks "has the world changed under a decision made earlier?",
	// where the answer is almost always no and asking cheaply beats asking quickly.
	// Turning this down to chase release latency would put the whole accumulated
	// withheld set — which is what the gate exists to let accumulate — back under a
	// near-continuous scan, which is the cost the gate was built to remove.
	//
	// The right fix for release latency is not a shorter interval but a wake: the
	// transports know the instant a device returns, and this is the net under it.
	HoldReconcileInterval = 120

	// StrandedReconcileInterval is the cadence (in seconds) of the pass that re-arms
	// commands abandoned in SENT.
	//
	// 🔑 SLOWER THAN THE HOLD RECONCILER, BECAUSE WHAT IT WAITS FOR IS SLOWER. A row is
	// not eligible until it has been in SENT for StrandedSentGrace (600s today). This is a
	// floor under a failure that is already minutes to hours from its visible consequence;
	// there is no latency to win by ticking faster.
	//
	// ⚠️ An earlier version of this note argued that ticking faster than the grace "would
	// mostly re-ask a question whose answer cannot have changed". That was never quite
	// right and is now plainly wrong: eligibility is per-row against each row's own
	// sent_time, so rows cross the horizon continuously and no pass re-asks the same
	// question. What this cadence actually bounds is how long a newly-eligible row waits
	// (at most one tick) and how fast the cursored 500-row walk drains a backlog. A
	// cadence shorter than the grace is therefore sensible, not redundant.
	//
	// ⚠️ It is deliberately NOT derived from StrandedSentGrace even though it is close to
	// it. They are independent: the grace period is a correctness bound (act no sooner
	// than this, or you race the messaging layer), while this is a polling cadence. Tying
	// them would mean a change to the broker's ack budget silently retuned a ticker.
	StrandedReconcileInterval = 300

	// WindowRestampInterval is the cadence (in seconds) of the pass that moves commands
	// waiting on a maintenance window onto the window's CURRENT schedule. It bounds how long
	// a window edit takes to reach commands already waiting on it, and how long after a
	// window closes an undelivered command stays claimable before it is rolled to the next
	// opening. Like the other reconcile cadences it has no operator knob.
	//
	// It rides the delivery sweep's tick (one leader, one lock) and is throttled to this
	// interval, so it is a floor on the cadence, not an independent timer: a sweep slower
	// than this runs it every sweep.
	WindowRestampInterval = 60

	// DefaultCommandTTLSeconds is the fallback command time-to-live (168h = 7 days)
	// stamped onto a command whose creator supplies no explicit expiresAt. It is
	// deliberately aligned with the device-commands stream MaxAge (core/messaging
	// streamMaxAge = 7d): the stream already ages a command's *message* out at 7d, so
	// a command row that outlives that is undeliverable zombie state, never a promise
	// the platform can keep. Stamping a default closes the "stuck in SENT forever" gap
	// — a TTL-less command (every REACT send-command, ADR-051) previously never reached
	// a terminal state because ExpireStale only touches rows with a non-null expires_at.
	// It is also what makes the LwM2M queue-mode hold (ADR-075 L4b) bounded: a held
	// command a device never wakes to receive resolves to EXPIRED at this horizon —
	// EXPIRED rather than TIMEOUT because it was never dispatched, which is the
	// distinction HELD exists to preserve (see model.CommandStatus).
	DefaultCommandTTLSeconds = 168 * 60 * 60

	// MinCommandTTLSeconds floors the configured default so a fat-fingered tiny value
	// cannot expire commands out from under a device before it can answer.
	MinCommandTTLSeconds = 60

	// DefaultMaxDispatchFailures is how many times dispatching one command may FAIL
	// before the platform stops trying and drives the row to FAILED.
	//
	// 🔴 IT IS A COUNT, BUT THE VALUE IS CHOSEN AS A DURATION, AND ANYONE CHANGING IT MUST
	// DO THE SAME ARITHMETIC. A failed publish returns the row to QUEUED, so the next
	// attempt comes on the next sweep tick: the wall-clock window this bound buys is
	// roughly maxDispatchFailures × sweepIntervalSeconds. Twenty at the default cadence is
	// ten minutes — long enough to ride out a broker restart or a rolling upgrade of the
	// messaging layer, and short enough that a command that can never be published stops
	// at minutes instead of retrying for the whole 7-day TTL. An operator who shortens the
	// sweep shortens this window with it.
	//
	// 🔴 WHAT THIS TRADES, STATED PLAINLY: a messaging outage longer than that window fails
	// the queued commands rather than waiting it out. That is the direction to be wrong in.
	// A command that reaches FAILED says so, names the platform as the cause in its error,
	// and can be re-issued; the behaviour it replaces spun for seven days and then recorded
	// TIMEOUT, which asserts the device was sent the command and did not answer — a claim
	// about hardware that never received anything, and one no operator could tell apart
	// from a genuine unanswered command.
	DefaultMaxDispatchFailures = 20

	// MinMaxDispatchFailures floors the bound.
	//
	// 🔑 A BOUND THIS SMALL CANNOT MAKE THE JUDGEMENT IT EXISTS TO MAKE. The point of
	// counting failures is to separate a transient publish error from a command that can
	// never go out; at 1 the first blip is terminal and no separation happens at all, and
	// at 2 the verdict rests on a single retry, which across a broker restart is a coin
	// toss. Three is the smallest bound whose answer rests on more than one retry.
	//
	// Like MinSweepIntervalSeconds it is deliberately above 1 so Validate also refuses
	// positive values that are too small. ApplyDefaults replaces only unset (zero) values.
	MinMaxDispatchFailures = 3

	// MaxMaxDispatchFailures ceilings the bound. Past this it is a bound in name only:
	// at the default cadence a thousand failures is most of a day, and the wedge this
	// whole mechanism exists to end simply comes back with a longer fuse. An operator who
	// wants a command to keep trying for days already has that knob — it is the command
	// TTL — and it is the one that ends in EXPIRED rather than in a lie about the device.
	MaxMaxDispatchFailures = 1000

	// DefaultHeldCommandCeiling is the platform default bound on how many WITHHELD
	// (HELD) commands one tenant may accumulate. HELD is where an offline fleet's
	// backlog collects and it can sit for days, so it is the one lifecycle state that
	// grows without a natural brake: the delivery sweep reads every dispatchable row
	// into the pod on each tick, so an unbounded hold is both a per-tenant storage
	// problem and an instance-wide memory one.
	//
	// 🔴 A MISSING OR ZERO VALUE MEANS THIS DEFAULT, NEVER UNLIMITED — in the service
	// config (ApplyDefaults floors it), in a per-tenant override, and in a tier. A
	// governance bound whose absent value reads as "no bound" stops governing exactly
	// when the thing that carries it is unreachable.
	//
	// It is DERIVED from core's last-resort floor rather than restated, because the
	// two are the same number by intent: the resolver falls back to core's value when
	// this service supplies a non-positive default, so a lone edit here would leave a
	// tenant's ceiling depending on which of the two paths answered.
	DefaultHeldCommandCeiling = governance.DefaultHeldCommandCeiling

	// MinHeldCommandCeiling floors the configured ceiling. A handful of held commands
	// per tenant is not a bound, it is an outage for any fleet that sleeps: a device
	// waking to find its backlog was refused at enqueue never receives the commands
	// at all, and the refusal is invisible from the device's side.
	MinHeldCommandCeiling = 100

	// DefaultDeliveryMachineryReserve is the share of the ceiling kept for the platform's
	// own command delivery, so one fleet write cannot consume the whole ceiling and leave
	// every automated send-command for that tenant refused until the backlog drains.
	//
	// Derived from core's value for the same reason the ceiling above is: the two are one
	// number by intent, and a lone edit here would make a tenant's effective limit depend
	// on which path answered.
	DefaultDeliveryMachineryReserve = governance.DefaultDeliveryMachineryReserve

	// MaxDeliveryMachineryReserve caps the configured reserve. Past half the ceiling the
	// reserve stops being a reserve: it becomes the main allocation, and fleet writes —
	// the capability this whole subsystem exists to provide — are bounded by the leftovers
	// of a guard meant to protect delivery, not to prevent it.
	MaxDeliveryMachineryReserve = 0.5
)

// CommandDeliveryConfiguration is the microservice configuration. Commands are
// persisted to the relational store (ADR-012 #4).
type CommandDeliveryConfiguration struct {
	RdbConfiguration config.MicroserviceDatastoreConfiguration

	// DefaultCommandTTLSeconds is the TTL stamped on a command whose creator omits an
	// explicit expiresAt (a caller-supplied value always wins). An unset (zero) value
	// takes the platform default in ApplyDefaults; a negative is left for Validate to
	// refuse, so the field can never disable expiry.
	DefaultCommandTTLSeconds int

	// HeldCommandCeiling is this instance's fallback bound on withheld (HELD) commands
	// per tenant, used when no per-tenant or tier ceiling has been resolved. An unset
	// (zero) value takes the platform default in ApplyDefaults, never "unlimited";
	// a negative is left for Validate to refuse.
	HeldCommandCeiling int

	// SweepIntervalSeconds is the cadence of the expiry + delivery sweep. An unset
	// (zero) value takes the platform default in ApplyDefaults, never "never sweep";
	// a negative is left for Validate to refuse. A sweep that does not run stops
	// expiring commands as well as dispatching them.
	SweepIntervalSeconds int

	// MaxDispatchFailures is how many failed dispatch attempts one command may accumulate
	// before it is driven to FAILED instead of being returned to the queue. An unset
	// (zero) value takes the platform default in ApplyDefaults, never "retry forever";
	// a negative is left for Validate to refuse.
	MaxDispatchFailures int

	// DeliveryMachineryReserve is the fraction of the ceiling in force that only the
	// platform's own service-token callers may draw on. It is OPERATOR-SIDE ONLY — there
	// is deliberately no per-tenant override and no tier key, because a tenant able to
	// lower the reserve could defeat the protection that exists against its own fleet
	// writes.
	//
	// An unset (zero) value takes the platform reserve, never "no reserve". A negative
	// or NaN is left for Validate to refuse.
	DeliveryMachineryReserve float64

	// SparkplugCommands says that at least one Sparkplug source of this instance publishes
	// commands (NCMD/DCMD) on its Host Application session. It makes the delivery gate treat
	// Sparkplug as a transport with a command path, so a Sparkplug command is dispatched (or
	// withheld for an absent device) rather than failed on sight.
	//
	// 🔴 NOBODY AUTHORS IT. The chart sets it to true exactly when some rendered Sparkplug source
	// has commands enabled, so it cannot disagree with the sources: an operator who could set it
	// alone would either strand commands (flag on, no source enabled) or hide a working path
	// (flag off, source enabled). Absent is false, which is the behaviour that predates the
	// feature, byte for byte: a Sparkplug command fails within seconds, naming the platform.
	// The adapter, not this flag, refuses a command to a source that is not itself enabled.
	SparkplugCommands bool

	// LpwanDownlink says that the outbound-connectors LPWAN downlink adapter is enabled, so a
	// command to a device that reports through an inbound integration (a LoRaWAN network server)
	// is dispatched to the adapter instead of failed on sight with COMMAND_TRANSPORT_UNSUPPORTED.
	//
	// 🔴 NOBODY AUTHORS IT, for the reason SparkplugCommands is not authored: the chart sets it to
	// true exactly when outbound-connectors is among the enabled areas with lpwanDownlink.enabled,
	// so it cannot say "deliverable" while no adapter runs. Absent is false, the behaviour that
	// predates the feature byte for byte. The adapter, not this flag, refuses a command whose
	// integration has no network-server link.
	LpwanDownlink bool
}

// NewCommandDeliveryConfiguration creates the default command delivery configuration.
func NewCommandDeliveryConfiguration() *CommandDeliveryConfiguration {
	cfg := &CommandDeliveryConfiguration{}
	cfg.ApplyDefaults()
	return cfg
}

// ApplyDefaults is the ADR-022 decision-1 defaulting hook for this service. It
// defaults the command TTL to the platform default when unset (zero) — the
// fail-safe that keeps a missing/zero value from disabling expiry entirely.
func (c *CommandDeliveryConfiguration) ApplyDefaults() {
	// An unset (zero) TTL takes the default; a negative is left for Validate to refuse.
	if c.DefaultCommandTTLSeconds == 0 {
		c.DefaultCommandTTLSeconds = DefaultCommandTTLSeconds
	}
	// An unset (zero) ceiling takes the default, never unlimited; a negative is left
	// for Validate to refuse.
	if c.HeldCommandCeiling == 0 {
		c.HeldCommandCeiling = DefaultHeldCommandCeiling
	}
	// An unset (zero) reserve takes the default, never no reserve; a negative is left
	// for Validate to refuse. NaN compares false to equality and ordering checks, so it
	// survives defaulting and the upper bound; Validate refuses it explicitly.
	// governance.RestrictedCommandLimit falls back to the platform reserve as defence
	// in depth. JSON has no NaN literal, so the deployed config path cannot carry one,
	// but a configuration struct built in Go can.
	if c.DeliveryMachineryReserve == 0 {
		c.DeliveryMachineryReserve = DefaultDeliveryMachineryReserve
	}
	// An unset (zero) cadence takes the default, never a zero-second tick; a negative
	// is left for Validate to refuse.
	if c.SweepIntervalSeconds == 0 {
		c.SweepIntervalSeconds = DefaultSweepIntervalSeconds
	}
	// An unset (zero) dispatch bound takes the default, never "no bound"; a negative
	// is left for Validate to refuse.
	if c.MaxDispatchFailures == 0 {
		c.MaxDispatchFailures = DefaultMaxDispatchFailures
	}
}

// Validate is the ADR-022 decision-1 validation hook for this service. It rejects a
// command TTL below the floor: a sub-minute default would expire commands before a
// device on a marginal radio could ever answer — a check that cannot fail silently
// (the whole point of the default is that every command reaches a terminal state).
func (c *CommandDeliveryConfiguration) Validate() error {
	if c.DefaultCommandTTLSeconds < MinCommandTTLSeconds {
		return fmt.Errorf("defaultCommandTtlSeconds must be at least %d (got %d)",
			MinCommandTTLSeconds, c.DefaultCommandTTLSeconds)
	}
	// Startup converts seconds to time.Duration. Overflow can silently disable expiry.
	const maxTTLSeconds = math.MaxInt64 / int64(time.Second)
	if int64(c.DefaultCommandTTLSeconds) > maxTTLSeconds {
		return fmt.Errorf("defaultCommandTtlSeconds must be at most %d (got %d)",
			maxTTLSeconds, c.DefaultCommandTTLSeconds)
	}
	// Same shape for the held-command ceiling: a value below the floor is refused
	// rather than quietly accepted, because a tiny ceiling is not a conservative
	// setting — it refuses a sleeping fleet's backlog at enqueue, and the device
	// never learns the commands existed.
	if c.HeldCommandCeiling < MinHeldCommandCeiling {
		return fmt.Errorf("heldCommandCeiling must be at least %d (got %d)",
			MinHeldCommandCeiling, c.HeldCommandCeiling)
	}
	// The sweep cadence is bounded at BOTH ends, and the two ends refuse different
	// mistakes. Below the floor the pass stops being a sweep and becomes a spin against
	// the advisory lock; above the ceiling it delays expiry, not just dispatch, so a
	// command's terminal state drifts with it.
	//
	// 🔴 THE CEILING IS ALSO A CORRECTNESS BOUND, NOT ONLY AN ERGONOMIC ONE, THOUGH NOT
	// IN THE DIRECTION IT FIRST APPEARS. processor.StrandedSentGrace is a const EXPRESSION
	// over MaxSweepIntervalSeconds, so raising this ceiling raises that horizon WITH it,
	// automatically -- which is the whole point of deriving rather than writing a number.
	// Raising it therefore cannot make the stranded pass park commands too early; what it
	// does is lengthen stranded DETECTION, since a row waits the longer horizon before it
	// is eligible at all.
	//
	// The thing that would leave the horizon short is REPLACING that term -- deriving the
	// grace from the default, say -- and TestStrandedGraceCoversTheSlowestPermittedSweep
	// is what catches that.
	if c.SweepIntervalSeconds < MinSweepIntervalSeconds || c.SweepIntervalSeconds > MaxSweepIntervalSeconds {
		return fmt.Errorf("sweepIntervalSeconds must be between %d and %d (got %d)",
			MinSweepIntervalSeconds, MaxSweepIntervalSeconds, c.SweepIntervalSeconds)
	}
	// The dispatch bound is refused at both ends, and the two ends refuse different
	// mistakes. Below the floor the bound cannot tell a transient publish failure from a
	// command that can never go out, so it converts a broker blip into a terminal state;
	// above the ceiling it is not a bound at all and the week-long retry it replaced comes
	// back with a longer fuse.
	if c.MaxDispatchFailures < MinMaxDispatchFailures || c.MaxDispatchFailures > MaxMaxDispatchFailures {
		return fmt.Errorf("maxDispatchFailures must be between %d and %d (got %d)",
			MinMaxDispatchFailures, MaxMaxDispatchFailures, c.MaxDispatchFailures)
	}
	// Refuse NaN and negative reserves that defaulting deliberately preserves.
	if math.IsNaN(c.DeliveryMachineryReserve) || c.DeliveryMachineryReserve < 0 {
		return fmt.Errorf("deliveryMachineryReserve must be a number from 0 to %v (got %v)",
			MaxDeliveryMachineryReserve, c.DeliveryMachineryReserve)
	}
	// An over-large reserve is refused rather than clamped. Unlike an absent value —
	// which has an obviously right answer — a reserve of 0.8 or 3 is an operator saying
	// something they did not mean, and silently substituting 0.2 would leave them
	// believing a split that is not in force.
	if c.DeliveryMachineryReserve > MaxDeliveryMachineryReserve {
		return fmt.Errorf("deliveryMachineryReserve must be at most %v (got %v)",
			MaxDeliveryMachineryReserve, c.DeliveryMachineryReserve)
	}
	return nil
}
