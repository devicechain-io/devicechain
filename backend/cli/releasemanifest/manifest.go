// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package releasemanifest is the record of what one DeviceChain release published to the
// registry: every image and Helm chart, each by the digest its push reported. The release
// workflow generates it from the pushes' own records and goreleaser stamps it into dcctl, so a
// released dcctl can name its release's artifacts by digest, never by a tag that can be pushed
// again. A build outside the release carries none, and asking it for one is an error
// (ErrNotStamped), never an empty manifest that reads as "this release published nothing".
//
// The stamped form is base64url (unpadded) of the canonical JSON, so it passes through an
// ldflags -X value with nothing to quote. Canonical means: validated, artifacts sorted by name,
// encoded by encoding/json from the struct below. Digest is the SHA-256 of those JSON bytes.
package releasemanifest

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/devicechain-io/dc-k8s/imageindex"
)

const (
	// Schema is the original digest-only manifest format.
	Schema = 1
	// IndexSchema requires the exact image index bytes for every image.
	IndexSchema = 2
)

// MaxReleaseLength bounds a release name, as the executor's API fields do (the release guard
// in release.yml refuses a longer tag before anything is pushed).
const MaxReleaseLength = 64

// MaxNameLength and MaxImages bound an artifact name and the image count as an approval on the
// executor's enrollment does, so a manifest the approval could not hold is refused when it is
// made, not when it is approved.
const (
	MaxNameLength = 63
	MaxImages     = 64
)

// Artifact kinds.
const (
	KindImage = "image"
	KindChart = "chart"
)

const (
	instanceChartName = "chart"
	fleetChartName    = "fleet-chart"
	instanceChartRepo = "charts/devicechain"
	fleetChartRepo    = "charts/devicechain-fleet"
)

// Artifact is one thing the release pushed. Name is what the release's signing matrix calls
// it (the digest record's artifact name); Repository is its path under the registry.
type Artifact struct {
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	Repository string `json:"repository"`
	Digest     string `json:"digest"`
	// Index is the exact registry response named by Digest in an IndexSchema image.
	// JSON encodes these bytes as base64 to preserve the original hash and child descriptors.
	Index []byte `json:"index,omitempty"`
}

// Manifest is one release's published artifacts.
type Manifest struct {
	Schema    int        `json:"schema"`
	Release   string     `json:"release"`
	Registry  string     `json:"registry"`
	Artifacts []Artifact `json:"artifacts"`
}

// ErrNotStamped is what a build that was not made by the release workflow answers when asked
// for its manifest.
var ErrNotStamped = errors.New("this dcctl carries no release manifest (not a release build)")

// ErrNoFleetChart means the release manifest has no fleet chart.
var ErrNoFleetChart = errors.New("release manifest has no fleet chart")

var (
	digestRE = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	// releaseRE is the release workflow's own tag rule (release.yml, the guard job's "Validate tag
	// is strict semver" step), so a tag the guard lets through can never fail here, after its
	// images and chart are already pushed.
	releaseRE = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`)
	nameRE    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
	pathRE    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(/[a-z0-9]([a-z0-9-]*[a-z0-9])?)*$`)
	hostRE    = regexp.MustCompile(`^[a-z0-9.-]+(:[0-9]+)?(/[a-z0-9]([a-z0-9._-]*[a-z0-9])?)*$`)
)

// Validate checks the release record, including the bytes named by each IndexSchema image
// digest. Schema 1 records carry only artifact digests.
func (m Manifest) Validate() error {
	if m.Schema != Schema && m.Schema != IndexSchema {
		return fmt.Errorf("manifest schema %d, this build reads %d and %d", m.Schema, Schema, IndexSchema)
	}
	if !releaseRE.MatchString(m.Release) || len(m.Release) > MaxReleaseLength {
		return fmt.Errorf("manifest release %q is not vX.Y.Z[-prerelease]", m.Release)
	}
	if !hostRE.MatchString(m.Registry) {
		return fmt.Errorf("manifest registry %q is not a registry path", m.Registry)
	}
	images := 0
	var charts []Artifact
	for i, a := range m.Artifacts {
		if !nameRE.MatchString(a.Name) || len(a.Name) > MaxNameLength {
			return fmt.Errorf("artifact %d: name %q is not a lowercase artifact name", i, a.Name)
		}
		if i > 0 && m.Artifacts[i-1].Name >= a.Name {
			return fmt.Errorf("artifact %q: artifacts must be unique and sorted by name", a.Name)
		}
		switch a.Kind {
		case KindImage:
			images++
		case KindChart:
			charts = append(charts, a)
		default:
			return fmt.Errorf("artifact %q: kind %q is neither %q nor %q", a.Name, a.Kind, KindImage, KindChart)
		}
		if !pathRE.MatchString(a.Repository) {
			return fmt.Errorf("artifact %q: repository %q is not a path under the registry", a.Name, a.Repository)
		}
		if !digestRE.MatchString(a.Digest) {
			return fmt.Errorf("artifact %q: digest %q is not sha256:<64 hex>", a.Name, a.Digest)
		}
		if m.Schema == IndexSchema && a.Kind == KindImage {
			if _, err := imageindex.ValidateRelease(a.Index, a.Digest); err != nil {
				return fmt.Errorf("artifact %q: %w", a.Name, err)
			}
		} else if a.Index != nil {
			return fmt.Errorf("artifact %q: index bytes are only allowed for schema %d images", a.Name, IndexSchema)
		}
	}
	if images == 0 {
		return errors.New("manifest names no image")
	}
	if images > MaxImages {
		return fmt.Errorf("manifest names %d images, more than the %d an approval holds", images, MaxImages)
	}
	return validateCharts(charts)
}

func validateCharts(charts []Artifact) error {
	switch len(charts) {
	case 0:
		return errors.New("manifest names 0 charts, want an instance chart")
	case 1:
		// Legacy releases did not prescribe a chart name or repository.
		a := charts[0]
		if a.Name == fleetChartName {
			return fmt.Errorf("artifact %q: fleet chart requires the instance chart", a.Name)
		}
		// The fleet repository is reserved whatever the name: a lone chart is returned by
		// Chart() as the instance chart, and its digest goes into the executor approval.
		if a.Repository == fleetChartRepo {
			return fmt.Errorf("artifact %q: a lone chart cannot use the fleet chart repository %q", a.Name, a.Repository)
		}
		return nil
	}
	// Names are already unique, so only this exact pair can pass.
	for _, a := range charts {
		switch a.Name {
		case instanceChartName:
			if a.Repository != instanceChartRepo {
				return fmt.Errorf("artifact %q: repository %q, want %q", a.Name, a.Repository, instanceChartRepo)
			}
		case fleetChartName:
			if a.Repository != fleetChartRepo {
				return fmt.Errorf("artifact %q: repository %q, want %q", a.Name, a.Repository, fleetChartRepo)
			}
		default:
			return fmt.Errorf("artifact %q: unexpected chart alongside another chart", a.Name)
		}
	}
	return nil
}

// Chart returns the instance chart of a validated manifest, including legacy
// releases whose sole chart had a different name.
func (m Manifest) Chart() Artifact {
	var legacy Artifact
	for _, a := range m.Artifacts {
		if a.Kind != KindChart {
			continue
		}
		if a.Name == instanceChartName {
			return a
		}
		if a.Name != fleetChartName {
			legacy = a
		}
	}
	return legacy
}

// FleetChart returns the fleet chart or ErrNoFleetChart for a release without one.
func (m Manifest) FleetChart() (Artifact, error) {
	for _, a := range m.Artifacts {
		if a.Kind == KindChart && a.Name == fleetChartName {
			return a, nil
		}
	}
	return Artifact{}, ErrNoFleetChart
}

// Images are the manifest's images, in name order.
func (m Manifest) Images() []Artifact {
	var out []Artifact
	for _, a := range m.Artifacts {
		if a.Kind == KindImage {
			out = append(out, a)
		}
	}
	return out
}

// IndexChild returns the manifest digest for an OS and architecture in this image index.
// The release index admits only one child per OS and architecture, including variants.
func (a Artifact) IndexChild(platform string) (string, error) {
	images, err := imageindex.ValidateRelease(a.Index, a.Digest)
	if err != nil {
		return "", err
	}
	for _, image := range images {
		if image.Platform == platform || strings.HasPrefix(image.Platform, platform+"/") {
			return image.Digest, nil
		}
	}
	return "", fmt.Errorf("index %s has no child for node platform %q", a.Digest, platform)
}

func (m Manifest) sortAndValidate() error {
	slices.SortFunc(m.Artifacts, func(a, b Artifact) int { return strings.Compare(a.Name, b.Name) })
	return m.Validate()
}

// canonical sorts, validates and encodes. The sort is on a copy: the caller's slice is not
// reordered behind its back.
func canonical(m Manifest) ([]byte, error) {
	m.Artifacts = slices.Clone(m.Artifacts)
	if err := m.sortAndValidate(); err != nil {
		return nil, err
	}
	return json.Marshal(m)
}

// Encode returns the stamped form of m.
func Encode(m Manifest) (string, error) {
	b, err := canonical(m)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// Digest is "sha256:" + hex SHA-256 of m's canonical JSON.
func Digest(m Manifest) (string, error) {
	b, err := canonical(m)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// Decode reads a stamped manifest and refuses it unless it is canonical, valid and the record
// of wantRelease: a dcctl stamped with another release's manifest would vouch for artifacts its
// own release did not publish. An empty stamp is ErrNotStamped.
func Decode(stamped, wantRelease string) (Manifest, error) {
	if strings.TrimSpace(stamped) == "" {
		return Manifest{}, ErrNotStamped
	}
	raw, err := base64.RawURLEncoding.DecodeString(stamped)
	if err != nil {
		return Manifest{}, fmt.Errorf("release manifest is not base64url: %w", err)
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return Manifest{}, fmt.Errorf("release manifest is not a manifest: %w", err)
	}
	// The stamp must be character-for-character the canonical encoding of what it decodes to.
	// That one comparison refuses unknown fields, trailing data, reordering, and another base64
	// spelling of the same bytes (unpadded base64 decodes a last character whose unused bits
	// differ to the same bytes), so the digest computed from the decoded value is the stamp's.
	want, err := Encode(m)
	if err != nil {
		return Manifest{}, err
	}
	if want != stamped {
		return Manifest{}, errors.New("release manifest is not in canonical form")
	}
	if m.Release != wantRelease {
		return Manifest{}, fmt.Errorf("release manifest is for %s, but this dcctl is %s", m.Release, wantRelease)
	}
	return m, nil
}
