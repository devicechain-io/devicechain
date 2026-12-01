// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package control

import "fmt"

// PointPattern is a closed pattern vocabulary. FAMILY is reserved and unsupported.
type PointPattern string

const (
	PointKey PointPattern = "KEY"
	PointAll PointPattern = "ALL"
)

// Point names a single key or every point on a resolved device scope.
type Point struct {
	Kind PointPattern
	Name string
}

// Validate rejects unknown patterns, including FAMILY, and ambiguous names.
func (p Point) Validate() error {
	switch p.Kind {
	case PointKey:
		if p.Name != "" {
			return nil
		}
	case PointAll:
		if p.Name == "" {
			return nil
		}
	}
	return fmt.Errorf("invalid control point: %q %q", p.Kind, p.Name)
}

// Matches never accepts an invalid pattern or an empty effect key.
func (p Point) Matches(key string) bool {
	return key != "" && p.Validate() == nil && (p.Kind == PointAll || p.Name == key)
}
