// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/sharelink"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func newShareReadingsApi(t *testing.T) (*Api, *gorm.DB) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := rdb.RegisterTenantScoping(db); err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&MeasurementEvent{}); err != nil {
		t.Fatal(err)
	}
	return NewApi(&rdb.RdbManager{Database: db}), db
}

var shareSeq byte

func seedShareReading(t *testing.T, db *gorm.DB, tenant, device, name string, at time.Time, value *float64) {
	t.Helper()
	shareSeq++
	row := MeasurementEvent{EventId: []byte{shareSeq}, PayloadId: []byte{shareSeq}, DeviceToken: device,
		OccurredTime: at, Name: name}
	if value != nil {
		row.Value = sql.NullFloat64{Float64: *value, Valid: true}
	} else {
		text := "open"
		row.TextValue = &text
	}
	if err := db.WithContext(core.WithTenant(context.Background(), tenant)).Create(&row).Error; err != nil {
		t.Fatal(err)
	}
}

func shareNum(v float64) *float64 { return &v }

func readShare(t *testing.T, api *Api, tenant string, in sharelink.ReadingsInput) [][]sharelink.Point {
	t.Helper()
	out, err := api.ShareReadings(core.WithTenant(context.Background(), tenant), in)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestShareReadingsAreOneTenantsDeviceAndNameFromTheOwnershipInstant(t *testing.T) {
	api, db := newShareReadingsApi(t)
	now := time.Now().UTC()
	owned := now.Add(-2 * time.Hour)
	// tenant-b has the same device token and name, with a newer reading: it must never show.
	seedShareReading(t, db, "tenant-b", "pump-1", "temp", now.Add(-time.Minute), shareNum(99))
	// The previous owner's readings, and a buffered one uploaded late, are dated before the bound.
	seedShareReading(t, db, "tenant-a", "pump-1", "temp", owned.Add(-time.Hour), shareNum(1))
	seedShareReading(t, db, "tenant-a", "pump-1", "temp", owned.Add(-time.Second), shareNum(2))
	seedShareReading(t, db, "tenant-a", "pump-1", "temp", owned.Add(time.Hour), shareNum(3))
	seedShareReading(t, db, "tenant-a", "pump-1", "temp", owned.Add(90*time.Minute), shareNum(4))
	seedShareReading(t, db, "tenant-a", "pump-1", "pressure", now.Add(-time.Minute), shareNum(50))
	seedShareReading(t, db, "tenant-a", "valve-1", "temp", now.Add(-time.Minute), shareNum(60))
	seedShareReading(t, db, "tenant-a", "pump-1", "temp", now.Add(-30*time.Second), nil) // text: not a number

	series := []sharelink.SeriesRead{{DeviceToken: "pump-1", Measurement: "temp", ReadableFrom: owned}}
	latest := readShare(t, api, "tenant-a", sharelink.ReadingsInput{Series: series})
	if len(latest) != 1 || len(latest[0]) != 1 || latest[0][0].Value != 4 {
		t.Fatalf("latest = %+v, want tenant-a's pump-1 temp 4", latest)
	}

	history := readShare(t, api, "tenant-a", sharelink.ReadingsInput{Series: series, Preset: sharelink.SixHours})
	var total, count float64
	for _, p := range history[0] {
		if p.Time.Before(owned.Truncate(15 * time.Minute)) {
			t.Fatalf("a bucket starts at %s, before the bucket holding the ownership instant", p.Time)
		}
		total += p.Value
		count++
	}
	if count == 0 || total/count < 3 || total/count > 4 {
		t.Fatalf("history %+v holds readings from before the ownership instant", history[0])
	}

	// No ownership instant inside the window: nothing.
	later := []sharelink.SeriesRead{{DeviceToken: "pump-1", Measurement: "temp", ReadableFrom: now.Add(time.Hour)}}
	if got := readShare(t, api, "tenant-a", sharelink.ReadingsInput{Series: later}); len(got[0]) != 0 {
		t.Fatalf("a future ownership instant returned %+v", got)
	}
	// tenant-b reads its own row only.
	if got := readShare(t, api, "tenant-b", sharelink.ReadingsInput{Series: series}); len(got[0]) != 1 || got[0][0].Value != 99 {
		t.Fatalf("tenant-b read %+v", got)
	}
}

func TestShareReadingsStayInsideThePresetWindow(t *testing.T) {
	api, db := newShareReadingsApi(t)
	now := time.Now().UTC()
	seedShareReading(t, db, "tenant-a", "pump-1", "temp", now.Add(-25*time.Hour), shareNum(7))
	seedShareReading(t, db, "tenant-a", "pump-1", "temp", now.Add(-90*time.Minute), shareNum(8))
	series := []sharelink.SeriesRead{{DeviceToken: "pump-1", Measurement: "temp", ReadableFrom: now.Add(-30 * 24 * time.Hour)}}
	if got := readShare(t, api, "tenant-a", sharelink.ReadingsInput{Series: series, Preset: sharelink.Hour}); len(got[0]) != 0 {
		t.Fatalf("an hour's history returned %+v", got)
	}
	day := readShare(t, api, "tenant-a", sharelink.ReadingsInput{Series: series, Preset: sharelink.Day})
	if len(day[0]) != 1 || day[0][0].Value != 8 {
		t.Fatalf("a day's history returned %+v, want only the reading inside the day", day)
	}
	if len(day[0]) > sharelink.MaxBuckets {
		t.Fatal("more buckets than the bound")
	}
}

func TestShareReadingsIncludeOwnershipInstantAndExcludeFutureSamples(t *testing.T) {
	api, db := newShareReadingsApi(t)
	now := time.Now().UTC()
	owned := now.Truncate(5 * time.Minute).Add(-9 * time.Minute)
	seedShareReading(t, db, "tenant-a", "pump-1", "temp", owned.Add(-time.Second), shareNum(100))
	seedShareReading(t, db, "tenant-a", "pump-1", "temp", owned, shareNum(5))
	seedShareReading(t, db, "tenant-a", "pump-1", "temp", now.Add(10*time.Minute), shareNum(200))

	series := []sharelink.SeriesRead{{DeviceToken: "pump-1", Measurement: "temp", ReadableFrom: owned}}
	latest := readShare(t, api, "tenant-a", sharelink.ReadingsInput{Series: series})
	if len(latest) != 1 || len(latest[0]) != 1 || latest[0][0].Value != 5 || !latest[0][0].Time.Equal(owned) {
		t.Fatalf("latest = %+v, want just the value at the ownership instant", latest)
	}
	history := readShare(t, api, "tenant-a", sharelink.ReadingsInput{Series: series, Preset: sharelink.Hour})
	if len(history) != 1 || len(history[0]) != 1 || history[0][0].Value != 5 {
		t.Fatalf("history = %+v, want just the bucket containing the ownership reading", history)
	}
}
