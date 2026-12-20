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

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/test/msgtest"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestRecordESIMObservation(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&Device{}, &DeviceESIM{}, &DeviceReplacement{}, &rdb.AuditEvent{}))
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
	seed := ESIMInventory{EID: &eid, ICCID: strp("8947010000123456784F"), ActiveProfile: strp("old profile"),
		ConnectivityProvider: strp("old provider"), Source: ESIMOperatorSeed, ObservedAt: &seedAt}
	report := ESIMInventory{EID: &eid, ICCID: strp("89470100001234567853"), Source: ESIMDeviceReport, ObservedAt: &reportAt}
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
	require.NoError(t, loadESIM(db.WithContext(ctx), fresh))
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

	// The old pod saves its old shape. A new pod can also save a stale Device
	// loaded before inventory was written.
	require.NoError(t, db.WithContext(ctx).Table("devices").Save(&old).Error)
	stale.Name = sql.NullString{String: "renamed", Valid: true}
	require.NoError(t, db.WithContext(ctx).Save(stale).Error)
	require.NoError(t, db.WithContext(ctx).First(fresh, old.ID).Error)
	require.NoError(t, loadESIM(db.WithContext(ctx), fresh))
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
	require.Equal(t, "create", audit[0].Operation)
	require.Equal(t, "update", audit[1].Operation)
	for _, event := range audit {
		require.Equal(t, "device_esim", event.TableName)
		require.Equal(t, strconv.FormatUint(uint64(old.ID), 10), event.EntityPK)
		require.False(t, event.OccurredTime.Before(seedAt))
		require.Empty(t, event.EntityLabel)
		wire, err := json.Marshal(event)
		require.NoError(t, err)
		require.NotContains(t, string(wire), eid)
		require.NotContains(t, string(wire), *seed.ICCID)
		require.NotContains(t, string(wire), *report.ICCID)
	}
	// Even a projection of inventory without its parent Device must redact
	// identifiers in generic JSON. The GraphQL projection is field-authorized.
	wire, err := json.Marshal(fresh.ESIM)
	require.NoError(t, err)
	require.Contains(t, string(wire), string(ESIMDeviceReport))
	require.NotContains(t, string(wire), eid)
	require.NotContains(t, string(wire), *report.ICCID)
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
		"bad ICCID check digit":        {ICCID: strp("8947010000123456785")},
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
		"894701000012345672":   "894701000012345672",
		"894701000012345672FF": "894701000012345672",
		"8947010000123456784":  "8947010000123456784", // with its check digit
		"8947010000123456784F": "8947010000123456784",
		"8947010000123456784f": "8947010000123456784",
		"89470100001234567853": "89470100001234567853", // 20 digits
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
	var row DeviceESIM
	require.NoError(t, api.RDB.DB(ctx).Where("device_id = ?", id).Limit(1).Find(&row).Error)
	return row.ESIMInventory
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
	require.Empty(t, storedESIM(t, api, ctx, a.ID))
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
	next := ESIMInventory{ICCID: strp("8947010000123456792"), Source: ESIMOperatorSeed, ObservedAt: &later}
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
	require.Equal(t, ReportRejectedReplacedUnit, refusalReason(err))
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

func TestESIMReplacementSession(t *testing.T) {
	api, ctx, device, _ := esimFixture(t)
	old := seedCredential(t, api, ctx, device.Token, "old", "old-credential-0123456789abcdefghij", true, nil)
	connect := func(cred *DeviceCredential) uint {
		t.Helper()
		connected, err := api.AuthenticateDeviceConnect(ctx, accessToken(cred.IssuedCredentialId), time.Now())
		require.NoError(t, err)
		return api.ConnectReplacement(ctx, connected)
	}
	require.Zero(t, connect(old), "a device that was never replaced")
	at := time.Now().UTC().Add(-20 * time.Hour).Truncate(time.Microsecond)
	report := ESIMInventory{ICCID: strp("8947010000123456784")}
	apply := func(segment string, stamp time.Time) error {
		return api.ApplyDeviceESIMReport(WithDeviceReportPublishTime(WithDeviceReportAppendTime(ctx, stamp), stamp), segment, report)
	}
	require.NoError(t, apply(device.Token, at.Add(-time.Second)))
	api.SessionKicker = &recordingKicker{err: context.DeadlineExceeded}
	first, err := api.ReplaceDevice(ctx, &DeviceReplaceRequest{DeviceToken: device.Token}, "operator", at)
	require.ErrorIs(t, err, ErrSessionsNotEnded)
	require.Empty(t, storedESIM(t, api, ctx, device.ID))

	_, err = api.AuthenticateDeviceConnect(ctx, accessToken(old.IssuedCredentialId), time.Now())
	require.ErrorIs(t, err, ErrCredentialNotResolved)
	require.Equal(t, first.Replacement.ID, connect(first.NewCredential))
	// The per-event check reads the same credential and never names it for the read.
	event, err := api.AuthenticateDevice(ctx, accessToken(first.NewCredential.IssuedCredentialId), time.Now())
	require.NoError(t, err)
	require.Zero(t, event.ConnectCredentialID)
	require.Zero(t, api.ConnectReplacement(ctx, event))
	incoming := messaging.DeviceReportSegment(device.Token, first.Replacement.ID)
	// No kick, and a broker clock ahead of the journal's.
	fast := at.Add(4 * time.Minute)
	require.Equal(t, ReportRejectedReplacedUnit, refusalReason(apply(device.Token, fast)))
	require.Empty(t, storedESIM(t, api, ctx, device.ID))

	seeded, err := api.SeedDeviceESIM(ctx, device.Token, ESIMInventory{ICCID: strp("8947010000123456792")})
	require.NoError(t, err)
	require.True(t, seeded)
	// A slower broker stamps the incoming unit before both journal and seed.
	slow := at.Add(-4 * time.Minute)
	require.NoError(t, apply(incoming, slow))
	require.Equal(t, ReportRejectedStale, refusalReason(apply(incoming, slow)))
	require.Equal(t, ReportRejectedReplacedUnit, refusalReason(apply(device.Token, fast)))
	got := storedESIM(t, api, ctx, device.ID)
	require.Equal(t, report.ICCID, got.ICCID)
	require.Equal(t, slow, *got.ObservedAt)

	// A second swap with an earlier clock must still win in lock order.
	api.SessionKicker = nil
	second, err := api.ReplaceDevice(ctx, &DeviceReplaceRequest{DeviceToken: device.Token}, "operator", at.Add(-time.Second))
	require.NoError(t, err)
	require.Equal(t, ReportRejectedReplacedUnit, refusalReason(apply(incoming, fast)))
	// However late: a named unit that is no longer in the field never becomes current.
	require.Equal(t, ReportRejectedReplacedUnit, refusalReason(apply(incoming, at.Add(19*time.Hour))))
	require.Empty(t, storedESIM(t, api, ctx, device.ID))
	require.Equal(t, second.Replacement.ID, connect(second.NewCredential))
	require.NoError(t, apply(messaging.DeviceReportSegment(device.Token, second.Replacement.ID), slow))

	// Rotating the credential is not a replacement: the session still belongs to the same unit.
	rotated := seedCredential(t, api, ctx, device.Token, "rotated", "new-credential-0123456789abcdefghij", true, nil)
	require.Equal(t, second.Replacement.ID, connect(rotated))
}

// A unit whose firmware only knows the ordinary topic is recorded again by itself, once no session
// opened before the swap can be open, and only on proof of when the broker accepted the report.
func TestESIMOrdinaryTopicHealsAfterAReplacement(t *testing.T) {
	require.Equal(t, 13*time.Hour, outgoingSessionLimit, "the documented wait; sessions last 12h in every release")
	api, ctx, device, _ := esimFixture(t)
	at := time.Now().UTC().Add(-20 * time.Hour).Truncate(time.Microsecond)
	_, err := api.ReplaceDevice(ctx, &DeviceReplaceRequest{DeviceToken: device.Token}, "operator", at)
	require.NoError(t, err)
	report := ESIMInventory{ICCID: strp("8947010000123456784")}
	limit := at.Add(outgoingSessionLimit)
	late := WithDeviceReportAppendTime(ctx, limit.Add(time.Hour))
	for name, c := range map[string]context.Context{
		// What a forwarder of an earlier release writes after a backlog.
		"unproven":                  late,
		"sent before, written late": WithDeviceReportPublishTime(late, at.Add(time.Hour)),
		"at the limit":              WithDeviceReportPublishTime(late, limit),
	} {
		require.Equal(t, ReportRejectedReplacedUnit, refusalReason(api.ApplyDeviceESIMReport(c, device.Token, report)), name)
		require.Empty(t, storedESIM(t, api, ctx, device.ID), name)
	}
	require.NoError(t, api.ApplyDeviceESIMReport(WithDeviceReportPublishTime(late, limit.Add(time.Microsecond)), device.Token, report))
	require.Equal(t, report.ICCID, storedESIM(t, api, ctx, device.ID).ICCID)
}

func TestESIMSQLLoggingGuardRefusesUnredactedParameters(t *testing.T) {
	conn, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer conn.Close()
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: conn}), &gorm.Config{DisableAutomaticPing: true})
	require.NoError(t, err)
	for _, safe := range []bool{false, true} {
		mock.ExpectBegin()
		mock.ExpectExec("SET LOCAL log_parameter_max_length_on_error = 0").WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery("SELECT current_setting").WillReturnRows(sqlmock.NewRows([]string{"safe"}).AddRow(safe))
		tx := db.Begin()
		require.NoError(t, tx.Error)
		err := protectESIMSQL(tx)
		if safe {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, errESIMSQLLogging)
		}
		mock.ExpectRollback()
		require.NoError(t, tx.Rollback().Error)
	}
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestESIMModelFiltersSelectRowsAndTotals(t *testing.T) {
	api, ctx, a, b := esimFixture(t)
	unobserved, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "no-esim", DeviceTypeToken: "modem"})
	require.NoError(t, err)
	ctx = auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess,
		Authorities: []string{string(auth.DeviceRead), string(auth.DeviceESIMIdentifiersRead)}})
	at := time.Now().Add(-time.Hour)
	first := ESIMInventory{EID: strp("89049032123451234512345678901235"), ICCID: strp("8947010000123456784"),
		ConnectivityProvider: strp("first carrier"), Source: ESIMDeviceReport, ObservedAt: &at}
	second := ESIMInventory{EID: strp("89049032000000000000000000001230"), ICCID: strp("8947010000123456792"),
		ConnectivityProvider: strp("second carrier"), Source: ESIMDeviceReport, ObservedAt: &at}
	for _, item := range []struct {
		device    *Device
		inventory ESIMInventory
	}{{a, first}, {b, second}} {
		changed, err := api.RecordESIMObservation(ctx, item.device.ID, item.inventory)
		require.NoError(t, err)
		require.True(t, changed)
	}
	yes, no := true, false
	for _, tc := range []struct {
		criteria DeviceSearchCriteria
		want     []uint
	}{
		{DeviceSearchCriteria{HasESIM: &yes}, []uint{a.ID, b.ID}},
		{DeviceSearchCriteria{HasESIM: &no}, []uint{unobserved.ID}},
		{DeviceSearchCriteria{ESIMProvider: second.ConnectivityProvider}, []uint{b.ID}},
		{DeviceSearchCriteria{EID: first.EID}, []uint{a.ID}},
		{DeviceSearchCriteria{ICCID: strp(*second.ICCID + "F")}, []uint{b.ID}},
		{DeviceSearchCriteria{EID: first.EID, ICCID: second.ICCID}, nil},
	} {
		page, err := api.Devices(ctx, tc.criteria)
		require.NoError(t, err)
		require.EqualValues(t, len(tc.want), page.Pagination.TotalRecords)
		var got []uint
		for _, row := range page.Results {
			got = append(got, row.ID)
		}
		require.ElementsMatch(t, tc.want, got)
	}
}

func TestESIMWarmReplicaReadsCurrentObservation(t *testing.T) {
	api, ctx, a, _ := esimFixture(t)
	kv := msgtest.NewMemoryKV()
	writer := NewCachedApi(api, &Caches{DeviceByToken: kv.NewCache()})
	api.CacheEvictor = writer
	reader := NewCachedApi(NewApi(api.RDB), &Caches{DeviceByToken: kv.NewCache()})
	at := time.Now().Add(-time.Minute)
	in := ESIMInventory{EID: strp("89049032123451234512345678901235"), Source: ESIMDeviceReport, ObservedAt: &at}
	changed, err := writer.RecordESIMObservation(ctx, a.ID, in)
	require.NoError(t, err)
	require.True(t, changed)
	warm, err := reader.DevicesByToken(ctx, []string{a.Token})
	require.NoError(t, err)
	require.Len(t, warm, 1)
	require.Equal(t, in.EID, warm[0].ESIM.EID)
	hits, deletes := kv.Gets, kv.Deletes
	at = at.Add(time.Second)
	in.EID = strp("89049032000000000000000000001230")
	changed, err = writer.RecordESIMObservation(ctx, a.ID, in)
	require.NoError(t, err)
	require.True(t, changed)
	require.Equal(t, deletes+1, kv.Deletes)
	// No broadcast reaches this replica. It still serves its local device.
	got, err := reader.DevicesByToken(ctx, []string{a.Token})
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, hits, kv.Gets)
	require.Equal(t, in.EID, got[0].ESIM.EID)
}

func TestESIMBatchBoundAndLiveJoin(t *testing.T) {
	api, ctx, a, b := esimFixture(t)
	at := time.Now().Add(-time.Minute)
	in := ESIMInventory{EID: strp("89049032123451234512345678901235"), Source: ESIMDeviceReport, ObservedAt: &at}
	changed, err := api.RecordESIMObservation(ctx, a.ID, in)
	require.NoError(t, err)
	require.True(t, changed)
	db := api.RDB.DB(ctx)
	queries := 0
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:esim_batches", func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "JOIN device_esim") {
			queries++
			require.LessOrEqual(t, len(tx.Statement.Vars), rdb.KeyBatchSize+1)
		}
	}))
	rows := []*Device{a, b, a}
	for i := 1; i <= rdb.KeyBatchSize; i++ {
		rows = append(rows, &Device{Model: gorm.Model{ID: b.ID + uint(i)}})
	}
	require.NoError(t, loadESIM(db, rows...))
	require.Equal(t, 2, queries)
	require.Equal(t, in.EID, a.ESIM.EID)
	require.Empty(t, b.ESIM)
	require.NoError(t, db.Delete(&Device{}, a.ID).Error)
	require.NoError(t, loadESIM(db, a))
	require.Empty(t, a.ESIM)
	require.Equal(t, in.EID, storedESIM(t, api, ctx, a.ID).EID)
	changed, err = api.RecordESIMObservation(ctx, b.ID, in)
	require.NoError(t, err)
	require.True(t, changed)
	require.Empty(t, storedESIM(t, api, ctx, a.ID))
}

func TestESIMImportPreservesObservation(t *testing.T) {
	api, ctx := newImportApi(t)
	require.NoError(t, api.RDB.Database.WithContext(core.WithSystemContext(ctx)).AutoMigrate(&DeviceReplacement{}))
	rows := importRows(1)
	require.EqualValues(t, 1, mustImport(t, api, ctx, rows, DeviceImportModeNone, false).Created)
	require.Zero(t, countOf(t, api, ctx, &DeviceESIM{}))
	devices, err := api.DevicesByToken(ctx, []string{rows[0].Token})
	require.NoError(t, err)
	require.Len(t, devices, 1)
	at := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	in := ESIMInventory{EID: strp("89049032123451234512345678901235"), Source: ESIMDeviceReport, ObservedAt: &at}
	changed, err := api.RecordESIMObservation(ctx, devices[0].ID, in)
	require.NoError(t, err)
	require.True(t, changed)
	for _, dry := range []bool{true, false} {
		require.EqualValues(t, 1, mustImport(t, api, ctx, rows, DeviceImportModeNone, dry).Exists)
		require.Equal(t, in, storedESIM(t, api, ctx, devices[0].ID))
	}
}

func TestESIMReportIncarnation(t *testing.T) {
	api, ctx, device, _ := esimFixture(t)
	api.TokenQuarantine = &quarantineTestBroker{}
	db := api.RDB.DB(ctx)
	opened := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	require.NoError(t, db.AutoMigrate(&DeviceTokenIncarnation{}))
	require.NoError(t, db.Create(&DeviceTokenIncarnation{
		TenantId: device.TenantId, Token: device.Token, Generation: 1,
		DeviceId: &device.ID, OpenedAt: &opened,
	}).Error)
	in := ESIMInventory{ICCID: strp("8947010000123456784")}
	apply := func(at time.Time) error {
		return api.ApplyDeviceESIMReport(WithDeviceReportAppendTime(ctx, at), device.Token, in)
	}
	require.Error(t, apply(time.Time{}))
	require.Equal(t, ReportRejectedStale, refusalReason(apply(opened)))
	require.Nil(t, storedESIM(t, api, ctx, device.ID).ObservedAt)
	at := opened.Add(time.Second)
	require.NoError(t, apply(at))
	require.Equal(t, ReportRejectedStale, refusalReason(apply(at)))
	saved := storedESIM(t, api, ctx, device.ID)
	require.Equal(t, ESIMDeviceReport, saved.Source)
	require.Equal(t, at, *saved.ObservedAt)
	require.NoError(t, db.Model(device).Update("disabled_at", at).Error)
	require.Equal(t, ReportRejectedDeviceDisabled, refusalReason(apply(at.Add(time.Second))))
	require.Equal(t, saved, storedESIM(t, api, ctx, device.ID))
}

// 🔴 A disable can commit between the report's own check and the device row lock, so the write
// re-checks under the lock. Calling the writer directly skips the earlier check: this fails the
// moment the re-check is removed.
func TestESIMReportWriterRechecksDisabledUnderTheLock(t *testing.T) {
	api, ctx, device, _ := esimFixture(t)
	db := api.RDB.DB(ctx)
	at := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	require.NoError(t, db.Model(device).Update("disabled_at", at).Error)
	observed := at.Add(time.Second)
	recorded, err := api.RecordESIMObservation(ctx, device.ID, ESIMInventory{
		ICCID: strp("8947010000123456784"), Source: ESIMDeviceReport, ObservedAt: &observed,
	})
	require.Equal(t, ReportRejectedDeviceDisabled, refusalReason(err))
	require.False(t, recorded)
	require.Nil(t, storedESIM(t, api, ctx, device.ID).ObservedAt)

	// An operator's seed is not a device report and is still recorded for a disabled device.
	recorded, err = api.RecordESIMObservation(ctx, device.ID, ESIMInventory{
		ICCID: strp("8947010000123456784"), Source: ESIMOperatorSeed, ObservedAt: &observed,
	})
	require.NoError(t, err)
	require.True(t, recorded)
}

// The real erasure fence, not a fake: a report for a tenant being erased is refused with
// ErrTenantPurged and writes nothing, and the same report is applied once the fence is released.
func TestESIMReportRefusedByTheErasureFenceThenAppliedWhenReleased(t *testing.T) {
	api, ctx, device, _ := esimFixture(t)
	require.NoError(t, api.RDB.Database.AutoMigrate(&rdb.PurgedTenant{}))
	require.NoError(t, rdb.RegisterTenantFence(api.RDB.Database))
	in := ESIMInventory{ICCID: strp("8947010000123456784")}
	apply := func(at time.Time) error {
		return api.ApplyDeviceESIMReport(WithDeviceReportAppendTime(ctx, at), device.Token, in)
	}
	tenant, _ := core.TenantFromContext(ctx)
	now := time.Now().UTC()
	fence := rdb.PurgedTenant{Token: tenant, Epoch: now, PlantedAt: now}
	sys := api.RDB.DB(core.WithSystemContext(ctx))
	require.NoError(t, sys.Create(&fence).Error)

	require.ErrorIs(t, apply(now.Add(-time.Second)), rdb.ErrTenantPurged)
	require.Nil(t, storedESIM(t, api, ctx, device.ID).ObservedAt, "a fenced report wrote inventory")

	done := now.Add(time.Minute)
	require.NoError(t, sys.Model(&rdb.PurgedTenant{}).Where("token = ?", tenant).Update("completed_at", done).Error)
	require.NoError(t, apply(now.Add(-time.Second)), "counterweight: a released fence lets the report through")
	require.NotNil(t, storedESIM(t, api, ctx, device.ID).ObservedAt)
}

// A unit its topic identifies has its first report recorded however far apart the clocks are, and
// the time recorded for it is never one that has not happened.
func TestESIMFirstReportOfANamedUnitIgnoresClocks(t *testing.T) {
	for name, skew := range map[string]time.Duration{"broker far ahead": time.Hour, "broker far behind": -100 * time.Hour} {
		t.Run(name, func(t *testing.T) {
			api, ctx, device, _ := esimFixture(t)
			// A second back: SQLite stamps the swap with this value as is, and a seed within the same
			// microsecond would be dated before it (Postgres stamps both with clock_timestamp()).
			res, err := api.ReplaceDevice(ctx, &DeviceReplaceRequest{DeviceToken: device.Token}, "operator", time.Now().Add(-time.Second))
			require.NoError(t, err)
			seeded, err := api.SeedDeviceESIM(ctx, device.Token, ESIMInventory{ICCID: strp("8947010000123456792")})
			require.NoError(t, err)
			require.True(t, seeded)
			report := ESIMInventory{ICCID: strp("8947010000123456784")}
			segment := messaging.DeviceReportSegment(device.Token, res.Replacement.ID)
			stamp := time.Now().UTC().Add(skew).Truncate(time.Microsecond)
			require.NoError(t, api.ApplyDeviceESIMReport(WithDeviceReportAppendTime(ctx, stamp), segment, report))
			got := storedESIM(t, api, ctx, device.ID)
			require.Equal(t, report.ICCID, got.ICCID)
			require.False(t, got.ObservedAt.After(time.Now()), "recorded as observed in the future: %v", got.ObservedAt)
			if skew < 0 {
				require.True(t, got.ObservedAt.Equal(stamp))
				return
			}
			// Only the first: a later one dated ahead would block every report until then.
			require.ErrorIs(t, api.ApplyDeviceESIMReport(WithDeviceReportAppendTime(ctx, stamp.Add(time.Second)), segment, report),
				ErrESIMObservationInFuture)
			// Once the broker's clock is right its reports are recorded again.
			require.NoError(t, api.ApplyDeviceESIMReport(WithDeviceReportAppendTime(ctx, time.Now().Add(time.Second)), segment, report))
		})
	}
}

// The ordinary topic counts from the later of the swap and the moment the last re-enabled
// credential of the outgoing unit went, and never while one is enabled.
func TestESIMOrdinaryTopicCountsFromTheRelease(t *testing.T) {
	swap := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	released := swap.Add(5 * time.Hour)
	latest := DeviceReplacement{OccurredTime: swap}
	latest.ID = 7
	proof := func(published time.Time) esimReportProof { return esimReportProof{publishedAt: published} }

	require.True(t, proof(swap.Add(outgoingSessionLimit+time.Second)).fromUnitAfter(latest))
	latest.PriorUnitEnabled = true
	require.False(t, proof(swap.Add(100*time.Hour)).fromUnitAfter(latest), "never while one is enabled")
	latest.PriorUnitEnabled = false
	latest.PriorUnitReleasedAt = &released
	require.False(t, proof(swap.Add(outgoingSessionLimit+time.Second)).fromUnitAfter(latest))
	require.True(t, proof(released.Add(outgoingSessionLimit+time.Second)).fromUnitAfter(latest))
	require.False(t, esimReportProof{}.fromUnitAfter(latest), "no proof of publish time is never enough")
	early := swap.Add(-time.Hour)
	latest.PriorUnitReleasedAt = &early
	require.False(t, proof(swap.Add(outgoingSessionLimit-time.Second)).fromUnitAfter(latest), "a release before the swap moves nothing")
}
