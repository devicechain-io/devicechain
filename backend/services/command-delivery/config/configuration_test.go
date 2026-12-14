// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"math"
	"strconv"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/assert"
)

// validBase returns a configuration that passes Validate. A negative fixture must start
// here and break exactly ONE field: a fixture built from a zero-value struct is rejected by
// whichever guard runs first, so the test passes whether or not the guard it names exists.
func validBase(t *testing.T) *CommandDeliveryConfiguration {
	t.Helper()
	cfg := &CommandDeliveryConfiguration{}
	cfg.ApplyDefaults()
	assert.NoError(t, cfg.Validate(), "the base fixture must itself be valid")
	return cfg
}

// Loading an empty document succeeds and floors the command TTL to the platform
// default through the ADR-022 decision-1 defaulting hook — the fail-safe that keeps
// an unset value from disabling expiry (which would resurrect the stuck-in-SENT
// gap, ADR-075 L4b).
func TestLoadEmptyConfiguration(t *testing.T) {
	cfg := &CommandDeliveryConfiguration{}
	err := core.LoadConfiguration([]byte(``), cfg)

	assert.NoError(t, err)
	assert.Equal(t, DefaultCommandTTLSeconds, cfg.DefaultCommandTTLSeconds)
}

// An unset (zero) TTL takes the platform default, never disables expiry.
func TestDefaultCommandTTLDefaultedWhenUnset(t *testing.T) {
	for _, v := range []int{0} {
		cfg := &CommandDeliveryConfiguration{DefaultCommandTTLSeconds: v}
		cfg.ApplyDefaults()
		assert.Equal(t, DefaultCommandTTLSeconds, cfg.DefaultCommandTTLSeconds)
	}
}

// A caller-supplied positive TTL survives defaulting untouched, but one below the
// floor is rejected by Validate — a sub-minute horizon would expire commands before
// a device on a marginal radio could answer.
func TestDefaultCommandTTLValidation(t *testing.T) {
	kept := &CommandDeliveryConfiguration{DefaultCommandTTLSeconds: 3600}
	kept.ApplyDefaults()
	assert.Equal(t, 3600, kept.DefaultCommandTTLSeconds)
	assert.NoError(t, kept.Validate())

	atFloor := validBase(t)
	atFloor.DefaultCommandTTLSeconds = MinCommandTTLSeconds
	assert.NoError(t, atFloor.Validate(), "the floor itself is a legal value")

	tooSmall := validBase(t)
	tooSmall.DefaultCommandTTLSeconds = MinCommandTTLSeconds - 1
	err := tooSmall.Validate()
	if assert.Error(t, err) {
		assert.Contains(t, err.Error(), "defaultCommandTtlSeconds")
	}
}

func TestDefaultCommandTTLRejectsDurationOverflow(t *testing.T) {
	if strconv.IntSize < 64 {
		t.Skip("all positive int values fit in a duration in seconds")
	}
	cfg := &CommandDeliveryConfiguration{}
	err := core.LoadConfiguration([]byte(`{"defaultCommandTtlSeconds":9223372036}`), cfg)
	assert.NoError(t, err)
	assert.Equal(t, int64(9223372036), int64(cfg.DefaultCommandTTLSeconds))

	for _, seconds := range []string{"9223372037", "9223372036854775807"} {
		err := core.LoadConfiguration([]byte(`{"defaultCommandTtlSeconds":`+seconds+`}`), &CommandDeliveryConfiguration{})
		assert.ErrorContains(t, err, "defaultCommandTtlSeconds", seconds)
	}
}

// The held-command ceiling gets the same fail-safe treatment as the TTL, and for the
// same reason in the opposite direction: an absent or zero value is the PLATFORM
// DEFAULT, never "unlimited". A governance bound whose missing value reads as no bound
// stops governing exactly when whatever carries it is unset or unreachable.
func TestHeldCommandCeilingDefaultedWhenUnset(t *testing.T) {
	empty := &CommandDeliveryConfiguration{}
	assert.NoError(t, core.LoadConfiguration([]byte(``), empty))
	assert.Equal(t, DefaultHeldCommandCeiling, empty.HeldCommandCeiling)

	for _, v := range []int{0} {
		cfg := &CommandDeliveryConfiguration{HeldCommandCeiling: v}
		cfg.ApplyDefaults()
		assert.Equal(t, DefaultHeldCommandCeiling, cfg.HeldCommandCeiling,
			"a missing or zero ceiling must mean the platform default, NEVER unlimited")
	}
}

// A configured ceiling survives defaulting untouched; one below the floor is refused.
// A handful of held commands per tenant is not a conservative setting — it refuses a
// sleeping fleet's backlog at enqueue, and the device never learns the commands existed.
func TestHeldCommandCeilingValidation(t *testing.T) {
	kept := &CommandDeliveryConfiguration{DefaultCommandTTLSeconds: 3600, HeldCommandCeiling: 250}
	kept.ApplyDefaults()
	assert.Equal(t, 250, kept.HeldCommandCeiling)
	assert.NoError(t, kept.Validate())

	atFloor := validBase(t)
	atFloor.HeldCommandCeiling = MinHeldCommandCeiling
	assert.NoError(t, atFloor.Validate(), "the floor itself is a legal value")

	tooSmall := validBase(t)
	tooSmall.HeldCommandCeiling = MinHeldCommandCeiling - 1
	err := tooSmall.Validate()
	if assert.Error(t, err) {
		assert.Contains(t, err.Error(), "heldCommandCeiling")
	}
}

// The delivery machinery reserve gets the same fail-safe treatment as the ceiling above,
// in the same direction: an unset (zero) value is the PLATFORM RESERVE, never
// "no reserve". There is deliberately no configured value that switches the reserve off —
// the thing it protects is the platform's ability to deliver at all.
func TestDeliveryMachineryReserveDefaultedWhenUnset(t *testing.T) {
	empty := &CommandDeliveryConfiguration{}
	assert.NoError(t, core.LoadConfiguration([]byte(``), empty))
	assert.Equal(t, DefaultDeliveryMachineryReserve, empty.DeliveryMachineryReserve)

	for _, v := range []float64{0} {
		cfg := &CommandDeliveryConfiguration{DeliveryMachineryReserve: v}
		cfg.ApplyDefaults()
		assert.Equal(t, DefaultDeliveryMachineryReserve, cfg.DeliveryMachineryReserve,
			"a missing or zero reserve must mean the platform reserve, NEVER no reserve")
	}
}

// NaN survives defaulting and the upper bound, so Validate must refuse it explicitly.
// JSON has no NaN literal, but a configuration struct built in Go can contain one.
func TestDeliveryMachineryReserveRejectsNaN(t *testing.T) {
	cfg := &CommandDeliveryConfiguration{DeliveryMachineryReserve: math.NaN()}
	cfg.ApplyDefaults()
	assert.True(t, math.IsNaN(cfg.DeliveryMachineryReserve), "defaulting must preserve NaN")
	if err := cfg.Validate(); assert.Error(t, err) {
		assert.Contains(t, err.Error(), "deliveryMachineryReserve")
	}
}

// Each negative setting must survive defaulting and be refused by its own guard at load.
func TestNegativeSettingsAreRefusedAtLoad(t *testing.T) {
	for _, tc := range []struct {
		key      string
		document string
	}{
		{"defaultCommandTtlSeconds", `{"defaultCommandTtlSeconds": -1}`},
		{"heldCommandCeiling", `{"heldCommandCeiling": -1}`},
		{"sweepIntervalSeconds", `{"sweepIntervalSeconds": -1}`},
		{"maxDispatchFailures", `{"maxDispatchFailures": -1}`},
		{"deliveryMachineryReserve", `{"deliveryMachineryReserve": -0.5}`},
	} {
		t.Run(tc.key, func(t *testing.T) {
			cfg := &CommandDeliveryConfiguration{}
			err := core.LoadConfiguration([]byte(tc.document), cfg)
			if assert.Error(t, err) {
				assert.Contains(t, err.Error(), tc.key)
			}
		})
	}
}

// Absent and explicitly zero settings both mean unset and take all five defaults.
func TestAbsentSettingsStillDefault(t *testing.T) {
	for _, tc := range []struct {
		name     string
		document string
	}{
		{"absent", `{}`},
		{"zero", `{"defaultCommandTtlSeconds": 0, "heldCommandCeiling": 0, "sweepIntervalSeconds": 0, "maxDispatchFailures": 0, "deliveryMachineryReserve": 0}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &CommandDeliveryConfiguration{}
			assert.NoError(t, core.LoadConfiguration([]byte(tc.document), cfg))
			assert.Equal(t, DefaultCommandTTLSeconds, cfg.DefaultCommandTTLSeconds)
			assert.Equal(t, DefaultHeldCommandCeiling, cfg.HeldCommandCeiling)
			assert.Equal(t, DefaultSweepIntervalSeconds, cfg.SweepIntervalSeconds)
			assert.Equal(t, DefaultMaxDispatchFailures, cfg.MaxDispatchFailures)
			assert.Equal(t, DefaultDeliveryMachineryReserve, cfg.DeliveryMachineryReserve)
		})
	}
}

// A configured reserve survives defaulting untouched; one above the cap is REFUSED rather
// than clamped. Unlike an absent value, a reserve of 0.8 is an operator saying something
// they did not mean, and quietly substituting the default would leave them believing a
// split that is not in force.
func TestDeliveryMachineryReserveValidation(t *testing.T) {
	kept := &CommandDeliveryConfiguration{
		DefaultCommandTTLSeconds: 3600, HeldCommandCeiling: 250, DeliveryMachineryReserve: 0.3,
	}
	kept.ApplyDefaults()
	assert.Equal(t, 0.3, kept.DeliveryMachineryReserve)
	assert.NoError(t, kept.Validate())

	atTheCap := &CommandDeliveryConfiguration{
		DefaultCommandTTLSeconds: 3600, HeldCommandCeiling: 250,
		DeliveryMachineryReserve: MaxDeliveryMachineryReserve,
	}
	atTheCap.ApplyDefaults()
	assert.NoError(t, atTheCap.Validate(), "the cap itself is a legal setting")

	tooLarge := &CommandDeliveryConfiguration{
		DefaultCommandTTLSeconds: 3600, HeldCommandCeiling: 250,
		DeliveryMachineryReserve: MaxDeliveryMachineryReserve + 0.01,
	}
	tooLarge.ApplyDefaults()
	assert.Error(t, tooLarge.Validate())
}

// The sweep cadence gets the same fail-safe direction as everything above it: the
// harmless-looking value lands on the default. Zero seconds is not "as fast as possible",
// and a sweep that never runs stops expiring commands as well as dispatching them, so
// there is deliberately no configured value meaning "off".
func TestSweepIntervalDefaultedWhenUnset(t *testing.T) {
	empty := &CommandDeliveryConfiguration{}
	assert.NoError(t, core.LoadConfiguration([]byte(``), empty))
	assert.Equal(t, DefaultSweepIntervalSeconds, empty.SweepIntervalSeconds)

	for _, v := range []int{0} {
		cfg := &CommandDeliveryConfiguration{SweepIntervalSeconds: v}
		cfg.ApplyDefaults()
		assert.Equal(t, DefaultSweepIntervalSeconds, cfg.SweepIntervalSeconds,
			"a missing or zero interval must mean the platform default, NEVER a zero-second tick")
	}
}

// Bounded at BOTH ends, because the two ends refuse different mistakes: below the floor the
// pass becomes a spin against the advisory lock, and above the ceiling it delays expiry —
// not merely dispatch — so a command's terminal state drifts with it.
func TestSweepIntervalValidation(t *testing.T) {
	kept := &CommandDeliveryConfiguration{DefaultCommandTTLSeconds: 3600, SweepIntervalSeconds: 5}
	kept.ApplyDefaults()
	assert.Equal(t, 5, kept.SweepIntervalSeconds, "a configured interval must survive defaulting")
	assert.NoError(t, kept.Validate())

	// 🔴 BOTH ENDPOINTS MUST BE ACCEPTED, and this is not pedantry: the bounds are
	// documented inclusive, and the CEILING is the value StrandedSentGrace derives from,
	// so an operator setting exactly the documented maximum being refused would be a
	// contradiction between the knob and the constant built on it. An off-by-one in
	// either comparison passes every other test in this file.
	for _, endpoint := range []int{MinSweepIntervalSeconds, MaxSweepIntervalSeconds} {
		cfg := &CommandDeliveryConfiguration{
			DefaultCommandTTLSeconds: 3600, SweepIntervalSeconds: endpoint,
		}
		cfg.ApplyDefaults()
		assert.Equal(t, endpoint, cfg.SweepIntervalSeconds)
		assert.NoError(t, cfg.Validate(), "the documented bounds are INCLUSIVE; %d was refused", endpoint)
	}

	// A positive sub-floor cadence survives defaulting and is refused by Validate.
	tooFast := &CommandDeliveryConfiguration{
		DefaultCommandTTLSeconds: 3600, SweepIntervalSeconds: MinSweepIntervalSeconds - 1,
	}
	tooFast.ApplyDefaults()
	assert.Equal(t, MinSweepIntervalSeconds-1, tooFast.SweepIntervalSeconds,
		"a positive sub-floor value must survive defaulting so Validate is the thing that refuses it")
	assert.Error(t, tooFast.Validate())

	tooSlow := &CommandDeliveryConfiguration{
		DefaultCommandTTLSeconds: 3600, SweepIntervalSeconds: MaxSweepIntervalSeconds + 1,
	}
	tooSlow.ApplyDefaults()
	assert.Error(t, tooSlow.Validate(),
		"an over-long interval delays expiry, not just dispatch, and is refused rather than clamped")
}

// 🔴 THE KNOB MUST REJECT WHAT THE TYPED LOADER REJECTS. Fail-closed is the repo rule, and
// a config key that only exists in the struct would be silently ignored by an operator's
// YAML -- the value would read as applied and the default would still be in force.
func TestSweepKeysAreAcceptedFromYaml(t *testing.T) {
	cfg := &CommandDeliveryConfiguration{}
	assert.NoError(t, core.LoadConfiguration([]byte(`{"sweepIntervalSeconds": 5}`), cfg))
	assert.Equal(t, 5, cfg.SweepIntervalSeconds, "sweepIntervalSeconds did not reach the struct")
	assert.NoError(t, cfg.Validate())
}

// The dispatch bound gets the same fail-safe as everything around it, and the reading that
// must never be reachable is "no bound": an unset value that meant zero would restore the
// retry-until-the-TTL behaviour the bound exists to end.
func TestMaxDispatchFailuresDefaultedWhenUnset(t *testing.T) {
	for _, v := range []int{0} {
		cfg := &CommandDeliveryConfiguration{MaxDispatchFailures: v}
		cfg.ApplyDefaults()
		assert.Equal(t, DefaultMaxDispatchFailures, cfg.MaxDispatchFailures)
	}
}

// Bounded at BOTH ends, and the two ends refuse different mistakes. Below the floor the
// bound cannot tell a transient publish failure from a command that can never go out, so it
// turns a broker blip into a terminal state; above the ceiling it is not a bound at all.
func TestMaxDispatchFailuresValidation(t *testing.T) {
	kept := &CommandDeliveryConfiguration{MaxDispatchFailures: 50}
	kept.ApplyDefaults()
	assert.Equal(t, 50, kept.MaxDispatchFailures)
	assert.NoError(t, kept.Validate())

	for _, edge := range []int{MinMaxDispatchFailures, MaxMaxDispatchFailures} {
		atEdge := validBase(t)
		atEdge.MaxDispatchFailures = edge
		assert.NoError(t, atEdge.Validate(), "both ends of the range are legal values (%d)", edge)
	}

	tooSmall := validBase(t)
	tooSmall.MaxDispatchFailures = MinMaxDispatchFailures - 1
	err := tooSmall.Validate()
	if assert.Error(t, err, "a bound this small makes the first transient publish error terminal") {
		assert.Contains(t, err.Error(), "maxDispatchFailures")
	}

	tooLarge := validBase(t)
	tooLarge.MaxDispatchFailures = MaxMaxDispatchFailures + 1
	err = tooLarge.Validate()
	if assert.Error(t, err, "a bound this large is the unbounded retry it replaced, with a longer fuse") {
		assert.Contains(t, err.Error(), "maxDispatchFailures")
	}
}

// A floor above 1 lets Validate refuse positive values that allow too few retries.
func TestMaxDispatchFailuresFloorIsReachable(t *testing.T) {
	assert.Greater(t, MinMaxDispatchFailures, 1,
		"the floor must refuse positive values that allow too few retries")
	assert.Less(t, MinMaxDispatchFailures, DefaultMaxDispatchFailures,
		"the default must sit above the floor, or the shipped value is itself refused")
}

// The key must reach the struct from YAML: a bound that exists only in Go would leave an
// operator's setting silently ignored while reading as applied.
func TestMaxDispatchFailuresIsAcceptedFromYaml(t *testing.T) {
	cfg := &CommandDeliveryConfiguration{}
	assert.NoError(t, core.LoadConfiguration([]byte(`{"maxDispatchFailures": 7}`), cfg))
	assert.Equal(t, 7, cfg.MaxDispatchFailures, "maxDispatchFailures did not reach the struct")
	assert.NoError(t, cfg.Validate())
}

// SparkplugCommands is derived by the chart, never authored, and absent means OFF: the behaviour
// that predates the feature. A default that landed on true would change every Sparkplug fleet's
// commands from failing fast to being dispatched at a source that may not be enabled.
func TestSparkplugCommandsDefaultsOffAndLoadsWhenSet(t *testing.T) {
	absent := &CommandDeliveryConfiguration{}
	assert.NoError(t, core.LoadConfiguration([]byte(``), absent))
	assert.False(t, absent.SparkplugCommands)

	set := &CommandDeliveryConfiguration{}
	assert.NoError(t, core.LoadConfiguration([]byte(`{"sparkplugCommands": true}`), set))
	assert.True(t, set.SparkplugCommands, "the key the chart renders must reach the field")
	assert.NoError(t, set.Validate())

	typo := &CommandDeliveryConfiguration{}
	assert.Error(t, core.LoadConfiguration([]byte(`{"sparkplugCommand": true}`), typo),
		"a misspelled key must be refused, not read as off")
}

// LpwanDownlink is derived by the chart, never authored, and absent means OFF: the behaviour that
// predates the adapter, in which a command to a device behind an inbound integration fails on sight.
func TestLpwanDownlinkDefaultsOffAndLoadsWhenSet(t *testing.T) {
	absent := &CommandDeliveryConfiguration{}
	assert.NoError(t, core.LoadConfiguration([]byte(``), absent))
	assert.False(t, absent.LpwanDownlink)

	set := &CommandDeliveryConfiguration{}
	assert.NoError(t, core.LoadConfiguration([]byte(`{"lpwanDownlink": true}`), set))
	assert.True(t, set.LpwanDownlink, "the key the chart renders must reach the field")
	assert.NoError(t, set.Validate())

	typo := &CommandDeliveryConfiguration{}
	assert.Error(t, core.LoadConfiguration([]byte(`{"lpwanDownlinks": true}`), typo),
		"a misspelled key must be refused, not read as off")
}
