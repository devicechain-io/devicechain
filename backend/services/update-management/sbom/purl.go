// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sbom

import (
	"errors"

	"github.com/package-url/packageurl-go"
)

// CanonicalPackage returns the one spelling of a package URL that names an exact version.
func CanonicalPackage(s string) (string, error) {
	p, err := packageurl.FromString(s)
	if err != nil || p.Version == "" {
		return "", errors.New("not a package URL with an exact version")
	}
	return p.ToString(), nil
}
