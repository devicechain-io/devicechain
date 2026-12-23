// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package imageindex

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
)

func dg(c byte) string { return "sha256:" + strings.Repeat(string(c), 64) }

func child(mediaType, digest, arch string) string {
	return fmt.Sprintf(`{"mediaType":%q,"digest":%q,"size":1234,"platform":{"os":"linux","architecture":%q}}`, mediaType, digest, arch)
}

func registryIndex(mediaType string, descriptors ...string) []byte {
	// Whitespace and descriptor order are part of what the registry hashed.
	return []byte(fmt.Sprintf("{\n  \"schemaVersion\": 2, \"mediaType\": %q, \"manifests\": [%s]\n}\n",
		mediaType, strings.Join(descriptors, ", ")))
}

func digestOf(raw []byte) string {
	return fmt.Sprintf("sha256:%x", sha256.Sum256(raw))
}

func TestNodeChildDigest(t *testing.T) {
	children := []PlatformImage{{Platform: "linux/amd64", Digest: dg('a')}, {Platform: "linux/arm64/v8", Digest: dg('b')}}
	for _, tc := range []struct{ platform, want string }{
		{"linux/amd64", dg('a')},
		{"linux/arm64", dg('b')},
		{"linux/arm64/v8", ""},
		{"windows/arm64", ""},
		{"linux", ""},
		{"", ""},
	} {
		if got := NodeChildDigest(children, tc.platform); got != tc.want {
			t.Errorf("node platform %q got child %q, want %q", tc.platform, got, tc.want)
		}
	}
}

func TestValidateRefusesInvalidIndexes(t *testing.T) {
	amd64 := child(ociManifest, dg('a'), "amd64")
	arm64 := child(ociManifest, dg('b'), "arm64")
	good := registryIndex(ociIndex, amd64, arm64)
	wrongOS := strings.Replace(arm64, `"linux"`, `"windows"`, 1)
	noPlatform := strings.Split(arm64, `,"platform"`)[0] + "}"
	single := []byte(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"digest":"` + dg('c') + `"},"layers":[]}`)
	platforms := map[string]bool{"linux/amd64": true, "linux/arm64": true}
	for _, tc := range []struct {
		name   string
		raw    []byte
		digest string
		want   string
	}{
		{name: "no bytes", want: "not JSON"},
		{name: "single-platform manifest", raw: single, want: "not a multi-platform image index"},
		{name: "single-platform media type with index fields", raw: registryIndex(ociManifest, amd64, arm64), want: "not a multi-platform image index"},
		{name: "missing media type", raw: registryIndex("", amd64, arm64), want: "not a multi-platform image index"},
		{name: "wrong schema version", raw: bytes.Replace(good, []byte(`"schemaVersion": 2`), []byte(`"schemaVersion": 1`), 1), want: "not a multi-platform image index"},
		{name: "wrong digest", raw: good, digest: dg('f'), want: "not the pushed"},
		{name: "child digest instead of index digest", raw: good, digest: dg('a'), want: "not the pushed"},
		{name: "missing arm64", raw: registryIndex(ociIndex, amd64), want: "no linux/arm64 image"},
		{name: "missing amd64", raw: registryIndex(ociIndex, arm64), want: "no linux/amd64 image"},
		{name: "extra architecture", raw: registryIndex(ociIndex, amd64, arm64, child(ociManifest, dg('c'), "s390x")), want: "linux/s390x"},
		{name: "unexpected OS", raw: registryIndex(ociIndex, amd64, arm64, wrongOS), want: "windows/arm64"},
		{name: "duplicate platform", raw: registryIndex(ociIndex, amd64, arm64, child(ociManifest, dg('c'), "arm64")), want: "linux/arm64 twice"},
		{name: "duplicate child", raw: registryIndex(ociIndex, amd64, child(ociManifest, dg('a'), "arm64")), want: "listed more than once"},
		{name: "non-image descriptor", raw: registryIndex(ociIndex, amd64, child("application/vnd.in-toto+json", dg('b'), "arm64")), want: "not an image manifest"},
		{name: "malformed child digest", raw: registryIndex(ociIndex, amd64, child(ociManifest, "sha256:abc", "arm64")), want: "not a sha256 digest"},
		{name: "child without platform", raw: registryIndex(ociIndex, amd64, noPlatform), want: "names no platform"},
		{name: "malformed JSON", raw: []byte("{"), want: "not JSON"},
		{name: "trailing JSON", raw: append(bytes.Clone(good), []byte("{}")...), want: "exactly one JSON object"},
		{name: "oversized index", raw: append(bytes.Clone(good), bytes.Repeat([]byte(" "), MaxBytes)...), want: "at most"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			digest := tc.digest
			if digest == "" {
				digest = digestOf(tc.raw)
			}
			if _, err := Validate(tc.raw, digest, platforms, false); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Validate error = %v, want %q", err, tc.want)
			}
		})
	}
}
