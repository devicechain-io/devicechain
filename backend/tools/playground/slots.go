// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// AllowedScenarios are the dc-simulator scenarios the playground will seed. towerpulse
// is left out on purpose: it needs its own tier with calculated metrics switched on,
// which no other scenario needs and which the public playground has no reason to pay for.
var AllowedScenarios = []string{"sitepulse", "buildingpulse", "fleetpulse", "widgetlab", "devicepulse"}

// The suffix matches daily names and the fixed slots used by earlier drivers.
var rotationName = regexp.MustCompile(`^pg-([a-z0-9]+)-(d-?[0-9]+|[a-j])$`)

// Config is what a rotation needs to know. Every field has a validated range, so a
// value that would make the reset a no-op is refused at startup instead of running.
type Config struct {
	Scenarios []string
	// ResetHour is the UTC hour at which the playground's day begins.
	ResetHour int
	// Seed is passed to every sim, so a scenario's content is the same every day.
	Seed int64
}

// Validate refuses a configuration that would not rotate or would seed something the
// playground does not allow.
func (c Config) Validate() error {
	if c.ResetHour < 0 || c.ResetHour > 23 {
		return fmt.Errorf("reset hour must be 0-23 (UTC), got %d", c.ResetHour)
	}
	if len(c.Scenarios) == 0 {
		return fmt.Errorf("at least one scenario is required")
	}
	seen := map[string]bool{}
	for _, s := range c.Scenarios {
		ok := false
		for _, a := range AllowedScenarios {
			ok = ok || a == s
		}
		if !ok {
			return fmt.Errorf("scenario %q is not allowed on the playground (allowed: %s)", s, strings.Join(AllowedScenarios, ", "))
		}
		if seen[s] {
			return fmt.Errorf("scenario %q is listed twice", s)
		}
		seen[s] = true
	}
	return nil
}

// Day is the playground day number of t: whole days since the Unix epoch, counted from
// the reset hour rather than from midnight. Two instants on either side of the reset
// hour are on different days; the same instant is on the same day in every time zone.
func Day(t time.Time, resetHour int) int64 {
	shifted := t.Add(-time.Duration(resetHour) * time.Hour)
	return shifted.Truncate(24*time.Hour).Unix() / 86400
}

// SimName is the dcctl sim name. dcctl adds "sim-" to make the tenant token.
func SimName(scenario string, day int64) string {
	return fmt.Sprintf("pg-%s-d%d", scenario, day)
}

// Plan is the set of sims for a playground day, in scenario order.
type Plan struct {
	Day    int64
	Create []string
}

func PlanRotation(t time.Time, c Config) Plan {
	p := Plan{Day: Day(t, c.ResetHour)}
	for _, sc := range c.Scenarios {
		p.Create = append(p.Create, SimName(sc, p.Day))
	}
	return p
}
