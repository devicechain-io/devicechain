// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rolloutfence

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"unicode/utf8"
)

// The replay protocol manifest is what a release says about its own images: for each area that
// takes part in failed-event replay, the image digests the release built and the replay protocol
// level compiled into them, plus the minimum level replay requires of that area. The release
// pipeline publishes it and signs it, and the release maintainer separately approves its exact
// SHA-256; the signatures are checked by dcctl (backend/cli/replaymanifest), never here. This
// file is the document alone: its one encoding, and the refusals that make it unambiguous.
//
// Nothing reads it yet. Replay stays locked off (readingquota.RequireReplayActivation); the
// manifest becomes an activation input in a later slice.
//
// 🔴 THERE IS EXACTLY ONE ACCEPTED ENCODING. The approval names the SHA-256 of the manifest's
// BYTES, so two encodings of "the same" manifest are two different approvals, and a parser that
// accepts both lets a signed document mean something other than what was approved. So the bytes
// must equal the canonical encoding of the struct they decode into: that one rule refuses
// duplicate keys (encoding/json keeps the last), keys differing only in case (encoding/json
// matches them), unknown keys, whitespace, reordered keys and alternative escapes. Areas and
// platforms are in ascending order, so a list cannot be reordered either.

const (
	// ReplayManifestKind names the document.
	ReplayManifestKind = "devicechain.replay-protocol-manifest"
	// ReplayManifestVersion is the only manifest version this build understands. Any other is
	// refused, never read as the nearest one it knows.
	ReplayManifestVersion = 1
	// MaxReplayManifestBytes bounds the document before any parsing.
	MaxReplayManifestBytes = 64 << 10
)

// ErrInvalidReplayManifest is wrapped by every refusal ParseReplayManifest returns.
var ErrInvalidReplayManifest = errors.New("rollout fence: invalid replay protocol manifest")

// The writer areas write events or mutate the device registry: the two sides of the event
// identity cutover. The live publishers publish readings against the shared reading budget.
// Every release builds all of them, so a manifest names every one; which publishers an
// instance actually requires is the preflight's business, not the manifest's.
var (
	replayWriterAreas        = []string{"event-management", "device-management"}
	replayLivePublisherAreas = []string{"event-sources", "sparkplug-ingest", "lwm2m-ingest"}
)

// ReplayWriterAreas returns the areas that write events or mutate the device registry.
func ReplayWriterAreas() []string { return slices.Clone(replayWriterAreas) }

// ReplayLivePublisherAreas returns the areas that publish live readings.
func ReplayLivePublisherAreas() []string { return slices.Clone(replayLivePublisherAreas) }

// ReplayManifestAreas returns every area a replay manifest must name, in canonical order.
func ReplayManifestAreas() []string {
	areas := append(ReplayWriterAreas(), replayLivePublisherAreas...)
	slices.Sort(areas)
	return areas
}

// ReplayManifest is the replay protocol manifest. Field order is the canonical key order.
type ReplayManifest struct {
	Kind    string `json:"kind"`
	Version int    `json:"version"`
	// Release is the release tag the manifest was built for (v1.15.0, v1.15.0-rc.1).
	Release string `json:"release"`
	// Commit is the full commit the release was built from.
	Commit string               `json:"commit"`
	Areas  []ReplayManifestArea `json:"areas"`
}

// ReplayManifestArea is one area's images and protocol levels.
type ReplayManifestArea struct {
	Area string `json:"area"`
	// Level is the replay protocol level compiled into every image listed for the area.
	Level int64 `json:"level"`
	// RequiredLevel is the lowest level replay activation accepts from this area. It is
	// stated, never defaulted.
	RequiredLevel int64 `json:"requiredLevel"`
	// Index is the multi-platform image index digest.
	Index string `json:"index"`
	// Platforms are the per-platform image digests. Both are listed because the registrar
	// derives the level from the digest the container runtime REPORTS for the running
	// container, and runtimes differ in which of the two they report.
	Platforms []ReplayManifestPlatform `json:"platforms"`
}

// ReplayManifestPlatform is one platform image of an area.
type ReplayManifestPlatform struct {
	Platform string `json:"platform"`
	Digest   string `json:"digest"`
}

var (
	releasePattern  = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?$`)
	commitPattern   = regexp.MustCompile(`^[0-9a-f]{40}$`)
	platformPattern = regexp.MustCompile(`^[a-z0-9]+/[a-z0-9]+(/[a-z0-9]+)?$`)
)

// ReleaseTagValid reports whether tag has the release tag grammar a manifest accepts.
func ReleaseTagValid(tag string) bool { return releasePattern.MatchString(tag) }

// ReplayManifestSHA256 is the digest an approval names: SHA-256 over the manifest's exact
// bytes, as "sha256:<64 lowercase hex>".
func ReplayManifestSHA256(raw []byte) string {
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func invalidManifest(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidReplayManifest, fmt.Sprintf(format, args...))
}

// ParseReplayManifest reads a manifest strictly and validates it. It refuses rather than
// repairs: see the canonical-encoding rule above, and Validate.
func ParseReplayManifest(raw []byte) (ReplayManifest, error) {
	if len(raw) > MaxReplayManifestBytes {
		return ReplayManifest{}, invalidManifest("the document is %d bytes; at most %d are accepted", len(raw), MaxReplayManifestBytes)
	}
	if !utf8.Valid(raw) {
		return ReplayManifest{}, invalidManifest("the document is not valid UTF-8")
	}
	var m ReplayManifest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return ReplayManifest{}, invalidManifest("the document is not a JSON object of the manifest schema: %v", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return ReplayManifest{}, invalidManifest("the document must be exactly one JSON object")
	}
	canonical, err := json.Marshal(m)
	if err != nil || !bytes.Equal(canonical, raw) {
		return ReplayManifest{}, invalidManifest("the document differs from its canonical encoding")
	}
	if err := m.Validate(); err != nil {
		return ReplayManifest{}, err
	}
	return m, nil
}

// Validate checks the manifest's content. Every area is required and named once, every level is
// stated, and every digest belongs to exactly one image of one area.
func (m ReplayManifest) Validate() error {
	if m.Kind != ReplayManifestKind {
		return invalidManifest("kind %q is not %q", m.Kind, ReplayManifestKind)
	}
	if m.Version != ReplayManifestVersion {
		return invalidManifest("manifest version %d is not supported by this build (it reads version %d)", m.Version, ReplayManifestVersion)
	}
	if !ReleaseTagValid(m.Release) {
		return invalidManifest("release %q is not a release tag", m.Release)
	}
	if !commitPattern.MatchString(m.Commit) {
		return invalidManifest("commit %q is not a full lowercase commit hash", m.Commit)
	}
	if len(m.Areas) == 0 {
		return invalidManifest("areas: none listed")
	}
	required := ReplayManifestAreas()
	seenArea := make(map[string]bool, len(m.Areas))
	seenDigest := make(map[string]string)
	digest := func(area, field, d string) error {
		if !digestPattern.MatchString(d) {
			return invalidManifest("area %q: %s %q is not a sha256 digest", area, field, d)
		}
		if owner, ok := seenDigest[d]; ok {
			return invalidManifest("digest %s is listed more than once (areas %q and %q)", d, owner, area)
		}
		seenDigest[d] = area
		return nil
	}
	for i, a := range m.Areas {
		if !slices.Contains(required, a.Area) {
			return invalidManifest("unknown area %q", a.Area)
		}
		if seenArea[a.Area] {
			return invalidManifest("duplicate area %q", a.Area)
		}
		seenArea[a.Area] = true
		if i > 0 && m.Areas[i-1].Area >= a.Area {
			return invalidManifest("areas are not in ascending order at %q", a.Area)
		}
		if a.Level <= 0 {
			return invalidManifest("area %q: level %d is not a protocol level", a.Area, a.Level)
		}
		if a.RequiredLevel <= 0 {
			return invalidManifest("area %q: requiredLevel %d is not a protocol level", a.Area, a.RequiredLevel)
		}
		if a.Level < a.RequiredLevel {
			return invalidManifest("area %q: level %d is below its requiredLevel %d", a.Area, a.Level, a.RequiredLevel)
		}
		if err := digest(a.Area, "index", a.Index); err != nil {
			return err
		}
		if len(a.Platforms) == 0 {
			return invalidManifest("area %q: no platform images", a.Area)
		}
		for j, p := range a.Platforms {
			if !platformPattern.MatchString(p.Platform) {
				return invalidManifest("area %q: platform %q is not os/arch", a.Area, p.Platform)
			}
			if j > 0 && a.Platforms[j-1].Platform >= p.Platform {
				return invalidManifest("area %q: platforms are not in ascending order at %q", a.Area, p.Platform)
			}
			if err := digest(a.Area, "platform "+p.Platform+" digest", p.Digest); err != nil {
				return err
			}
		}
	}
	for _, area := range required {
		if !seenArea[area] {
			return invalidManifest("missing area %q", area)
		}
	}
	return nil
}

// Approved is the manifest as the registrar and the replay preflight read it: area, then any
// digest of the area's images, to the level compiled into it. Call it only on a manifest
// ParseReplayManifest returned.
func (m ReplayManifest) Approved() Manifest {
	out := make(Manifest, len(m.Areas))
	for _, a := range m.Areas {
		images := map[string]int64{a.Index: a.Level}
		for _, p := range a.Platforms {
			images[p.Digest] = a.Level
		}
		out[a.Area] = images
	}
	return out
}

// RequiredLevels is the lowest replay protocol level each area must advertise.
func (m ReplayManifest) RequiredLevels() map[string]int64 {
	out := make(map[string]int64, len(m.Areas))
	for _, a := range m.Areas {
		out[a.Area] = a.RequiredLevel
	}
	return out
}
