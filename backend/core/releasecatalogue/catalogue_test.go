// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package releasecatalogue

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func digest(s string) string { return fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(s))) }

func fixture() Catalogue {
	image := func(name string) Image {
		return Image{Name: name, Repository: "release/" + name, Digest: digest(name), Children: []Child{
			{Platform: "linux/arm64/v8", Digest: digest(name + "/arm64")},
			{Platform: "linux/amd64", Digest: digest(name + "/amd64")},
		}}
	}
	return Catalogue{Schema: Schema, Release: "v2.0.0", ManifestDigest: digest("manifest"), Registry: "ghcr.io/devicechain-io",
		Images: []Image{image("user-management"), image("device-management"), image("command-delivery")}}
}

func TestEncodeIsDeterministicAndRoundTrips(t *testing.T) {
	c := fixture()
	first, err := Encode(c)
	if err != nil {
		t.Fatal(err)
	}
	if c.Images[0].Name != "user-management" || c.Images[0].Children[0].Platform != "linux/arm64/v8" {
		t.Fatal("Encode reordered the caller's slices")
	}
	reordered := fixture()
	reordered.Images[0], reordered.Images[2] = reordered.Images[2], reordered.Images[0]
	second, err := Encode(reordered)
	if err != nil {
		t.Fatal(err)
	}
	if string(first) != string(second) {
		t.Fatalf("input order changed the encoding:\n%s\n%s", first, second)
	}
	decoded, err := Decode(first)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Images[0].Name != "command-delivery" || decoded.Images[0].Children[0].Platform != "linux/amd64" {
		t.Fatalf("decoded catalogue is not sorted: %+v", decoded.Images[0])
	}
	again, _ := Encode(decoded)
	if string(again) != string(first) {
		t.Fatal("a decoded catalogue does not re-encode to the same bytes")
	}
}

func TestDecodeRefusesAnythingButTheCanonicalBytes(t *testing.T) {
	canonical, err := Encode(fixture())
	if err != nil {
		t.Fatal(err)
	}
	text := string(canonical)
	for name, raw := range map[string]string{
		"empty":         "",
		"not json":      "release",
		"trailing data": text + "\n",
		"unknown field": strings.Replace(text, `{"schema":1,`, `{"schema":1,"extra":true,`, 1),
		"indented":      strings.Replace(text, `{"schema":1,`, `{ "schema":1,`, 1),
		"wrong schema":  strings.Replace(text, `"schema":1`, `"schema":2`, 1),
		"mutable tag":   strings.Replace(text, `"release":"v2.0.0"`, `"release":"latest"`, 1),
		"duplicate key": strings.Replace(text, `{"schema":1,`, `{"schema":1,"schema":1,`, 1),
	} {
		if _, err := Decode([]byte(raw)); err == nil {
			t.Errorf("%s: decoded", name)
		}
	}
	unsorted := fixture()
	if raw, err := json.Marshal(unsorted); err != nil {
		t.Fatal(err)
	} else if _, err := Decode(raw); err == nil {
		t.Error("a catalogue with unsorted images decoded")
	}
	if _, err := Decode([]byte(strings.Repeat(" ", MaxBytes+1))); err == nil {
		t.Error("an oversized catalogue decoded")
	}
}

func TestValidateRefusesUnusableEvidence(t *testing.T) {
	for name, mutate := range map[string]func(*Catalogue){
		"no images":             func(c *Catalogue) { c.Images = nil },
		"bad manifest digest":   func(c *Catalogue) { c.ManifestDigest = "sha256:abc" },
		"bad registry":          func(c *Catalogue) { c.Registry = "https://ghcr.io" },
		"tag as digest":         func(c *Catalogue) { c.Images[0].Digest = "v2.0.0" },
		"no children":           func(c *Catalogue) { c.Images[0].Children = nil },
		"child is the parent":   func(c *Catalogue) { c.Images[0].Children[0].Digest = c.Images[0].Digest },
		"digest of two images":  func(c *Catalogue) { c.Images[1].Digest = c.Images[0].Digest },
		"child shared":          func(c *Catalogue) { c.Images[1].Children[0].Digest = c.Images[0].Children[0].Digest },
		"duplicate platform":    func(c *Catalogue) { c.Images[0].Children[1].Platform = c.Images[0].Children[0].Platform },
		"bad platform":          func(c *Catalogue) { c.Images[0].Children[0].Platform = "amd64" },
		"duplicate image name":  func(c *Catalogue) { c.Images[1].Name = c.Images[0].Name },
		"uppercase repository":  func(c *Catalogue) { c.Images[0].Repository = "Release/x" },
		"too many images":       func(c *Catalogue) { c.Images = make([]Image, MaxImages+1) },
		"release with no patch": func(c *Catalogue) { c.Release = "v2.0" },
	} {
		c := fixture()
		mutate(&c)
		if _, err := Encode(c); err == nil {
			t.Errorf("%s: encoded", name)
		}
	}
}
