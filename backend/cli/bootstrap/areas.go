// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import "github.com/devicechain-io/dc-k8s/functionalarea"

// ResolveEnabledAreas expands the base profile into its concrete functional-area
// set and unions in the extra areas requested via --enable-area, then validates the
// result (unknown area, missing core, unmet hard dependency) using the SAME catalog
// the operator and the chart's `devicechain.enabledAreas` guard mirror. It returns
// the enabled set as strings for the chart's `enabledFunctionalAreas` values key.
//
// The returned set is deployment-selection-equivalent to `profile` PLUS the extras,
// which is why helmValues emits it in place of `profile`: the two are mutually
// exclusive in the chart (_helpers.tpl), so an additive selection has to be expressed
// as one explicit set rather than profile + a delta. The base profile's areas are
// preserved verbatim (compact keeps `default`), so this is purely additive — it never
// drops an area the profile would have deployed.
//
// It returns (nil, nil) when no extras are requested, leaving the untouched
// profile-based path (helmValues emits `profile`) exactly as it was.
func ResolveEnabledAreas(profile string, extra []string) ([]string, error) {
	if len(extra) == 0 {
		return nil, nil
	}
	return functionalarea.ResolveProfileAreas(profile, extra)
}
