// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

const latestTextInlineBytes = 256

// LatestMeasurementText holds a full long STRING value. Writers in v1.11 keep
// text inline; the v1.12 contract writer will populate this table. Readers use it
// only for a row whose inline text is NULL. Obsolete siblings are harmless: readers require
// the main row's digest. No soft delete or generated id.
type LatestMeasurementText struct {
	TenantId    string `gorm:"not null;size:128;uniqueIndex:idx_latest_measurement_text_tenant_device_name,priority:1"`
	DeviceToken string `gorm:"type:text;not null;uniqueIndex:idx_latest_measurement_text_tenant_device_name,priority:2"`
	Name        string `gorm:"type:text;not null;uniqueIndex:idx_latest_measurement_text_tenant_device_name,priority:3"`
	TextDigest  []byte `gorm:"type:bytea;not null"`
	TextValue   string `gorm:"type:text;not null"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

func (LatestMeasurementText) AuditExempt() bool { return true }

func (LatestMeasurementText) ScopedBy() rdb.ScopeRule { return deviceOwners }

// hydrateLatestText is called inside the main read's snapshot. Using two unrelated
// READ COMMITTED queries could observe the main digest before, and the sibling
// after, a concurrent update. The common inline/numeric case makes no sibling query.
func hydrateLatestText(tx *gorm.DB, rows []*LatestMeasurement, deviceToken string) error {
	names := make([]string, 0)
	for _, row := range rows {
		if row.TextValue == nil && !row.Value.Valid && len(row.TextDigest) != 0 {
			names = append(names, row.Name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	var texts []LatestMeasurementText
	// The existing device query serves every metric. Chunk internal lookup keys so
	// a device with more than MaxLookupKeys long readings keeps that contract.
	for start := 0; start < len(names); start += rdb.MaxLookupKeys {
		var chunk []LatestMeasurementText
		if err := rdb.FindByKeys(tx.Where("device_token = ?", deviceToken), &chunk, "name", names[start:min(start+rdb.MaxLookupKeys, len(names))]); err != nil {
			return err
		}
		texts = append(texts, chunk...)
	}
	type key struct{ tenant, name string }
	byKey := make(map[key]*LatestMeasurementText, len(texts))
	for i := range texts {
		byKey[key{texts[i].TenantId, texts[i].Name}] = &texts[i]
	}
	for _, row := range rows {
		if row.TextValue != nil || row.Value.Valid || len(row.TextDigest) == 0 {
			continue
		}
		if text := byKey[key{row.TenantId, row.Name}]; text != nil && bytes.Equal(text.TextDigest, row.TextDigest) {
			row.TextValue = &text.TextValue
		}
	}
	return nil
}
