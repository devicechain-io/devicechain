// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sim

import (
	"context"
	"net/http"
	"slices"
	"sort"
	"sync"
	"testing"
	"time"
)

func TestAirpulseOnlyTheStoryStationsCrossTheirRules(t *testing.T) {
	for _, seed := range []int64{1, 42} {
		for _, station := range airStations() {
			var ozone, traffic, silent int
			// One tick per five simulated minutes.
			for bucket := range 24 * 12 {
				h := float64(bucket) / 12
				r := airStationReading(seed, station, h, int64(bucket))
				if r == nil {
					silent++
					continue
				}
				if r[AirpulseOzoneKey] > airpulseOzoneLimit {
					ozone++
					if h < 13 || h > 19 || r[AirpulseScoreKey] < airpulseBands[2].Value {
						t.Errorf("%s ozone did not raise the afternoon air score: hour %g, %v", station.name, h, r)
					}
				}
				if r[AirpulseNO2Key] > airpulseNO2Limit {
					traffic++
					if h < 7 || h > 10 || r[AirpulseScoreKey] < airpulseBands[2].Value {
						t.Errorf("%s traffic did not raise the morning air score: hour %g, %v", station.name, h, r)
					}
				}
			}
			if (station.token == airpulseMeadow && ozone < 18) || (station.token != airpulseMeadow && ozone != 0) {
				t.Errorf("seed %d: %s has %d ozone exceedances", seed, station.name, ozone)
			}
			if (station.token == airpulseJunction && traffic < 12) || (station.token != airpulseJunction && traffic != 0) {
				t.Errorf("seed %d: %s has %d traffic exceedances", seed, station.name, traffic)
			}
			wantSilence := 0
			if station.token == airpulseLock {
				wantSilence = int((airpulseQuietEnd - airpulseQuietAt) * 12)
			}
			if silent != wantSilence {
				t.Errorf("%s has %d silent ticks, want %d", station.name, silent, wantSilence)
			}
		}
	}
}

func TestAirpulseEmitsOnlyReportingStationsAndAllTheirMeasurements(t *testing.T) {
	s := NewAirpulse(1, Load{}).(*airpulse)
	manifest := s.Manifest()
	devices := manifest.Expand(manifest.Seed)
	var want []string
	for _, metric := range airpulseStationProfile().Metrics {
		want = append(want, metric.Key)
	}
	sort.Strings(want)
	for _, h := range []int{8, 16, 22} {
		var mu sync.Mutex
		got := map[string][]string{}
		rt := fakeIngress(t, 0, func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				Device  string
				Payload struct {
					Entries []struct{ Measurements map[string]string }
				}
			}
			decodeJSON(t, r, &body)
			var keys []string
			for _, entry := range body.Payload.Entries {
				for key := range entry.Measurements {
					keys = append(keys, key)
				}
			}
			sort.Strings(keys)
			mu.Lock()
			got[body.Device] = keys
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
		})
		for i := range devices {
			devices[i].CredentialId = "cred"
		}
		rt.Devices, rt.Load = devices, Load{Concurrency: 1}
		s.now = func() time.Time { return time.Unix(int64(h)*60, 0) }
		if err := s.Tick(context.Background(), rt); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		for _, d := range devices {
			keys := want
			if h == 16 && d.Token == airpulseLock {
				keys = nil
			}
			if !slices.Equal(got[d.Token], keys) {
				t.Errorf("hour %d, %s sent %v, want %v", h, d.Name, got[d.Token], keys)
			}
		}
		mu.Unlock()
	}
}
