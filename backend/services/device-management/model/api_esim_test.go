// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestRecordESIMObservation(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&Device{}, &DeviceReplacement{}, &rdb.AuditEvent{}))
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, rdb.RegisterAuditJournal(db))
	api := NewApi(&rdb.RdbManager{Database: db})
	ctx := core.WithTenant(context.Background(), "inventory-tenant")
	// A replica with the old model inserts using only its known columns.
	type oldDevice struct {
		gorm.Model
		rdb.TenantScoped
		rdb.TokenReference
	}
	old := oldDevice{TokenReference: rdb.TokenReference{Token: "modem"}}
	require.NoError(t, db.WithContext(ctx).Table("devices").Create(&old).Error)
	stale := &Device{}
	require.NoError(t, db.WithContext(ctx).First(stale, old.ID).Error)
	require.Nil(t, stale.ESIM.ObservedAt)

	eid := "89049032123451234512345678901235"
	seedAt := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	reportAt := seedAt.Add(time.Second)
	afterReport := reportAt.Add(time.Second)
	seed := ESIMInventory{EID: &eid, ICCID: strp("8947010000123456784F"), ActiveProfile: strp("old profile"),
		ConnectivityProvider: strp("old provider"), Source: ESIMOperatorSeed, ObservedAt: &seedAt}
	report := ESIMInventory{EID: &eid, ICCID: strp("89470100001234567850"), Source: ESIMDeviceReport, ObservedAt: &reportAt}
	apply := func(ctx context.Context, in ESIMInventory, want bool) {
		t.Helper()
		changed, err := api.RecordESIMObservation(ctx, old.ID, in)
		require.NoError(t, err)
		require.Equal(t, want, changed)
	}
	operator := auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "inventory-tenant", Username: "operator"})
	apply(operator, seed, true)
	apply(core.WithTenant(context.Background(), "different-tenant"), report, false)
	apply(ctx, report, true)

	fresh := &Device{}
	require.NoError(t, db.WithContext(ctx).First(fresh, old.ID).Error)
	require.Equal(t, report.ICCID, fresh.ESIM.ICCID)
	require.Nil(t, fresh.ESIM.ActiveProfile, "replacement ICCID inherited the old profile")
	require.Nil(t, fresh.ESIM.ConnectivityProvider, "replacement ICCID inherited the old provider")

	t.Run("exact filters require permission before returning data", func(t *testing.T) {
		reader := auth.WithClaims(ctx, &auth.Claims{
			TokenType: auth.TokenTypeAccess, Tenant: "inventory-tenant", Authorities: []string{string(auth.DeviceRead)},
		})
		for _, criteria := range []DeviceSearchCriteria{{EID: report.EID}, {ICCID: report.ICCID}} {
			result, err := api.Devices(reader, criteria)
			require.ErrorIs(t, err, auth.ErrForbidden)
			require.Nil(t, result)
		}
	})
	t.Run("exact filters are tenant scoped", func(t *testing.T) {
		other := auth.WithClaims(core.WithTenant(context.Background(), "different-tenant"), &auth.Claims{
			TokenType: auth.TokenTypeAccess, Tenant: "different-tenant",
			Authorities: []string{string(auth.DeviceRead), string(auth.DeviceESIMIdentifiersRead)},
		})
		result, err := api.Devices(other, DeviceSearchCriteria{ICCID: report.ICCID})
		require.NoError(t, err)
		require.Empty(t, result.Results)
		require.Zero(t, result.Pagination.TotalRecords)
	})

	staleReport := seed
	staleReport.Source = ESIMDeviceReport
	apply(ctx, staleReport, false)
	staleReport.ObservedAt = &reportAt
	apply(ctx, staleReport, false)
	seed.ObservedAt = &afterReport
	apply(operator, seed, false)

	// The old pod saves its old shape. A new pod can also save a stale Device
	// loaded before inventory was written.
	require.NoError(t, db.WithContext(ctx).Table("devices").Save(&old).Error)
	stale.Name = sql.NullString{String: "renamed", Valid: true}
	require.NoError(t, db.WithContext(ctx).Save(stale).Error)
	require.NoError(t, db.WithContext(ctx).First(fresh, old.ID).Error)
	require.Equal(t, stale.Name, fresh.Name)
	require.Equal(t, report, fresh.ESIM)
	cached, err := json.Marshal(fresh)
	require.NoError(t, err)
	require.NotContains(t, string(cached), eid)
	require.NotContains(t, string(cached), *report.ICCID)

	var audit []rdb.AuditEvent
	require.NoError(t, db.WithContext(ctx).Where("actor IN ?", []string{"operator", "DEVICE_REPORT"}).Order("id").Find(&audit).Error)
	require.Len(t, audit, 2)
	require.Equal(t, "operator", audit[0].Actor)
	require.Equal(t, "DEVICE_REPORT", audit[1].Actor)
	for _, event := range audit {
		require.Equal(t, "update", event.Operation)
		require.Equal(t, strconv.FormatUint(uint64(old.ID), 10), event.EntityPK)
		require.False(t, event.OccurredTime.Before(seedAt))
		require.Empty(t, event.EntityLabel)
	}
}

func TestESIMValidation(t *testing.T) {
	api := &Api{}
	ctx := core.WithTenant(context.Background(), "inventory-tenant")
	observedAt := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	iccid := strp("8947010000123456784")
	for name, in := range map[string]ESIMInventory{
		"EID with a letter":            {EID: strp("8904903212345123451234567890123X")},
		"EID with wrong check digits":  {EID: strp("89049032123451234512345678901234")},
		"short EID":                    {EID: strp("8904903212345123451234567890123")},
		"empty EID":                    {EID: strp(""), ICCID: iccid},
		"ICCID with a letter":          {ICCID: strp("894701000012345678X")},
		"17 digit ICCID":               {ICCID: strp("89470100001234567")},
		"21 digit ICCID":               {ICCID: strp("894701000012345678412")},
		"empty ICCID":                  {ICCID: strp("")},
		"identifier in profile":        {ICCID: iccid, ActiveProfile: strp("profile 8947010000123456784")},
		"identifier in provider":       {ICCID: iccid, ConnectivityProvider: strp("8947010000123456784")},
		"18 digit identifier":          {ICCID: iccid, ConnectivityProvider: strp("894701000012345678")},
		"grouped identifier":           {ICCID: iccid, ConnectivityProvider: strp("8947 0100 0012 3456 784")},
		"punctuated identifier":        {ICCID: iccid, ActiveProfile: strp("89.47-01.00-00.12-34.56-78.4")},
		"fullwidth digits":             {ICCID: iccid, ActiveProfile: strp("\uff18\uff19\uff14\uff17\uff10\uff11\uff10\uff10\uff10\uff10\uff11\uff12\uff13\uff14\uff15\uff16\uff17\uff18\uff14")},
		"empty label":                  {ICCID: iccid, ActiveProfile: strp("")},
		"label with surrounding space": {ICCID: iccid, ConnectivityProvider: strp("carrier ")},
		"oversized label":              {ICCID: iccid, ConnectivityProvider: strp(strings.Repeat("A", 129))},
	} {
		t.Run(name, func(t *testing.T) {
			in.ObservedAt = &observedAt
			in.Source = ESIMDeviceReport
			_, err := api.RecordESIMObservation(ctx, 1, in)
			var refusal *integrity.Refusal
			require.ErrorAs(t, err, &refusal)
			for _, value := range []*string{in.EID, in.ICCID, in.ActiveProfile, in.ConnectivityProvider} {
				if value != nil && *value != "" {
					require.NotContains(t, err.Error(), *value)
				}
			}
		})
	}

	// Cards are issued and reported in every one of these forms.
	for given, stored := range map[string]string{
		"894701000012345678":   "894701000012345678",  // no check digit
		"894701000012345678FF": "894701000012345678",  // as read from the card
		"8947010000123456784":  "8947010000123456784", // with its check digit
		"8947010000123456784F": "8947010000123456784",
		"8947010000123456784f": "8947010000123456784",
		"8947010000123456785":  "8947010000123456785",  // fails the check digit, and is accepted
		"89470100001234567850": "89470100001234567850", // 20 digits
	} {
		got, err := canonicalESIMIdentifiers(nil, &given)
		require.NoError(t, err, given)
		require.Equal(t, stored, *got)
	}
	require.True(t, validESIMLabel(strp("Carrier 5G plan 2026-12")))
	require.True(t, validESIMLabel(strp(strings.Repeat("é", 128))))

	future := time.Now().Add(time.Hour)
	_, err := api.RecordESIMObservation(ctx, 1, ESIMInventory{ICCID: iccid, Source: ESIMDeviceReport, ObservedAt: &future})
	require.ErrorContains(t, err, "future")
}

// esimFixture is a tenant with two devices, on the replacement harness because it enforces
// foreign keys. The unique indexes exist only in the migration chain, so what refuses a
// duplicate here is the writer's own check; the PostgreSQL test covers the indexes.
func esimFixture(t *testing.T) (*Api, context.Context, *Device, *Device) {
	t.Helper()
	api, ctx := replacementTestApi(t)
	_, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "modem"})
	require.NoError(t, err)
	var devices []*Device
	for _, token := range []string{"modem-a", "modem-b"} {
		device, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: token, DeviceTypeToken: "modem"})
		require.NoError(t, err)
		devices = append(devices, device)
	}
	return api, ctx, devices[0], devices[1]
}

func storedESIM(t *testing.T, api *Api, ctx context.Context, id uint) ESIMInventory {
	t.Helper()
	var device Device
	require.NoError(t, api.RDB.DB(ctx).First(&device, id).Error)
	return device.ESIM
}

func TestESIMIdentifierBelongsToOneDevice(t *testing.T) {
	api, ctx, a, b := esimFixture(t)
	eid, iccid := strp("89049032123451234512345678901235"), strp("8947010000123456784")
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	later := at.Add(time.Hour)
	_, err := api.RecordESIMObservation(ctx, a.ID, ESIMInventory{EID: eid, ICCID: iccid, Source: ESIMDeviceReport, ObservedAt: &at})
	require.NoError(t, err)
	own := ESIMInventory{ICCID: strp("8947010000123456792"), Source: ESIMDeviceReport, ObservedAt: &at}
	changed, err := api.RecordESIMObservation(ctx, b.ID, own)
	require.NoError(t, err)
	require.True(t, changed)

	for name, duplicate := range map[string]ESIMInventory{
		"EID": {EID: eid}, "ICCID": {ICCID: iccid}, "padded ICCID": {ICCID: strp(*iccid + "F")},
	} {
		t.Run(name, func(t *testing.T) {
			duplicate.Source, duplicate.ObservedAt = ESIMDeviceReport, &later
			changed, err := api.RecordESIMObservation(ctx, b.ID, duplicate)
			require.ErrorIs(t, err, ErrESIMIdentifierInUse)
			require.False(t, changed)
			require.NotContains(t, err.Error(), *iccid)
			require.Equal(t, own, storedESIM(t, api, ctx, b.ID))
			// A stale duplicate would have changed nothing, so it is not an error.
			duplicate.ObservedAt = &at
			changed, err = api.RecordESIMObservation(ctx, b.ID, duplicate)
			require.NoError(t, err)
			require.False(t, changed)
		})
	}

	// The device that holds an identifier may report it again.
	changed, err = api.RecordESIMObservation(ctx, a.ID, ESIMInventory{EID: eid, ICCID: iccid, Source: ESIMDeviceReport, ObservedAt: &later})
	require.NoError(t, err)
	require.True(t, changed)

	// Deleting the holder frees them.
	_, err = api.DeleteDevice(ctx, a.Token)
	require.NoError(t, err)
	changed, err = api.RecordESIMObservation(ctx, b.ID, ESIMInventory{EID: eid, ICCID: iccid, Source: ESIMDeviceReport, ObservedAt: &later})
	require.NoError(t, err)
	require.True(t, changed)
}

func TestESIMSnapshotDropsOmittedValues(t *testing.T) {
	api, ctx, a, _ := esimFixture(t)
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	later := at.Add(time.Hour)
	_, err := api.RecordESIMObservation(ctx, a.ID, ESIMInventory{EID: strp("89049032123451234512345678901235"),
		ICCID: strp("8947010000123456784"), ActiveProfile: strp("metering"), Source: ESIMDeviceReport, ObservedAt: &at})
	require.NoError(t, err)
	next := ESIMInventory{ICCID: strp("8947010000123456792"), Source: ESIMDeviceReport, ObservedAt: &later}
	_, err = api.RecordESIMObservation(ctx, a.ID, next)
	require.NoError(t, err)
	require.Equal(t, next, storedESIM(t, api, ctx, a.ID))
}

func TestReplaceDeviceForgetsTheOutgoingUnitsESIM(t *testing.T) {
	api, ctx, a, b := esimFixture(t)
	eid, iccid := strp("89049032123451234512345678901235"), strp("8947010000123456784")
	reported := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	_, err := api.RecordESIMObservation(ctx, a.ID, ESIMInventory{EID: eid, ICCID: iccid,
		Source: ESIMDeviceReport, ObservedAt: &reported})
	require.NoError(t, err)

	replacedAt := reported.Add(time.Hour)
	result, err := api.ReplaceDevice(ctx, &DeviceReplaceRequest{DeviceToken: a.Token}, "operator", replacedAt)
	require.NoError(t, err)
	require.Equal(t, ESIMInventory{}, result.Device.ESIM)
	require.Equal(t, ESIMInventory{}, storedESIM(t, api, ctx, a.ID))

	// A report the outgoing unit sent before the swap may still be queued.
	queued := replacedAt.Add(-time.Minute)
	changed, err := api.RecordESIMObservation(ctx, a.ID, ESIMInventory{ICCID: iccid, Source: ESIMDeviceReport, ObservedAt: &queued})
	require.NoError(t, err)
	require.False(t, changed)
	require.Equal(t, ESIMInventory{}, storedESIM(t, api, ctx, a.ID))

	// The incoming unit can be seeded, and the old one can go into service elsewhere.
	after := replacedAt.Add(time.Minute)
	changed, err = api.RecordESIMObservation(ctx, a.ID, ESIMInventory{ICCID: strp("8947010000123456792"), Source: ESIMOperatorSeed, ObservedAt: &after})
	require.NoError(t, err)
	require.True(t, changed)
	changed, err = api.RecordESIMObservation(ctx, b.ID, ESIMInventory{EID: eid, ICCID: iccid, Source: ESIMDeviceReport, ObservedAt: &after})
	require.NoError(t, err)
	require.True(t, changed)
}
