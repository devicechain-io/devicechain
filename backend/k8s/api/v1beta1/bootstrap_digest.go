// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package v1beta1

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
)

// bootstrapDigestPrefix versions the canonical form. A change to what the form covers or how it
// is written is a new prefix, never an edit of this one.
const bootstrapDigestPrefix = "devicechain bootstrap input v1\n"

// Digest is the canonical digest of a Bootstrap request's choices: the profile, the size and the
// set of extra areas, sorted and without repeats, so the order a requester listed them in does not
// change it and any one choice does. It is "sha256:" and 64 lowercase hex digits.
func (b BootstrapInput) Digest() string {
	seen := make(map[AreaName]bool, len(b.ExtraAreas))
	areas := make([]string, 0, len(b.ExtraAreas))
	for _, a := range b.ExtraAreas {
		if !seen[a] {
			seen[a] = true
			areas = append(areas, string(a))
		}
	}
	sort.Strings(areas)
	form, err := json.Marshal(struct {
		Profile    string   `json:"profile"`
		Size       string   `json:"size"`
		ExtraAreas []string `json:"extraAreas"`
	}{b.Profile, b.Size, areas})
	if err != nil {
		// Only strings and a slice of strings: Marshal cannot fail.
		panic(err)
	}
	sum := sha256.Sum256(append([]byte(bootstrapDigestPrefix), form...))
	return "sha256:" + hex.EncodeToString(sum[:])
}
