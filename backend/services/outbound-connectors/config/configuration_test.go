// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"strings"
	"testing"

	"github.com/devicechain-io/dc-event-processing/connectorwire"
	"github.com/devicechain-io/dc-microservice/core"
)

// TestApplyDefaults fills every unset tunable with its platform default.
func TestApplyDefaults(t *testing.T) {
	c := &OutboundConnectorsConfiguration{}
	c.ApplyDefaults()
	if c.SendTimeoutMs != DefaultSendTimeoutMs {
		t.Fatalf("sendTimeoutMs = %d, want %d", c.SendTimeoutMs, DefaultSendTimeoutMs)
	}
	if c.MaxConcurrentSends != DefaultMaxConcurrentSends {
		t.Fatalf("maxConcurrentSends = %d, want %d", c.MaxConcurrentSends, DefaultMaxConcurrentSends)
	}
	if c.OutboundCallsPerSecond != DefaultOutboundCallsPerSecond {
		t.Fatalf("outboundCallsPerSecond = %v, want %v", c.OutboundCallsPerSecond, float64(DefaultOutboundCallsPerSecond))
	}
	if c.OutboundBurst != DefaultOutboundBurst {
		t.Fatalf("outboundBurst = %d, want %d", c.OutboundBurst, DefaultOutboundBurst)
	}
	if c.EgressWaitBudgetMs != DefaultEgressWaitBudgetMs {
		t.Fatalf("egressWaitBudgetMs = %d, want %d", c.EgressWaitBudgetMs, DefaultEgressWaitBudgetMs)
	}
}

// TestApplyDefaultsPreservesSet leaves an explicitly-set value untouched.
func TestApplyDefaultsPreservesSet(t *testing.T) {
	c := &OutboundConnectorsConfiguration{
		SendTimeoutMs: 3000, MaxConcurrentSends: 4,
		OutboundCallsPerSecond: 25, OutboundBurst: 50, EgressWaitBudgetMs: 2000,
	}
	c.ApplyDefaults()
	if c.SendTimeoutMs != 3000 || c.MaxConcurrentSends != 4 ||
		c.OutboundCallsPerSecond != 25 || c.OutboundBurst != 50 || c.EgressWaitBudgetMs != 2000 {
		t.Fatalf("ApplyDefaults overwrote a set value: %+v", c)
	}
}

// valid is a fully-populated, valid configuration; each bad case perturbs one field.
func valid() OutboundConnectorsConfiguration {
	return OutboundConnectorsConfiguration{
		SendTimeoutMs: 1, MaxConcurrentSends: 1,
		OutboundCallsPerSecond: 10, OutboundBurst: 20, EgressWaitBudgetMs: 5000,
	}
}

// TestValidate rejects non-positive / out-of-range tunables fail-closed and accepts a defaulted config.
func TestValidate(t *testing.T) {
	if err := NewOutboundConnectorsConfiguration().Validate(); err != nil {
		t.Fatalf("default config should validate, got %v", err)
	}
	v := valid()
	if err := v.Validate(); err != nil {
		t.Fatalf("valid config should validate, got %v", err)
	}
	bad := map[string]func(*OutboundConnectorsConfiguration){
		"negative sendTimeout":          func(c *OutboundConnectorsConfiguration) { c.SendTimeoutMs = -1 },
		"sendTimeout above the ceiling": func(c *OutboundConnectorsConfiguration) { c.SendTimeoutMs = connectorwire.MaxTimeoutMs + 1 },
		"negative concurrency":          func(c *OutboundConnectorsConfiguration) { c.MaxConcurrentSends = -1 },
		"negative outbound burst":       func(c *OutboundConnectorsConfiguration) { c.OutboundBurst = -1 },
		"zero concurrency":              func(c *OutboundConnectorsConfiguration) { c.MaxConcurrentSends = 0 },
		"zero outbound rate":            func(c *OutboundConnectorsConfiguration) { c.OutboundCallsPerSecond = 0 },
		"negative outbound rate":        func(c *OutboundConnectorsConfiguration) { c.OutboundCallsPerSecond = -1 },
		"zero outbound burst":           func(c *OutboundConnectorsConfiguration) { c.OutboundBurst = 0 },
		"zero wait budget":              func(c *OutboundConnectorsConfiguration) { c.EgressWaitBudgetMs = 0 },
		"negative wait budget":          func(c *OutboundConnectorsConfiguration) { c.EgressWaitBudgetMs = -5 },
		"wait budget above the ceiling": func(c *OutboundConnectorsConfiguration) { c.EgressWaitBudgetMs = MaxEgressWaitBudgetMs + 1 },
	}
	for name, perturb := range bad {
		c := valid()
		perturb(&c)
		if err := c.Validate(); err == nil {
			t.Fatalf("case %q (%+v): expected a validation error", name, c)
		}
	}
}

func TestLoadSendLimits(t *testing.T) {
	for _, field := range []string{"maxConcurrentSends", "outboundBurst"} {
		t.Run(field, func(t *testing.T) {
			var cfg OutboundConnectorsConfiguration
			err := core.LoadConfiguration([]byte(`{"`+field+`":-1}`), &cfg)
			if err == nil || !strings.Contains(err.Error(), field) {
				t.Fatalf("expected a startup error naming %s, got %v", field, err)
			}
		})
	}
	var cfg OutboundConnectorsConfiguration
	if err := core.LoadConfiguration([]byte(`{}`), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.MaxConcurrentSends != DefaultMaxConcurrentSends || cfg.OutboundBurst != DefaultOutboundBurst {
		t.Fatalf("omitted limits did not default: %+v", cfg)
	}
}

// TestDispatchBacklogIsRejected pins the cutover. dispatchBacklog sized a hand-off buffer that no
// longer exists — the dispatch reader now fetches only what a worker can start — so a configuration
// still carrying it is refused at load rather than accepted and ignored: an operator who set it was
// tuning something, and a silent no-op would leave them believing the tuning applied.
func TestDispatchBacklogIsRejected(t *testing.T) {
	cfg := &OutboundConnectorsConfiguration{}
	err := core.LoadConfiguration([]byte(`{"maxConcurrentSends":4,"dispatchBacklog":8}`), cfg)
	if err == nil {
		t.Fatalf("a configuration carrying dispatchBacklog loaded cleanly (%+v); it must be refused", cfg)
	}
	if !strings.Contains(err.Error(), "dispatchBacklog") {
		t.Fatalf("the refusal must name the key, got %v", err)
	}

	// The counterweight: the same document without the key loads, so the refusal above is about
	// that key and not about the loader refusing everything.
	ok := &OutboundConnectorsConfiguration{}
	if err := core.LoadConfiguration([]byte(`{"maxConcurrentSends":4}`), ok); err != nil {
		t.Fatalf("the same configuration without dispatchBacklog must load, got %v", err)
	}
	if ok.MaxConcurrentSends != 4 {
		t.Fatalf("maxConcurrentSends = %d, want 4", ok.MaxConcurrentSends)
	}
}

// The downlink switch loads from the key the chart reads, is off when absent, and a misspelling is
// refused rather than read as off.
func TestLpwanDownlinkLoads(t *testing.T) {
	absent := &OutboundConnectorsConfiguration{}
	if err := core.LoadConfiguration([]byte(``), absent); err != nil || absent.LpwanDownlink.Enabled {
		t.Fatalf("absent: err=%v enabled=%v, want off", err, absent.LpwanDownlink.Enabled)
	}
	on := &OutboundConnectorsConfiguration{}
	if err := core.LoadConfiguration([]byte(`{"lpwanDownlink":{"enabled":true}}`), on); err != nil || !on.LpwanDownlink.Enabled {
		t.Fatalf("set: err=%v enabled=%v, want on", err, on.LpwanDownlink.Enabled)
	}
	typo := &OutboundConnectorsConfiguration{}
	if err := core.LoadConfiguration([]byte(`{"lpwanDownlink":{"enable":true}}`), typo); err == nil {
		t.Fatal("a misspelled key must be refused, not read as off")
	}
}
