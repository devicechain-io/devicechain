// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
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

	args := []string{"generate", "--release", "v1.16.0", "--registry", "ghcr.io/devicechain-io",
		"--sign", sign, "--refs", dir, "--require-indexes"}
	out.Reset()
	if err := run(args, &out, &errOut); err == nil || !strings.Contains(err.Error(), "read image index") || out.Len() != 0 {
		t.Fatalf("missing required index: output = %q, err = %v", out.String(), err)
	}

	index := []byte(fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[
		{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"sha256:%s","size":1234,"platform":{"os":"linux","architecture":"amd64"}},
		{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"sha256:%s","size":1234,"platform":{"os":"linux","architecture":"arm64"}}
	]}`, strings.Repeat("a", 64), strings.Repeat("b", 64)))
	indexDigest := fmt.Sprintf("sha256:%x", sha256.Sum256(index))
	if err := os.WriteFile(filepath.Join(dir, "ref-operator", "ref.txt"), []byte("ghcr.io/devicechain-io/operator@"+indexDigest+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ref-operator", "index.json"), index, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run(args, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	line, _, _ := strings.Cut(out.String(), "\n")
	m, err = releasemanifest.Decode(strings.TrimPrefix(line, "DC_RELEASE_MANIFEST="), "v1.16.0")
	if err != nil {
		t.Fatal(err)
	}
	images := m.Images()
	if m.Schema != releasemanifest.IndexSchema || len(images) != 1 || images[0].Digest != indexDigest || !bytes.Equal(images[0].Index, index) {
		t.Fatalf("indexed stamp = %+v", m)
	}
}

// check-bridge refuses every stamp dcctl's own decoder would refuse, so a stamp the release
// workflow's pattern lets through but dcctl would reject fails the release. It is stricter than
// the decoder in one way: it takes only a schema 2 manifest. It checks shape, not provenance:
// it does not authenticate the stamp against the signed v1.18 release.
func TestCheckBridgeDecodesAsDcctlDoes(t *testing.T) {
	dir := t.TempDir()
	for name, ref := range map[string]string{
		"operator":    "ghcr.io/devicechain-io/operator@sha256:" + strings.Repeat("a", 64),
		"chart":       "ghcr.io/devicechain-io/charts/devicechain@sha256:" + strings.Repeat("b", 64),
		"fleet-chart": "ghcr.io/devicechain-io/charts/devicechain-fleet@sha256:" + strings.Repeat("f", 64),
	} {
		if err := os.MkdirAll(filepath.Join(dir, "ref-"+name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "ref-"+name, "ref.txt"), []byte(ref+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sign := `[{"artifact":"operator","path":"operator","kind":"image"},
		{"artifact":"fleet-chart","path":"charts/devicechain-fleet","kind":"chart"},
		{"artifact":"chart","path":"charts/devicechain","kind":"chart"}]`
	generate := func(extra ...string) string {
		t.Helper()
		var out, errOut bytes.Buffer
		args := append([]string{"generate", "--release", "v1.18.2", "--registry", "ghcr.io/devicechain-io",
			"--sign", sign, "--refs", dir}, extra...)
		if err := run(args, &out, &errOut); err != nil {
			t.Fatal(err)
		}
		stamp, _, _ := strings.Cut(strings.TrimPrefix(out.String(), "DC_RELEASE_MANIFEST="), "\n")
		return stamp
	}
	var out, errOut bytes.Buffer

	// Negative control: a schema 1 bridge decodes as dcctl decodes it, but would take
	// tag-only images past v2 entry's platform-index checks, so the bridge boundary refuses it.
	if err := run([]string{"check-bridge", "v1.18.2:" + generate()}, &out, &errOut); err == nil ||
		!strings.Contains(err.Error(), "schema 1") {
		t.Errorf("a schema 1 bridge stamp: err = %v", err)
	}

	index := []byte(fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[
		{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"sha256:%s","size":1234,"platform":{"os":"linux","architecture":"amd64"}},
		{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"sha256:%s","size":1234,"platform":{"os":"linux","architecture":"arm64"}}
	]}`, strings.Repeat("c", 64), strings.Repeat("e", 64)))
	indexDigest := fmt.Sprintf("sha256:%x", sha256.Sum256(index))
	if err := os.WriteFile(filepath.Join(dir, "ref-operator", "ref.txt"), []byte("ghcr.io/devicechain-io/operator@"+indexDigest+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ref-operator", "index.json"), index, 0o644); err != nil {
		t.Fatal(err)
	}
	stamp := generate("--require-indexes")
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

// The approved bridge is a committed file, so a bad value fails here, on the pull request that
// changes it, and not while a release is being built.
func TestTheCommittedBridgeIsAccepted(t *testing.T) {
	value, err := os.ReadFile("../../../../../hack/approved-bridge-release.txt")
	if err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if err := run([]string{"check-bridge", strings.TrimSpace(string(value))}, &out, &errOut); err != nil {
		t.Fatalf("hack/approved-bridge-release.txt: %v", err)
	}
}
