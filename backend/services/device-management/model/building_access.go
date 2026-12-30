// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import "os"

// BuildingsPreviewEnabled reads the opt-in. A value it does not know refuses to start.
func BuildingsPreviewEnabled(getenv func(string) string) (bool, error) {
	return fleetPreviewEnabled(getenv, "DC_BUILDINGS_PREVIEW")
}

// BuildingV2WritesEnabled gates authoring separately from reading stored plans.
func BuildingV2WritesEnabled(getenv func(string) string) (bool, error) {
	writes, err := fleetPreviewEnabled(getenv, "DC_BUILDINGS_V2_WRITES")
	if err != nil || !writes {
		return false, err
	}
	return BuildingsPreviewEnabled(getenv)
}

// BuildingV2Writes reports whether this pod accepts plans with several floors.
func BuildingV2Writes() bool {
	on, _ := BuildingV2WritesEnabled(os.Getenv)
	return on
}

// BuildingV3WritesEnabled requires the v2 writer rollout first.
func BuildingV3WritesEnabled(getenv func(string) string) (bool, error) {
	writes, err := fleetPreviewEnabled(getenv, "DC_BUILDINGS_V3_WRITES")
	if err != nil || !writes {
		return false, err
	}
	return BuildingV2WritesEnabled(getenv)
}

// BuildingV3Writes reports whether this pod accepts equipment and pipes.
func BuildingV3Writes() bool {
	on, _ := BuildingV3WritesEnabled(os.Getenv)
	return on
}

// BuildingsPreview is independent of the writer census. Earlier pods never
// need to parse a new setting in the shared configuration.
func BuildingsPreview() bool {
	on, _ := BuildingsPreviewEnabled(os.Getenv)
	return on
}
