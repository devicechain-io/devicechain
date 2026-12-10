// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import "github.com/devicechain-io/dcctl/releasemanifest"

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
