// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/stretchr/testify/require"
)

const (
	smsTestOrigin = "https://sms.example.com"
	smsTestTo     = "+15550100123"
	smsTestFrom   = "+15550100456"
	smsTestInput  = `{"accountId":"AC1","authToken":"not-a-real-token","from":"` + smsTestFrom + `","to":"` + smsTestTo + `","consent":true}`
)

var smsTestAt = time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

func sealedForTest(t *testing.T) string {
	t.Helper()
	c, err := NewSMSCredential(smsTestInput, smsTestOrigin, "ana@example.com", smsTestAt)
	require.NoError(t, err)
	sealed, err := c.Seal()
	require.NoError(t, err)
	return sealed
}

func TestSMSCredentialRoundTrip(t *testing.T) {
	c, err := OpenSMSCredential(sealedForTest(t))
	require.NoError(t, err)
	require.Equal(t, smsTestTo, c.To)
	require.Equal(t, smsTestFrom, c.From)
	require.Equal(t, smsTestOrigin, c.Origin)
	require.Equal(t, "ana@example.com", c.ConsentBy)
	require.True(t, c.ConsentAt.Equal(smsTestAt))
}

func TestSMSCredentialNeedsConsentTheServerRecorded(t *testing.T) {
	without := strings.Replace(smsTestInput, `,"consent":true`, "", 1)
	for name, tc := range map[string]struct {
		raw, actor string
		at         time.Time
		want       error
	}{
		"not given":       {without, "ana", smsTestAt, ErrSMSConsent},
		"refused":         {strings.Replace(smsTestInput, "true", "false", 1), "ana", smsTestAt, ErrSMSConsent},
		"nobody recorded": {smsTestInput, " ", smsTestAt, ErrSMSConsent},
		"no time":         {smsTestInput, "ana", time.Time{}, ErrSMSConsent},
		"actor supplied":  {strings.Replace(smsTestInput, `"consent":true`, `"consent":true,"consentBy":"bob"`, 1), "ana", smsTestAt, ErrSMSSecret},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NewSMSCredential(tc.raw, smsTestOrigin, tc.actor, tc.at)
			require.ErrorIs(t, err, tc.want)
		})
	}
	// The stored form is checked as well: what a caller sends is not what may be stored.
	_, err := OpenSMSCredential(smsTestInput)
	require.ErrorIs(t, err, ErrSMSSecret)
	_, err = OpenSMSCredential("")
	require.ErrorIs(t, err, ErrSMSConsent)
	_, err = OpenSMSCredential(strings.Replace(sealedForTest(t), "ana@example.com", "", 1))
	require.ErrorIs(t, err, ErrSMSConsent)
}

func TestSMSCredentialRefusals(t *testing.T) {
	for name, edit := range map[string][2]string{
		"account with a slash":  {`"AC1"`, `"AC1/../x"`},
		"empty account":         {`"AC1"`, `""`},
		"token with a space":    {"not-a-real-token", "not a token"},
		"number without a plus": {`"` + smsTestTo, `"15550100123`},
		"number starting at 0":  {smsTestTo, "+05550100123"},
		"number with 7 digits":  {smsTestTo, "+1555010"},
		"number with 16 digits": {smsTestTo, "+1555010012345678"},
		"number with spaces":    {smsTestTo, "+1 555 010 0123"},
		"two numbers":           {smsTestTo, smsTestTo + "," + smsTestFrom},
		"sender name":           {smsTestFrom, "DEVICECHAIN"},
		"trailing data":         {`true}`, `true}{}`},
		"list of numbers":       {`"` + smsTestTo + `"`, `["` + smsTestTo + `"]`},
	} {
		t.Run(name, func(t *testing.T) {
			raw := strings.Replace(smsTestInput, edit[0], edit[1], 1)
			require.NotEqual(t, smsTestInput, raw)
			_, err := NewSMSCredential(raw, smsTestOrigin, "ana", smsTestAt)
			require.ErrorIs(t, err, ErrSMSSecret)
			for _, secret := range []string{"5550100", "token\"", "a-real"} {
				require.NotContains(t, err.Error(), secret)
			}
		})
	}
}

func TestSMSCredentialNeverPrintsItself(t *testing.T) {
	c, err := OpenSMSCredential(sealedForTest(t))
	require.NoError(t, err)
	marshaled, err := json.Marshal(map[string]any{"c": c, "v": *c})
	require.NoError(t, err)
	out := fmt.Sprintf("%v %+v %#v %s %d %v %#v %s", c, c, c, c, c, *c, *c, marshaled)
	for _, secret := range []string{smsTestTo, smsTestFrom, "5550100", "not-a-real-token", "AC1"} {
		require.NotContains(t, out, secret)
	}
	require.Contains(t, out, "***123")
	require.Equal(t, "***", MaskPhoneNumber("+123"), "a value that is not a number shows nothing of itself")
}

func TestSMSOrigin(t *testing.T) {
	for raw, want := range map[string]string{
		"https://sms.example.com":       "https://sms.example.com",
		"https://SMS.Example.com:8443/": "https://sms.example.com:8443",
		"http://sms.example.com":        "",
		"https://":                      "",
		"https://u:p@sms.example.com":   "",
		"https://sms.example.com/v1":    "",
		"https://sms.example.com?x=1":   "",
		"https://sms.example.com#":      "",
		"sms.example.com":               "",
		"":                              "",
	} {
		got, err := ParseSMSOrigin(raw)
		require.Equal(t, want, got, raw)
		require.Equal(t, want == "", err != nil, raw)
	}
}

func TestSMSConfigHoldsOnlyTheLanguage(t *testing.T) {
	cfg, err := ParseSMSConfig("t", nil)
	require.NoError(t, err)
	require.Equal(t, SMSLocaleEnglish, cfg.Locale)
	for _, locale := range []string{"en", "es", "de", "zh-CN"} {
		cfg, err := ParseSMSConfig("t", strPtr(`{"locale":"`+locale+`"}`))
		require.NoError(t, err)
		require.Equal(t, locale, cfg.Locale)
	}
	for _, bad := range []string{`{"locale":"fr"}`, `{"to":"` + smsTestTo + `"}`, `{"` + smsTestTo + `":1}`, `{"locale":"` + smsTestTo + `"}`} {
		_, err := ParseSMSConfig("t", strPtr(bad))
		require.Error(t, err)
		require.NotContains(t, err.Error(), smsTestTo)
	}
}

// Check the committed row independently of the mutation's return value.
func TestSMSConsentUnderChannelLock(t *testing.T) {
	api := newTestApi(t)
	ctx := auth.WithClaims(tenantCtx("A"), &auth.Claims{Username: "ana"})
	allowSMS(ctx, api, 3)
	req := &NotificationChannelCreateRequest{Token: "phone", ChannelType: ChannelTypeSMS,
		Enabled: true, Secret: strPtr(smsTestInput)}
	_, err := api.CreateNotificationChannel(ctx, req)
	require.NoError(t, err)
	edit := func(req NotificationChannelUpdateRequest) error {
		_, err := api.UpdateNotificationChannel(ctx, "phone", &req)
		return err
	}
	on := NotificationChannelUpdateRequest{Enabled: dcgraphql.OptionalBoolOf(true)}
	change := NotificationChannelUpdateRequest{Secret: dcgraphql.OptionalStringOf(strings.Replace(smsTestInput, smsTestTo, smsTestFrom, 1))}
	require.ErrorContains(t, edit(change), "recipient")
	api.SMS.Tenants["A"] = SMSTenant{Origin: "https://another.example.com", DailyLimit: 1}
	require.ErrorIs(t, edit(on), ErrSMSNotAllowed)
	delete(api.SMS.Tenants, "A")
	req.Token = "other"
	_, err = api.CreateNotificationChannel(ctx, req)
	require.ErrorIs(t, err, ErrSMSNotAllowed)
	require.NoError(t, edit(NotificationChannelUpdateRequest{Enabled: dcgraphql.OptionalBoolOf(false)}))
	allowSMS(ctx, api, 3)
	require.NoError(t, edit(on))
	require.NoError(t, edit(NotificationChannelUpdateRequest{Secret: dcgraphql.ClearedString()}))
	require.False(t, channelRow(t, api, ctx, "phone").Enabled)
	require.ErrorIs(t, edit(on), ErrSMSNotAllowed)
	require.ErrorContains(t, edit(change), "recipient")
}

func TestSMSIsNotOfferedByDefault(t *testing.T) {
	api, ctx := newTestApi(t), tenantCtx("A")
	_, err := api.CreateNotificationChannel(ctx, &NotificationChannelCreateRequest{
		Token: "phone", ChannelType: ChannelTypeSMS, Secret: strPtr(smsTestInput)})
	require.ErrorIs(t, err, ErrSMSNotAllowed)
}
