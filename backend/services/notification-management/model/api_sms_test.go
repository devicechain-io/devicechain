// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func allowSMS(ctx context.Context, api *Api, limit int64) {
	tenant, _ := core.TenantFromContext(ctx)
	if api.SMS == nil {
		api.SMS = &SMSPolicy{Tenants: map[string]SMSTenant{}}
	}
	api.SMS.Tenants[tenant] = SMSTenant{Origin: smsTestOrigin, DailyLimit: limit}
}

// smsChannel stores an enabled SMS channel the way the channel API will: the row, then its sealed
// credential.
func smsChannel(t *testing.T, api *Api, ctx context.Context, token string) *NotificationChannel {
	t.Helper()
	ch := &NotificationChannel{ChannelType: ChannelTypeSMS, Enabled: true}
	ch.Token = token
	sealed := sealedForTest(t)
	require.NoError(t, api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(ch).Error; err != nil {
			return err
		}
		return api.applyChannelSecret(ctx, tx, ch.ID, &sealed)
	}))
	return ch
}

func raisedStep(alarm string) SMSStep { return NewSMSStep(alarm, smsTestAt, SMSStepRaised, smsTestAt) }

func at(now *time.Time) func() time.Time { return func() time.Time { return *now } }

func smsUsed(t *testing.T, api *Api, ctx context.Context) map[string]int64 {
	t.Helper()
	var rows []SMSDaily
	require.NoError(t, api.RDB.DB(ctx).Find(&rows).Error)
	used := map[string]int64{}
	for _, r := range rows {
		used[r.Day] = r.Used
	}
	return used
}

func TestSMSIsClaimedOnce(t *testing.T) {
	api, ctx, now := newTestApi(t), tenantCtx("A"), smsTestAt
	allowSMS(ctx, api, 10)
	ch := smsChannel(t, api, ctx, "phone")
	first, err := api.ClaimSMS(ctx, ch.ID, raisedStep("a1"), at(&now))
	require.NoError(t, err)
	require.True(t, first.Send())
	cred, err := OpenSMSCredential(first.Secret)
	require.NoError(t, err)
	require.Equal(t, smsTestTo, cred.To)

	again, err := api.ClaimSMS(ctx, ch.ID, raisedStep("a1"), at(&now))
	require.NoError(t, err)
	require.Equal(t, &SMSClaim{ID: first.ID, ReservedAt: now.UTC(), Status: SMSSending}, again, "a replay was given the text, or its credential")
	require.Equal(t, map[string]int64{"2027-01-01": 1}, smsUsed(t, api, ctx))

	require.NoError(t, api.SettleSMS(ctx, first.ID, SMSAccepted, ""))
	require.NoError(t, api.SettleSMS(ctx, first.ID, SMSRefused, SMSReasonRejected), "repeating a settlement is not an error")
	again, err = api.ClaimSMS(ctx, ch.ID, raisedStep("a1"), at(&now))
	require.NoError(t, err)
	require.Equal(t, SMSAccepted, again.Status, "an accepted text changed its outcome")

	for name, step := range map[string]SMSStep{
		"worse":    NewSMSStep("a1", smsTestAt, SMSStepEscalated, smsTestAt),
		"reminder": {AlarmToken: "a1", Cycle: smsTestAt, Kind: SMSStepReminder, Ref: 1},
		"second":   {AlarmToken: "a1", Cycle: smsTestAt, Kind: SMSStepReminder, Ref: 2},
		"clear":    {AlarmToken: "a1", Cycle: smsTestAt, Kind: SMSStepCleared},
		"re-raise": NewSMSStep("a1", smsTestAt.Add(time.Hour), SMSStepRaised, smsTestAt.Add(time.Hour)),
		"alarm":    raisedStep("a2"),
	} {
		c, err := api.ClaimSMS(ctx, ch.ID, step, at(&now))
		require.NoError(t, err)
		require.True(t, c.Send(), name)
	}
}

// A sender that died between its reservation and the answer leaves a text nobody sends again.
func TestAStrandedSMSIsUnknownAndNeverSentAgain(t *testing.T) {
	api, ctx, now := newTestApi(t), tenantCtx("A"), smsTestAt
	allowSMS(ctx, api, 10)
	ch := smsChannel(t, api, ctx, "phone")
	dead, err := api.ClaimSMS(ctx, ch.ID, raisedStep("a1"), at(&now))
	require.NoError(t, err)
	for i, wait := range []time.Duration{smsClaimLease - time.Second, smsClaimLease, 48 * time.Hour} {
		now = smsTestAt.Add(wait)
		c, err := api.ClaimSMS(ctx, ch.ID, raisedStep("a1"), at(&now))
		require.NoError(t, err)
		require.False(t, c.Send(), wait)
		require.Equal(t, i == 1, c.Stranded, "only the replay that finds it first reports it")
		require.Equal(t, i > 0, c.Status == SMSUnknown, wait)
	}
	require.Equal(t, map[string]int64{"2027-01-01": 1}, smsUsed(t, api, ctx))
	// The sender was only slow: its answer still counts.
	require.NoError(t, api.SettleSMS(ctx, dead.ID, SMSAccepted, ""))
	c, err := api.ClaimSMS(ctx, ch.ID, raisedStep("a1"), at(&now))
	require.NoError(t, err)
	require.Equal(t, SMSAccepted, c.Status)
}

func TestSMSDailyLimit(t *testing.T) {
	api, ctx, now := newTestApi(t), tenantCtx("A"), smsTestAt
	allowSMS(ctx, api, 2)
	ch := smsChannel(t, api, ctx, "phone")
	claim := func(alarm string) string {
		t.Helper()
		c, err := api.ClaimSMS(ctx, ch.ID, raisedStep(alarm), at(&now))
		require.NoError(t, err)
		require.Equal(t, c.Status == SMSSending && c.New, c.Secret != "")
		return c.Status
	}
	first, err := api.ClaimSMS(ctx, ch.ID, raisedStep("a1"), at(&now))
	require.NoError(t, err)
	require.NoError(t, api.SettleSMS(ctx, first.ID, SMSRefused, SMSReasonRejected))
	require.Equal(t, SMSSending, claim("a2"))
	require.Equal(t, SMSCapped, claim("a3"), "a refused text gave its place back")

	// A higher limit counts from tomorrow, a lower one at once.
	allowSMS(ctx, api, 5)
	require.Equal(t, SMSCapped, claim("a4"), "a higher limit counted the same day")

	now = now.AddDate(0, 0, 1)
	require.Equal(t, SMSCapped, claim("a3"), "a text over yesterday's limit was sent today")
	require.Equal(t, SMSSending, claim("b1"))
	allowSMS(ctx, api, 1)
	require.Equal(t, SMSCapped, claim("b2"), "a lower limit did not count at once")
	allowSMS(ctx, api, 5)
	require.Equal(t, SMSCapped, claim("b3"), "the limit rose again within the day")
	require.Equal(t, map[string]int64{"2027-01-01": 2, "2027-01-02": 1}, smsUsed(t, api, ctx))

	other := tenantCtx("B")
	allowSMS(other, api, 1)
	otherChannel := smsChannel(t, api, other, "phone")
	c, err := api.ClaimSMS(other, otherChannel.ID, raisedStep("a1"), at(&now))
	require.NoError(t, err)
	require.True(t, c.Send(), "another tenant's texts used up this one's limit")
}

// The day is the UTC day whatever zone the clock reads in: five in the morning in Sydney is still
// the day before.
func TestSMSLimitCountsUTCDays(t *testing.T) {
	api, ctx := newTestApi(t), tenantCtx("A")
	allowSMS(ctx, api, 1)
	ch := smsChannel(t, api, ctx, "phone")
	sydney := time.FixedZone("AEDT", 11*3600)
	now := time.Date(2027, 1, 2, 5, 0, 0, 0, sydney)
	c, err := api.ClaimSMS(ctx, ch.ID, raisedStep("a1"), at(&now))
	require.NoError(t, err)
	require.True(t, c.Send())
	require.Equal(t, map[string]int64{"2027-01-01": 1}, smsUsed(t, api, ctx))
	now = time.Date(2027, 1, 2, 10, 59, 59, 0, sydney)
	c, err = api.ClaimSMS(ctx, ch.ID, raisedStep("a2"), at(&now))
	require.NoError(t, err)
	require.Equal(t, SMSCapped, c.Status)
	now = now.Add(time.Second)
	c, err = api.ClaimSMS(ctx, ch.ID, raisedStep("a3"), at(&now))
	require.NoError(t, err)
	require.True(t, c.Send(), "midnight UTC did not start a new day")
}

// A reservation that waits past midnight counts on the day it got its place.
func TestSMSReservedAcrossMidnightCountsOnTheNewDay(t *testing.T) {
	api, ctx := newTestApi(t), tenantCtx("A")
	allowSMS(ctx, api, 1)
	ch := smsChannel(t, api, ctx, "phone")
	times := []time.Time{time.Date(2027, 1, 1, 23, 59, 59, 0, time.UTC), time.Date(2027, 1, 2, 0, 0, 1, 0, time.UTC)}
	calls := 0
	c, err := api.ClaimSMS(ctx, ch.ID, raisedStep("a1"), func() time.Time {
		calls++
		return times[min(calls, 2)-1]
	})
	require.NoError(t, err)
	require.True(t, c.Send())
	require.Equal(t, map[string]int64{"2027-01-02": 1}, smsUsed(t, api, ctx), "the abandoned day must not keep a place")
}

// A reservation that fails on any of its writes leaves nothing: no row, no place used.
func TestAFailedSMSReservationLeavesNothing(t *testing.T) {
	for _, table := range []string{"sms_daily", "sms_sends"} {
		t.Run(table, func(t *testing.T) {
			api, ctx, now := newTestApi(t), tenantCtx("A"), smsTestAt
			allowSMS(ctx, api, 1)
			ch := smsChannel(t, api, ctx, "phone")
			down, broken := errors.New("the store failed"), true
			require.NoError(t, api.RDB.Database.Callback().Update().After("gorm:update").Register("test:fail", func(tx *gorm.DB) {
				if broken && tx.Statement.Table == "sms_daily" {
					_ = tx.AddError(down)
				}
			}))
			require.NoError(t, api.RDB.Database.Callback().Create().After("gorm:create").Register("test:fail", func(tx *gorm.DB) {
				if broken && table == "sms_sends" && tx.Statement.Table == "sms_sends" {
					_ = tx.AddError(down)
				}
			}))
			_, err := api.ClaimSMS(ctx, ch.ID, raisedStep("a1"), at(&now))
			require.ErrorIs(t, err, down)
			require.Empty(t, smsUsed(t, api, ctx))
			var rows int64
			require.NoError(t, api.RDB.DB(ctx).Model(&SMSSend{}).Count(&rows).Error)
			require.Zero(t, rows)
			broken = false
			c, err := api.ClaimSMS(ctx, ch.ID, raisedStep("a1"), at(&now))
			require.NoError(t, err)
			require.True(t, c.Send())
		})
	}
}

// Nothing is reserved without the operator's allowance, an enabled channel and recorded consent. The
// edits are the ones a pod that predates SMS still accepts, since it checks nothing about the type.
func TestSMSIsNotReservedWhenItIsNotAllowed(t *testing.T) {
	for name, tc := range map[string]struct {
		edit   *NotificationChannelUpdateRequest
		legacy string
		policy func(api *Api)
	}{
		"preview off":        {policy: func(api *Api) { api.SMS = nil }},
		"tenant not listed":  {policy: func(api *Api) { delete(api.SMS.Tenants, "A") }},
		"limit of zero":      {policy: func(api *Api) { api.SMS.Tenants["A"] = SMSTenant{Origin: smsTestOrigin} }},
		"provider not https": {policy: func(api *Api) { api.SMS.Tenants["A"] = SMSTenant{Origin: "http://sms.example.com", DailyLimit: 5} }},
		"provider changed":   {policy: func(api *Api) { api.SMS.Tenants["A"] = SMSTenant{Origin: "https://other.example.com", DailyLimit: 5} }},
		"disabled":           {edit: &NotificationChannelUpdateRequest{Enabled: dcgraphql.OptionalBool{Set: true, Value: new(bool)}}},
		"consent withdrawn":  {edit: &NotificationChannelUpdateRequest{Secret: dcgraphql.OptionalString{Set: true}}},
		"unchecked secret":   {legacy: smsTestInput},
		"unreadable secret":  {legacy: "x"},
	} {
		t.Run(name, func(t *testing.T) {
			api, ctx, now := newTestApi(t), tenantCtx("A"), smsTestAt
			allowSMS(ctx, api, 5)
			ch := smsChannel(t, api, ctx, "phone")
			// An old pod can still store an unchecked value directly.
			if tc.legacy != "" {
				ref, err := ChannelSecretRef(ctx, ch.ID)
				require.NoError(t, err)
				require.NoError(t, api.Secrets.Put(ctx, ref, []byte(tc.legacy)))
			}
			if tc.edit != nil {
				_, err := api.UpdateNotificationChannel(ctx, "phone", tc.edit)
				require.NoError(t, err)
			}
			if tc.policy != nil {
				tc.policy(api)
			}
			_, err := api.ClaimSMS(ctx, ch.ID, raisedStep("a1"), at(&now))
			require.ErrorIs(t, err, ErrSMSNotAllowed)
			for _, secret := range []string{"5550100", "not-a-real-token"} {
				require.NotContains(t, err.Error(), secret)
			}
			require.Empty(t, smsUsed(t, api, ctx))
		})
	}
	api, ctx, now := newTestApi(t), tenantCtx("A"), smsTestAt
	allowSMS(ctx, api, 5)
	_, err := api.ClaimSMS(ctx, 99, raisedStep("a1"), at(&now))
	require.ErrorIs(t, err, ErrSMSNotAllowed)
}
