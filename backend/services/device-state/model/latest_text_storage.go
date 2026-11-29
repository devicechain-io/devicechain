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

// LatestMeasurementText holds a full long STRING value. In this release it is
// dual-written beside the inline copy, which readers prefer; it is read only for a
// row whose inline text is NULL. Obsolete siblings are harmless: readers require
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

var latestTextUpsert = rdb.NewColumnUpsert(func(r *LatestMeasurementText) *string { return &r.TenantId },
	[]string{"tenant_id", "device_token", "name"}, rdb.Upsert{
		Set: []rdb.Assignment{
			rdb.SetTo("text_digest", "excluded.text_digest"),
			rdb.SetTo("text_value", "excluded.text_value"),
			rdb.SetTo("updated_at", "excluded.updated_at"),
		},
		Where:  "t.text_digest IS DISTINCT FROM excluded.text_digest",
		Source: &rdb.SourceMatch{Model: &LatestMeasurement{}, Columns: []string{"device_token", "name", "text_digest"}},
	},
	rdb.TextColumn("device_token", func(r *LatestMeasurementText) string { return r.DeviceToken }),
	rdb.TextColumn("name", func(r *LatestMeasurementText) string { return r.Name }),
	rdb.BytesColumn("text_digest", func(r *LatestMeasurementText) []byte { return r.TextDigest }),
	rdb.TextColumn("text_value", func(r *LatestMeasurementText) string { return r.TextValue }),
	rdb.TimeColumn("created_at", func(r *LatestMeasurementText) time.Time { return r.CreatedAt }),
	rdb.TimeColumn("updated_at", func(r *LatestMeasurementText) time.Time { return r.UpdatedAt }),
)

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
