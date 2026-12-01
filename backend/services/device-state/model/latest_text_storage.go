// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// latestTextInlineBytes is the longest STRING reading kept inline on the hot
// latest_measurements row. Longer text goes to LatestMeasurementText and the hot row keeps
// only its digest.
//
// Derived from PostgreSQL's TOAST trigger, not chosen by taste. A row whose whole tuple is
// wider than TOAST_TUPLE_THRESHOLD (2032 bytes on 8 KiB pages) has its wide values compressed
// and, still too wide, moved to the TOAST table: from then on every change of the text writes
// new TOAST chunks and dead ones behind them, which is the cliff a 4 KiB incompressible
// reading drove the hot table into. The rest of a text row is bounded by the schema: the
// tuple header and null bitmap (32), id, created_at, updated_at, occurred_time and classifier
// (40), tenant_id, device_token and name at varchar(128) each (3 x 129), data_type at
// varchar(32) (33), the digest (33) and the text's own 4-byte length word, about 530 bytes.
// That leaves roughly 1500 bytes for the text and the (unbounded, in practice short) unit.
// 1024 keeps a worst-case row of every bounded column plus a ~450-byte unit under the
// trigger, so an inline value is never compressed or toasted; above it a reading goes
// off-row whole. A higher bound would let ordinary rows cross the trigger; a lower one
// (v1.11 drew the digest line at 256) splits short text into two row writes for no TOAST
// saving.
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
// It is keyed by the reading, not by the digest alone. That is what the readers of the
// previous release look up (hydrateLatestText), and they must keep serving every row this
// writer leaves while old and new pods overlap in a rolling upgrade. Identical text therefore
// deduplicates per reading: a repeat of the stored text rewrites neither table.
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

// latestTextDigest names a long text for one tenant: HMAC-SHA-256 keyed by the tenant id.
// It is tenant-scoped so that the same text never carries the same digest in two tenants:
// a digest held in one tenant's rows (a dump, a support bundle) cannot confirm a guess at
// another tenant's text, and no comparison of digests can match across tenants even where
// a query forgets the tenant term. Readers only compare a main row's digest with its
// sibling's, so the function is the writer's alone; v1.11 pods compute a plain SHA-256 for
// the inline rows they write, which no reader ever compares against a sibling, because a
// row with inline text is served inline.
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
// 🔴 This is also the reader the previous release (v1.11) runs, unchanged, during a rolling
// upgrade onto this writer. Changing what it accepts is a change to that contract.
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
