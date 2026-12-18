// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import "strconv"

// FleetOperationLockKey is the advisory fence of one bulk change. Device-management
// takes it (shared to post, exclusive to plan or control) and the tenant purge tries
// it, so both must derive the same key. Releases already in the field use this exact
// formula: changing it would let an old pod and a new one miss each other.
func FleetOperationLockKey(tenant string, id uint) int64 {
	return AdvisoryLockKey(tenant + "\x00fleet-op\x00" + strconv.FormatUint(uint64(id), 10))
}
