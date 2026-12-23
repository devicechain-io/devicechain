// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package imageindex validates the raw registry response for a pushed image index.
package imageindex

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
)

// MaxBytes bounds an image index before it is parsed.
const MaxBytes = 1 << 20

const (
	ociIndex       = "application/vnd.oci.image.index.v1+json"
	dockerList     = "application/vnd.docker.distribution.manifest.list.v2+json"
	ociManifest    = "application/vnd.oci.image.manifest.v1+json"
	dockerManifest = "application/vnd.docker.distribution.manifest.v2+json"
)

var sha256Pattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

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

// PlatformImage names the indexed child and its os/arch[/variant] as stated by the index.
type PlatformImage struct {
	Platform string
	Digest   string
}

// ChildDigest selects a child from a validated index. An os/arch also matches
// its variant because validation admits only one child per os/arch.
func ChildDigest(children []PlatformImage, platform string) string {
	for _, child := range children {
		if child.Platform == platform || strings.HasPrefix(child.Platform, platform+"/") {
			return child.Digest
		}
	}
	return ""
}

// NodeChildDigest accepts only the node's os/arch, since NodeInfo carries no variant.
func NodeChildDigest(children []PlatformImage, platform string) string {
	if strings.Count(platform, "/") != 1 {
		return ""
	}
	return ChildDigest(children, platform)
}

// ContainsChild reports whether the digest is a child of the validated index.
func ContainsChild(children []PlatformImage, digest string) bool {
	return slices.ContainsFunc(children, func(child PlatformImage) bool { return child.Digest == digest })
}

// ValidateRelease checks the same release record at publication and during Pod observation.
func ValidateRelease(raw []byte, digest string) ([]PlatformImage, error) {
	return Validate(raw, digest, map[string]bool{"linux/amd64": true, "linux/arm64": true}, false)
}

// Validate hashes the exact bytes and checks for one image descriptor per required os/arch.
// It returns the platform images in ascending order. Replay generation also accepts an index
// that omits mediaType for compatibility with its existing input format.
func Validate(raw []byte, digest string, want map[string]bool, allowMissingMediaType bool) ([]PlatformImage, error) {
	if len(raw) > MaxBytes {
		return nil, fmt.Errorf("the index is %d bytes; at most %d are accepted", len(raw), MaxBytes)
	}
	if got := fmt.Sprintf("sha256:%x", sha256.Sum256(raw)); got != digest {
		return nil, fmt.Errorf("the index read back is %s, not the pushed %s", got, digest)
	}
	var idx imageIndex
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&idx); err != nil {
		return nil, fmt.Errorf("the index is not JSON: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("the index must be exactly one JSON object")
	}
	if idx.SchemaVersion != 2 || (idx.MediaType != ociIndex && idx.MediaType != dockerList && !(allowMissingMediaType && idx.MediaType == "")) {
		return nil, fmt.Errorf("not a multi-platform image index (schemaVersion %d, mediaType %q)", idx.SchemaVersion, idx.MediaType)
	}
	seen := make(map[string]bool, len(want))
	seenDigest := make(map[string]bool, len(want))
	var out []PlatformImage
	for _, e := range idx.Manifests {
		if e.MediaType != ociManifest && e.MediaType != dockerManifest {
			return nil, fmt.Errorf("index entry %s has media type %q, not an image manifest", e.Digest, e.MediaType)
		}
		if !sha256Pattern.MatchString(e.Digest) {
			return nil, fmt.Errorf("index entry digest %q is not a sha256 digest", e.Digest)
		}
		if e.Platform == nil {
			return nil, fmt.Errorf("index entry %s names no platform", e.Digest)
		}
		osArch := e.Platform.OS + "/" + e.Platform.Architecture
		if !want[osArch] {
			return nil, fmt.Errorf("index entry %s is for %s, which the release does not build", e.Digest, osArch)
		}
		if seen[osArch] {
			return nil, fmt.Errorf("the index carries %s twice", osArch)
		}
		if seenDigest[e.Digest] {
			return nil, fmt.Errorf("index entry digest %s is listed more than once", e.Digest)
		}
		seen[osArch] = true
		seenDigest[e.Digest] = true
		platform := osArch
		if e.Platform.Variant != "" {
			platform += "/" + e.Platform.Variant
		}
		out = append(out, PlatformImage{Platform: platform, Digest: e.Digest})
	}
	for p := range want {
		if !seen[p] {
			return nil, fmt.Errorf("the index has no %s image", p)
		}
	}
	slices.SortFunc(out, func(a, b PlatformImage) int { return strings.Compare(a.Platform, b.Platform) })
	return out, nil
}
