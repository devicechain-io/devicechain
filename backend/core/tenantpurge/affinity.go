// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package tenantpurge

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// The bootstrap writes the marker in the same transaction that grants execution.
// The migration chain may leave an empty marker table on a non-affinity instance.
func affinityPurgeEnabled(tx *gorm.DB, plan *Plan) (bool, error) {
	for _, e := range plan.Entries {
		if e.Table == (Table{Schema: rdb.AffinityPurgeSchema, Name: rdb.AffinityPurgeMarker}) {
			var enabled bool
			err := tx.Raw(`SELECT EXISTS (SELECT 1 FROM ` + e.Table.quoted() + `)`).Scan(&enabled).Error
			return enabled, err
		}
	}
	return false, nil
}

func setAffinityPurgeEpoch(tx *gorm.DB, epoch time.Time) error {
	return tx.Exec(`SELECT pg_catalog.set_config('devicechain.purge_epoch', ?, true)`,
		epoch.UTC().Format(time.RFC3339Nano)).Error
}

func setAffinityPurgeTime(tx *gorm.DB, at time.Time) error {
	return tx.Exec(`SELECT pg_catalog.set_config('devicechain.purge_at', ?, true)`,
		at.UTC().Format(time.RFC3339Nano)).Error
}

func sweepAffinity(tx *gorm.DB, tenant string, epoch time.Time) (map[string]int64, error) {
	if err := rdb.LockAffinityTenantPurge(tx, tenant); err != nil {
		return nil, err
	}
	if err := setAffinityPurgeEpoch(tx, epoch); err != nil {
		return nil, err
	}
	var raw string
	if err := tx.Raw(`SELECT "device-state".`+rdb.AffinitySweep+`(?::pg_catalog.text)::pg_catalog.text`, tenant).Scan(&raw).Error; err != nil {
		return nil, err
	}
	var counts map[string]int64
	if err := json.Unmarshal([]byte(raw), &counts); err != nil {
		return nil, fmt.Errorf("decoding the device-state purge counts: %w", err)
	}
	if counts == nil {
		return nil, fmt.Errorf("device-state sweep returned no table counts")
	}
	return counts, nil
}
