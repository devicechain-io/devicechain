// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-notification-management/model"
	"github.com/stretchr/testify/require"
)

const (
	smsInput  = `{"accountId":"Preview42","authToken":"sampleToken","from":"+15550100456","to":"+15550100123","consent":true}`
	createSMS = `mutation($s: String) { createNotificationChannel(request:{token:"phone", channelType:"sms", enabled:true, secret:$s}) { enabled hasSecret } }`
	changeSMS = `mutation($r: NotificationChannelUpdateRequest!) { updateNotificationChannel(token:"phone",request:$r) { enabled hasSecret } }`
	preview   = `{ smsPreview { available dailyLimit usedToday } }`
)

func smsWire(t *testing.T) (context.Context, *model.Api) {
	t.Helper()
	ctx := as(newWireCtx(t), "ana@example.com", auth.NotificationRead, auth.NotificationWrite)
	api := apiOf(t, ctx)
	require.NoError(t, api.RDB.DB(ctx).AutoMigrate(&model.SMSDaily{}, &model.SMSSend{}))
	api.SMS = &model.SMSPolicy{Tenants: map[string]model.SMSTenant{"acme": {Origin: "https://sms.example.com", DailyLimit: 4}}}
	return ctx, api
}

func withPhone(t *testing.T) (context.Context, *model.Api) {
	t.Helper()
	ctx, api := smsWire(t)
	requireNoErrors(t, execReport(ctx, createSMS, map[string]any{"s": smsInput}))
	return ctx, api
}

func TestSMSPreviewOnTheWire(t *testing.T) {
	ctx, api := withPhone(t)
	catalog := execReport(ctx, `{notificationChannelTypes{id available}}`, nil)
	requireNoErrors(t, catalog)
	require.Contains(t, string(catalog.Data), `"sms"`)
	check := func(ctx context.Context, want string) {
		t.Helper()
		res := execReport(ctx, preview, nil)
		requireNoErrors(t, res)
		require.JSONEq(t, want, string(res.Data))
	}
	check(ctx, `{"smsPreview":{"available":true,"dailyLimit":4,"usedToday":0}}`)
	rows, err := api.NotificationChannelsByToken(ctx, []string{"phone"})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	claim, err := api.ClaimSMS(ctx, rows[0].ID, model.NewSMSStep("alarm", time.Now(), model.SMSStepRaised, time.Now()), time.Now)
	require.NoError(t, err)
	require.True(t, claim.Send())
	check(ctx, `{"smsPreview":{"available":true,"dailyLimit":4,"usedToday":1}}`)
	other := core.WithTenant(ctx, "west")
	check(other, `{"smsPreview":null}`)
	api.SMS.Tenants["west"] = api.SMS.Tenants["acme"]
	check(other, `{"smsPreview":{"available":true,"dailyLimit":4,"usedToday":0}}`)
	require.NotEmpty(t, execReport(as(ctx, "a", auth.NotificationWrite), preview, nil).Errors)
	scoped := auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, ScopeAnchors: []string{"customer:shop"},
		Authorities: []string{string(auth.NotificationRead), string(auth.NotificationWrite)}})
	require.NotEmpty(t, execReport(scoped, preview, nil).Errors)
	require.NotEmpty(t, execReport(scoped, changeSMS, map[string]any{"r": map[string]any{"secret": nil}}).Errors)
	api.SMS = nil
	check(ctx, `{"smsPreview":null}`)
}

func TestSMSAdmission(t *testing.T) {
	ctx, api := smsWire(t)
	for _, raw := range []any{nil, "", strings.Replace(smsInput, "true", "false", 1)} {
		require.NotEmpty(t, execReport(ctx, createSMS, map[string]any{"s": raw}).Errors)
	}
	input := map[string]any{"s": smsInput}
	require.NotEmpty(t, execReport(core.WithTenant(ctx, "west"), createSMS, input).Errors)
	api.SMS = nil
	require.NotEmpty(t, execReport(ctx, createSMS, input).Errors)
}

func TestSMSRead(t *testing.T) {
	ctx, _ := withPhone(t)
	res := execReport(ctx, `{notificationChannelsByToken(tokens:["phone"]){token config metadata hasSecret enabled}}`, nil)
	requireNoErrors(t, res)
	require.JSONEq(t, `{"notificationChannelsByToken":[{"token":"phone","config":null,"metadata":null,"hasSecret":true,"enabled":true}]}`, string(res.Data))
}

func TestSMSChanges(t *testing.T) {
	ctx, _ := withPhone(t)
	edit := func(r map[string]any) bool {
		return len(execReport(ctx, changeSMS, map[string]any{"r": r}).Errors) == 0
	}
	other := strings.Replace(smsInput, "123", "999", 1)
	require.False(t, edit(map[string]any{"secret": other}))
	require.False(t, edit(map[string]any{"config": `{"to":"+15550100123"}`}))
	require.False(t, edit(map[string]any{"channelType": "smtp", "secret": nil}))
	require.True(t, edit(map[string]any{"config": `{"locale":"de"}`, "enabled": false}))
	require.True(t, edit(map[string]any{"enabled": true}))
	require.True(t, edit(map[string]any{"secret": ""}))
	require.False(t, edit(map[string]any{"enabled": true}))
	require.False(t, edit(map[string]any{"secret": other, "enabled": true}))
	require.True(t, edit(map[string]any{"secret": smsInput, "enabled": true}))
	requireNoErrors(t, execReport(ctx, `mutation { createNotificationChannel(request:{token:"mail",channelType:"smtp",enabled:false}) { token } }`, nil))
	require.NotEmpty(t, execReport(ctx, `mutation($s:String){updateNotificationChannel(token:"mail",request:{channelType:"sms",secret:$s}){token}}`, map[string]any{"s": smsInput}).Errors)
	require.NotEmpty(t, execReport(ctx, `mutation {createNotificationPolicy(request:{token:"p",enabled:true,rules:[{severity:"*",channelToken:"phone",recipients:"[\"+15550100123\"]"}]}){token}}`, nil).Errors)
}

func TestSMSRevocation(t *testing.T) {
	ctx, api := withPhone(t)
	policy := api.SMS
	delete(policy.Tenants, "acme")
	edit := func(r map[string]any) string {
		t.Helper()
		res := execReport(ctx, changeSMS, map[string]any{"r": r})
		requireNoErrors(t, res)
		return string(res.Data)
	}
	require.Contains(t, edit(map[string]any{"enabled": false}), `"enabled":false`)
	on := map[string]any{"r": map[string]any{"enabled": true}}
	require.NotEmpty(t, execReport(ctx, changeSMS, on).Errors)
	policy.Tenants["acme"] = model.SMSTenant{Origin: "https://sms.example.com", DailyLimit: 4}
	requireNoErrors(t, execReport(ctx, changeSMS, on))
	api.SMS = nil
	require.JSONEq(t, `{"updateNotificationChannel":{"hasSecret":false,"enabled":false}}`, edit(map[string]any{"secret": nil}))
	api.SMS = policy
	require.NotEmpty(t, execReport(ctx, changeSMS, on).Errors)
	api.SMS = nil
	requireNoErrors(t, execReport(ctx, `mutation {deleteNotificationChannel(token:"phone")}`, nil))
}
