// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rolloutfence

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const manifestCommit = "0123456789abcdef0123456789abcdef01234567"

func manifestDigest(n int) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("image-%d", n)))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// validReplayManifest is a manifest naming every replay area once, with an index and two
// platform images each, in the canonical order.
func validReplayManifest() ReplayManifest {
	m := ReplayManifest{Kind: ReplayManifestKind, Version: ReplayManifestVersion, Release: "v1.15.0", Commit: manifestCommit}
	n := 0
	for _, area := range ReplayManifestAreas() {
		a := ReplayManifestArea{Area: area, Level: 3, RequiredLevel: 2, Index: manifestDigest(n)}
		a.Platforms = []ReplayManifestPlatform{
			{Platform: "linux/amd64", Digest: manifestDigest(n + 1)},
			{Platform: "linux/arm64", Digest: manifestDigest(n + 2)},
		}
		n += 3
		m.Areas = append(m.Areas, a)
	}
	return m
}

func encodeManifest(t *testing.T, m ReplayManifest) []byte {
	t.Helper()
	raw, err := json.Marshal(m)
	require.NoError(t, err)
	return raw
}

func TestParseReplayManifestAcceptsTheCanonicalManifest(t *testing.T) {
	raw := encodeManifest(t, validReplayManifest())
	m, err := ParseReplayManifest(raw)
	require.NoError(t, err)
	require.Equal(t, validReplayManifest(), m)

	approved := m.Approved()
	require.Len(t, approved, len(ReplayManifestAreas()))
	for _, a := range m.Areas {
		// The registrar derives the level from the RUNNING digest, which the runtime may
		// report as the index or as the platform image, so every one of them maps to the level.
		require.Equal(t, map[string]int64{
			a.Index: 3, a.Platforms[0].Digest: 3, a.Platforms[1].Digest: 3,
		}, approved[a.Area])
	}
	require.Equal(t, map[string]int64{
		"device-management": 2, "event-management": 2, "event-sources": 2, "lwm2m-ingest": 2, "sparkplug-ingest": 2,
	}, m.RequiredLevels())

	sum := sha256.Sum256(raw)
	require.Equal(t, "sha256:"+hex.EncodeToString(sum[:]), ReplayManifestSHA256(raw))
}

func TestReplayManifestAreasAreTheWritersAndEveryLivePublisher(t *testing.T) {
	want := append(ReplayWriterAreas(), ReplayLivePublisherAreas()...)
	slices.Sort(want)
	require.Equal(t, want, ReplayManifestAreas())
	// Callers get copies: editing one cannot change what the next caller requires.
	ReplayWriterAreas()[0] = "x"
	ReplayLivePublisherAreas()[0] = "x"
	ReplayManifestAreas()[0] = "x"
	require.Equal(t, want, ReplayManifestAreas())
	require.NotContains(t, ReplayWriterAreas(), "x")
	require.NotContains(t, ReplayLivePublisherAreas(), "x")
}

// Every refusal is its own case, so removing any one check turns exactly its case red.
func TestParseReplayManifestRefusesEveryAmbiguity(t *testing.T) {
	edit := func(f func(*ReplayManifest)) func(*testing.T) []byte {
		return func(t *testing.T) []byte {
			m := validReplayManifest()
			f(&m)
			return encodeManifest(t, m)
		}
	}
	text := func(f func(string) string) func(*testing.T) []byte {
		return func(t *testing.T) []byte { return []byte(f(string(encodeManifest(t, validReplayManifest())))) }
	}
	area := func(name string) func(*ReplayManifest) *ReplayManifestArea {
		return func(m *ReplayManifest) *ReplayManifestArea {
			for i := range m.Areas {
				if m.Areas[i].Area == name {
					return &m.Areas[i]
				}
			}
			panic(name)
		}
	}
	em := area("event-management")
	cases := []struct {
		name string
		raw  func(*testing.T) []byte
		want string
	}{
		{"empty", func(*testing.T) []byte { return nil }, "not a JSON object"},
		{"oversized", func(*testing.T) []byte { return make([]byte, MaxReplayManifestBytes+1) }, "bytes"},
		{"invalid UTF-8", text(func(s string) string { return strings.Replace(s, "v1.15.0", "v1.15.0\xff", 1) }), "UTF-8"},
		{"unknown field", text(func(s string) string { return strings.Replace(s, `{"kind"`, `{"extra":1,"kind"`, 1) }), "unknown field"},
		{"unknown nested field", text(func(s string) string {
			return strings.Replace(s, `"requiredLevel":2`, `"requiredLevel":2,"minimum":9`, 1)
		}), "unknown field"},
		{"duplicate key", text(func(s string) string {
			return strings.Replace(s, `"release":"v1.15.0"`, `"release":"v1.14.0","release":"v1.15.0"`, 1)
		}), "canonical"},
		{"case-folded key", text(func(s string) string { return strings.Replace(s, `"release"`, `"Release"`, 1) }), "canonical"},
		{"whitespace", text(func(s string) string { return s + "\n" }), "canonical"},
		{"trailing value", text(func(s string) string { return s + "{}" }), "one JSON object"},
		{"null areas", text(func(s string) string {
			i := strings.Index(s, `"areas":`)
			return s[:i] + `"areas":null}`
		}), "areas"},
		{"wrong kind", edit(func(m *ReplayManifest) { m.Kind = "devicechain.something-else" }), "kind"},
		{"unknown version", edit(func(m *ReplayManifest) { m.Version = 2 }), "version 2"},
		{"missing release", edit(func(m *ReplayManifest) { m.Release = "" }), "release"},
		{"malformed release", edit(func(m *ReplayManifest) { m.Release = "1.15.0" }), "release"},
		{"short commit", edit(func(m *ReplayManifest) { m.Commit = manifestCommit[:39] }), "commit"},
		{"uppercase commit", edit(func(m *ReplayManifest) { m.Commit = strings.ToUpper(manifestCommit) }), "commit"},
		{"missing area", edit(func(m *ReplayManifest) { m.Areas = slices.Delete(m.Areas, 2, 3) }), "missing area"},
		{"unknown area", edit(func(m *ReplayManifest) { m.Areas[0].Area = "a-first-unknown-area" }), "unknown area"},
		{"duplicate area", edit(func(m *ReplayManifest) {
			dup := m.Areas[1]
			dup.Index, dup.Platforms = manifestDigest(100), []ReplayManifestPlatform{{Platform: "linux/amd64", Digest: manifestDigest(101)}}
			m.Areas = slices.Insert(m.Areas, 1, dup)
		}), "duplicate area"},
		{"areas out of order", edit(func(m *ReplayManifest) { m.Areas[0], m.Areas[1] = m.Areas[1], m.Areas[0] }), "order"},
		{"missing level", edit(func(m *ReplayManifest) { em(m).Level = 0 }), "level"},
		{"negative level", edit(func(m *ReplayManifest) { em(m).Level = -3 }), "level"},
		{"missing required level", edit(func(m *ReplayManifest) { em(m).RequiredLevel = 0 }), "requiredLevel"},
		{"level below required", edit(func(m *ReplayManifest) { em(m).Level, em(m).RequiredLevel = 2, 3 }), "below"},
		{"missing index", edit(func(m *ReplayManifest) { em(m).Index = "" }), "index"},
		{"malformed index", edit(func(m *ReplayManifest) { em(m).Index = "sha256:" + strings.Repeat("A", 64) }), "index"},
		{"no platforms", edit(func(m *ReplayManifest) { em(m).Platforms = nil }), "platform"},
		{"malformed platform", edit(func(m *ReplayManifest) { em(m).Platforms[0].Platform = "amd64" }), "platform"},
		{"malformed platform digest", edit(func(m *ReplayManifest) { em(m).Platforms[0].Digest = "sha512:00" }), "digest"},
		{"duplicate platform", edit(func(m *ReplayManifest) { em(m).Platforms[1].Platform = "linux/amd64" }), "order"},
		{"platforms out of order", edit(func(m *ReplayManifest) {
			p := em(m).Platforms
			p[0], p[1] = p[1], p[0]
		}), "order"},
		{"digest repeated within an area", edit(func(m *ReplayManifest) { em(m).Platforms[0].Digest = em(m).Index }), "more than once"},
		{"digest repeated across areas", edit(func(m *ReplayManifest) { m.Areas[0].Index = m.Areas[1].Index }), "more than once"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := ParseReplayManifest(c.raw(t))
			require.ErrorIs(t, err, ErrInvalidReplayManifest)
			require.ErrorContains(t, err, c.want)
		})
	}
}
