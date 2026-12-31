// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sim

import (
	"context"
	"math"
	"net/http"
	"slices"
	"sort"
	"testing"
	"time"
)

func TestCampuspulseStories(t *testing.T) {
	type trigger struct{ device, metric string }
	want := map[trigger]bool{
		{campusPool, campusLeakKey}: true, {campusLibrary, campusExcessKey}: true, {campusWorkshop, campusFaultKey}: true,
	}
	thresholds := map[string]float64{campusLeakKey: campusLeakLimit, campusExcessKey: 0, campusFaultKey: 0}
	for _, seed := range []int64{1, 7, 42} {
		counts := map[trigger]int{}
		for second := range int64(2 * OfficepulseDayLength / time.Second) {
			if second%5 != 0 {
				continue
			}
			at := time.Unix(second, 0)
			hour := officeHour(at)
			readings := campusReadings(seed, at, 1.0/12)
			for _, b := range campusBuildings() {
				values := readings[b.token]
				for key, threshold := range thresholds {
					cause := trigger{b.token, key}
					if values[key] <= threshold {
						continue
					}
					if !want[cause] || officeDay(at) != 0 {
						t.Fatalf("seed %d: unplanned %s at %s, hour %.2f", seed, key, b.name, hour)
					}
					counts[cause]++
					switch key {
					case campusLeakKey:
						if hour >= 5.5 || values[campusWaterKey] <= campusLeakLimit || values[campusStatusKey] != 1 {
							t.Fatalf("the leak and visible water flow/status disagree at %.2f", hour)
						}
					case campusExcessKey:
						if hour < 7 || hour >= 10 || values[campusLoadKey] <= values[campusLimitKey] || values[campusStatusKey] != 2 {
							t.Fatalf("the peak and visible load/limit/status disagree at %.2f", hour)
						}
					case campusFaultKey:
						roof := readings[campusSolar]
						if roof[campusSolarTarget] < 125 || roof[campusSolarOutput] != 0 || values[campusFaultKey] != roof[campusSolarTarget] ||
							readings[campusSummary][campusSolarShare] != 0 || values[campusStatusKey] != 3 {
							t.Fatalf("the trip and visible output/share/status disagree at %.2f", hour)
						}
					}
				}
			}
		}
		for cause := range want {
			if counts[cause] < 12 {
				t.Errorf("seed %d: %v lasted %d samples, want at least one simulated hour", seed, cause, counts[cause])
			}
		}
	}
}

func TestCampuspulseMeterBalanceAndBattery(t *testing.T) {
	var energy [24]float64
	var supplied, delivered float64
	for second := int64(0); second < 24*60; second += 5 {
		at := time.Unix(second, 0)
		readings := campusReadings(1, at, officeIntervalHours(5*time.Second))
		var demand, water float64
		for _, b := range campusBuildings() {
			v := readings[b.token]
			// Five wall seconds are five campus minutes. Check each meter
			// independently so distribution loss cannot migrate into a building.
			amount := v[campusWaterUsedKey]
			if math.Abs(amount-v[campusWaterKey]/12) > 1e-9 {
				t.Fatalf("%s reports %g L for %g L/h over five minutes", b.name, amount, v[campusWaterKey])
			}
			water += amount
			demand += v[campusLoadKey]
			if v[campusHeatKey] <= 0 || v[campusWaterKey] < 0 || v[campusLoadKey] <= 0 {
				t.Fatalf("%s has an invalid reading at %s: %v", b.name, at, v)
			}
		}
		summary := readings[campusSummary]
		if math.Abs(summary[campusEnergyKey]-demand/12) > 0.0051 ||
			summary[campusSolarShare] != round1(100*readings[campusSolar][campusSolarOutput]/demand) {
			t.Fatalf("meter summary disagrees with the buildings or roof at %s", at)
		}
		used := readings[campusWaterMain][campusWaterUsedKey]
		if math.Abs(used-water-2) > 1e-9 {
			t.Fatalf("main %.3f L, buildings %.3f L at %s, want 2 L lost before the buildings", used, water, at)
		}
		supplied += used
		delivered += water
		energy[second/60] += summary[campusEnergyKey]
		if charge := readings[campusBattery][campusChargeKey]; charge < 20 || charge > 85 {
			t.Fatalf("battery charge %.1f%% is outside its dispatch band", charge)
		}
	}
	loss := supplied - delivered
	if share := loss / supplied; math.Abs(loss-576) > 1e-8 || share < 0.03 || share > 0.06 {
		t.Errorf("campus day: main %.3f L, buildings %.3f L, loss %.3f L (%.2f%%)", supplied, delivered, loss, 100*share)
	}
	if energy[8] <= 2*energy[3] {
		t.Errorf("opening demand does not stand out against the night: %.0f vs %.0f kWh", energy[8], energy[3])
	}
}

func TestCampuspulseEmitsEachDevicesDeclaredMeasurements(t *testing.T) {
	s := NewCampuspulse(1, Load{}).(*campuspulse)
	s.now = func() time.Time { return time.Unix(13*60, 0) }
	manifest := s.Manifest()
	profiles := map[string]string{}
	for _, typ := range manifest.DeviceTypes {
		profiles[typ.Token] = typ.ProfileToken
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
		for _, entry := range body.Payload.Entries {
			for key := range entry.Measurements {
				got[body.Device] = append(got[body.Device], key)
			}
		}
		w.WriteHeader(http.StatusAccepted)
	})
	rt.Devices = manifest.Expand(manifest.Seed)
	rt.Load = Load{Concurrency: 1}
	for i := range rt.Devices {
		rt.Devices[i].CredentialId = "cred"
	}
	if err := s.Tick(context.Background(), rt); err != nil {
		t.Fatal(err)
	}
	if len(got) != len(rt.Devices) {
		t.Fatalf("%d devices reached the wire, want %d", len(got), len(rt.Devices))
	}
	for _, d := range rt.Devices {
		var want []string
		for _, m := range profileByToken(t, manifest, profiles[d.DeviceTypeToken]).Metrics {
			want = append(want, m.Key)
		}
		sort.Strings(want)
		sort.Strings(got[d.Token])
		if !slices.Equal(got[d.Token], want) {
			t.Errorf("%s sent %v, want %v", d.Token, got[d.Token], want)
		}
	}
}

// A screen shows an alarm's name beside its value. This one's value is what goes over the limit, not
// the demand itself, so its name says so.
func TestCampuspulseLimitAlarmNamesTheExtraDemand(t *testing.T) {
	for _, profile := range NewCampuspulse(1, Load{}).Manifest().Profiles {
		for _, rule := range profile.DetectionRules {
			if rule.Token == CampusPeakRule {
				if want := "Extra demand above agreed limit"; rule.Name != want {
					t.Fatalf("the alarm is called %q, want %q", rule.Name, want)
				}
				return
			}
		}
	}
	t.Fatal("the campus has no limit alarm")
}
