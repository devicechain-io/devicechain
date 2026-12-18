// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"math"
	"testing"
	"time"

	detectcore "github.com/devicechain-io/dc-event-processing/internal/detect/core"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

// ApplyDefaults fills the checkpoint cadence when unset and leaves explicit values.
func TestApplyDefaults(t *testing.T) {
	c := &EventProcessingConfiguration{}
	c.ApplyDefaults()
	if c.CheckpointEvents != DefaultCheckpointEvents {
		t.Fatalf("CheckpointEvents = %d, want default %d", c.CheckpointEvents, DefaultCheckpointEvents)
	}
	if c.CheckpointIntervalSeconds != DefaultCheckpointIntervalSeconds {
		t.Fatalf("CheckpointIntervalSeconds = %d, want default %d", c.CheckpointIntervalSeconds, DefaultCheckpointIntervalSeconds)
	}

	explicit := &EventProcessingConfiguration{CheckpointEvents: 50, CheckpointIntervalSeconds: 3}
	explicit.ApplyDefaults()
	if explicit.CheckpointEvents != 50 || explicit.CheckpointIntervalSeconds != 3 {
		t.Fatalf("ApplyDefaults overwrote explicit values: %+v", explicit)
	}

	// The per-tenant state budgets default to the platform ceilings when unset (fail-safe, never
	// unlimited) and leave an explicit value untouched (ADR-023, slice 6c).
	if c.MaxRulesPerTenant != DefaultMaxRulesPerTenant || c.MaxLiveKeysPerTenant != DefaultMaxLiveKeysPerTenant {
		t.Fatalf("budgets should default to the platform ceilings; got rules=%d keys=%d", c.MaxRulesPerTenant, c.MaxLiveKeysPerTenant)
	}
	tuned := &EventProcessingConfiguration{MaxRulesPerTenant: 5, MaxLiveKeysPerTenant: 42}
	tuned.ApplyDefaults()
	if tuned.MaxRulesPerTenant != 5 || tuned.MaxLiveKeysPerTenant != 42 {
		t.Fatalf("ApplyDefaults overwrote explicit budgets: %+v", tuned)
	}

	// The outbound egress ceiling (ADR-060 SD-3) defaults to the platform ceilings when unset
	// (fail-safe, never unlimited) and leaves explicit values untouched.
	if c.OutboundCallsPerSecond != DefaultOutboundCallsPerSecond || c.OutboundBurst != DefaultOutboundBurst {
		t.Fatalf("outbound egress should default to the platform ceilings; got rate=%g burst=%d", c.OutboundCallsPerSecond, c.OutboundBurst)
	}
	tunedOut := &EventProcessingConfiguration{OutboundCallsPerSecond: 7, OutboundBurst: 9}
	tunedOut.ApplyDefaults()
	if tunedOut.OutboundCallsPerSecond != 7 || tunedOut.OutboundBurst != 9 {
		t.Fatalf("ApplyDefaults overwrote explicit outbound ceiling: %+v", tunedOut)
	}
}

// Validate fails closed on a NEGATIVE per-tenant budget (an operator error, not an unlimited escape
// hatch — unset defaults to the platform ceiling, never unlimited).
func TestValidateRejectsNegativeBudget(t *testing.T) {
	for _, tc := range []struct {
		field string
		set   func(*EventProcessingConfiguration)
	}{
		{"maxRulesPerTenant", func(c *EventProcessingConfiguration) { c.MaxRulesPerTenant = -1 }},
		{"maxLiveKeysPerTenant", func(c *EventProcessingConfiguration) { c.MaxLiveKeysPerTenant = -1 }},
		{"maxRetainedSamplesPerTenant", func(c *EventProcessingConfiguration) { c.MaxRetainedSamplesPerTenant = -1 }},
		{"maxRuleDurationSeconds", func(c *EventProcessingConfiguration) { c.MaxRuleDurationSeconds = -1 }},
		{"outboundCallsPerSecond", func(c *EventProcessingConfiguration) { c.OutboundCallsPerSecond = -1 }},
		{"outboundBurst", func(c *EventProcessingConfiguration) { c.OutboundBurst = -1 }},
	} {
		t.Run(tc.field, func(t *testing.T) {
			c := NewEventProcessingConfiguration()
			require.NoError(t, c.Validate())
			tc.set(c)
			require.ErrorContains(t, c.Validate(), tc.field)
		})
	}
}

func TestValidateRuleDurationOverflow(t *testing.T) {
	c := NewEventProcessingConfiguration()
	require.NoError(t, c.Validate())
	maxSeconds := int64(math.MaxInt64) / int64(time.Second)
	if int64(int(maxSeconds)) != maxSeconds {
		return // every representable setting fits in time.Duration on 32-bit platforms
	}
	c.MaxRuleDurationSeconds = int(maxSeconds)
	require.NoError(t, c.Validate())
	c.MaxRuleDurationSeconds++
	require.ErrorContains(t, c.Validate(), "maxRuleDurationSeconds")
}

func TestValidateRejectsNonPositiveCadence(t *testing.T) {
	for _, n := range []int{0, -1} {
		c := NewEventProcessingConfiguration()
		require.NoError(t, c.Validate())
		c.CheckpointEvents = n
		require.ErrorContains(t, c.Validate(), "checkpointEvents")

		c = NewEventProcessingConfiguration()
		require.NoError(t, c.Validate())
		c.CheckpointIntervalSeconds = n
		require.ErrorContains(t, c.Validate(), "checkpointIntervalSeconds")
	}
}

// 🔴 THE UPGRADE THIS EXISTS FOR. v0.11.0 documented maxEventFutureSkewSeconds as an
// event-processing key, in both locales. The key moved to device-management, and the
// fail-closed decode calls anything it does not recognise unknown — so without the
// retirement declaration an operator who followed our own documentation gets a DETECT
// engine that will not start, and detection is down for every tenant on the instance.
//
// It goes through core.LoadConfiguration rather than calling RetiredConfigKeys directly:
// the map is only worth anything if the loader consults it, and asserting on the map
// would pass just as happily with the interface unimplemented.
func TestRetiredSkewKeyDoesNotStopTheService(t *testing.T) {
	cfg := &EventProcessingConfiguration{}
	err := core.LoadConfiguration([]byte(`{"maxEventFutureSkewSeconds":600,"checkpointEvents":250}`), cfg)

	if err != nil {
		t.Fatalf("a document carrying the retired key must load: %v", err)
	}
	if cfg.CheckpointEvents != 250 {
		t.Errorf("settings alongside the retired key must still apply; checkpointEvents = %d, want 250", cfg.CheckpointEvents)
	}
}

// The counterweight: retiring one key must not relax the posture for any other. A typo is
// still a setting the operator believes is in force, and is still refused.
func TestRetirementDoesNotAdmitATypo(t *testing.T) {
	cfg := &EventProcessingConfiguration{}
	err := core.LoadConfiguration([]byte(`{"maxEventFutureSkewSeconds":600,"checkpontEvents":250}`), cfg)

	if err == nil {
		t.Fatal("an unknown key alongside a retired one must still fail the load closed")
	}
}

// The retired value is dropped, never honoured — there is no field for it to reach and
// nothing forwards it. A future change that wired it back into a live setting would have
// to make this test say so.
func TestRetiredSkewValueIsNotHonoured(t *testing.T) {
	cfg := &EventProcessingConfiguration{}
	if err := core.LoadConfiguration([]byte(`{"maxEventFutureSkewSeconds":600}`), cfg); err != nil {
		t.Fatalf("load: %v", err)
	}

	// Every live field must read as though the key had never been written. Watermark
	// lateness is the nearest neighbour in meaning — the other event-time knob — so it is
	// the one a careless re-wiring would most plausibly land on.
	if cfg.WatermarkLatenessSeconds != DefaultWatermarkLatenessSeconds {
		t.Errorf("watermarkLatenessSeconds = %d, want the default %d — the retired value must reach no live setting",
			cfg.WatermarkLatenessSeconds, DefaultWatermarkLatenessSeconds)
	}
}

// The checkpoint call deadline fails closed on both sides: zero would mean no deadline at all
// (the hang it exists to prevent) and an unbounded value is the same thing said slowly.
func TestValidateBoundsTheCheckpointTimeout(t *testing.T) {
	for _, secs := range []int{0, -1, MaxCheckpointTimeoutSeconds + 1} {
		c := EventProcessingConfiguration{CheckpointEvents: 100, CheckpointIntervalSeconds: 10, CheckpointTimeoutSeconds: secs}
		if err := c.Validate(); err == nil {
			t.Errorf("checkpointTimeoutSeconds %d was accepted", secs)
		}
	}
	c := EventProcessingConfiguration{CheckpointEvents: 100, CheckpointIntervalSeconds: 10, CheckpointTimeoutSeconds: MaxCheckpointTimeoutSeconds}
	if err := c.Validate(); err != nil {
		t.Errorf("the maximum was refused: %v", err)
	}
	if got := NewEventProcessingConfiguration().CheckpointTimeoutSeconds; got != DefaultCheckpointTimeoutSeconds {
		t.Errorf("default = %d, want %d", got, DefaultCheckpointTimeoutSeconds)
	}
}

// detectShards defaults to the unsplit engine, and is refused (not clamped) outside 1..64: the
// engine would otherwise quietly run a count the operator did not write.
func TestValidateBoundsDetectShards(t *testing.T) {
	if got := NewEventProcessingConfiguration().DetectShards; got != 1 || DefaultDetectShards != 1 {
		t.Errorf("default detectShards = %d, want 1", got)
	}
	for _, k := range []int{-1, detectcore.MaxShards + 1} {
		c := NewEventProcessingConfiguration()
		c.DetectShards = k
		if err := c.Validate(); err == nil {
			t.Errorf("detectShards %d was accepted", k)
		}
	}
	for _, k := range []int{0, 1, 4, detectcore.MaxShards} {
		c := NewEventProcessingConfiguration()
		c.DetectShards = k
		if err := c.Validate(); err != nil {
			t.Errorf("detectShards %d was refused: %v", k, err)
		}
	}
}
