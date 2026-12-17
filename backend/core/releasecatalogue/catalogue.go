// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package releasecatalogue is the image record the writer census reads to recognise the
// candidate release's own pods. dcctl derives it from the release manifest it was stamped
// with, after validating that manifest and every image index in it, and the chart projects it
// read-only into user-management's census volume. user-management never derives a catalogue
// itself: a catalogue that is missing, unreadable or not canonical is no evidence, so no pod is
// cleared by digest and control admission stays in SHADOW.
//
// The file form is the canonical JSON of Catalogue: validated, images sorted by name, each
// image's platform children sorted by platform, encoded by encoding/json from the structs
// below. Decode accepts only that exact byte sequence.
//
// Pattern-exempt: a single-purpose wire record between dcctl and the user-management writer census, not a shared helper.
package releasecatalogue

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Schema is the only catalogue format this build reads or writes.
const Schema = 1

// FileName is the catalogue's name inside the census volume.
const FileName = "release.json"

// MaxBytes bounds a catalogue: a release names at most 64 images (the release manifest's own
// ceiling), each with a handful of platform children, so anything near this is not one.
const MaxBytes = 64 << 10

// MaxImages matches the release manifest's image ceiling.
const MaxImages = 64

// Child is one platform image inside an image's multi-platform index.
type Child struct {
	Platform string `json:"platform"`
	Digest   string `json:"digest"`
}

// Image is one image of the release: the index digest dcctl pins workloads to and the
// platform children that index names, any of which a node may report as the running image.
type Image struct {
	Name       string  `json:"name"`
	Repository string  `json:"repository"`
	Digest     string  `json:"digest"`
	Children   []Child `json:"children"`
}

// Catalogue binds a release's images to the release and the digest of the manifest they came
// from. Registry is normalized (lowercase, no scheme, no trailing slash, no :443); a reader
// compares image references in the same normalized form.
type Catalogue struct {
	Schema         int     `json:"schema"`
	Release        string  `json:"release"`
	ManifestDigest string  `json:"manifestDigest"`
	Registry       string  `json:"registry"`
	Images         []Image `json:"images"`
}

var (
	digestRE   = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	releaseRE  = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`)
	nameRE     = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
	pathRE     = regexp.MustCompile(`^[a-z0-9]([a-z0-9._-]*[a-z0-9])?(/[a-z0-9]([a-z0-9._-]*[a-z0-9])?)*$`)
	hostRE     = regexp.MustCompile(`^[a-z0-9.-]+(:[0-9]+)?(/[a-z0-9]([a-z0-9._-]*[a-z0-9])?)*$`)
	platformRE = regexp.MustCompile(`^[a-z0-9]+/[a-z0-9]+(/[a-z0-9]+)?$`)
)

// Validate checks a catalogue as Encode writes it and Decode reads it.
func (c Catalogue) Validate() error {
	if c.Schema != Schema {
		return fmt.Errorf("release catalogue schema %d, this build reads %d", c.Schema, Schema)
	}
	if !releaseRE.MatchString(c.Release) || len(c.Release) > 64 {
		return fmt.Errorf("release catalogue release %q is not vX.Y.Z[-prerelease]", c.Release)
	}
	if !digestRE.MatchString(c.ManifestDigest) {
		return fmt.Errorf("release catalogue manifest digest %q is not sha256:<64 hex>", c.ManifestDigest)
	}
	if !hostRE.MatchString(c.Registry) || NormalizeRegistry(c.Registry) != c.Registry {
		return fmt.Errorf("release catalogue registry %q is not a registry path", c.Registry)
	}
	if len(c.Images) == 0 {
		return errors.New("release catalogue names no image")
	}
	if len(c.Images) > MaxImages {
		return fmt.Errorf("release catalogue names %d images, more than %d", len(c.Images), MaxImages)
	}
	digests := make(map[string]bool)
	repositories := make(map[string]bool)
	claim := func(image, digest string) error {
		if !digestRE.MatchString(digest) {
			return fmt.Errorf("image %q: digest %q is not sha256:<64 hex>", image, digest)
		}
		// One digest names one thing. A digest listed twice would let a pod of one image be
		// counted as another.
		if digests[digest] {
			return fmt.Errorf("image %q: digest %s is listed more than once in the catalogue", image, digest)
		}
		digests[digest] = true
		return nil
	}
	for i, image := range c.Images {
		if !nameRE.MatchString(image.Name) || len(image.Name) > 63 {
			return fmt.Errorf("image %d: name %q is not a lowercase artifact name", i, image.Name)
		}
		if i > 0 && c.Images[i-1].Name >= image.Name {
			return fmt.Errorf("image %q: images must be unique and sorted by name", image.Name)
		}
		if !pathRE.MatchString(image.Repository) {
			return fmt.Errorf("image %q: repository %q is not a path under the registry", image.Name, image.Repository)
		}
		// The census recognises an image's owner by its repository whatever the digest, so
		// one repository listed under two names would let a pod of one be read as the other.
		if repositories[image.Repository] {
			return fmt.Errorf("image %q: repository %q is listed more than once in the catalogue", image.Name, image.Repository)
		}
		repositories[image.Repository] = true
		if err := claim(image.Name, image.Digest); err != nil {
			return err
		}
		if len(image.Children) == 0 {
			return fmt.Errorf("image %q: names no platform image; a release image is a multi-platform index", image.Name)
		}
		for j, child := range image.Children {
			if !platformRE.MatchString(child.Platform) {
				return fmt.Errorf("image %q: platform %q is not os/arch[/variant]", image.Name, child.Platform)
			}
			if j > 0 && image.Children[j-1].Platform >= child.Platform {
				return fmt.Errorf("image %q: platforms must be unique and sorted", image.Name)
			}
			if err := claim(image.Name, child.Digest); err != nil {
				return err
			}
		}
	}
	return nil
}

// Encode returns the canonical bytes of c. The caller's slices are not reordered.
func Encode(c Catalogue) ([]byte, error) {
	c.Images = slices.Clone(c.Images)
	for i := range c.Images {
		c.Images[i].Children = slices.Clone(c.Images[i].Children)
		slices.SortFunc(c.Images[i].Children, func(a, b Child) int { return strings.Compare(a.Platform, b.Platform) })
	}
	slices.SortFunc(c.Images, func(a, b Image) int { return strings.Compare(a.Name, b.Name) })
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(c)
}

// NormalizeRegistry is the registry spelling a catalogue records and a reader compares, and
// the form dcctl compares registries in: surrounding space, an https:// scheme, trailing
// slashes, case (including the path) and the default :443 are not differences.
func NormalizeRegistry(r string) string {
	r = strings.ToLower(strings.TrimSpace(r))
	r = strings.TrimPrefix(r, "https://")
	r = strings.TrimRight(r, "/")
	host, rest, hasPath := strings.Cut(r, "/")
	host = strings.TrimSuffix(host, ":443")
	if hasPath {
		return host + "/" + rest
	}
	return host
}

// Decode reads a catalogue and refuses anything that is not exactly its canonical encoding,
// so unknown fields, trailing data, reordering and duplicate keys are all refusals.
func Decode(raw []byte) (Catalogue, error) {
	if len(raw) == 0 {
		return Catalogue{}, errors.New("release catalogue is empty")
	}
	if len(raw) > MaxBytes {
		return Catalogue{}, fmt.Errorf("release catalogue is %d bytes, more than %d", len(raw), MaxBytes)
	}
	var c Catalogue
	if err := json.Unmarshal(raw, &c); err != nil {
		return Catalogue{}, fmt.Errorf("release catalogue is not a catalogue: %w", err)
	}
	want, err := Encode(c)
	if err != nil {
		return Catalogue{}, err
	}
	if !bytes.Equal(want, raw) {
		return Catalogue{}, errors.New("release catalogue is not in canonical form")
	}
	return c, nil
}
