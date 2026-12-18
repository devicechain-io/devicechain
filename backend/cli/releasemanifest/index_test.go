// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package releasemanifest

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	ociIndex       = "application/vnd.oci.image.index.v1+json"
	dockerList     = "application/vnd.docker.distribution.manifest.list.v2+json"
	ociManifest    = "application/vnd.oci.image.manifest.v1+json"
	dockerManifest = "application/vnd.docker.distribution.manifest.v2+json"
)

func child(mediaType, digest, arch string) string {
	return fmt.Sprintf(`{"mediaType":%q,"digest":%q,"size":1234,"platform":{"os":"linux","architecture":%q}}`, mediaType, digest, arch)
}

func registryIndex(mediaType string, descriptors ...string) []byte {
	// Whitespace and descriptor order are part of what the registry hashed.
	return []byte(fmt.Sprintf("{\n  \"schemaVersion\": 2, \"mediaType\": %q, \"manifests\": [%s]\n}\n",
		mediaType, strings.Join(descriptors, ", ")))
}

func indexDigest(raw []byte) string {
	return fmt.Sprintf("sha256:%x", sha256.Sum256(raw))
}

func TestGenerateWithIndexesRoundTripsEveryImage(t *testing.T) {
	indexes := map[string][]byte{
		"device-management": registryIndex(ociIndex, child(ociManifest, dg('a'), "arm64"), child(ociManifest, dg('b'), "amd64")),
		"frontend":          registryIndex(dockerList, child(dockerManifest, dg('c'), "amd64"), child(dockerManifest, dg('d'), "arm64")),
		"operator":          registryIndex(ociIndex, child(ociManifest, dg('e'), "amd64"), child(ociManifest, dg('f'), "arm64")),
	}
	// The release fetches indexes only for images. Both charts have just ref.txt.
	sign := append(testSign, SignItem{Artifact: "fleet-chart", Path: "charts/devicechain-fleet", Kind: KindChart})
	refs := goodRefs()
	refs["fleet-chart"] = testRegistry + "/charts/devicechain-fleet@" + dg('f')
	for name, raw := range indexes {
		refs[name] = testRegistry + "/" + name + "@" + indexDigest(raw)
	}
	dir := writeRefs(t, refs)
	for name, raw := range indexes {
		if err := os.WriteFile(filepath.Join(dir, "ref-"+name, "index.json"), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m, err := GenerateWithIndexes(testRelease, testRegistry, sign, dir)
	if err != nil {
		t.Fatal(err)
	}
	stamp, err := Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(stamp, testRelease)
	if err != nil {
		t.Fatal(err)
	}
	if got.Schema != IndexSchema || len(got.Images()) != len(indexes) || got.Chart().Index != nil || got.Chart().Digest != dg('d') {
		t.Fatalf("indexed manifest did not round-trip: %+v", got)
	}
	if fleet, err := got.FleetChart(); err != nil || fleet.Index != nil || fleet.Digest != dg('f') {
		t.Fatalf("fleet chart = %+v, err = %v", fleet, err)
	}
	for _, image := range got.Images() {
		raw := indexes[image.Name]
		if image.Repository != image.Name || image.Digest != indexDigest(raw) || !bytes.Equal(image.Index, raw) {
			t.Errorf("wrong repository, digest or raw index for %s: %+v", image.Name, image)
		}
	}

	for name := range indexes {
		t.Run("missing index for "+name, func(t *testing.T) {
			path := filepath.Join(dir, "ref-"+name, "index.json")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if _, err := GenerateWithIndexes(testRelease, testRegistry, sign, dir); err == nil ||
				!strings.Contains(err.Error(), fmt.Sprintf("artifact %q: read image index", name)) {
				t.Errorf("missing index for %s: %v", name, err)
			}
			if err := os.WriteFile(path, indexes[name], 0o644); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDecodeRefusesInvalidImageIndexes(t *testing.T) {
	amd64 := child(ociManifest, dg('a'), "amd64")
	arm64 := child(ociManifest, dg('b'), "arm64")
	good := registryIndex(ociIndex, amd64, arm64)
	single := []byte(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"digest":"` + dg('c') + `"},"layers":[]}`)
	for _, tc := range []struct {
		name   string
		raw    []byte
		digest string
		want   string
	}{
		{name: "no bytes", want: "not JSON"},
		{name: "single-platform manifest", raw: single, want: "not a multi-platform image index"},
		{name: "child digest instead of index digest", raw: good, digest: dg('a'), want: "not the pushed"},
		{name: "missing arm64", raw: registryIndex(ociIndex, amd64), want: "no linux/arm64 image"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			digest := tc.digest
			if digest == "" {
				digest = indexDigest(tc.raw)
			}
			m := Manifest{Schema: IndexSchema, Release: testRelease, Registry: testRegistry, Artifacts: []Artifact{
				{Name: "chart", Kind: KindChart, Repository: "charts/devicechain", Digest: dg('d')},
				{Name: "frontend", Kind: KindImage, Repository: "frontend", Digest: digest, Index: tc.raw},
				{Name: "operator", Kind: KindImage, Repository: "operator", Digest: indexDigest(good), Index: good},
			}}
			// Encode would refuse at write time. Stamp the JSON directly to exercise reading too.
			raw, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Decode(base64.RawURLEncoding.EncodeToString(raw), testRelease); err == nil ||
				!strings.Contains(err.Error(), `artifact "frontend":`) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Decode error = %v, want frontend index refusal containing %q", err, tc.want)
			}
		})
	}
}

func TestValidateRefusesIndexOutsideAnIndexedImage(t *testing.T) {
	index := registryIndex(ociIndex, child(ociManifest, dg('a'), "amd64"), child(ociManifest, dg('b'), "arm64"))
	chart := Artifact{Name: "chart", Kind: KindChart, Repository: "charts/devicechain", Digest: dg('d')}
	image := Artifact{Name: "operator", Kind: KindImage, Repository: "operator", Digest: indexDigest(index), Index: index}
	m := Manifest{Schema: Schema, Release: testRelease, Registry: testRegistry, Artifacts: []Artifact{chart, image}}
	if err := m.Validate(); err == nil || !strings.Contains(err.Error(), `artifact "operator": index bytes are only allowed`) {
		t.Errorf("index on schema 1 image: %v", err)
	}
	m.Schema = IndexSchema
	m.Artifacts[0].Index = index
	if err := m.Validate(); err == nil || !strings.Contains(err.Error(), `artifact "chart": index bytes are only allowed`) {
		t.Errorf("index on schema 2 chart: %v", err)
	}
}
