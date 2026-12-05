// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// latestTextInlineBytes is the longest STRING reading kept inline on the hot
// latest_measurements row. Longer text goes to LatestMeasurementText and the hot row keeps
// only its digest.
//
// PostgreSQL starts TOAST processing when a tuple exceeds 2032 bytes on an 8 KiB page.
// Changing 4 KiB incompressible text repeatedly inserted new TOAST chunks for the hot row
// and left dead chunks behind. A 1024-byte cutoff leaves about 1 KiB for the hot row's other
// fields before reaching the trigger. The exact row size also depends on the metadata.
//
// Readers do not depend on the number: they serve inline text when present and hydrate from
// the sibling only when the inline copy is NULL and the row carries a digest, so a release
// that moves the line needs no backfill and no reader change.
const latestTextInlineBytes = 1024

// LatestMeasurementText holds a full long STRING value, one row per (tenant, device, name):
// the reading whose hot row names it by TextDigest. The writer stores text longer than
// latestTextInlineBytes here and clears the inline copy (upsertLatestMeasurements). Readers
// use it only for a row whose inline text is NULL. Obsolete siblings are harmless: readers
// require the main row's digest. No soft delete or generated id.
//
// It uses the reading's key because v1.12 readers look up siblings by that key during a
// rolling upgrade. Repeating a stored value skips the sibling write while the main row
// can advance its occurrence time and other metadata.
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

// latestTextDigest uses the tenant ID as the HMAC-SHA-256 key to give identical text
// different digests across tenants. Readers compare the stored digests byte for byte.
// v1.12 writers use plain SHA-256 alongside inline text, which readers serve directly.
func latestTextDigest(tenant, text string) []byte {
	mac := hmac.New(sha256.New, []byte(tenant))
	mac.Write([]byte(text))
	return mac.Sum(nil)
}

// latestTextUpsert writes the sibling of each long reading the main upsert just accepted.
// SourceMatch admits a sibling only when the tenant's main row now names exactly its digest,
// so a reading the main row's monotonic guard refused writes nothing here, and the WHERE skips
// a sibling that already holds that digest: an unchanged text rewrites no row and no TOAST.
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
//
// The v1.12 reader must also be able to hydrate the writer's rows during a rolling
// upgrade. Its behavior and storage mappings are frozen in latest_text_v112_reader_test.go.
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
		text := byKey[key{row.TenantId, row.Name}]
		if text == nil {
			return fmt.Errorf("missing sibling for latest measurement %q on device %q", row.Name, deviceToken)
		}
		if !bytes.Equal(text.TextDigest, row.TextDigest) {
			return fmt.Errorf("sibling digest mismatch for latest measurement %q on device %q", row.Name, deviceToken)
		}
		row.TextValue = &text.TextValue
	}
	return nil
}
