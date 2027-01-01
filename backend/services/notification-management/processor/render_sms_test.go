// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"math"
	"strings"
	"testing"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-notification-management/model"
	"github.com/stretchr/testify/require"
)

func TestSMSSizeCountsSeptetsAndUTF16Units(t *testing.T) {
	for text, want := range map[string][2]int{
		"":                       {0, 160},
		"abc":                    {3, 160},
		"äöüß ñ é":               {8, 160},
		"[a]":                    {5, 160}, // an escape in front of each bracket
		"€":                      {2, 160},
		"ç":                      {1, 70}, // only the capital is in the alphabet
		"Crítica":                {7, 70},
		"报警":                     {2, 70},
		"a😀":                     {3, 70}, // two units outside the basic plane
		strings.Repeat("~", 80):  {160, 160},
		strings.Repeat("a", 161): {161, 160},
	} {
		used, limit := smsSize(text)
		require.Equal(t, want, [2]int{used, limit}, "%q", text)
	}
}

func smsFacts(event, severity, key string) AlarmFacts {
	return AlarmFacts{AlarmToken: "a1", EventType: event, Severity: severity, AlarmKey: key, Escalation: 2}
}

func TestSMSWording(t *testing.T) {
	for _, tc := range []struct{ locale, event, want string }{
		{"en", "RAISED", "Critical: alarm raised, temp-high"},
		{"en", "ESCALATED", "Critical: alarm got worse, temp-high"},
		{"en", "RENOTIFIED", "Critical: alarm still unresolved (reminder 2), temp-high"},
		{"en", "CLEARED", "Critical: alarm cleared, temp-high"},
		{"es", "RAISED", "Crítica: alarma activada, temp-high"},
		{"de", "RAISED", "Kritisch: Alarm ausgelöst, temp-high"},
		{"zh-CN", "RENOTIFIED", "紧急：报警仍未处理（第2次提醒），temp-high"},
	} {
		got, err := renderSMS(tc.locale, smsFacts(tc.event, "CRITICAL", "temp-high"))
		require.NoError(t, err)
		require.Equal(t, tc.want, got)
	}
}

// Whatever the language, the event, the severity and the alarm's key, a text is one segment.
func TestEverySMSIsOneSegment(t *testing.T) {
	keys := map[string]string{
		"short":    "k",
		"long":     strings.Repeat("k", 300),
		"brackets": strings.Repeat("[x]", 100),
		"chinese":  strings.Repeat("温", 300),
		"emoji":    strings.Repeat("😀", 300),
		"accents":  strings.Repeat("ç", 300),
		"breaks":   "a\n\n\tb" + strings.Repeat(" c", 200),
		"empty":    "",
	}
	for _, locale := range []string{"en", "es", "de", "zh-CN"} {
		words := smsLanguages[locale]
		require.Len(t, words.severity, 5, locale)
		require.Len(t, words.event, 5, locale)
		for event := range words.event {
			for severity := range words.severity {
				for name, key := range keys {
					facts := smsFacts(event, severity, key)
					facts.Escalation = math.MaxInt32
					if event == smsEnded {
						facts.EventType, facts.ClearReason = "CLEARED", dmcontract.AlarmClearReasonOriginatorDeleted
					}
					text, err := renderSMS(locale, facts)
					require.NoError(t, err, "%s %s %s", locale, event, name)
					used, limit := smsSize(text)
					require.LessOrEqual(t, used, limit, "%s %s %s: %q", locale, event, name, text)
					require.NotContains(t, text, "{n}")
					require.NotContains(t, text, "\n")
					require.Contains(t, text, words.severity[severity])
					if name == "long" {
						require.True(t, strings.HasSuffix(text, "k..."), text)
						require.GreaterOrEqual(t, used, limit-1, "the key was cut more than it had to be: %q", text)
					}
				}
			}
		}
	}
}

// The text carries nothing the subject of the same alarm's e-mail does not.
func TestSMSLeavesOutWhatTheEMailSubjectDoes(t *testing.T) {
	event := raisedEvent("MAJOR")
	value := 98.25
	event.DeviceName, event.DeviceToken, event.DeviceTypeToken = "Ward 4 freezer", "freezer-4", "freezer"
	event.MetricKey, event.LastValue = "temperature", &value
	msg := renderNotification(event)
	text, err := renderSMS(model.SMSLocaleEnglish, msg.Alarm)
	require.NoError(t, err)
	require.Equal(t, "Major: alarm raised, k", text)
	require.Contains(t, msg.Subject, "k")
	for _, private := range []string{"freezer", "Ward", "98", "temperature", "a1", "http"} {
		require.NotContains(t, text, private)
	}
}

func TestSMSWithoutWordingIsAnError(t *testing.T) {
	for name, tc := range map[string]struct {
		locale string
		facts  AlarmFacts
	}{
		"locale":   {"fr", smsFacts("RAISED", "MAJOR", "k")},
		"event":    {"en", smsFacts("ACKNOWLEDGED", "MAJOR", "k")},
		"severity": {"en", smsFacts("RAISED", "major", "k")},
		"no alarm": {"en", AlarmFacts{EventType: "RAISED", Severity: "MAJOR"}},
	} {
		_, err := renderSMS(tc.locale, tc.facts)
		require.Error(t, err, name)
	}
}
