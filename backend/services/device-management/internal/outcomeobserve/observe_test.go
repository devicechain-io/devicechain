// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package outcomeobserve

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/outcome"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	re "github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// doorStore, when set, replaces door's in-memory store with a migrated one.
var doorStore func(*testing.T) *rdb.RdbManager

func door(t *testing.T) (*fixture, *model.Api, outcome.Batch) {
	f := setup(t)
	mgr := &rdb.RdbManager{}
	if doorStore != nil {
		mgr = doorStore(t)
	} else {
		mgr.Database = sqlitetest.OpenMemory(t, nil)
		require.NoError(t, mgr.Database.AutoMigrate(&rdb.PurgedTenant{}, &model.DeviceReplacement{}, &model.UnitReplacement{}))
	}
	db := mgr.Database
	const spec = `{"groupToken":"g","groupVersion":1,"deviceToken":"thermostat","profileVersion":"room@1",
	"measurement":"temp","unit":"C","scale":10,"plausibleMin":-400,"plausibleMax":600,
	"settingMeasurement":{"name":"setting","unit":"C","scale":1},"minProgress":2,"responseDeadlineSeconds":900,
	"configKey":"heat","settingUnit":"C","settingType":"LONG","direction":"DIRECT","low":200,"high":220,
	"minSetting":15,"maxSetting":25,"step":2,"maxAgeSeconds":300,"minIntervalSeconds":1800,
	"settleSeconds":60,"maxPosts":4,"maxMovement":8}`
	body := `{"heat":21}`
	digest := model.ConfigurationDigest([]byte(body))
	at := sample().OccurredTime.Add(-time.Hour)
	rows := []any{
		&model.EntityGroup{TokenReference: rdb.TokenReference{Token: "g"}, MemberType: "device", MembershipMode: "dynamic"},
		&model.EntityGroupVersion{EntityGroupId: 1, Version: 1, MemberType: "device", Selector: `!("excluded" in attr)`},
		&model.DeviceProfile{TokenReference: rdb.TokenReference{Token: "room"}, ActiveVersion: sql.NullInt32{Int32: 1, Valid: true}},
		&model.DeviceProfileVersion{DeviceProfileId: 1, Version: 1, Snapshot: []byte(`{"configuration":[{"key":"heat","valueType":"LONG"}],
		"outcome":{"profileVersion":"room@1","measurement":"temp","unit":"C","scale":10,"plausibleMin":-400,"plausibleMax":600,
		"settingMeasurement":{"name":"setting","unit":"C","scale":1},"minProgress":2,"responseDeadlineSeconds":900,
		"configKey":"heat","settingUnit":"C","settingType":"LONG","direction":"DIRECT","minSetting":15,"maxSetting":25,
		"step":2,"maxAgeSeconds":300,"minIntervalSeconds":1800,"settleSeconds":60,"maxPosts":4,"maxMovement":8},
		"metrics":[{"ID":11,"MetricKey":"temp","DataType":"DOUBLE","Unit":{"Valid":true,"String":"C"}},
		{"ID":12,"MetricKey":"setting","DataType":"INT","Unit":{"Valid":true,"String":"C"}}]}`)},
		&model.DeviceType{TokenReference: rdb.TokenReference{Token: "thermostats"}, ProfileId: new(uint(1))},
		&model.Device{Model: gorm.Model{ID: 7}, TokenReference: rdb.TokenReference{Token: "thermostat"}, DeviceTypeId: 1},
		&model.EntityAttribute{EntityType: "device", EntityId: 7, Scope: "SHARED", AttrKey: "heat", ValueType: "LONG", Value: sql.NullString{String: "21", Valid: true}},
		&model.AttributeGeneration{DeviceId: 7, Scope: "SHARED", AttrKey: "heat", Generation: 9},
		&model.DeviceConfigurationRevision{CreatedAt: at.Add(-time.Minute), DeviceId: 7, Revision: 2, Document: body, Digest: digest},
		&model.DeviceConfigurationReport{DeviceId: 7, Revision: 2, Digest: digest, Status: "APPLIED", Source: "REPORT", CreatedAt: at},
		&model.DeviceConfigurationState{DeviceId: 7, CapturedRevision: sql.NullInt64{Int64: 2, Valid: true},
			CapturedStatus: sql.NullString{String: "APPLIED", Valid: true}, CapturedReportedAt: sql.NullTime{Time: at, Valid: true},
			CaptureCompleteSince: sql.NullTime{Time: at, Valid: true}, ReportedRevision: sql.NullInt64{Int64: 2, Valid: true},
			ReportedStatus: sql.NullString{String: "APPLIED", Valid: true}, ReportedDigest: sql.NullString{String: digest, Valid: true}, ReportedAt: sql.NullTime{Time: at, Valid: true}},
	}
	if doorStore == nil {
		require.NoError(t, db.AutoMigrate(rows...))
		require.NoError(t, rdb.RegisterTenantScoping(db))
		require.NoError(t, rdb.RegisterTokenGrammar(db))
	}
	seed(t, db.WithContext(f.ctx), rows...)
	api := &model.Api{RDB: mgr, IntentSeam: intentseam.New()}
	api.OutcomeObserver = func(ctx context.Context, b outcome.Batch) outcome.Answer {
		return Observe(ctx, api, f.manager, b)
	}
	return f, api, outcome.Batch{After: f.start, Targets: []outcome.Target{{Token: "trial", Version: 1, Spec: spec, Incarnation: 7}}}
}

// seed writes rows as they stand. PostgreSQL's write guards want each row's own protocol. The database
// is this test's own, so it turns off those it can and carries the attribute writer's marker.
func seed(t *testing.T, db *gorm.DB, rows ...any) {
	t.Helper()
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		if tx.Name() == "postgres" {
			for _, set := range []string{
				"SET LOCAL session_replication_role = replica",
				"SET LOCAL devicechain.attr_protocol = '1'",
				`ALTER TABLE "device-management".device_replacements DISABLE TRIGGER USER`,
			} {
				if err := tx.Exec(set).Error; err != nil {
					return err
				}
			}
		}
		for _, row := range rows {
			if err := tx.Create(row).Error; err != nil {
				return err
			}
		}
		return nil
	}))
}

func TestLateReadingsCannotRebuildStep(t *testing.T) {
	for _, clock := range []string{"both", "sample", "receipt"} {
		t.Run(clock, func(t *testing.T) {
			f, api, b := door(t)
			s, err := outcome.ParseCandidate([]byte(b.Targets[0].Spec))
			require.NoError(t, err)
			for i, value := range []string{"21", "18", "19", "18", "19"} {
				e := sample()
				lag := time.Duration([]int{2, 0, 1, 3, 4}[i]) * time.Second
				entries := e.Payload.(*re.ResolvedMeasurementsPayload).Entries
				entries[0].Entries[0].Value = value
				entries[0].OccurredTime = e.OccurredTime.Add(lag)
				e.ProcessedTime = e.ProcessedTime.Add(lag + 10*time.Second)
				if clock == "receipt" {
					entries[0].OccurredTime = e.OccurredTime.Add(time.Duration(i) * time.Second)
				}
				if clock == "sample" {
					e.ProcessedTime = e.OccurredTime.Add(time.Duration(i+10) * time.Second)
				}
				entries[1].OccurredTime = e.ProcessedTime
				f.publish(t, message(t, "one", e))
				a := Observe(f.ctx, api, f.manager, b)
				require.True(t, a.Complete)
				row := a.Rows[0]
				require.Empty(t, row.Reason)
				d := outcome.Evaluate(s, row.Value, row.Window.Evidence(row.AppliedAt()), nil, e.ProcessedTime)
				require.Equal(t, i == 4, d.Action == outcome.Step, "arrival %d: %+v", i, d)
				wire, err := json.Marshal(a)
				require.NoError(t, err)
				var saved outcome.Answer
				require.True(t, outcome.Decode(string(wire), &saved))
				b.After, b.Targets[0].Window = saved.Position, saved.Rows[0].Window
			}
		})
	}
}

func TestObserveInterveningDisagreement(t *testing.T) {
	f, api, b := door(t)
	for i, value := range []string{"19", "21", "21"} {
		e := sample()
		m := e.Payload.(*re.ResolvedMeasurementsPayload).Entries
		m[0].Entries[0].Value, m[1].Entries[0].Value = "18.00", value
		m[0].OccurredTime = m[0].OccurredTime.Add(time.Duration(i) * time.Second)
		e.ProcessedTime = e.ProcessedTime.Add(time.Duration(i) * time.Second)
		f.publish(t, message(t, "one", e))
	}
	a := Observe(f.ctx, api, f.manager, b)
	require.True(t, a.Complete, "%+v", a)
	row := a.Rows[0]
	require.EqualValues(t, 9, row.KeyGeneration)
	require.Len(t, row.Window.Readings, 2)
	require.Equal(t, "18.00", row.Window.Readings[0].Raw)
	require.Equal(t, "21", row.Window.Actual.Raw)
	require.NotNil(t, row.Window.Conflict)
	require.Equal(t, "19", row.Window.Conflict.Actual.Raw)
	b.After, b.Targets[0].Window = a.Position, row.Window
	require.Equal(t, a, Observe(f.ctx, api, f.manager, b))
}

func TestObserveReplacement(t *testing.T) {
	f, api, b := door(t)
	before, err := api.InspectOutcomeTarget(f.ctx, b.Targets[0].Spec)
	require.NoError(t, err)
	released := sample().OccurredTime.Add(-2 * time.Hour)
	seed(t, api.RDB.DB(f.ctx), &model.DeviceReplacement{DeviceId: 7, RetiredCredentialTokens: []byte("[]")},
		&model.UnitReplacement{DeviceID: 7, Generation: new(uint(1)), CommandsReleased: &released, UpdatesReleased: &released})
	require.Equal(t, outcome.TargetChanged, Observe(f.ctx, api, f.manager, b).Rows[0].Reason)
	after, err := api.InspectOutcomeTarget(f.ctx, b.Targets[0].Spec)
	require.NoError(t, err)
	require.NotEqual(t, before.TargetDigest, after.TargetDigest)
	b.Targets[0].Generation = 1
	require.Empty(t, Observe(f.ctx, api, f.manager, b).Rows[0].Reason)
	require.NoError(t, api.RDB.DB(f.ctx).Model(&model.UnitReplacement{}).Where("device_id = ?", 7).Update("commands_released", nil).Error)
	require.Equal(t, outcome.TargetChanged, Observe(f.ctx, api, f.manager, b).Rows[0].Reason)
}

func TestObserveSharedHole(t *testing.T) {
	f, api, b := door(t)
	for range 3 {
		f.publish(t, message(t, "two", sample()))
	}
	require.NoError(t, f.stream.DeleteMsg(f.ctx, 2))
	require.Equal(t, outcome.Answer{Position: f.start, Reason: outcome.Unavailable}, Observe(f.ctx, api, f.manager, b))
}

// Trying the same interval again can never succeed, so the trial starts again from the present.
func TestObserveOversizedMinuteResets(t *testing.T) {
	f, api, b := door(t)
	e := sample()
	e.Source = strings.Repeat("s", 768<<10)
	msg := message(t, "one", e)
	for range 11 {
		f.publish(t, msg)
	}
	require.Equal(t, outcome.Answer{Position: f.start, Reason: outcome.ResetRequired}, Observe(f.ctx, api, f.manager, b))
}

func TestObserveOneChangedOfFour(t *testing.T) {
	f, api, b := door(t)
	for _, token := range []string{"b", "c", "d"} {
		target := b.Targets[0]
		target.Token = token
		b.Targets = append(b.Targets, target)
	}
	b.Targets[0].Incarnation++
	f.publish(t, message(t, "one", sample()))
	a := Observe(f.ctx, api, f.manager, b)
	require.True(t, a.Complete, "%+v", a)
	require.Len(t, a.Rows, 4)
	require.Empty(t, a.Rows[0].Window)
	require.Equal(t, outcome.TargetChanged, a.Rows[0].Reason)
	for _, row := range a.Rows[1:] {
		require.NotEmpty(t, row.Window.Readings)
	}
}

func TestObserveLaterPublication(t *testing.T) {
	f, api, b := door(t)
	f.publish(t, message(t, "one", sample()))
	first := b.After
	b.After = Position{}
	head := Observe(f.ctx, api, f.manager, b)
	require.True(t, head.Complete)
	later := b.Targets[0]
	later.Start, later.Window = head.Position.Sequence, head.Rows[0].Window
	b.Targets[0].Token = "earlier"
	b.After, b.Targets = first, append(b.Targets, later)
	a := Observe(f.ctx, api, f.manager, b)
	require.True(t, a.Complete)
	require.NotEmpty(t, a.Rows[0].Window.Readings)
	require.Equal(t, head.Rows[0], a.Rows[1])
	b.Targets[1].Window.Binding = "stale"
	a = Observe(f.ctx, api, f.manager, b)
	require.True(t, a.Complete)
	require.EqualValues(t, "BASELINE_CHANGED", a.Rows[1].Reason)
	require.Equal(t, head.Rows[0].Facts, a.Rows[1].Facts)
	require.Empty(t, a.Rows[1].Window)
}

func TestObserveMissingConfigurationWaits(t *testing.T) {
	f, api, b := door(t)
	require.NoError(t, api.RDB.DB(f.ctx).Where("device_id = ?", 7).Delete(&model.DeviceConfigurationRevision{}).Error)
	replaced := b.Targets[0]
	replaced.Token, replaced.Incarnation = "other", 8
	b.Targets = append(b.Targets, replaced)
	a := Observe(f.ctx, api, f.manager, b)
	require.True(t, a.Complete)
	require.Equal(t, outcome.Unavailable, a.Rows[0].Reason)
	require.Equal(t, outcome.TargetChanged, a.Rows[1].Reason)
}

func TestObserveAppliedAfterPublication(t *testing.T) {
	f, api, b := door(t)
	db := api.RDB.DB(f.ctx).Model(&model.DeviceConfigurationState{}).Where("device_id = ?", 7)
	require.NoError(t, db.Updates(map[string]any{"reported_status": "RECEIVED", "captured_status": "RECEIVED"}).Error)
	require.NoError(t, api.RDB.DB(f.ctx).Where("device_id = ?", 7).Delete(&model.DeviceConfigurationReport{}).Error)
	a := Observe(f.ctx, api, f.manager, b)
	require.Zero(t, a.Rows[0].AppliedAt())
	b.After, b.Targets[0].Window = a.Position, a.Rows[0].Window
	require.NoError(t, db.Updates(map[string]any{"reported_status": "APPLIED", "captured_status": "APPLIED"}).Error)
	_, digest, _ := strings.Cut(a.Rows[0].Digest, "#")
	seed(t, api.RDB.DB(f.ctx), &model.DeviceConfigurationReport{DeviceId: 7, Revision: 2, Digest: digest, Status: "APPLIED", Source: "REPORT"})
	f.publish(t, message(t, "one", sample()))
	row := Observe(f.ctx, api, f.manager, b).Rows[0]
	require.EqualValues(t, "BASELINE_CHANGED", row.Reason)
	require.NotZero(t, row.AppliedAt())
	require.Empty(t, row.Window)
}

type standing struct {
	model.ReviewStandingChecker
	deny bool
}

func (s standing) PrincipalSessionStanding(_ context.Context, pairs []model.PrincipalSession, required []string) (map[model.PrincipalSession]bool, error) {
	pat := model.PrincipalSession{Principal: "pat", Sid: "sid"}
	if len(pairs) == 1 && pairs[0].Sid == "" {
		// An empty sign-in must be rejected locally even with a broken checker.
		return map[model.PrincipalSession]bool{pairs[0]: true}, nil
	}
	if len(pairs) != 1 || pairs[0] != pat {
		return nil, auth.ErrForbidden
	}
	allowed := !s.deny && len(required) == 3
	for _, a := range []auth.Authority{auth.IntentActuationPolicy, auth.DeviceWrite, auth.FleetOperate} {
		allowed = allowed && slices.Contains(required, string(a))
	}
	return map[model.PrincipalSession]bool{pat: allowed}, nil
}

func (standing) PrincipalStanding(context.Context, []string, []string) (map[string]bool, error) {
	return map[string]bool{"owner": true}, nil
}

func (standing) ApproverIncarnation(_ context.Context, p model.PrincipalSession, _ []string) (string, error) {
	return p.Principal + "-" + p.Sid, nil
}

// offered is a review of door's target as it stands, and a function that freezes it as an offer.
func offered(t *testing.T, ctx context.Context, api *model.Api, b outcome.Batch) (outcome.Facts, *outcome.Review, func() outcome.Offer) {
	t.Helper()
	db := api.RDB.DB(ctx)
	var profile outcome.Profile
	raw := []byte(b.Targets[0].Spec)
	require.NoError(t, json.Unmarshal(raw, &profile))
	spec, err := outcome.Parse(raw, profile)
	require.NoError(t, err)
	facts, err := model.OutcomeFacts(db, spec)
	require.NoError(t, err)
	review := &outcome.Review{Binding: outcome.Binding{Tenant: "one", Token: "trial", Version: 1, Publisher: "owner", RequiredApprovals: 1, CompilerBuild: intent.CompilerBuild, PolicyGeneration: 1, Incarnation: 7, Baseline: facts}}
	freeze := func() outcome.Offer {
		wire, digest, err := review.Freeze(spec)
		require.NoError(t, err)
		// An approval expires by the database's clock, which counts microseconds.
		expires := time.Now().UTC().Truncate(time.Microsecond).Add(time.Hour)
		return outcome.Offer{Review: string(wire), ReviewDigest: digest, ExpiresAt: expires, Reviewers: []outcome.Reviewer{{Principal: "rae", Incarnation: "rae-session", Session: "session"}}}
	}
	return facts, review, freeze
}

func reviewFixture(t *testing.T) (context.Context, *model.Api, *outcome.Review, func() outcome.Offer) {
	f, api, b := door(t)
	ctx, review, freeze := prepareReview(t, f, api, b)
	return ctx, api, review, freeze
}

func prepareReview(t *testing.T, f *fixture, api *model.Api, b outcome.Batch) (context.Context, *outcome.Review, func() outcome.Offer) {
	ctx := f.ctx
	db := api.RDB.DB(ctx)
	api.PrincipalStanding, api.IntentActing = standing{}, true
	api.OutcomePreview = true
	require.NoError(t, db.AutoMigrate(&model.IntentExecutionPolicy{}, &model.IntentPermit{}, &model.IntentOffer{}, &model.FleetOperation{}, &model.FleetOperationLine{}, &controljournal.Policy{}, &controljournal.ActivationStage{}, &controljournal.DeliveryHold{}))
	require.NoError(t, db.Create(&model.IntentExecutionPolicy{Enabled: true}).Error)
	for _, table := range []string{"commands", "control_activation_identities", "control_activation_releases"} {
		require.NoError(t, db.Exec("CREATE TABLE "+table+" (tenant_id text, incarnation integer, epoch integer)").Error)
	}
	require.NoError(t, db.Exec("ALTER TABLE control_admission_policies ADD activation_epoch integer").Error)
	require.NoError(t, schema.OutcomeOffersSchema.Migrate(db))
	require.NoError(t, db.AutoMigrate(&model.IntentPermitDevice{}))
	require.NoError(t, schema.OutcomePermitsSchema.Migrate(db.WithContext(core.WithSystemContext(ctx))))
	require.NoError(t, schema.OutcomePostsSchema.Migrate(db.WithContext(core.WithSystemContext(ctx))))
	_, review, freeze := offered(t, ctx, api, b)
	return ctx, review, freeze
}

func TestRevokeBeforeOffer(t *testing.T) {
	ctx, api, _, freeze := reviewFixture(t)
	o := freeze()
	require.NoError(t, Revoke(ctx, api, o.ReviewDigest))
	_, err := Offer(ctx, api, o)
	require.EqualError(t, err, model.IntentExecutionTermsChanged)
}

func TestOutcomeOffer(t *testing.T) {
	ctx, api, review, freeze := reviewFixture(t)
	db := api.RDB.DB(ctx)
	o := freeze()
	refused := func(in outcome.Offer, code string) {
		t.Helper()
		terms, err := Offer(ctx, api, in)
		require.EqualError(t, err, code)
		require.Empty(t, terms)
	}
	bad := o
	bad.ExpiresAt = time.Now().Add(-time.Minute)
	refused(bad, model.IntentExecutionExpired)
	bad = o
	bad.ReviewDigest = "other"
	refused(bad, "INVALID_REVIEW")
	bad = freeze()
	bad.Reviewers[0].Session = "other"
	refused(bad, "INVALID_STANDING")
	require.NoError(t, db.Exec("INSERT INTO control_admission_policies (tenant_id, effective, requested) VALUES ('one','ENFORCE','ENFORCE')").Error)
	refused(o, model.IntentExecutionClosed)
	require.NoError(t, db.Exec("DELETE FROM control_admission_policies").Error)
	_, err := intent.Parse([]byte(o.Review))
	require.Error(t, err)
	terms, err := Offer(ctx, api, o)
	require.NoError(t, err)
	want, err := o.TermsDigest()
	require.NoError(t, err)
	require.Equal(t, want, terms)
	require.NoError(t, schema.OutcomeOffersSchema.Migrate(db))
	again, err := Offer(ctx, api, o)
	require.NoError(t, err)
	require.Equal(t, terms, again)
	review.Report.Last.Digest = "changed"
	next := freeze()
	refused(next, model.IntentExecutionTermsChanged)
	require.NoError(t, Revoke(core.WithTenant(ctx, "two"), api, o.ReviewDigest))
	refused(next, model.IntentExecutionTermsChanged)
	for range 2 {
		require.NoError(t, Revoke(ctx, api, o.ReviewDigest))
	}
	refused(o, model.IntentExecutionTermsChanged)
	_, err = Offer(ctx, api, next)
	require.NoError(t, err)
	for _, table := range []string{"intent_offers", "intent_permits", "fleet_operations", "fleet_operation_lines", "commands"} {
		var n int64
		require.NoError(t, db.Raw("SELECT COUNT(*) FROM "+table).Scan(&n).Error)
		require.Zero(t, n, table)
	}
	var revisions []model.DeviceConfigurationRevision
	require.NoError(t, db.Find(&revisions).Error)
	require.Len(t, revisions, 1)
	require.Equal(t, model.OutcomeActivation(review.Baseline)+"#"+revisions[0].Digest, review.Baseline.Digest)
	require.NoError(t, db.Model(&model.AttributeGeneration{}).Where("device_id = 7").Update("generation", 10).Error)
	refused(next, "BASELINE_CHANGED")
	require.NoError(t, db.Model(&model.AttributeGeneration{}).Where("device_id = 7").Update("generation", 9).Error)
	require.NoError(t, db.Create(&model.DeviceReplacement{DeviceId: 7, RetiredCredentialTokens: []byte("[]")}).Error)
	released := sample().OccurredTime.Add(-2 * time.Hour)
	require.NoError(t, db.Create(&model.UnitReplacement{DeviceID: 7, Generation: new(uint(1)), CommandsReleased: &released, UpdatesReleased: &released}).Error)
	refused(next, "TARGET_CHANGED")
}

func (standing) PrincipalIncarnationStanding(_ context.Context, pairs []model.PrincipalIncarnation, _ []string) (map[model.PrincipalIncarnation]bool, error) {
	return map[model.PrincipalIncarnation]bool{pairs[0]: true}, nil
}

func offeredOutcome(t *testing.T) (context.Context, *model.Api, string, string) {
	ctx, api, _, freeze := reviewFixture(t)
	o := freeze()
	terms, err := Offer(ctx, api, o)
	require.NoError(t, err)
	return starterContext(ctx, api), api, o.ReviewDigest, terms
}

func starterContext(ctx context.Context, api *model.Api) context.Context {
	api.OutcomeProfiles = []string{"room@1"}
	return auth.WithClaims(ctx, &auth.Claims{Username: "pat", Tenant: "one", TokenType: auth.TokenTypeAccess, SessionID: "sid",
		Amr: auth.AmrPasswordOTP(), MfaTime: jwt.NewNumericDate(time.Now())})
}

func TestOutcomeStartRefusesProfileRollback(t *testing.T) {
	ctx, api, digest, terms := offeredOutcome(t)
	db := api.RDB.DB(ctx)
	// Move the pointer away and back without touching configuration or reports.
	profile := db.Model(&model.DeviceProfile{}).Where("token = ?", "room")
	require.NoError(t, profile.Update("active_version", 2).Error)
	require.EqualError(t, Start(ctx, api, digest, terms), string(outcome.TargetChanged))
	require.NoError(t, profile.Updates(map[string]any{"active_version": 1, "active_since": time.Date(2035, 1, 1, 0, 0, 0, 0, time.UTC)}).Error)
	require.EqualError(t, Start(ctx, api, digest, terms), string(outcome.TargetChanged))
	var row model.OutcomeOffer
	require.NoError(t, db.Take(&row).Error)
	require.Nil(t, row.PermitId)
}

func TestOutcomeStartNeedsPersonalStanding(t *testing.T) {
	ctx, api, digest, terms := offeredOutcome(t)
	claims, _ := auth.ClaimsFromContext(ctx)
	for _, sid := range []auth.SessionID{"", "sid"} {
		claims.SessionID = sid
		api.PrincipalStanding = standing{deny: true}
		require.EqualError(t, Start(ctx, api, digest, terms), "INVALID_STANDING")
	}
	api.PrincipalStanding = standing{}
	require.NoError(t, Start(ctx, api, digest, terms))
	var row model.OutcomeOffer
	require.NoError(t, api.RDB.DB(ctx).Where("review_digest = ?", digest).Take(&row).Error)
	require.Equal(t, "pat", *row.StartedBy)
	require.Equal(t, "sid", *row.StartedSession)
}

func TestOutcomeOfferAfterClosure(t *testing.T) {
	ctx, api, review, freeze := reviewFixture(t)
	ctx = starterContext(ctx, api)
	review.Report.Last.At = time.Now().UTC().Add(-time.Minute)
	first := freeze()
	terms, err := Offer(ctx, api, first)
	require.NoError(t, err)
	require.NoError(t, Start(ctx, api, first.ReviewDigest, terms))
	review.Report.Last.At = review.Report.Last.At.Add(time.Second)
	pending := freeze() // another approved digest before Stop
	require.NoError(t, api.StopOutcomeExecution(ctx, first.ReviewDigest))
	var closed model.OutcomeOffer
	require.NoError(t, api.RDB.DB(ctx).Take(&closed).Error)
	require.NotNil(t, closed.ClosedAt)
	review.Report.Last.At = *closed.ClosedAt
	for _, stale := range []outcome.Offer{pending, freeze()} {
		_, err := Offer(ctx, api, stale)
		require.EqualError(t, err, model.IntentExecutionNeedsReview)
	}
	review.Report.Last.At = time.Now().UTC()
	fresh := freeze()
	terms, err = Offer(ctx, api, fresh)
	require.NoError(t, err)
	require.NoError(t, Start(ctx, api, fresh.ReviewDigest, terms))
}

func TestOutcomeStartRejectsPreClosureApproval(t *testing.T) {
	// An older pod already accepted the second review as an offer.
	ctx, api, review, freeze := reviewFixture(t)
	review.Report.Last.At = time.Now().UTC().Add(-time.Minute)
	next := freeze()
	terms, err := Offer(ctx, api, next)
	require.NoError(t, err)
	db := api.RDB.DB(ctx)
	at := time.Now().UTC()
	require.NoError(t, db.Create(&model.OutcomeOffer{Token: "trial", Version: 1, ReviewDigest: "previous",
		PermitId: new(int64(42)), ClosedAt: &at, RevokedAt: &at}).Error)
	var refusal *model.FleetOperationError
	require.ErrorAs(t, Start(starterContext(ctx, api), api, next.ReviewDigest, terms), &refusal)
	require.Equal(t, model.IntentExecutionNeedsReview, refusal.Code)
	var reservations []model.IntentPermitDevice
	require.NoError(t, db.Find(&reservations).Error)
	require.Empty(t, reservations)
}

func TestOutcomeClosureScope(t *testing.T) {
	ctx, api, review, freeze := reviewFixture(t)
	at := time.Now().UTC()
	review.Report.Last.At = at.Add(-time.Minute)
	closed := model.OutcomeOffer{Token: "trial", Version: 1, ReviewDigest: "other",
		PermitId: new(int64(42)), ClosedAt: &at, RevokedAt: &at}
	require.NoError(t, api.RDB.DB(core.WithTenant(ctx, "two")).Create(&closed).Error)
	closed.TenantId, closed.Version = "", 2
	require.NoError(t, api.RDB.DB(ctx).Create(&closed).Error)
	closed.ReviewDigest, closed.Token, closed.Version = "unrelated", "other", 1
	require.NoError(t, api.RDB.DB(ctx).Create(&closed).Error)
	o := freeze()
	terms, err := Offer(ctx, api, o)
	require.NoError(t, err)
	require.NoError(t, Start(starterContext(ctx, api), api, o.ReviewDigest, terms))
}

func TestOutcomeExpiredOfferReplacement(t *testing.T) {
	ctx, api, review, freeze := reviewFixture(t)
	db := api.RDB.DB(ctx)
	review.Report.Last.At = time.Now().UTC().Add(-time.Hour)
	old := freeze()
	_, err := Offer(ctx, api, old)
	require.NoError(t, err)
	expired := time.Now().UTC().Add(-time.Minute)
	require.NoError(t, db.Model(&model.OutcomeOffer{}).Where("review_digest = ?", old.ReviewDigest).Update("expires_at", expired).Error)
	review.Report.Last.At = time.Now().UTC()
	next := freeze()
	bad := next
	bad.ExpiresAt = expired
	_, err = Offer(ctx, api, bad)
	require.Error(t, err)
	var row model.OutcomeOffer
	require.NoError(t, db.Where("review_digest = ?", old.ReviewDigest).Take(&row).Error)
	require.Nil(t, row.RevokedAt, "failed replacement must roll back retirement")
	terms, err := Offer(ctx, api, next)
	require.NoError(t, err)
	require.NoError(t, db.Where("review_digest = ?", old.ReviewDigest).Take(&row).Error)
	require.NotNil(t, row.RevokedAt)
	require.Nil(t, row.PermitId)
	require.NoError(t, Start(starterContext(ctx, api), api, next.ReviewDigest, terms))
}

func TestOutcomeExpiredPermitIsNotAnUnstartedOffer(t *testing.T) {
	ctx, api, review, freeze := reviewFixture(t)
	ctx = starterContext(ctx, api)
	first := freeze()
	terms, err := Offer(ctx, api, first)
	require.NoError(t, err)
	require.NoError(t, Start(ctx, api, first.ReviewDigest, terms))
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Model(&model.OutcomeOffer{}).Where("review_digest = ?", first.ReviewDigest).
		Update("expires_at", time.Now().Add(-time.Minute)).Error)
	review.Report.Last.At = time.Now().UTC()
	_, err = Offer(ctx, api, freeze())
	require.EqualError(t, err, model.IntentExecutionTermsChanged)
	var row model.OutcomeOffer
	require.NoError(t, db.Where("review_digest = ?", first.ReviewDigest).Take(&row).Error)
	require.Nil(t, row.ClosedAt)
}

func TestOutcomeLiveOfferBlocksReplacement(t *testing.T) {
	ctx, api, review, freeze := reviewFixture(t)
	review.Report.Last.At = time.Now().UTC().Add(-time.Minute)
	old := freeze()
	terms, err := Offer(ctx, api, old)
	require.NoError(t, err)
	review.Report.Last.At = time.Now().UTC()
	_, err = Offer(ctx, api, freeze())
	require.EqualError(t, err, model.IntentExecutionTermsChanged)
	require.NoError(t, Start(starterContext(ctx, api), api, old.ReviewDigest, terms))
}

func TestOutcomePreviewOffOffer(t *testing.T) {
	ctx, api, _, freeze := reviewFixture(t)
	api.OutcomePreview = false
	_, err := Offer(ctx, api, freeze())
	require.EqualError(t, err, model.OutcomePreviewOff)
	var n int64
	require.NoError(t, api.RDB.DB(ctx).Model(&model.OutcomeOffer{}).Count(&n).Error)
	require.Zero(t, n)
}

func TestOutcomePreviewOffStart(t *testing.T) {
	ctx, api, digest, terms := offeredOutcome(t)
	api.OutcomePreview = false
	require.EqualError(t, Start(ctx, api, digest, terms), "PREVIEW_OFF")
	require.NoError(t, Revoke(ctx, api, digest))
}

func TestOutcomeProfileList(t *testing.T) {
	ctx, api, digest, terms := offeredOutcome(t)
	for _, api.OutcomeProfiles = range [][]string{nil, {"room@2"}} {
		require.EqualError(t, Start(ctx, api, digest, terms), "PROFILE_NOT_APPROVED")
	}
}

func TestOutcomeRechecksTerms(t *testing.T) {
	ctx, api, digest, terms := offeredOutcome(t)
	require.EqualError(t, Start(ctx, api, digest, terms+"x"), model.IntentExecutionTermsChanged)
	api.PrincipalStanding = nil
	require.EqualError(t, Start(ctx, api, digest, terms), "INVALID_STANDING")
	api.PrincipalStanding = standing{}
	require.NoError(t, api.RDB.DB(ctx).Model(&model.AttributeGeneration{}).Where("device_id = 7").Update("generation", 10).Error)
	require.EqualError(t, Start(ctx, api, digest, terms), "BASELINE_CHANGED")
}

func TestOutcomeTenantBoundary(t *testing.T) {
	ctx, api, digest, terms := offeredOutcome(t)
	other := core.WithTenant(ctx, "two")
	require.Error(t, Start(other, api, digest, terms))
	require.NoError(t, Start(ctx, api, digest, terms))
	require.Error(t, api.StopOutcomeExecution(other, digest))
	var row model.OutcomeOffer
	require.NoError(t, api.RDB.DB(ctx).Take(&row).Error)
	require.Nil(t, row.ClosedAt)
	require.Nil(t, row.LeaseUntil)
	require.Equal(t, "pat", *row.StartedBy)
	require.Equal(t, "sid", *row.StartedSession)
	require.NoError(t, api.StopOutcomeExecution(ctx, digest))
	require.Error(t, Start(ctx, api, digest, terms))
}

func TestFixedAndOutcomeReservation(t *testing.T) { testReservationOrder(t, false) }
func TestFixedBlocksOutcomeStart(t *testing.T)    { testReservationOrder(t, true) }

func testReservationOrder(t *testing.T, fixedFirst bool) {
	ctx, api, digest, terms := offeredOutcome(t)
	db := api.RDB.DB(ctx)
	spec := intent.Spec{Target: intent.Target{GroupToken: "g", GroupVersion: 1}, Class: intent.ClassOptimization,
		Point: intent.Point{ConfigKey: "heat"}, Value: intent.Value{ValueType: "LONG", Value: new("20")},
		Ceiling: intent.Ceiling{MaxDevices: 1}, Reconcile: intent.Reconcile{MinIntervalSeconds: 300, MaxLinesPerReconcile: 1, MaxActuationsPerDevicePerDay: 2}}
	doc, err := intent.Canonical(spec)
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.IntentOffer{Token: "fixed", Reviewed: `[{"DeviceID":7,"Token":"thermostat"}]`,
		IntentTerms: model.IntentTerms{IntentToken: "fixed", Spec: string(doc), Reviewers: `[{"Principal":"rae","Incarnation":"i"}]`,
			TermsDigest: "fixed-terms", ExpiresAt: time.Now().Add(time.Hour)}}).Error)
	fixed := func() error {
		_, err := api.StartIntentExecution(ctx, "fixed", "fixed-terms", model.FleetApprover{Name: "pat"})
		return err
	}
	if fixedFirst {
		require.NoError(t, fixed())
		require.EqualError(t, Start(ctx, api, digest, terms), "SETTING_RESERVED")
		return
	}
	require.NoError(t, Start(ctx, api, digest, terms))
	require.Error(t, fixed())
	require.NoError(t, api.StopOutcomeExecution(ctx, digest))
	require.NoError(t, fixed())
}

func TestOutcomeStartRetainsOverride(t *testing.T) {
	f, api, b := door(t)
	ctx, _, freeze := prepareReview(t, f, api, b)
	ctx = starterContext(ctx, api)
	o := freeze()
	terms, err := Offer(ctx, api, o)
	require.NoError(t, err)
	require.NoError(t, Start(ctx, api, o.ReviewDigest, terms))
	for i, setting := range []string{"19", "21", "21"} {
		e := sample()
		entries := e.Payload.(*re.ResolvedMeasurementsPayload).Entries
		entries[0].Entries[0].Value, entries[1].Entries[0].Value = "18", setting
		for j := range entries {
			entries[j].OccurredTime = entries[j].OccurredTime.Add(time.Duration(i) * time.Second)
		}
		e.ProcessedTime = e.ProcessedTime.Add(time.Duration(i) * time.Second)
		f.publish(t, message(t, "one", e))
	}
	var live model.OutcomeOffer
	require.NoError(t, api.RDB.DB(ctx).Where("review_digest = ?", o.ReviewDigest).Take(&live).Error)
	b.After = Position{}
	var a outcome.Answer
	if live.Observation != nil {
		require.True(t, outcome.Decode(*live.Observation, &a))
		b.After, b.Targets[0].Window = a.Position, a.Rows[0].Window
	}
	a = api.OutcomeObserver(ctx, b)
	require.True(t, a.Complete)
	require.NotNil(t, a.Rows[0].Window.Conflict, "first read skipped change and restoration")
	require.Equal(t, "19", a.Rows[0].Window.Conflict.Actual.Raw)
}

func TestOutcomeWithdrawal(t *testing.T) {
	ctx, api, digest, terms := offeredOutcome(t)
	require.NoError(t, Start(ctx, api, digest, terms))
	require.NoError(t, Revoke(ctx, api, digest))
	var rows []model.IntentPermitDevice
	require.NoError(t, api.RDB.DB(ctx).Find(&rows).Error)
	require.Empty(t, rows)
}

func TestActingRemembersOverride(t *testing.T) {
	f, api, b := door(t)
	at := sample().OccurredTime
	b.Targets[0].Response = &outcome.Response{Post: outcome.Post{From: 19, To: 21, At: at.Add(-time.Minute)}}
	b.Targets[0].Window.Binding = "before-own-post"
	for i, v := range []string{"19", "18", "21"} {
		e := sample()
		m := e.Payload.(*re.ResolvedMeasurementsPayload).Entries
		m[0].Entries[0].Value, m[1].Entries[0].Value = "18", v
		e.ProcessedTime = e.ProcessedTime.Add(time.Duration(i) * time.Second)
		f.publish(t, message(t, "one", e))
	}
	row := Observe(f.ctx, api, f.manager, b).Rows[0]
	require.Equal(t, "21", row.Window.Actual.Raw)
	require.NotNil(t, row.Window.Conflict)
	require.Equal(t, "18", row.Window.Conflict.Actual.Raw)
}
