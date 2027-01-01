// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/devicechain-io/dc-notification-management/model"
)

// A text message that fits these limits is one segment, which is what the daily limit counts and
// what the provider bills. A single character outside the GSM 7-bit alphabet moves the whole
// message to UTF-16, which holds fewer.
const (
	gsmSegment   = 160
	utf16Segment = 70
)

// The GSM 7-bit default alphabet (3GPP TS 23.038), and the characters that take an escape in front
// and so count twice.
const (
	gsmBasic = "@£$¥èéùìòÇ\nØø\rÅåΔ_ΦΓΛΩΠΨΣΘΞÆæßÉ !\"#¤%&'()*+,-./0123456789:;<=>?¡" +
		"ABCDEFGHIJKLMNOPQRSTUVWXYZÄÖÑÜ§¿abcdefghijklmnopqrstuvwxyzäöñüà"
	gsmExtended = "^{}\\[~]|€"
)

// smsSize is how much of its segment a text uses, and how much the segment holds.
func smsSize(text string) (used, limit int) {
	for _, r := range text {
		switch {
		case strings.ContainsRune(gsmBasic, r):
			used++
		case strings.ContainsRune(gsmExtended, r):
			used += 2
		default:
			return len(utf16.Encode([]rune(text))), utf16Segment
		}
	}
	return used, gsmSegment
}

// smsWords is one language. A text is "severity: what happened, which alarm".
type smsWords struct {
	severity  map[string]string
	event     map[string]string
	colon     string
	separator string
}

// smsEnded is the event key of an alarm that ended because what it was about was deleted.
const smsEnded = "ENDED"

var smsLanguages = map[string]smsWords{
	model.SMSLocaleEnglish: {
		severity: map[string]string{"CRITICAL": "Critical", "MAJOR": "Major", "MINOR": "Minor",
			"WARNING": "Warning", "INDETERMINATE": "Indeterminate"},
		event: map[string]string{"RAISED": "alarm raised", "ESCALATED": "alarm got worse",
			"RENOTIFIED": "alarm still unresolved (reminder {n})", "CLEARED": "alarm cleared",
			smsEnded: "alarm ended, its source was deleted"},
		colon: ": ", separator: ", ",
	},
	model.SMSLocaleSpanish: {
		severity: map[string]string{"CRITICAL": "Crítica", "MAJOR": "Grave", "MINOR": "Menor",
			"WARNING": "Advertencia", "INDETERMINATE": "Indeterminada"},
		event: map[string]string{"RAISED": "alarma activada", "ESCALATED": "alarma agravada",
			"RENOTIFIED": "alarma sin resolver (aviso {n})", "CLEARED": "alarma resuelta",
			smsEnded: "alarma finalizada, su origen se eliminó"},
		colon: ": ", separator: ", ",
	},
	model.SMSLocaleGerman: {
		severity: map[string]string{"CRITICAL": "Kritisch", "MAJOR": "Hoch", "MINOR": "Gering",
			"WARNING": "Warnung", "INDETERMINATE": "Unbestimmt"},
		event: map[string]string{"RAISED": "Alarm ausgelöst", "ESCALATED": "Alarm verschärft",
			"RENOTIFIED": "Alarm weiterhin offen (Erinnerung {n})", "CLEARED": "Alarm aufgehoben",
			smsEnded: "Alarm beendet, Quelle wurde gelöscht"},
		colon: ": ", separator: ", ",
	},
	model.SMSLocaleChinese: {
		severity: map[string]string{"CRITICAL": "紧急", "MAJOR": "严重", "MINOR": "次要",
			"WARNING": "警告", "INDETERMINATE": "未确定"},
		event: map[string]string{"RAISED": "报警已触发", "ESCALATED": "报警已升级",
			"RENOTIFIED": "报警仍未处理（第{n}次提醒）", "CLEARED": "报警已解除",
			smsEnded: "报警已结束，其来源已删除"},
		colon: "：", separator: "，",
	},
}

// renderSMS writes one alarm as a single-segment text: its severity, what happened and the alarm's
// key, all of which the subject of an alarm e-mail carries too. It leaves out the device's name, the
// value and every link. The key gives way first when there is no room. An event or a severity with
// no wording is an error, never a text that says something else.
func renderSMS(locale string, a AlarmFacts) (string, error) {
	words, ok := smsLanguages[locale]
	if !ok {
		return "", fmt.Errorf("no text message wording for locale %q", locale)
	}
	if a.AlarmToken == "" {
		return "", errNoAlarm
	}
	kind := a.EventType
	if kind == "CLEARED" && a.ClearReason == "ORIGINATOR_DELETED" {
		kind = smsEnded
	}
	event, known := words.event[kind]
	severity, graded := words.severity[a.Severity]
	if !known || !graded {
		return "", fmt.Errorf("no text message wording for alarm event %q of severity %q", a.EventType, a.Severity)
	}
	head := severity + words.colon + strings.ReplaceAll(event, "{n}", strconv.Itoa(a.Escalation))
	key := []rune(strings.Join(strings.FieldsFunc(a.AlarmKey, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " "))
	for keep, cut := len(key), ""; keep > 0; keep, cut = keep-1, "..." {
		text := head + words.separator + strings.TrimSpace(string(key[:keep])) + cut
		if used, limit := smsSize(text); used <= limit {
			return text, nil
		}
	}
	if used, limit := smsSize(head); used > limit {
		return "", fmt.Errorf("the text message for alarm event %q does not fit one segment", a.EventType)
	}
	return head, nil
}
