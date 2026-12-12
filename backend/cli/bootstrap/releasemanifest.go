// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"errors"
	"fmt"
	"strings"

	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dcctl/releasemanifest"
)

// DefaultReleaseManifest is the stamped release manifest (backend/cli/releasemanifest): every
// image and the chart the release that built this dcctl pushed, each by digest. goreleaser
// stamps it from DC_RELEASE_MANIFEST, which release.yml's cli job generates from the push
// jobs' own digest records and the guard job's sign matrix, and the job refuses a binary whose
// `dcctl version` does not report its digest. Empty in every other build.
var DefaultReleaseManifest = ""

// StampedReleaseManifest decodes DefaultReleaseManifest, refusing one that is not the record of
// DefaultImageVersion. A build with none answers releasemanifest.ErrNotStamped: a caller that
// needs digests (the executor release allowlist) must fail there, never fall back to tags.
func StampedReleaseManifest() (releasemanifest.Manifest, error) {
	return releasemanifest.Decode(DefaultReleaseManifest, DefaultImageVersion)
}

func releaseImageArtifacts(m releasemanifest.Manifest) map[string]releasemanifest.Artifact {
	images := make(map[string]releasemanifest.Artifact)
	for _, artifact := range m.Images() {
		images[artifact.Name] = artifact
	}
	return images
}

// releaseIndexImages uses the stamped record only for the registry and release it describes.
// Older release records and explicitly selected builds, registries, and tags keep their
// existing image resolution.
func releaseIndexImages(registry, version string, build bool) (map[string]releasemanifest.Artifact, error) {
	tag, _, hasDigest := strings.Cut(version, "@")
	if hasDigest && isPublishedRegistry(registry) && bareSemver.MatchString(tag) {
		tag = "v" + tag
	}
	if build || tag != DefaultImageVersion {
		return nil, nil
	}
	m, err := StampedReleaseManifest()
	if errors.Is(err, releasemanifest.ErrNotStamped) && (!isPublishedRegistry(registry) || IsUnpublishedImageVersion(tag)) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("resolving release image indexes: %w", err)
	}
	if m.Schema != releasemanifest.IndexSchema {
		return nil, nil
	}
	if normalizeRegistry(m.Registry) != normalizeRegistry(registry) {
		if isPublishedRegistry(registry) {
			return nil, fmt.Errorf("release %s has no image indexes for the published registry", tag)
		}
		return nil, nil
	}
	if hasDigest {
		return nil, fmt.Errorf("release %s requires a multi-platform index digest for each image; use --version %s to select the approved pins", tag, tag)
	}
	return releaseImageArtifacts(m), nil
}

func requireReleaseIndex(images map[string]releasemanifest.Artifact, name string) (releasemanifest.Artifact, error) {
	artifact, ok := images[name]
	if !ok {
		return releasemanifest.Artifact{}, fmt.Errorf("the release manifest is missing the required multi-platform index digest for image %q", name)
	}
	return artifact, nil
}

// ResolveInstanceImagePins settles the required release image pins before an instance apply.
// A profile-only run resolves the same area set here that the chart will deploy.
func (st *State) ResolveInstanceImagePins() error {
	images, err := releaseIndexImages(st.ImageRegistry, st.ImageVersion, st.BuildImages)
	if err != nil {
		return err
	}
	if images == nil {
		st.releaseImagePins = nil
		return nil
	}
	areas := st.EnabledAreas
	if len(areas) == 0 {
		areas, err = functionalarea.ResolveProfileAreas(st.Profile, nil)
		if err != nil {
			return err
		}
	}
	required := append([]string{brokerImageName, brokerAdminImageName, "frontend"}, areas...)
	pins := make(map[string]releasemanifest.Artifact, len(required))
	for _, name := range required {
		artifact, err := requireReleaseIndex(images, name)
		if err != nil {
			return err
		}
		pins[name] = artifact
	}
	st.releaseImagePins = pins
	return nil
}

func pinnedImageRef(registry, version string, artifact releasemanifest.Artifact) string {
	return registry + "/" + artifact.Repository + ":" + version + "@" + artifact.Digest
}

// Match only the registry by identity. The repository, tag and digest must be exact.
func matchesIndexRef(image, registry, suffix string) bool {
	prefix, ok := strings.CutSuffix(image, "/"+suffix)
	return ok && normalizeRegistry(prefix) == normalizeRegistry(registry)
}

// The declaration records a version but no digests. A flagless upgrade can keep
// a release older than this binary, whose indexes we cannot reconstruct from tags.
func hasReleaseImagePins(previous map[string]interface{}) bool {
	pinned := func(v interface{}) bool {
		ref, _ := v.(string)
		return strings.Contains(ref, "@sha256:")
	}
	if pinned(valueAt2(previous, "frontend", "image", "tag")) || pinned(valueAt2(previous, "brokerAdmin", "image")) {
		return true
	}
	for _, area := range asMap(previous["functionalAreas"]) {
		if pinned(asMap(area)["image"]) {
			return true
		}
	}
	return false
}
