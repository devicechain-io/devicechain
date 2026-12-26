// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"math/big"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/calcfield"
	"gorm.io/gorm"
)

// ReplayStored is how much of a replayed event is already in the store.
type ReplayStored int

const (
	ReplayStoredNone ReplayStored = iota // nothing: it can be written
	ReplayStoredAll                      // every reading, with the same value: a duplicate
	ReplayStoredPart                     // some readings, or another value for one: refuse it
)

// replayRow is what one payload row says. Unit, data type and classifier come from the profile,
// which may have changed since, so they are not compared.
type replayRow struct {
	key     replayRowKey
	text    string
	numbers [6]replayNumber
}

type replayRowKey struct {
	name string
	at   int64
}

// replayNumber is a value and the decimal places its column keeps.
type replayNumber struct {
	value  sql.NullFloat64
	places int
}

func (a replayNumber) same(b replayNumber) bool {
	return a.value.Valid == b.value.Valid && a.stored() == b.stored()
}

// stored is the value as its column gives it back: the server rounds the shortest decimal of the
// float (rdb.NumericColumn), a half away from zero, and FloatString rounds the same way.
func (a replayNumber) stored() float64 {
	exact, ok := new(big.Rat).SetString(strconv.FormatFloat(a.value.Float64, 'f', -1, 64))
	if !ok {
		return a.value.Float64 // NaN or an infinity
	}
	rounded, _ := strconv.ParseFloat(exact.FloatString(a.places), 64)
	return rounded
}

func (a replayRow) same(b replayRow) bool {
	for i := range a.numbers {
		if !a.numbers[i].same(b.numbers[i]) {
			return false
		}
	}
	return a.key == b.key && a.text == b.text
}

func replayRows(rows *EventRows) []replayRow {
	var out []replayRow
	for _, m := range rows.Measurements {
		text := ""
		if m.TextValue != nil {
			text = "=" + *m.TextValue
		}
		out = append(out, replayRow{key: replayRowKey{m.Name, m.OccurredTime.UnixMicro()}, text: text,
			numbers: [6]replayNumber{{m.Value, calcfield.StoredDecimals}}})
	}
	for _, l := range rows.Locations {
		out = append(out, replayRow{key: replayRowKey{"", l.OccurredTime.UnixMicro()},
			numbers: [6]replayNumber{{l.Latitude, 8}, {l.Longitude, 8}, {l.Elevation, 4},
				{l.Accuracy, 4}, {l.Speed, 4}, {l.Heading, 4}}})
	}
	for _, a := range rows.Alerts {
		out = append(out, replayRow{key: replayRowKey{fmt.Sprintf("%q %q", a.Type, a.Source), a.OccurredTime.UnixMicro()},
			text: fmt.Sprintf("%d %s", a.Level, a.Message)})
	}
	return out
}

// ReplayStored compares what the replayed event would store with what the store holds of the same
// message. A changed profile can give a message another event ID, so its events are also found by
// the time the platform received it (every delivery carries the same one) and by the alternate ID.
// The pieces of one long device report share both times, so finding one of them decides nothing by
// itself: the readings do.
func (api *Api) ReplayStored(ctx context.Context, tx *gorm.DB, parent *Event, own *EventRows) (ReplayStored, error) {
	db := tx.WithContext(ctx)
	var found []Event
	if err := db.Select("event_id", "alt_id").
		Where("occurred_time = ? AND (event_id = ? OR (device_token = ? AND ((processed_time = ? AND event_type = ?) OR alt_id = ?)))",
			parent.OccurredTime, parent.EventId, parent.DeviceToken, parent.ProcessedTime, parent.EventType, parent.AltId).
		Find(&found).Error; err != nil || len(found) == 0 {
		return ReplayStoredNone, err
	}
	ids, sameID, taken := make([][]byte, len(found)), false, false
	for i, e := range found {
		ids[i] = e.EventId
		sameID = sameID || bytes.Equal(e.EventId, parent.EventId)
		taken = taken || (e.AltId.Valid && e.AltId == parent.AltId)
	}
	want := replayRows(own)
	if len(want) == 0 {
		// Nothing to compare but the identity itself.
		if sameID {
			return ReplayStoredAll, nil
		}
		return ReplayStoredPart, nil
	}
	from, to := want[0].key.at, want[0].key.at
	for _, w := range want {
		from, to = min(from, w.key.at), max(to, w.key.at)
	}
	// The found events are the pieces of one message, so the lists are short.
	db = db.Where("device_token = ? AND event_id IN ? AND occurred_time BETWEEN ? AND ?",
		parent.DeviceToken, ids, time.UnixMicro(from).UTC(), time.UnixMicro(to+1).UTC()).Session(&gorm.Session{})
	var held EventRows
	var err error
	switch {
	case len(own.Measurements) != 0:
		err = db.Find(&held.Measurements).Error
	case len(own.Locations) != 0:
		err = db.Find(&held.Locations).Error
	default:
		err = db.Find(&held.Alerts).Error
	}
	if err != nil {
		return ReplayStoredNone, err
	}
	stored := make(map[replayRowKey][]replayRow)
	for _, h := range replayRows(&held) {
		stored[h.key] = append(stored[h.key], h)
	}
	matched, clash := 0, sameID || taken
	for _, w := range want {
		same := false
		for _, h := range stored[w.key] {
			same = same || w.same(h)
		}
		if same {
			matched++
		} else if len(stored[w.key]) != 0 {
			clash = true
		}
	}
	switch {
	case matched == len(want):
		return ReplayStoredAll, nil
	case matched == 0 && !clash:
		return ReplayStoredNone, nil
	}
	return ReplayStoredPart, nil
}
