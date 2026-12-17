// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"fmt"

	"github.com/devicechain-io/dc-k8s/imageindex"
	"github.com/devicechain-io/dc-microservice/releasecatalogue"
	"github.com/devicechain-io/dcctl/releasemanifest"
)

// claimReadinessReleaseValue is the chart value the writer census catalogue travels in. It is
// not operator-tunable (refuseOverlayKey refuses it like every other dcctl-owned value), so
// the only catalogue an instance installed by dcctl can carry is the one derived below.
var claimReadinessReleaseValue = []string{"claimReadinessCensus", "release"}

// claimReadinessCatalogue derives the writer census's release catalogue from the stamped
// manifest this run's release image pins came from. It answers "" exactly when there are no
// pins: an explicit build, registry or tag, a flagless upgrade that carries an older release's
// pins, and a development build all deploy images no stamped record describes, and the census
// must then clear no pod by digest. With pins, a manifest that does not yield a catalogue is an
// error, never an empty answer: the run is deploying the release the catalogue would describe.
func claimReadinessCatalogue(registry string, pins map[string]releasemanifest.Artifact) (string, error) {
	if pins == nil {
		return "", nil
	}
	m, err := StampedReleaseManifest()
	if err != nil {
		return "", fmt.Errorf("deriving the claim readiness release catalogue: %w", err)
	}
	raw, err := releaseCatalogueFor(m, registry)
	if err != nil {
		return "", fmt.Errorf("deriving the claim readiness release catalogue: %w", err)
	}
	return string(raw), nil
}

// releaseCatalogueFor binds every image of a validated index manifest to the manifest's
// release and digest, in the catalogue's canonical encoding. Each image's children come from
// the image index bytes the manifest carries, re-validated against the image's digest here, so
// no child is accepted that the pushed index does not name.
func releaseCatalogueFor(m releasemanifest.Manifest, registry string) ([]byte, error) {
	if m.Schema != releasemanifest.IndexSchema {
		return nil, fmt.Errorf("release %s's manifest is schema %d, which carries no image indexes", m.Release, m.Schema)
	}
	digest, err := releasemanifest.Digest(m)
	if err != nil {
		return nil, err
	}
	catalogue := releasecatalogue.Catalogue{
		Schema: releasecatalogue.Schema, Release: m.Release, ManifestDigest: digest, Registry: registry,
	}
	for _, artifact := range m.Images() {
		children, err := imageindex.ValidateRelease(artifact.Index, artifact.Digest)
		if err != nil {
			return nil, fmt.Errorf("image %q: %w", artifact.Name, err)
		}
		image := releasecatalogue.Image{Name: artifact.Name, Repository: artifact.Repository, Digest: artifact.Digest}
		for _, child := range children {
			image.Children = append(image.Children, releasecatalogue.Child{Platform: child.Platform, Digest: child.Digest})
		}
		catalogue.Images = append(catalogue.Images, image)
	}
	return releasecatalogue.Encode(catalogue)
}
