// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package releasemanifest

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/devicechain-io/dc-k8s/imageindex"
)

// SignItem is one entry of the release's signing matrix (release.yml, the guard job's `sign`
// output): every artifact the release publishes, by the name of its digest record and its path
// under the registry. The matrix is what the release contract test in backend/k8s/functionalarea
// already holds against the chart and the signature verifier, so generating from it means the
// manifest names exactly what the matrix names. The manifest does not itself prove that any
// artifact was signed or that a signature verified: signing and verification are the release
// workflow's jobs, and each artifact is in the manifest only by the digest its push reported.
type SignItem struct {
	Artifact string `json:"artifact"`
	Path     string `json:"path"`
	Kind     string `json:"kind"`
}

// ParseSignMatrix decodes the guard job's `sign` output, refusing unknown fields.
func ParseSignMatrix(raw string) ([]SignItem, error) {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	var items []SignItem
	if err := dec.Decode(&items); err != nil {
		return nil, fmt.Errorf("sign matrix: %w", err)
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("sign matrix is empty")
	}
	return items, nil
}

// Generate builds the manifest from the digest records the release's push jobs upload: for each
// matrix item, refsDir/ref-<artifact>/ref.txt, whose first line is <registry>/<path>@sha256:<hex>.
//
// 🔴 It refuses rather than omits. A matrix item with no record, a record for an artifact the
// matrix does not name, a reference outside <registry>/<path>, or a reference by tag each fail
// the release: a manifest short of one image would let that image be deployed by tag alone, and
// nothing downstream could tell it had been left out.
func Generate(release, registry string, sign []SignItem, refsDir string) (Manifest, error) {
	return generate(release, registry, sign, refsDir, Schema)
}

// GenerateWithIndexes builds an IndexSchema manifest. Each image's ref-<artifact> directory
// must also contain index.json with the raw registry response for the pushed digest.
func GenerateWithIndexes(release, registry string, sign []SignItem, refsDir string) (Manifest, error) {
	return generate(release, registry, sign, refsDir, IndexSchema)
}

func generate(release, registry string, sign []SignItem, refsDir string, schema int) (Manifest, error) {
	m := Manifest{Schema: schema, Release: release, Registry: registry}
	want := map[string]bool{}
	for _, it := range sign {
		if want[it.Artifact] {
			return Manifest{}, fmt.Errorf("sign matrix names %q twice", it.Artifact)
		}
		want[it.Artifact] = true
		dir := filepath.Join(refsDir, "ref-"+it.Artifact)
		ref, err := readRef(filepath.Join(dir, "ref.txt"))
		if err != nil {
			return Manifest{}, fmt.Errorf("artifact %q: %w", it.Artifact, err)
		}
		repo, digest, ok := strings.Cut(ref, "@")
		if !ok {
			return Manifest{}, fmt.Errorf("artifact %q: pushed reference %q is not by digest", it.Artifact, ref)
		}
		if repo != registry+"/"+it.Path {
			return Manifest{}, fmt.Errorf("artifact %q: pushed reference %q is not in %s/%s", it.Artifact, ref, registry, it.Path)
		}
		artifact := Artifact{Name: it.Artifact, Kind: it.Kind, Repository: it.Path, Digest: digest}
		if schema == IndexSchema && it.Kind == KindImage {
			artifact.Index, err = readIndex(filepath.Join(dir, "index.json"))
			if err != nil {
				return Manifest{}, fmt.Errorf("artifact %q: read image index: %w", it.Artifact, err)
			}
		}
		m.Artifacts = append(m.Artifacts, artifact)
	}
	entries, err := os.ReadDir(refsDir)
	if err != nil {
		return Manifest{}, err
	}
	for _, e := range entries {
		name, ok := strings.CutPrefix(e.Name(), "ref-")
		if ok && e.IsDir() && !want[name] {
			return Manifest{}, fmt.Errorf("digest record %s names an artifact the sign matrix does not", e.Name())
		}
	}
	if err := m.sortAndValidate(); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

func readIndex(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, imageindex.MaxBytes+1))
}

func readRef(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("no digest record: %w", err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	if !sc.Scan() {
		if err := sc.Err(); err != nil {
			return "", err
		}
		return "", fmt.Errorf("digest record %s is empty", path)
	}
	return strings.TrimSpace(sc.Text()), nil
}
