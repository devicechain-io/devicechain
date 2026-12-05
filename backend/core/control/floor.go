// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package control

import "time"

const (
	FloorPresent = "PRESENT"
	FloorAbsent  = "ABSENT"
)

// ClaimFloor is an observation from the claim store for one tenant placement.
// Generation zero has meaning only when the store explicitly observes absence.
type ClaimFloor struct {
	Tenant        string    `json:"tenant"`
	Presence      string    `json:"presence"`
	Generation    int64     `json:"generation"`
	CoverageEpoch int64     `json:"coverageEpoch"`
	ObservedAt    time.Time `json:"observedAt"`
	Group         int       `json:"group"`
	Placement     uint64    `json:"placement"`
	Incarnation   int64     `json:"incarnation"`
}

func (f ClaimFloor) Valid() bool {
	return f.Tenant != "" && f.Group >= 0 && f.CoverageEpoch >= 0 && !f.ObservedAt.IsZero() &&
		((f.Presence == FloorAbsent && f.Generation == 0 && f.CoverageEpoch == 0) ||
			(f.Presence == FloorPresent && f.Generation > 0))
}
