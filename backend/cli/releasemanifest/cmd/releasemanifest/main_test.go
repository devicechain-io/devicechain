// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devicechain-io/dcctl/releasemanifest"
)

func TestGeneratePrintsTheStampAndItsDigest(t *testing.T) {
	dir := t.TempDir()
	for name, ref := range map[string]string{
		"operator": "ghcr.io/devicechain-io/operator@sha256:" + strings.Repeat("a", 64),
		"chart":    "ghcr.io/devicechain-io/charts/devicechain@sha256:" + strings.Repeat("b", 64),
	} {
		if err := os.MkdirAll(filepath.Join(dir, "ref-"+name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "ref-"+name, "ref.txt"), []byte(ref+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sign := `[{"artifact":"operator","path":"operator","kind":"image"},{"artifact":"chart","path":"charts/devicechain","kind":"chart"}]`
	var out, errOut bytes.Buffer
	if err := run([]string{"generate", "--release", "v1.16.0", "--registry", "ghcr.io/devicechain-io",
		"--sign", sign, "--refs", dir}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("want two env lines, got %q", out.String())
	}
	stamp, ok := strings.CutPrefix(lines[0], "DC_RELEASE_MANIFEST=")
	if !ok {
		t.Fatalf("line 1 = %q", lines[0])
	}
	digest, ok := strings.CutPrefix(lines[1], "DC_RELEASE_MANIFEST_DIGEST=")
	if !ok {
		t.Fatalf("line 2 = %q", lines[1])
	}
	m, err := releasemanifest.Decode(stamp, "v1.16.0")
	if err != nil {
		t.Fatal(err)
	}
	if d, _ := releasemanifest.Digest(m); d != digest {
		t.Errorf("printed digest %s is not the stamp's %s", digest, d)
	}

	// Negative control: a sign matrix naming an artifact with no record fails the run.
	bad := strings.Replace(sign, `]`, `,{"artifact":"frontend","path":"frontend","kind":"image"}]`, 1)
	if err := run([]string{"generate", "--release", "v1.16.0", "--registry", "ghcr.io/devicechain-io",
		"--sign", bad, "--refs", dir}, &out, &errOut); err == nil {
		t.Error("an artifact with no digest record was not refused")
	}
	if err := run([]string{"generate", "--release", "v1.16.0", "--sign", sign, "--refs", dir}, &out, &errOut); err == nil ||
		!strings.Contains(err.Error(), "--registry") {
		t.Errorf("missing --registry: err = %v", err)
	}
	// An unknown field on an otherwise valid matrix entry is refused by the matrix parse itself.
	unknown := strings.Replace(sign, `"kind":"image"}`, `"kind":"image","extra":1}`, 1)
	if err := run([]string{"generate", "--release", "v1.16.0", "--registry", "ghcr.io/devicechain-io", "--sign", unknown,
		"--refs", dir}, &out, &errOut); err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Errorf("a sign matrix entry with an unknown field: err = %v", err)
	}
}

// check-bridge accepts exactly what dcctl's own decoder accepts for the approved bridge, so a
// stamp the release workflow's pattern lets through but dcctl would reject fails the release.
func TestCheckBridgeDecodesAsDcctlDoes(t *testing.T) {
	dir := t.TempDir()
	for name, ref := range map[string]string{
		"operator": "ghcr.io/devicechain-io/operator@sha256:" + strings.Repeat("a", 64),
		"chart":    "ghcr.io/devicechain-io/charts/devicechain@sha256:" + strings.Repeat("b", 64),
	} {
		if err := os.MkdirAll(filepath.Join(dir, "ref-"+name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "ref-"+name, "ref.txt"), []byte(ref+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var out, errOut bytes.Buffer
	if err := run([]string{"generate", "--release", "v1.18.2", "--registry", "ghcr.io/devicechain-io",
		"--sign", `[{"artifact":"operator","path":"operator","kind":"image"},{"artifact":"chart","path":"charts/devicechain","kind":"chart"}]`, "--refs", dir}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	stamp, _, _ := strings.Cut(strings.TrimPrefix(out.String(), "DC_RELEASE_MANIFEST="), "\n")
	if err := run([]string{"check-bridge", "v1.18.2:" + stamp}, &out, &errOut); err != nil {
		t.Fatalf("a valid bridge stamp was refused: %v", err)
	}
	for name, value := range map[string]string{
		"undecodable stamp": "v1.18.1:eA",
		"wrong release":     "v1.18.3:" + stamp,
		"not a bridge":      "v1.17.0:" + stamp,
		"pre-release":       "v1.18.2-rc.1:" + stamp,
		"no stamp":          "v1.18.2",
	} {
		if err := run([]string{"check-bridge", value}, &out, &errOut); err == nil {
			t.Errorf("%s: check-bridge accepted %q", name, value)
		}
	}
}
