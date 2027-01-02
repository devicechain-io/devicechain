// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPublishedParts(t *testing.T) {
	db := claimDB(t)
	require.NoError(t, NewParquetPartsSchema().Migrate(db))
	for range 2 {
		require.NoError(t, NewParquetReceiptsSchema().Migrate(db))
	}
	checkPublishedParts(t, db)
}

func checkPublishedParts(t *testing.T, db *gorm.DB) {
	at := time.Date(2026, 2, 1, 12, 0, 0, 123000, time.UTC)
	pin := ParquetRun{TenantId: "a", ExportID: "x", Incarnation: at, RunID: "current", DestinationID: "dest"}
	key := func(id byte) MeasurementKey { return MeasurementKey{at, []byte{0, id}} }
	for i, id := range []string{"b", "a", "other", "old", "current", "open"} {
		r := pin
		r.RunID, r.Part, r.State = id, i, ParquetRunPublished
		switch id {
		case "other":
			r.ExportID = "y"
		case "old":
			r.Incarnation = at.Add(-time.Hour)
		case "open":
			r.State = ParquetRunActive
		}
		require.NoError(t, db.Create(&r).Error)
		p := ParquetPart{TenantId: "a", RunID: id, Kind: "DATA", State: "VERIFIED",
			Ordinal: 1, Day: usageDayStart(at), First: key(2), Last: key(4), SHA256: []byte{1}}
		require.NoError(t, db.Create(&p).Error)
		if id == "open" {
			// Another tenant has already published the same run ID.
			r.TenantId, r.State = "b", ParquetRunPublished
			require.NoError(t, db.Create(&r).Error)
		}
		if id == "a" {
			p.TenantId, p.Ordinal = "b", 8
			require.NoError(t, db.Create(&p).Error)
			p.TenantId = "a"
			for j, state := range []string{"FROZEN", "ABANDONED", "VERIFIED"} {
				p.Ordinal, p.State = int64(j+2), state
				require.NoError(t, db.Create(&p).Error)
			}
			p.Kind = "INDEX"
			require.NoError(t, db.Create(&p).Error)
		}
	}
	c := ParquetClaims{DB: db.WithContext(core.WithTenant(t.Context(), "a"))}
	all, err := c.PublishedParts(pin, key(2), key(4), PartCursor{}, 10)
	require.NoError(t, err)
	require.Len(t, all, 3)
	for _, id := range []byte{2, 4} {
		var after PartCursor
		var got []PartCursor
		for range 4 {
			parts, err := c.PublishedParts(pin, key(id), key(id), after, 1)
			require.NoError(t, err)
			if len(parts) == 0 {
				break
			}
			require.Len(t, parts, 1)
			require.Equal(t, "a", parts[0].TenantId)
			after = PartCursor{parts[0].Ordinal, parts[0].RunID}
			got = append(got, after)
		}
		require.Equal(t, []PartCursor{{1, "a"}, {1, "b"}, {4, "a"}}, got)
	}
	for _, id := range []byte{1, 5} {
		parts, err := c.PublishedParts(pin, key(id), key(id), PartCursor{}, 10)
		require.NoError(t, err)
		require.Empty(t, parts)
	}
}
