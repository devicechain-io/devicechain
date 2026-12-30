// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-fleet/schema"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

func readyCell(now time.Time) (InventoryRecord, Placement) {
	r := observedInstance(now)
	r.Adopted, r.Spec.TLS, r.Spec.Host = true, true, "console.example.org"
	r.Spec.MQTTExposure, r.Spec.MQTTHost = "gateway", "mqtt.example.org"
	return r, Placement{ID: "global-a", Token: "local", Binding: r.Binding,
		HTTPS: "https://console.example.org", MQTT: "mqtts://mqtt.example.org:8883"}
}

func TestPlacementPinsInstance(t *testing.T) {
	now := time.Now()
	r, p := readyCell(now)
	require.NoError(t, p.check(r.Project, r, now, time.Minute))
	r.Binding.InstanceUID = "replacement"
	require.ErrorIs(t, p.check(r.Project, r, now, time.Minute), ErrStaleBinding)
}

func TestPlacementApprovedAddresses(t *testing.T) {
	now := time.Now()
	r, p := readyCell(now)
	for _, bad := range []string{"http://console.example.org", "https://elsewhere.org", "https://console.example.org@evil.org"} {
		q := p
		q.HTTPS = bad
		require.ErrorIs(t, q.check(r.Project, r, now, time.Minute), ErrStaleBinding)
	}
	p.MQTT = "mqtts://elsewhere.org:8883"
	require.ErrorIs(t, p.check(r.Project, r, now, time.Minute), ErrStaleBinding)
}

func placementFixture(t *testing.T) (placements, Placement) {
	db := grantFixture(t).DB
	require.NoError(t, db.AutoMigrate(&rdb.AuditEvent{}))
	for _, m := range schema.Migrations {
		if m.ID == "20270701000001" {
			require.NoError(t, m.Migrate(db))
			require.NoError(t, m.Migrate(db))
		}
	}
	a, _ := previewActor(t.Context(), "test")
	d := placements{db, "project-a", a}
	_, p := readyCell(time.Now())
	require.NoError(t, d.insert(p))
	return d, p
}

func TestPlacementProjectRead(t *testing.T) {
	d, p := placementFixture(t)
	got, err := d.get(p.ID)
	require.NoError(t, err)
	require.Equal(t, p, got)
	d.project = "project-b"
	_, err = d.get(p.ID)
	require.ErrorIs(t, err, ErrNotFound)
	page, err := d.list("", 1)
	require.NoError(t, err)
	require.Empty(t, page)
	_, err = d.retire(p.ID, false)
	require.ErrorIs(t, err, ErrNotFound)
}

func TestPlacementSingleHome(t *testing.T) {
	d, p := placementFixture(t)
	require.ErrorIs(t, d.insert(p), ErrPlacementConflict)
	p.Binding.InstanceUID = "other"
	require.ErrorIs(t, d.insert(p), ErrPlacementConflict)
	p.ID = "global-b"
	require.NoError(t, d.insert(p))
	page, err := d.list("global-a", 1)
	require.NoError(t, err)
	require.Equal(t, []Placement{p}, page)
}

func TestPlacementRetirementPair(t *testing.T) {
	d, p := placementFixture(t)
	require.Error(t, d.rows().Where("id = ?", p.ID).Update("retired_at", time.Now()).Error)
	require.Error(t, d.rows().Where("id = ?", p.ID).Update("retired_by", "{}").Error)
}

func TestPlacementRetirementPermanent(t *testing.T) {
	d, p := placementFixture(t)
	first, err := d.retire(p.ID, false)
	require.NoError(t, err)
	replay, err := d.retire(p.ID, false)
	require.NoError(t, err)
	require.Equal(t, first, replay)
	p.Binding.InstanceUID = "other"
	require.ErrorIs(t, d.insert(p), ErrPlacementConflict)
	got, err := d.get(p.ID)
	require.NoError(t, err)
	require.NotNil(t, got.RetiredAt)
	var count int64
	require.NoError(t, d.tx.Table("provider_placements").Where("registered_by IS NOT NULL AND retired_by IS NOT NULL").Count(&count).Error)
	require.EqualValues(t, 1, count)
}
