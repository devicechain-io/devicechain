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
		st.releaseImagePins, st.releaseCatalogue = nil, ""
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
	catalogue, err := claimReadinessCatalogue(st.ImageRegistry, pins)
	if err != nil {
		return err
	}
	st.releaseImagePins, st.releaseCatalogue = pins, catalogue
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

// errDiscardedReleasePins is the refusal an upgrade gets when it has no index pins of its own
// for a release whose deployed images are pinned to another one.
func errDiscardedReleasePins(version string) error {
	return fmt.Errorf("refusing to replace pinned images with tags for %s: use the dcctl for that release or specify --version with the intended target release", version)
}

// releasePinsVersion names the one release every digest pin in vals carries, from the published
// registry. ok is false when vals hold no pin, when two pins disagree, or when a pin is from
// another registry: none of those is a record this run can carry.
func releasePinsVersion(vals map[string]interface{}, registry string) (version string, ok bool) {
	consistent := true
	note := func(ref string, frontendTag bool) {
		if !strings.Contains(ref, "@sha256:") {
			return
		}
		ref, _, _ = strings.Cut(ref, "@")
		tag := ref
		if !frontendTag {
			slash := strings.LastIndex(ref, "/")
			colon := strings.LastIndex(ref, ":")
			if slash < 0 || colon < slash || normalizeRegistry(ref[:slash]) == "" ||
				!strings.HasPrefix(normalizeRegistry(ref[:slash])+"/", normalizeRegistry(registry)+"/") {
				consistent = false
				return
			}
			tag = ref[colon+1:]
		}
		switch {
		case tag == "":
			consistent = false
		case version == "":
			version = tag
		case version != tag:
			consistent = false
		}
	}
	if tag, _ := valueAt2(vals, "frontend", "image", "tag").(string); strings.Contains(tag, "@sha256:") {
		repository, _ := valueAt2(vals, "frontend", "image", "repository").(string)
		slash := strings.LastIndex(repository, "/")
		if slash < 0 || normalizeRegistry(repository[:slash]) != normalizeRegistry(registry) {
			consistent = false
		}
		note(tag, true)
	}
	if ref, _ := valueAt2(vals, "brokerAdmin", "image").(string); ref != "" {
		note(ref, false)
	}
	for _, area := range asMap(vals["functionalAreas"]) {
		if ref, _ := asMap(area)["image"].(string); ref != "" {
			note(ref, false)
		}
	}
	return version, consistent && version != ""
}

// carriedPinSource decides what a run with no index pins of its own does with the digest pins
// its Helm release already holds, in the latest revision or in the last DEPLOYED one (a failed
// tag-only revision on top of a pinned deployment must not hide the pins Helm still runs).
//
// A pin set for exactly the release this run applies is carried: it is a same-release repair,
// and the digests are the ones the release's own dcctl validated when it wrote them. A pin set
// for any other release is refused, because tags would replace it. nil means nothing to carry.
func carriedPinSource(st *State, latest, deployed map[string]interface{}) (map[string]interface{}, error) {
	if st.BuildImages || !isPublishedRegistry(st.ImageRegistry) || len(st.releaseImagePins) != 0 {
		return nil, nil
	}
	var source map[string]interface{}
	for _, vals := range []map[string]interface{}{latest, deployed} {
		if !hasReleaseImagePins(vals) {
			continue
		}
		if version, ok := releasePinsVersion(vals, st.ImageRegistry); !ok || version != st.ImageVersion {
			return nil, errDiscardedReleasePins(st.ImageVersion)
		}
		if source == nil {
			source = vals
		}
	}
	return source, nil
}

// carryReleaseImagePins writes source's digest pins over the tag-based images vals would
// otherwise deploy: the console, the broker admin and each area (with the index record the
// release wrote beside it, when there is one). The broker is OpenTofu's: see precheckBrokerPin.
func carryReleaseImagePins(vals, source map[string]interface{}) {
	if source == nil {
		return
	}
	if image := asMap(valueAt2(source, "frontend", "image")); image != nil {
		if tag, _ := image["tag"].(string); strings.Contains(tag, "@sha256:") {
			// Merged, not assigned: the console's replicas and resources (an overlay's, or
			// the HA preset's) sit beside the image in the same block.
			mergeOverlay(vals, map[string]interface{}{"frontend": map[string]interface{}{"image": map[string]interface{}{
				"repository": image["repository"],
				"tag":        tag,
			}}})
		}
	}
	if ref, _ := valueAt2(source, "brokerAdmin", "image").(string); strings.Contains(ref, "@sha256:") {
		mergeOverlay(vals, map[string]interface{}{"brokerAdmin": map[string]interface{}{"image": ref}})
	}
	for name, area := range asMap(source["functionalAreas"]) {
		ref, _ := asMap(area)["image"].(string)
		if !strings.Contains(ref, "@sha256:") {
			continue
		}
		block := map[string]interface{}{"image": ref}
		if index, _ := asMap(area)["imageIndex"].(string); index != "" {
			block["imageIndex"] = index
		}
		mergeFunctionalArea(vals, name, block)
	}
}
