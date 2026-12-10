// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package v1beta1

import (
	"regexp"
	"testing"
)

// The digest is of the choices, not of how they were listed: reordering or repeating an extra
// area leaves it, and changing any one choice moves it.
func TestBootstrapDigestIsCanonical(t *testing.T) {
	base := BootstrapInput{Profile: "default", Size: "base", ExtraAreas: []AreaName{"mcp", "ai-inference"}}
	d := base.Digest()
	if !regexp.MustCompile(`^sha256:[a-f0-9]{64}$`).MatchString(d) {
		t.Fatalf("digest form: %q", d)
	}
	for name, same := range map[string]BootstrapInput{
		"reordered": {Profile: "default", Size: "base", ExtraAreas: []AreaName{"ai-inference", "mcp"}},
		"repeated":  {Profile: "default", Size: "base", ExtraAreas: []AreaName{"mcp", "ai-inference", "mcp"}},
	} {
		if same.Digest() != d {
			t.Errorf("%s: digest moved", name)
		}
	}
	seen := map[string]string{d: "base"}
	for name, other := range map[string]BootstrapInput{
		"profile":        {Profile: "full", Size: "base", ExtraAreas: base.ExtraAreas},
		"size":           {Profile: "default", Size: "compact", ExtraAreas: base.ExtraAreas},
		"an area less":   {Profile: "default", Size: "base", ExtraAreas: []AreaName{"mcp"}},
		"an area more":   {Profile: "default", Size: "base", ExtraAreas: []AreaName{"mcp", "ai-inference", "automation"}},
		"no areas":       {Profile: "default", Size: "base"},
		"areas as size":  {Profile: "default", Size: "base,mcp", ExtraAreas: []AreaName{"ai-inference"}},
		"profile joined": {Profile: "defaultbase", Size: "", ExtraAreas: base.ExtraAreas},
	} {
		got := other.Digest()
		if prev, dup := seen[got]; dup {
			t.Errorf("%s: same digest as %s", name, prev)
		}
		seen[got] = name
	}
	// No areas and an empty list are the same choice.
	if (BootstrapInput{Profile: "default", Size: "base"}).Digest() != (BootstrapInput{Profile: "default", Size: "base", ExtraAreas: []AreaName{}}).Digest() {
		t.Error("nil and empty extra areas differ")
	}
}

// The canonical form is pinned: a release that changed it would change every recorded digest,
// so the change must come with a new prefix, not slip in.
func TestBootstrapDigestIsPinned(t *testing.T) {
	for _, tc := range []struct {
		in   BootstrapInput
		want string
	}{
		{BootstrapInput{Profile: "default", Size: "base", ExtraAreas: []AreaName{"mcp"}}, "sha256:3c413c1585e21132071d7da2d58bb159b32206e7d6ef1f491fbad2c1e70ac38d"},
		// Several areas, given out of order: pins their sorted order in the form.
		{BootstrapInput{Profile: "telemetry", Size: "compact", ExtraAreas: []AreaName{"mcp", "automation", "ai-inference"}}, "sha256:600c7136b5ef538cd0a12640d2037d20bd046aedf7527552a2452173e768dd25"},
	} {
		if got := tc.in.Digest(); got != tc.want {
			t.Errorf("canonical form moved for %+v: %s", tc.in, got)
		}
	}
}
