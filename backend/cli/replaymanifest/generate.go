// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package replaymanifest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/devicechain-io/dc-microservice/rolloutfence"
)

// The release assets a release publishes for failed-event replay. release.yml uploads the
// manifest and its publication bundle; replay-manifest-approval.yml uploads the approval
// bundle. dcctl fetches all three by these names.
const (
	ManifestAsset    = "replay-manifest.json"
	PublicationAsset = "replay-manifest.json.sigstore.json"
	ApprovalAsset    = "replay-manifest-approval.sigstore.json"
	// ApprovalEnvironment is the GitHub environment that gates the approval job. Its required
	// reviewer is the release maintainer; the environment is repository configuration, not
	// something this repository's files can create.
	ApprovalEnvironment = "replay-manifest-approval"
	// MaxIndexBytes bounds an image index before it is parsed.
	MaxIndexBytes = 1 << 20
)

// The media types an image index and its platform images may carry: OCI and Docker's
// equivalents. Anything else (an attestation manifest, an artifact) is refused rather than
// skipped, so an index the generator does not understand cannot lose an image.
var (
	indexMediaTypes    = []string{"application/vnd.oci.image.index.v1+json", "application/vnd.docker.distribution.manifest.list.v2+json"}
	manifestMediaTypes = []string{"application/vnd.oci.image.manifest.v1+json", "application/vnd.docker.distribution.manifest.v2+json"}
	sha256Pattern      = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	osArchPattern      = regexp.MustCompile(`^[a-z0-9]+/[a-z0-9]+$`)
)

// AreaImage is one area's image as the release pushed it.
type AreaImage struct {
	// Reference is what the release's images job recorded: <registry>/<area>@sha256:<index>.
	Reference string
	// Index is the image index's exact bytes, read back from the registry by that digest. Its
	// SHA-256 must be the reference's digest, so the platform images come from the index that
	// was pushed and nowhere else.
	Index []byte
}

// GenerateInput is everything a replay manifest is made from.
type GenerateInput struct {
	Release string
	Commit  string
	// Registry is the repository prefix every area's image is pushed under.
	Registry string
	// Platforms are the os/arch pairs the release builds; every index must carry exactly these,
	// each once.
	Platforms []string
	// Images holds every manifest area's image, by area.
	Images map[string]AreaImage
	// Levels are the protocol levels the release's source tree builds
	// (rolloutfence.ReplayLevels at the release commit).
	Levels map[string]rolloutfence.ReplayLevel
}

// Generate builds the replay manifest a release publishes, in its one canonical encoding. It
// refuses anything it would otherwise have to guess: a missing or extra area, a missing level,
// a reference to another repository, an index that is not the one the digest names, and a
// platform the release does not build or one it builds but the index lacks.
func Generate(in GenerateInput) ([]byte, error) {
	areas := rolloutfence.ReplayManifestAreas()
	if got := slices.Sorted(maps.Keys(in.Images)); !slices.Equal(got, areas) {
		return nil, refused("images are given for areas %v; a manifest names exactly %v", got, areas)
	}
	if got := slices.Sorted(maps.Keys(in.Levels)); !slices.Equal(got, areas) {
		return nil, refused("protocol levels are given for areas %v; a manifest names exactly %v", got, areas)
	}
	platforms, err := platformSet(in.Platforms)
	if err != nil {
		return nil, err
	}
	if in.Registry == "" || strings.HasSuffix(in.Registry, "/") || strings.ContainsAny(in.Registry, "@ \t\r\n") {
		return nil, refused("registry %q is not a repository prefix", in.Registry)
	}
	m := rolloutfence.ReplayManifest{
		Kind: rolloutfence.ReplayManifestKind, Version: rolloutfence.ReplayManifestVersion,
		Release: in.Release, Commit: in.Commit,
	}
	for _, area := range areas {
		img := in.Images[area]
		repo, index, ok := strings.Cut(img.Reference, "@")
		if !ok || repo != in.Registry+"/"+area || !sha256Pattern.MatchString(index) {
			return nil, refused("area %q: reference %q is not %s/%s@sha256:<64 hex>", area, img.Reference, in.Registry, area)
		}
		if got := rolloutfence.ReplayManifestSHA256(img.Index); got != index {
			return nil, refused("area %q: the index read back is %s, not the pushed %s", area, got, index)
		}
		images, err := platformImages(area, img.Index, platforms)
		if err != nil {
			return nil, err
		}
		level := in.Levels[area]
		m.Areas = append(m.Areas, rolloutfence.ReplayManifestArea{
			Area: area, Level: level.Level, RequiredLevel: level.Required, Index: index, Platforms: images,
		})
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return nil, refused("encode: %v", err)
	}
	// The generator writes only what the verifier reads: anything ParseReplayManifest would
	// refuse (a zero level, a duplicated digest, a malformed tag or commit) fails here, at the
	// release, rather than at an operator's activation.
	if _, err := rolloutfence.ParseReplayManifest(raw); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRefused, err)
	}
	return raw, nil
}

func platformSet(platforms []string) (map[string]bool, error) {
	if len(platforms) == 0 {
		return nil, refused("no platforms given")
	}
	set := make(map[string]bool, len(platforms))
	for _, p := range platforms {
		if !osArchPattern.MatchString(p) {
			return nil, refused("platform %q is not os/arch", p)
		}
		if set[p] {
			return nil, refused("platform %q is given twice", p)
		}
		set[p] = true
	}
	return set, nil
}

type imageIndex struct {
	SchemaVersion int             `json:"schemaVersion"`
	MediaType     string          `json:"mediaType"`
	Manifests     []indexManifest `json:"manifests"`
}

type indexManifest struct {
	MediaType string         `json:"mediaType"`
	Digest    string         `json:"digest"`
	Platform  *indexPlatform `json:"platform"`
}

type indexPlatform struct {
	OS           string `json:"os"`
	Architecture string `json:"architecture"`
	Variant      string `json:"variant"`
}

// platformImages reads an image index and returns its platform images in ascending order.
// The platform is recorded as the index states it (os/arch, or os/arch/variant where the
// index names a variant), so the manifest says what the registry says.
func platformImages(area string, raw []byte, want map[string]bool) ([]rolloutfence.ReplayManifestPlatform, error) {
	if len(raw) > MaxIndexBytes {
		return nil, refused("area %q: the index is %d bytes; at most %d are accepted", area, len(raw), MaxIndexBytes)
	}
	var idx imageIndex
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&idx); err != nil {
		return nil, refused("area %q: the index is not JSON: %v", area, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, refused("area %q: the index must be exactly one JSON object", area)
	}
	if idx.SchemaVersion != 2 || (idx.MediaType != "" && !slices.Contains(indexMediaTypes, idx.MediaType)) {
		return nil, refused("area %q: not a multi-platform image index (schemaVersion %d, mediaType %q)", area, idx.SchemaVersion, idx.MediaType)
	}
	seen := make(map[string]bool, len(want))
	var out []rolloutfence.ReplayManifestPlatform
	for _, e := range idx.Manifests {
		if !slices.Contains(manifestMediaTypes, e.MediaType) {
			return nil, refused("area %q: index entry %s has media type %q, not an image manifest", area, e.Digest, e.MediaType)
		}
		if !sha256Pattern.MatchString(e.Digest) {
			return nil, refused("area %q: index entry digest %q is not a sha256 digest", area, e.Digest)
		}
		if e.Platform == nil {
			return nil, refused("area %q: index entry %s names no platform", area, e.Digest)
		}
		osArch := e.Platform.OS + "/" + e.Platform.Architecture
		if !want[osArch] {
			return nil, refused("area %q: index entry %s is for %s, which the release does not build", area, e.Digest, osArch)
		}
		if seen[osArch] {
			return nil, refused("area %q: the index carries %s twice", area, osArch)
		}
		seen[osArch] = true
		platform := osArch
		if e.Platform.Variant != "" {
			platform += "/" + e.Platform.Variant
		}
		out = append(out, rolloutfence.ReplayManifestPlatform{Platform: platform, Digest: e.Digest})
	}
	for p := range want {
		if !seen[p] {
			return nil, refused("area %q: the index has no %s image", area, p)
		}
	}
	slices.SortFunc(out, func(a, b rolloutfence.ReplayManifestPlatform) int { return strings.Compare(a.Platform, b.Platform) })
	return out, nil
}
