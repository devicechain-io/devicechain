// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import "github.com/devicechain-io/dc-microservice/releasecatalogue"

// isPublishedRegistry compares registry identities without changing the spelling
// the operator supplied for stored state or rendered image references.
func isPublishedRegistry(r string) bool {
	return normalizeRegistry(r) == DefaultImageRegistry
}

// normalizeRegistry reduces the spellings of one registry to a comparable form:
// surrounding space, an https:// scheme, trailing slashes, case (including the
// path) and the default :443 are not differences. Other ports and paths remain.
// The writer census's release catalogue records and compares the same form.
func normalizeRegistry(r string) string {
	return releasecatalogue.NormalizeRegistry(r)
}
