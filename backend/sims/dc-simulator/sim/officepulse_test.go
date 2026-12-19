// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sim

import (
	"context"
	"math"
	"net/http"
	"sort"
	"testing"
	"time"
)

// ---- The rooms' stories, checked against the rules that must see them ----------------------------
//
// The board's alarm story is two rooms: Meeting room 3's air turns poor when eleven people sit in a
// room for eight, and Open plan B, which faces west, is too hot late in the afternoon. The failure
// this file exists to catch is the curve and the rule drifting apart (a rooms' ppm-per-person edit
// that leaves the rule's threshold where it was), which leaves the alarm table empty forever with
// every other test green. So each story is asserted from BOTH sides: the room that must cross does,
// and every other room stays under, because a rule that fires in all eight rooms is the same defect
// pointing the other way.

// officeSweep samples a room's readings through a whole sim day, a minute of sim time apart.
func officeSweep(r officeRoom, seed int64) []map[string]float64 {
	var out []map[string]float64
	for m := 0; m < 24*60; m++ {
		h := float64(m) / 60
		out = append(out, officeRoomReading(seed, r, h, int64(m/5)))
	}
	return out
}

func officeCrosses(readings []map[string]float64, key string, threshold float64) (above, below bool) {
	for _, v := range readings {
		if v[key] > threshold {
			above = true
		} else {
			below = true
		}
	}
	return above, below
}

func TestOfficepulseOnlyTheStoryRoomsCrossTheirRules(t *testing.T) {
	poorAir := map[string]bool{"office-meeting-room-3": true}
	tooHot := map[string]bool{"office-open-plan-b": true}
	for _, r := range officeRooms() {
		sweep := officeSweep(r, 1)
		above, below := officeCrosses(sweep, OfficepulseCO2Key, OfficepulseCO2PoorPPM)
		if poorAir[r.token] && !(above && below) {
			t.Errorf("%s: CO2 above the rule's %v ppm = %v, below = %v; the story room must raise AND clear",
				r.name, OfficepulseCO2PoorPPM, above, below)
		}
		if !poorAir[r.token] && above {
			t.Errorf("%s: CO2 crosses the %v ppm rule, so a room with no story raises an alarm", r.name, OfficepulseCO2PoorPPM)
		}
		above, below = officeCrosses(sweep, OfficepulseTemperatureKey, OfficepulseTooHotC)
		if tooHot[r.token] && !(above && below) {
			t.Errorf("%s: temperature above the rule's %v °C = %v, below = %v; the story room must raise AND clear",
				r.name, OfficepulseTooHotC, above, below)
		}
		if !tooHot[r.token] && above {
			t.Errorf("%s: temperature crosses the %v °C rule, so a room with no story raises an alarm", r.name, OfficepulseTooHotC)
		}
	}
}

// The raises are long enough to be seen. A crossing that lasts one sample is a flicker on a board
// whose day is 24 minutes: at a 5 s reading interval a sim hour is 12 readings.
func TestOfficepulseAlarmsLastLongEnoughToWatch(t *testing.T) {
	for _, tc := range []struct {
		token, key string
		threshold  float64
	}{
		{"office-meeting-room-3", OfficepulseCO2Key, OfficepulseCO2PoorPPM},
		{"office-open-plan-b", OfficepulseTemperatureKey, OfficepulseTooHotC},
	} {
		for _, r := range officeRooms() {
			if r.token != tc.token {
				continue
			}
			var minutes int
			for _, v := range officeSweep(r, 1) {
				if v[tc.key] > tc.threshold {
					minutes++
				}
			}
			if minutes < 90 { // sim minutes: at least an hour and a half
				t.Errorf("%s stays above %v for only %d sim minutes", r.name, tc.threshold, minutes)
			}
			if minutes > 8*60 {
				t.Errorf("%s stays above %v for %d sim minutes: the alarm would be on all day", r.name, tc.threshold, minutes)
			}
		}
	}
}

// Every reading stays in the range of a real room, at every sim minute of every room.
func TestOfficepulseReadingsStayPlausible(t *testing.T) {
	for _, r := range officeRooms() {
		for _, v := range officeSweep(r, 7) {
			if v[OfficepulseTemperatureKey] < 17 || v[OfficepulseTemperatureKey] > 31 {
				t.Fatalf("%s temperature %v °C is not a room's", r.name, v[OfficepulseTemperatureKey])
			}
			if v[OfficepulseHumidityKey] < 30 || v[OfficepulseHumidityKey] > 65 {
				t.Fatalf("%s humidity %v %% is not a room's", r.name, v[OfficepulseHumidityKey])
			}
			if v[OfficepulseCO2Key] < 400 || v[OfficepulseCO2Key] > 1700 {
				t.Fatalf("%s CO2 %v ppm is not a room's", r.name, v[OfficepulseCO2Key])
			}
			people := v[OfficepulseOccupancyKey]
			if people != math.Trunc(people) || people < 0 || people > float64(r.capacity+4) {
				t.Fatalf("%s holds %v people (capacity %d)", r.name, people, r.capacity)
			}
		}
	}
}

// The building is empty at night and busy in the day, in every room that is not a meeting room.
func TestOfficepulseOccupancyFollowsTheWorkingDay(t *testing.T) {
	for _, r := range officeRooms() {
		night := officeRoomReading(1, r, 3.0, 0)[OfficepulseOccupancyKey]
		if night != 0 {
			t.Errorf("%s holds %v people at 03:00", r.name, night)
		}
		if r.kind != officeOpen {
			continue
		}
		noon := officeRoomReading(1, r, 10.5, 0)[OfficepulseOccupancyKey]
		if noon < float64(r.capacity)/2 {
			t.Errorf("%s holds only %v of %d people at 10:30", r.name, noon, r.capacity)
		}
	}
}

// A day ends where the next begins: no curve steps at midnight, which would draw a cliff on every
// chart and a spike in every hourly bar.
func TestOfficepulseCurvesAreContinuousAcrossMidnight(t *testing.T) {
	for _, r := range officeRooms() {
		a := officeRoomReading(1, r, 23.99, 100)
		b := officeRoomReading(1, r, 0.0, 100)
		for key, tolerance := range map[string]float64{OfficepulseTemperatureKey: 0.5, OfficepulseCO2Key: 25, OfficepulseHumidityKey: 1.5} {
			if math.Abs(a[key]-b[key]) > tolerance {
				t.Errorf("%s %s steps from %v to %v across midnight", r.name, key, a[key], b[key])
			}
		}
	}
	if d := math.Abs(officePowerKW(1, 23.99, 1) - officePowerKW(1, 0, 1)); d > 0.5 {
		t.Errorf("the building's demand steps by %v kW across midnight", d)
	}
}

// ---- Energy and water are amounts per reading interval ---------------------------------------------

// The bars sum a bucket of per-interval amounts to "used this hour", so the intervals have to add
// up to the rate: twelve readings of one sim hour sum to the demand times an hour.
func TestOfficepulseHourlyAmountsAddUpToTheRate(t *testing.T) {
	dt := officeIntervalHours(5 * time.Second)
	if math.Abs(dt-1.0/12) > 1e-9 {
		t.Fatalf("a 5 s interval is %v sim hours, want 1/12", dt)
	}
	rooms := map[string]officeRoom{}
	var kwh13, kwhDay, litresDay float64
	litresByHour := make([]float64, 24)
	for hour := 0; hour < 24; hour++ {
		var hourKWh float64
		for i := 0; i < 12; i++ {
			h := float64(hour) + float64(i)/12
			kwhNow := officeReading(1, OfficepulsePowerMeter, rooms, h, int64(hour*12+i), dt)[OfficepulseEnergyKey]
			litresNow := officeReading(1, OfficepulseWaterMeter, rooms, h, int64(hour*12+i), dt)[OfficepulseWaterKey]
			hourKWh += kwhNow
			kwhDay += kwhNow
			litresDay += litresNow
			litresByHour[hour] += litresNow
		}
		if hour == 13 {
			kwh13 = hourKWh
		}
		if hourKWh < 10 || hourKWh > 80 {
			t.Errorf("hour %d uses %.1f kWh, outside a 12-80 kW building's range", hour, hourKWh)
		}
	}
	if kwh13 < 45 || kwh13 > 70 {
		t.Errorf("the 13:00 hour uses %.1f kWh, want the afternoon peak (45-70)", kwh13)
	}
	if litresByHour[12] < 250 || litresByHour[12] > 600 {
		t.Errorf("the lunch hour uses %.0f L of water, want 250-600", litresByHour[12])
	}
	if litresByHour[3] > 40 {
		t.Errorf("the 03:00 hour uses %.0f L of water in an empty building", litresByHour[3])
	}
	if kwhDay < 500 || kwhDay > 1100 {
		t.Errorf("a day uses %.0f kWh, want a 60-person office's 500-1100", kwhDay)
	}
	if litresDay < 1500 || litresDay > 5000 {
		t.Errorf("a day uses %.0f L of water, want 1500-5000", litresDay)
	}
}

// ---- The wire ----------------------------------------------------------------------------------------------

// What reaches the ingress is exactly what each device's profile declares, from the real Tick through
// the real emit path: nothing the profile lacks (a card bound to it would be empty) and nothing missing.
func TestOfficepulseEmitsEachDevicesDeclaredMeasurements(t *testing.T) {
	m := NewOfficepulse(1, Load{}).Manifest()
	devices := m.Expand(m.Seed)
	profileOf := map[string]string{}
	for _, dt := range m.DeviceTypes {
		profileOf[dt.Token] = dt.ProfileToken
	}
	want := map[string][]string{}
	for _, d := range devices {
		var keys []string
		for _, mx := range profileByToken(t, m, profileOf[d.DeviceTypeToken]).Metrics {
			keys = append(keys, mx.Key)
		}
		sort.Strings(keys)
		want[d.Token] = keys
	}

	got := map[string][]string{}
	rt := fakeIngress(t, 0, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Device  string `json:"device"`
			Payload struct {
				Entries []struct {
					Measurements map[string]string `json:"measurements"`
				} `json:"entries"`
			} `json:"payload"`
		}
		decodeJSON(t, r, &body)
		var keys []string
		for _, e := range body.Payload.Entries {
			for k := range e.Measurements {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		got[body.Device] = keys
		w.WriteHeader(http.StatusAccepted)
	})
	for i := range devices {
		devices[i].CredentialId = "cred"
	}
	rt.Devices = devices
	rt.Load = Load{Concurrency: 1}

	s := NewOfficepulse(1, Load{}).(*officepulse)
	s.now = func() time.Time { return time.Unix(1_800_000_000, 0) }
	if err := s.Tick(context.Background(), rt); err != nil {
		t.Fatal(err)
	}
	if len(got) != len(devices) {
		t.Fatalf("%d devices reached the wire, want %d", len(got), len(devices))
	}
	for token, keys := range want {
		if len(got[token]) != len(keys) {
			t.Errorf("%s sent %v, its profile declares %v", token, got[token], keys)
			continue
		}
		for i := range keys {
			if got[token][i] != keys[i] {
				t.Errorf("%s sent %v, its profile declares %v", token, got[token], keys)
				break
			}
		}
	}
}

// ---- The clock -----------------------------------------------------------------------------------------------

func TestOfficepulseHourIsAPureFunctionOfTheWallClock(t *testing.T) {
	// The epoch is a sim midnight; 6 wall minutes in is 6:00 sim time.
	if h := officeHour(time.Unix(0, 0)); h != 0 {
		t.Errorf("hour at the epoch = %v", h)
	}
	if h := officeHour(time.Unix(6*60, 0)); math.Abs(h-6) > 1e-9 {
		t.Errorf("hour six wall minutes in = %v, want 6", h)
	}
	a := officeHour(time.Unix(1_800_000_000, 0))
	b := officeHour(time.Unix(1_800_000_000+int64(OfficepulseDayLength/time.Second), 0))
	if math.Abs(a-b) > 1e-9 {
		t.Errorf("one day apart reads %v then %v: the clock drifts", a, b)
	}
	if h := officeHour(time.Unix(1_800_000_000, 999_000_000)); h < 0 || h >= 24 {
		t.Errorf("hour %v outside [0, 24)", h)
	}
}

// The rule and the board's band start at the same number: a band that says "Poor" where the rule has
// not raised yet would be a card and an alarm disagreeing.
func TestOfficepulseBandsStartWhereTheRulesRaise(t *testing.T) {
	m := NewOfficepulse(1, Load{}).Manifest()
	rules := profileByToken(t, m, OfficepulseRoomProfile).DetectionRules
	if len(rules) != 2 {
		t.Fatalf("%d rules on the room profile, want 2", len(rules))
	}
	start := func(bands []widgetThreshold, label string) float64 {
		for _, b := range bands {
			if b.Label == label {
				return b.Value
			}
		}
		t.Fatalf("no band labelled %q", label)
		return 0
	}
	if got := start(officeCO2Bands, "Poor"); got != OfficepulseCO2PoorPPM {
		t.Errorf("the Poor band starts at %v, the rule raises above %v", got, OfficepulseCO2PoorPPM)
	}
	if got := start(officeTempBands, "Too hot"); got != OfficepulseTooHotC {
		t.Errorf("the Too hot band starts at %v, the rule raises above %v", got, OfficepulseTooHotC)
	}
}
