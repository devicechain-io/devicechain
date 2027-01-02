// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sbom

import (
	"errors"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/package-url/packageurl-go"
)

var errPackage = errors.New("invalid package URL")

// CanonicalPackage supplies the same exact join key for feeds and parts lists.
func CanonicalPackage(s string) (string, error) {
	id, err := parsePackage(s)
	if err != nil || id.version == "" {
		return "", errors.New("expected an exact package version")
	}
	return id.key, nil
}

type packageID struct {
	key     string
	version string
	epoch   string // a qualifier of RPM packages, whose own version field carries it as "epoch:version"
}

// An unversioned URL can explain missing coverage but cannot supply a join key.
func parsePackage(s string) (packageID, error) {
	if len(s) > maxIdentifierBytes || strings.IndexFunc(s, unicode.IsSpace) >= 0 {
		return packageID{}, errPackage
	}
	decoded, err := url.PathUnescape(s)
	if err != nil || !utf8.ValidString(decoded) || strings.IndexFunc(decoded, unicode.IsControl) >= 0 {
		return packageID{}, errPackage
	}
	p, err := packageurl.FromString(s)
	if err != nil || strings.TrimSpace(p.Name) == "" {
		return packageID{}, errPackage
	}
	// Refuse empty qualifiers that normalization would silently discard.
	path, _, _ := strings.Cut(s, "#")
	path, query, qualified := strings.Cut(path, "?")
	if qualified && len(p.Qualifiers) != 1+strings.Count(query, "&") {
		return packageID{}, errPackage
	}
	if strings.HasSuffix(path, "@") || strings.HasPrefix(p.Version, "~") ||
		strings.ContainsAny(p.Version, "*<>=^|,[]") || strings.IndexFunc(p.Version, unicode.IsSpace) >= 0 {
		return packageID{}, errPackage
	}
	key := p.ToString()
	if len(key) > maxIdentifierBytes {
		return packageID{}, errPackage
	}
	return packageID{key: key, version: p.Version, epoch: p.Qualifiers.Map()["epoch"]}, nil
}
