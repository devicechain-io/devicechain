// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"testing"

	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dc-k8s/imageindex"
	"github.com/devicechain-io/dc-microservice/releasecatalogue"
	"github.com/devicechain-io/dcctl/releasemanifest"
	"github.com/stretchr/testify/require"
)

// The catalogue is the stamped record's images, each bound to the record's release and
// digest with exactly the children its own pushed index names, and nothing else.
func TestClaimReadinessCatalogueIsTheStampedRecord(t *testing.T) {
	const version = "v2.0.0"
	areas, err := functionalarea.ResolveProfileAreas("default", nil)
	require.NoError(t, err)
	m := pinTestManifest(version, append([]string{brokerImageName, brokerAdminImageName, "frontend", "spare"}, areas...)...)
	stampPinTestManifest(t, m)
	pins, err := releaseIndexImages(DefaultImageRegistry, version, false)
	require.NoError(t, err)
	require.NotNil(t, pins)
	require.Contains(t, pins, "spare", "the fixture must name an image no workload uses")

	raw, err := claimReadinessCatalogue(DefaultImageRegistry, pins)
	require.NoError(t, err)
	again, err := claimReadinessCatalogue(DefaultImageRegistry, pins)
	require.NoError(t, err)
	require.Equal(t, raw, again, "the catalogue is not deterministic")

	catalogue, err := releasecatalogue.Decode([]byte(raw))
	require.NoError(t, err, "dcctl wrote a catalogue the census cannot read")
	manifestDigest, err := releasemanifest.Digest(m)
	require.NoError(t, err)
	require.Equal(t, version, catalogue.Release)
	require.Equal(t, manifestDigest, catalogue.ManifestDigest)
	require.Equal(t, DefaultImageRegistry, catalogue.Registry)

	// Functional-area images only: the console, the broker, its admin and an image no area
	// names are never in it, so a pod running one of them is never cleared by digest.
	artifacts := releaseImageArtifacts(m)
	for name := range artifacts {
		if !functionalarea.Known(functionalarea.FunctionalArea(name)) {
			delete(artifacts, name)
		}
	}
	require.Len(t, artifacts, len(areas))
	require.Len(t, catalogue.Images, len(artifacts))
	for _, image := range catalogue.Images {
		artifact, ok := artifacts[image.Name]
		require.True(t, ok, "catalogue names %s, which the record does not", image.Name)
		require.Equal(t, artifact.Repository, image.Repository)
		require.Equal(t, artifact.Digest, image.Digest)
		children, err := imageindex.ValidateRelease(artifact.Index, artifact.Digest)
		require.NoError(t, err)
		require.Len(t, image.Children, len(children))
		for i, child := range children {
			require.Equal(t, releasecatalogue.Child{Platform: child.Platform, Digest: child.Digest}, image.Children[i])
		}
	}

	// The chart value carries exactly these bytes.
	st := &State{Instance: "acme", Profile: "default", ImageRegistry: DefaultImageRegistry, ImageVersion: version}
	require.NoError(t, st.ResolveInstanceImagePins())
	require.Equal(t, raw, st.releaseCatalogue)
	value, ok := lookupPath(helmValues(st), claimReadinessReleaseValue)
	require.True(t, ok, "the catalogue is not in the chart values")
	require.Equal(t, raw, value)
}

// Every spelling of the published registry that dcctl accepts as the published one yields a
// catalogue, recorded in the normalized form the census compares.
func TestClaimReadinessCatalogueNormalizesThePublishedRegistry(t *testing.T) {
	const version = "v2.0.0"
	stampPinTestManifest(t, pinTestManifest(version, "user-management", "device-management", "frontend"))
	for _, registry := range []string{DefaultImageRegistry, "https://GHCR.io/devicechain-io/", "ghcr.io:443/devicechain-io"} {
		pins, err := releaseIndexImages(registry, version, false)
		require.NoError(t, err, registry)
		require.NotNil(t, pins, registry)
		raw, err := claimReadinessCatalogue(registry, pins)
		require.NoError(t, err, registry)
		catalogue, err := releasecatalogue.Decode([]byte(raw))
		require.NoError(t, err, registry)
		require.Equal(t, DefaultImageRegistry, catalogue.Registry, registry)
	}
}

// No pins, no catalogue: every source this dcctl has no stamped record for deploys images the
// census must not recognise by digest.
func TestClaimReadinessCatalogueIsAbsentWithoutTheStampedRecord(t *testing.T) {
	const version = "v2.0.0"
	stampPinTestManifest(t, pinTestManifest(version, "user-management", "frontend"))
	for _, st := range []*State{
		{Instance: "acme", Profile: "default", ImageRegistry: "registry.example/mirror", ImageVersion: version},
		{Instance: "acme", Profile: "default", ImageRegistry: DefaultImageRegistry, ImageVersion: "v1.18.0"},
		{Instance: "acme", Profile: "default", ImageRegistry: DefaultImageRegistry, ImageVersion: version, BuildImages: true},
	} {
		require.NoError(t, st.ResolveInstanceImagePins())
		require.Empty(t, st.releaseCatalogue)
		_, ok := lookupPath(helmValues(st), claimReadinessReleaseValue)
		require.False(t, ok, "a catalogue was rendered for %s %s (build=%v)", st.ImageRegistry, st.ImageVersion, st.BuildImages)
	}
	raw, err := claimReadinessCatalogue(DefaultImageRegistry, nil)
	require.NoError(t, err)
	require.Empty(t, raw)

	// A dev build that is not stamped at all has no pins either.
	setPinTestStamp(t, "v0.0.0-dev", "")
	st := &State{Instance: "acme", Profile: "default", ImageRegistry: "localhost:5001", ImageVersion: "v0.0.0-dev"}
	require.NoError(t, st.ResolveInstanceImagePins())
	require.Empty(t, st.releaseCatalogue)
}

// With pins, a record that cannot become a catalogue is an error, never an empty catalogue.
func TestClaimReadinessCatalogueRefusesARecordItCannotBind(t *testing.T) {
	const version = "v2.0.0"
	m := pinTestManifest(version, "user-management", "device-management")
	stampPinTestManifest(t, m)
	pins, err := releaseIndexImages(DefaultImageRegistry, version, false)
	require.NoError(t, err)

	// A stamp for another release than this dcctl's.
	other := pinTestManifest("v2.0.1", "user-management", "device-management")
	stamp, err := releasemanifest.Encode(other)
	require.NoError(t, err)
	setPinTestStamp(t, version, stamp)
	_, err = claimReadinessCatalogue(DefaultImageRegistry, pins)
	require.Error(t, err)

	// A schema 1 record names no children, so it cannot bind a running image.
	one := m
	one.Schema = releasemanifest.Schema
	one.Artifacts = nil
	for _, artifact := range m.Artifacts {
		artifact.Index = nil
		one.Artifacts = append(one.Artifacts, artifact)
	}
	_, err = releaseCatalogueFor(one, DefaultImageRegistry)
	require.Error(t, err)

	// Two images that are the same index would let one image be counted as the other.
	twin := m
	twin.Artifacts = append([]releasemanifest.Artifact(nil), m.Artifacts...)
	var first *releasemanifest.Artifact
	for i := range twin.Artifacts {
		if twin.Artifacts[i].Kind != releasemanifest.KindImage {
			continue
		}
		if first == nil {
			first = &twin.Artifacts[i]
			continue
		}
		twin.Artifacts[i].Digest, twin.Artifacts[i].Index = first.Digest, first.Index
	}
	_, err = releaseCatalogueFor(twin, DefaultImageRegistry)
	require.Error(t, err)

	// A record with no functional-area image describes nothing the census could clear.
	none := pinTestManifest(version, "frontend")
	raw, err := releaseCatalogueFor(none, DefaultImageRegistry)
	require.NoError(t, err)
	require.Nil(t, raw)
}

// The catalogue is dcctl's: an overlay cannot supply one.
func TestClaimReadinessCatalogueIsNotAnOverlayValue(t *testing.T) {
	err := ValidateValuesOverlay(map[string]interface{}{"claimReadinessCensus": map[string]interface{}{"release": `{"schema":1}`}})
	require.Error(t, err)
}
