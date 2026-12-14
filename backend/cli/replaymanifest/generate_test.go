// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package replaymanifest

import (
	"encoding/json"
	"testing"

	"github.com/devicechain-io/dc-microservice/rolloutfence"
	"github.com/stretchr/testify/require"
)

const testRegistry = "ghcr.io/devicechain-io"

type testEntry struct {
	mediaType, digest, os, arch, variant string
	noPlatform                           bool
}

// koIndex is an image index shaped as ko pushes one: OCI media types, one image per platform,
// the arm64 image carrying the base image's v8 variant.
func koIndex(area string) []testEntry {
	return []testEntry{
		{mediaType: "application/vnd.oci.image.manifest.v1+json", digest: imageDigest(area, 1), os: "linux", arch: "amd64"},
		{mediaType: "application/vnd.oci.image.manifest.v1+json", digest: imageDigest(area, 2), os: "linux", arch: "arm64", variant: "v8"},
	}
}

func indexBytes(t *testing.T, entries []testEntry) []byte {
	t.Helper()
	var manifests []map[string]any
	for _, e := range entries {
		m := map[string]any{"mediaType": e.mediaType, "digest": e.digest, "size": 1234}
		if !e.noPlatform {
			p := map[string]any{"os": e.os, "architecture": e.arch}
			if e.variant != "" {
				p["variant"] = e.variant
			}
			m["platform"] = p
		}
		manifests = append(manifests, m)
	}
	return encode(t, map[string]any{
		"schemaVersion": 2, "mediaType": "application/vnd.oci.image.index.v1+json", "manifests": manifests,
	})
}

func generateInput(t *testing.T) GenerateInput {
	t.Helper()
	in := GenerateInput{
		Release: testRelease, Commit: testCommit, Registry: testRegistry,
		Platforms: []string{"linux/amd64", "linux/arm64"},
		Images:    map[string]AreaImage{}, Levels: rolloutfence.ReplayLevels(),
	}
	for _, area := range rolloutfence.ReplayManifestAreas() {
		idx := indexBytes(t, koIndex(area))
		in.Images[area] = AreaImage{Reference: testRegistry + "/" + area + "@" + rolloutfence.ReplayManifestSHA256(idx), Index: idx}
	}
	return in
}

func TestGenerateWritesTheCanonicalManifestOfTheImagesPushed(t *testing.T) {
	in := generateInput(t)
	raw, err := Generate(in)
	require.NoError(t, err)
	m, err := rolloutfence.ParseReplayManifest(raw)
	require.NoError(t, err, "the generator writes only what the verifier reads")
	require.Equal(t, testRelease, m.Release)
	require.Equal(t, testCommit, m.Commit)
	require.Len(t, m.Areas, len(rolloutfence.ReplayManifestAreas()))
	levels := rolloutfence.ReplayLevels()
	for _, a := range m.Areas {
		require.Equal(t, in.Images[a.Area].Reference, testRegistry+"/"+a.Area+"@"+a.Index)
		require.Equal(t, levels[a.Area].Level, a.Level, a.Area)
		require.Equal(t, levels[a.Area].Required, a.RequiredLevel, a.Area)
		require.Equal(t, []rolloutfence.ReplayManifestPlatform{
			{Platform: "linux/amd64", Digest: imageDigest(a.Area, 1)},
			{Platform: "linux/arm64/v8", Digest: imageDigest(a.Area, 2)},
		}, a.Platforms)
	}
	// Deterministic: a re-run of the release job publishes the same bytes, so an approval of
	// them still names them.
	again, err := Generate(generateInput(t))
	require.NoError(t, err)
	require.Equal(t, raw, again)
}

func TestGenerateAcceptsADockerManifestList(t *testing.T) {
	in := generateInput(t)
	area := "event-management"
	entries := koIndex(area)
	for i := range entries {
		entries[i].mediaType = "application/vnd.docker.distribution.manifest.v2+json"
	}
	idx := encode(t, map[string]any{
		"schemaVersion": 2, "mediaType": "application/vnd.docker.distribution.manifest.list.v2+json",
		"manifests": json.RawMessage(indexEntriesJSON(t, entries)),
	})
	in.Images[area] = AreaImage{Reference: testRegistry + "/" + area + "@" + rolloutfence.ReplayManifestSHA256(idx), Index: idx}
	_, err := Generate(in)
	require.NoError(t, err)
}

func TestGenerateStillAcceptsAnIndexWithoutMediaType(t *testing.T) {
	in := generateInput(t)
	area := "event-management"
	idx := encode(t, map[string]any{
		"schemaVersion": 2,
		"manifests":     json.RawMessage(indexEntriesJSON(t, koIndex(area))),
	})
	in.Images[area] = AreaImage{Reference: testRegistry + "/" + area + "@" + rolloutfence.ReplayManifestSHA256(idx), Index: idx}
	_, err := Generate(in)
	require.NoError(t, err)
}

func indexEntriesJSON(t *testing.T, entries []testEntry) []byte {
	var doc struct {
		Manifests json.RawMessage `json:"manifests"`
	}
	require.NoError(t, json.Unmarshal(indexBytes(t, entries), &doc))
	return doc.Manifests
}

// Each refusal is its own case, so dropping any one check turns exactly its case red.
func TestGenerateRefusesWhatItWouldHaveToGuess(t *testing.T) {
	const area = "sparkplug-ingest"
	setIndex := func(t *testing.T, in *GenerateInput, entries []testEntry) {
		idx := indexBytes(t, entries)
		in.Images[area] = AreaImage{Reference: testRegistry + "/" + area + "@" + rolloutfence.ReplayManifestSHA256(idx), Index: idx}
	}
	cases := []struct {
		name string
		edit func(*testing.T, *GenerateInput)
		want string
	}{
		{"an area without an image", func(t *testing.T, in *GenerateInput) { delete(in.Images, area) }, "images are given"},
		{"an image of no manifest area", func(t *testing.T, in *GenerateInput) {
			in.Images["command-delivery"] = in.Images[area]
		}, "images are given"},
		{"an area without a level", func(t *testing.T, in *GenerateInput) { delete(in.Levels, area) }, "protocol levels"},
		{"a zero level", func(t *testing.T, in *GenerateInput) { in.Levels[area] = rolloutfence.ReplayLevel{} }, "level 0"},
		{"a level below its requirement", func(t *testing.T, in *GenerateInput) {
			in.Levels[area] = rolloutfence.ReplayLevel{Level: 1, Required: 2}
		}, "below its requiredLevel"},
		{"no platforms", func(t *testing.T, in *GenerateInput) { in.Platforms = nil }, "no platforms"},
		{"a platform with a variant", func(t *testing.T, in *GenerateInput) {
			in.Platforms = []string{"linux/amd64", "linux/arm64/v8"}
		}, "not os/arch"},
		{"a platform twice", func(t *testing.T, in *GenerateInput) {
			in.Platforms = []string{"linux/amd64", "linux/amd64"}
		}, "twice"},
		{"no registry", func(t *testing.T, in *GenerateInput) { in.Registry = "" }, "registry"},
		{"a reference to another repository", func(t *testing.T, in *GenerateInput) {
			img := in.Images[area]
			img.Reference = testRegistry + "/event-sources@" + rolloutfence.ReplayManifestSHA256(img.Index)
			in.Images[area] = img
		}, "is not " + testRegistry + "/" + area},
		{"a tag reference", func(t *testing.T, in *GenerateInput) {
			img := in.Images[area]
			img.Reference = testRegistry + "/" + area + ":" + testRelease
			in.Images[area] = img
		}, "is not"},
		{"an index that is not the pushed one", func(t *testing.T, in *GenerateInput) {
			img := in.Images[area]
			img.Index = indexBytes(t, koIndex("event-sources"))
			in.Images[area] = img
		}, "not the pushed"},
		{"not JSON", func(t *testing.T, in *GenerateInput) {
			idx := []byte("not json")
			in.Images[area] = AreaImage{Reference: testRegistry + "/" + area + "@" + rolloutfence.ReplayManifestSHA256(idx), Index: idx}
		}, "not JSON"},
		{"two JSON documents", func(t *testing.T, in *GenerateInput) {
			idx := append(indexBytes(t, koIndex(area)), []byte("{}")...)
			in.Images[area] = AreaImage{Reference: testRegistry + "/" + area + "@" + rolloutfence.ReplayManifestSHA256(idx), Index: idx}
		}, "exactly one JSON object"},
		{"a single-platform manifest", func(t *testing.T, in *GenerateInput) {
			idx := encode(t, map[string]any{"schemaVersion": 2, "mediaType": "application/vnd.oci.image.manifest.v1+json"})
			in.Images[area] = AreaImage{Reference: testRegistry + "/" + area + "@" + rolloutfence.ReplayManifestSHA256(idx), Index: idx}
		}, "not a multi-platform image index"},
		{"an attestation entry", func(t *testing.T, in *GenerateInput) {
			setIndex(t, in, append(koIndex(area), testEntry{mediaType: "application/vnd.in-toto+json", digest: imageDigest(area, 9), os: "unknown", arch: "unknown"}))
		}, "not an image manifest"},
		{"an entry without a platform", func(t *testing.T, in *GenerateInput) {
			e := koIndex(area)
			e[1].noPlatform = true
			setIndex(t, in, e)
		}, "names no platform"},
		{"a malformed entry digest", func(t *testing.T, in *GenerateInput) {
			e := koIndex(area)
			e[1].digest = "sha256:abc"
			setIndex(t, in, e)
		}, "not a sha256 digest"},
		{"a platform the release does not build", func(t *testing.T, in *GenerateInput) {
			setIndex(t, in, append(koIndex(area), testEntry{mediaType: "application/vnd.oci.image.manifest.v1+json", digest: imageDigest(area, 3), os: "linux", arch: "s390x"}))
		}, "does not build"},
		{"a platform the index lacks", func(t *testing.T, in *GenerateInput) { setIndex(t, in, koIndex(area)[:1]) }, "has no linux/arm64 image"},
		{"a platform twice in the index", func(t *testing.T, in *GenerateInput) {
			e := koIndex(area)
			e[1].arch, e[1].variant = "amd64", ""
			setIndex(t, in, append(e, koIndex(area)[1]))
		}, "carries linux/amd64 twice"},
		{"one image in two areas", func(t *testing.T, in *GenerateInput) {
			setIndex(t, in, koIndex("event-sources"))
		}, "listed more than once"},
		{"a bad commit", func(t *testing.T, in *GenerateInput) { in.Commit = "HEAD" }, "commit"},
		{"a bad release", func(t *testing.T, in *GenerateInput) { in.Release = "main" }, "release"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := generateInput(t)
			c.edit(t, &in)
			raw, err := Generate(in)
			require.ErrorIs(t, err, ErrRefused)
			require.ErrorContains(t, err, c.want)
			require.Nil(t, raw)
		})
	}
}

// The release workflow checks its own signature with VerifyPublication right after signing, and
// the approval workflow checks it before the release maintainer attests. It must refuse what
// Verify refuses about the publication, and must not pass for an approval.
func TestVerifyPublicationChecksThePublicationAlone(t *testing.T) {
	f := newFixture(t)
	v, err := NewVerifier(f.sigstore, f.policy)
	require.NoError(t, err)

	p, err := v.VerifyPublication(f.manifest, f.publication)
	require.NoError(t, err)
	require.Equal(t, manifestFor(testRelease, 3), p.Manifest)
	require.Equal(t, "sha256:"+hexOf(f.manifest), p.SHA256)

	cases := map[string]struct {
		edit func(*testing.T, *fixture)
		want string
	}{
		"no publication":            {func(_ *testing.T, f *fixture) { f.publication = nil }, "publication signature is missing"},
		"the approval in its place": {func(_ *testing.T, f *fixture) { f.publication = f.approval }, "not an attestation"},
		"tampered manifest": {func(t *testing.T, f *fixture) {
			f.manifest = encode(t, manifestFor(testRelease, 4))
		}, "publication"},
		"signed by the approver": {func(t *testing.T, f *fixture) {
			f.publication = f.sign(t, f.policy.Approver, f.manifest)
		}, "publication"},
		"another release's manifest": {func(t *testing.T, f *fixture) {
			f.manifest = encode(t, manifestFor("v1.14.0", 3))
			f.publication = f.sign(t, f.policy.Publisher, f.manifest)
		}, "not v1.15.0"},
		"an invalid manifest": {func(t *testing.T, f *fixture) {
			f.manifest = encode(t, manifestFor(testRelease, 0))
			f.publication = f.sign(t, f.policy.Publisher, f.manifest)
		}, "level"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			c.edit(t, f)
			v, err := NewVerifier(f.sigstore, f.policy)
			require.NoError(t, err)
			got, err := v.VerifyPublication(f.manifest, f.publication)
			require.ErrorIs(t, err, ErrRefused)
			require.ErrorContains(t, err, c.want)
			require.Zero(t, got)
		})
	}
}
