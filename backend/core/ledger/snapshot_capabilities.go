// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package ledger

import "slices"

const (
	// SnapshotPlanContractV1 is the single-key, review-only contract.
	SnapshotPlanContractV1 = 1
	// SnapshotPlanContractVersion binds an ordered configuration patch and its waves.
	SnapshotPlanContractVersion = 2
	MaxSnapshotKeys             = 16
)

// SnapshotPlanCapabilities describes a single responder. The planner's protocol,
// supported kinds and admission ceilings are independent of start activation.
type SnapshotPlanCapabilities struct {
	ContractVersion int32          `json:"contractVersion"`
	DriverProtocol  DriverProtocol `json:"driverProtocol"`
	SupportedKinds  []string       `json:"supportedKinds"`
	MaxTargets      int32          `json:"maxTargets"`
	MaxKeys         int32          `json:"maxKeys"`
	MaxIntentBytes  int32          `json:"maxIntentBytes"`
	StartActivated  bool           `json:"startActivated"`
}

// CanStart is advisory. Use a nil capability when discovery is absent or fails,
// including on an older responder: a caller never keeps an earlier answer past an
// error. Protocol 2 alone also describes builds that only drive facets.set.
// Start still checks the reviewed contract and writer convergence itself.
func (c *SnapshotPlanCapabilities) CanStart(kind string) bool {
	return c != nil && c.ContractVersion == SnapshotPlanContractVersion && c.DriverProtocol == 2 &&
		c.StartActivated && c.MaxTargets > 0 && c.MaxKeys == MaxSnapshotKeys && c.MaxIntentBytes == MaxIntentBytes &&
		kind == "config.set" && slices.Contains(c.SupportedKinds, kind)
}
