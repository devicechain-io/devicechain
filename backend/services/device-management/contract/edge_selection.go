// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package contract

// EdgePair identifies a request independently of what the snapshot lookup finds.
type EdgePair struct {
	Child string
	Rule  string
}

const MaxEdgePairs = 16

// EdgeProfile carries the frozen inputs to eligibility for one child. Rules
// include disabled and scoped entries. Their definitions stay opaque here.
type EdgeProfile struct {
	Tenant              string
	Disabled            bool
	ProfileVersionToken string
	Rules               map[string]EdgeRule
	Metrics             map[string]EdgeMetric
}

type EdgeRule struct {
	Enabled    bool
	Scoped     bool
	Definition string
}

type EdgeMetric struct {
	Double     bool
	Calculated bool
	Validated  bool
}
