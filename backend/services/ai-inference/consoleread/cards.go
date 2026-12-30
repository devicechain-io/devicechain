// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package consoleread

import (
	"context"
	"errors"
	"strings"
	"unicode"

	"github.com/devicechain-io/dc-microservice/callerread"
	"github.com/rs/zerolog/log"
)

// Source says who wrote a text on a card.
type Source string

const (
	// SourceDevice is text a device sent or may have chosen, the least trusted answer.
	SourceDevice Source = "DEVICE"
	// SourceOperator is text a person of the tenant wrote.
	SourceOperator Source = "OPERATOR"
)

// Text is a string somebody else chose, for a card. The Console shows it as plain text next to
// its source; it is never markup, a link or part of a question to a model.
type Text struct {
	Value  string
	Source Source
}

// maxTextRunes bounds one text of a card.
const maxTextRunes = 1024

// textFrom keeps text on one line and in reading order: control and direction characters, which
// can make a value look like something else, become spaces.
func textFrom(source Source, value string) Text { return boundedText(source, value, maxTextRunes) }

func boundedText(source Source, value string, limit int) Text {
	runes := []rune(value)
	if len(runes) > limit {
		runes = append(runes[:limit:limit], '…')
	}
	return Text{Source: source, Value: strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return ' '
		}
		return r
	}, string(runes))}
}

// Section is one part of an answer. Its zero value is "unknown": a part that was refused or
// failed says so, and is never shown as empty or as zero.
type Section[T any] struct {
	Known bool
	Rows  []T
	// Total is how many there are; Rows holds the first MaxRows.
	Total int
}

func known[T any](rows []T, total int) Section[T] {
	return Section[T]{Known: true, Rows: rows[:min(len(rows), MaxRows)], Total: total}
}

// DeviceCard is one device.
type DeviceCard struct {
	Token, DeviceType             string
	Name, Description, ExternalID Text
}

// ReadingCard is the last value of one metric: Value for a number, TextValue for a text.
type ReadingCard struct {
	Name, Unit   Text
	Value        *float64
	TextValue    *Text
	OccurredTime string
}

// AlarmCard is one alarm.
type AlarmCard struct {
	Token, Device, State, Severity, RaisedTime string
	Acknowledged                               bool
	Key, Metric                                Text
	LastValue                                  *float64
}

// DeviceStatus is what a person asks first about one device. State has no row when the device
// never reported.
type DeviceStatus struct {
	Device   DeviceCard
	State    Section[callerread.DeviceState]
	Readings Section[ReadingCard]
	Alarms   Section[AlarmCard]
}

// ErrNotFound means the caller sees no such device, whether or not one exists.
var ErrNotFound = errors.New("no such device")

// DeviceCards turns devices into cards.
func DeviceCards(devices []callerread.Device) []DeviceCard {
	cards := make([]DeviceCard, 0, len(devices))
	for _, d := range devices {
		cards = append(cards, DeviceCard{Token: d.Token, DeviceType: d.DeviceType.Token, Name: textFrom(SourceDevice, d.Name),
			Description: textFrom(SourceDevice, d.Description), ExternalID: textFrom(SourceDevice, d.ExternalID)})
	}
	return cards
}

// AlarmCards turns alarms into cards.
func AlarmCards(alarms []callerread.Alarm) []AlarmCard {
	cards := make([]AlarmCard, 0, len(alarms))
	for _, a := range alarms {
		cards = append(cards, AlarmCard{Token: a.Token, Device: a.OriginatorToken, State: a.State, Severity: a.Severity,
			RaisedTime: a.RaisedTime, Acknowledged: a.Acknowledged, LastValue: a.LastValue,
			Key: textFrom(SourceOperator, a.AlarmKey), Metric: textFrom(SourceOperator, a.MetricKey)})
	}
	return cards
}

func readingCards(readings []callerread.Measurement) []ReadingCard {
	cards := make([]ReadingCard, 0, len(readings))
	for _, m := range readings {
		card := ReadingCard{Name: textFrom(SourceDevice, m.Name), Unit: textFrom(SourceOperator, m.Unit), Value: m.Value, OccurredTime: m.OccurredTime}
		if m.TextValue != nil {
			text := textFrom(SourceDevice, *m.TextValue)
			card.TextValue = &text
		}
		cards = append(cards, card)
	}
	return cards
}

// DeviceStatus reads one device with its state, last readings and active alarms. The device
// itself must be readable. Each other part stands on its own: one the caller may not read, or
// that fails, is unknown while the rest is shown.
func (r *Reader) DeviceStatus(ctx context.Context, token string) (DeviceStatus, error) {
	devices, err := r.Devices(ctx, []string{token})
	if err != nil {
		return DeviceStatus{}, err
	}
	if len(devices) == 0 {
		return DeviceStatus{}, ErrNotFound
	}
	out := DeviceStatus{Device: DeviceCards(devices)[0]}
	unknown := func(part string, err error) {
		log.Info().Err(err).Str("part", part).Msg("Part of an assistant answer is unknown")
	}

	if states, err := r.DeviceStates(ctx, []string{token}); err != nil {
		unknown("state", err)
	} else {
		out.State = known(states, len(states))
	}
	if readings, err := r.Measurements(ctx, token); err != nil {
		unknown("readings", err)
	} else {
		out.Readings = known(readingCards(readings), len(readings))
	}
	if page, err := r.ActiveAlarms(ctx, 1, token); err != nil {
		unknown("alarms", err)
	} else {
		out.Alarms = known(AlarmCards(page.Alarms), page.Total)
	}
	// A turn that was cancelled or ran out of time has no answer, rather than an unknown one.
	return out, ctx.Err()
}
