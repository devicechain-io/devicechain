// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package comparison

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"
	"time"
)

func TestGoldenSeedBit(t *testing.T) {
	devices := roster(40)
	slices.Reverse(devices)
	p, _, err := Draw(devices, 20, metric, 0b01)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"fixture-000", "fixture-003"} {
		if got := p.Pairs()[i].Treated.Token; got != want {
			t.Fatalf("pair %d treated %s, want %s", i, got, want)
		}
	}
}

func TestRefuseAmbiguousIdentity(t *testing.T) {
	// Leave enough good pairs to catch silently excluding the bad row.
	for name, edit := range map[string]func(*Identity){
		"tenant":      func(id *Identity) { id.Tenant.ID = "" },
		"unknown":     func(id *Identity) { id.Tenant.Known = false },
		"other epoch": func(id *Identity) { id.Tenant.Epoch = time.Time{} },
		"token":       func(id *Identity) { id.Token = "" },
		"missing ID":  func(id *Identity) { id.DeviceID = 0 },
		"alias":       func(id *Identity) { id.DeviceID = 1 },
		"incarnation": func(id *Identity) { id.Incarnation = 0 },
		"generation":  func(id *Identity) { id.GenerationKnown = false },
		"conflict":    func(id *Identity) { id.TrackingDisabled = true },
	} {
		devices := roster(41)
		edit(&devices[40].Before.Identity)
		if _, _, err := Draw(devices, 20, metric, 0); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	devices := roster(41)
	devices[40] = devices[0]
	devices[40].Before.Identity.DeviceID = 41
	if _, _, err := Draw(devices, 20, metric, 0); err == nil {
		t.Fatal("two IDs claimed one token")
	}
}

func TestStartRoster(t *testing.T) {
	p, _, _ := trial(t, 20, metric)
	var ids []Identity
	for _, pair := range p.Pairs() {
		ids = append(ids, pair.Control.Before.Identity, pair.Treated.Before.Identity)
	}
	slices.Reverse(ids)
	if err := p.CheckRoster(ids); err != nil {
		t.Fatal(err)
	}
	if p.CheckRoster(ids[1:]) == nil || p.CheckRoster(append(ids, ids[0])) == nil {
		t.Fatal("accepted different roster size")
	}
	ids[0].UnitGeneration++
	if p.CheckRoster(ids) == nil {
		t.Fatal("dispatch to replacement")
	}
	ids[0] = ids[1]
	if p.CheckRoster(ids) == nil {
		t.Fatal("duplicate masked missing device")
	}
}

func TestReplacementUnderSameToken(t *testing.T) {
	p, e, after := trial(t, 20, metric)
	pair := p.Pairs()[0]
	for _, d := range []Device{pair.Treated, pair.Control} {
		for _, replace := range []func(*Identity){
			func(id *Identity) { id.DeviceID++ },
			func(id *Identity) { id.Incarnation++ },
			func(id *Identity) { id.UnitGeneration++ },
			func(id *Identity) { id.GenerationKnown = false },
			func(id *Identity) { id.Tenant.Epoch = time.Time{} },
			func(id *Identity) { id.Tenant.ID = "another fixture" },
		} {
			original := after[d.Token]
			a := original
			replace(&a.Identity)
			a.Value += 50
			after[d.Token] = a
			r := p.Decide(e, after)
			if r.Verdict != CannotTell || r.Interval95 != nil || r.Worse != 0 ||
				len(r.Reasons) != 1 || r.Reasons[0] != (Exclusion{d.Token, "changed device"}) {
				t.Fatalf("compared replacement %+v under %s: %+v", a.Identity, d.Token, r)
			}
			after[d.Token] = original
		}
	}
}

func TestFrozenBaselineRoundTrip(t *testing.T) {
	devices := roster(43)
	devices[0].SharedLoad = true
	devices[1].Before.Identity.UnitGeneration = 9
	devices[2].Before.Value = 107
	devices[3].Before.Load = 108
	devices[4].Before.Identity = Identity{
		Tenant: Tenant{ID: "fixture", Known: true}, Token: devices[4].Token,
		DeviceID: 5, Incarnation: 5, TrackingDisabled: true,
	}
	if _, _, err := Draw(devices, 20, metric, 5); err == nil {
		t.Fatal("accepted mixed tenant epochs")
	}
	devices[4].Before.Identity.Tenant = devices[0].Before.Identity.Tenant
	p, _, err := Draw(devices, 20, metric, 5)
	if err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	slices.Reverse(devices)
	retry, _, err := Draw(devices, 20, metric, 5)
	if err != nil {
		t.Fatal(err)
	}
	clear(devices)
	clear(p.Pairs())
	var restored Plan
	if err := json.Unmarshal(want, &restored); err != nil {
		t.Fatal(err)
	}
	for _, plan := range []Plan{p, retry, restored} {
		got, err := json.Marshal(plan)
		if err != nil || !bytes.Equal(got, want) || !slices.Equal(plan.Pairs(), p.Pairs()) || plan.metric != metric {
			t.Fatal("changed frozen baseline", err)
		}
	}
	var f frozen
	if err := json.Unmarshal(want, &f); err != nil {
		t.Fatal(err)
	}
	f.Pairs[0].Treated, f.Pairs[0].Control = f.Pairs[0].Control, f.Pairs[0].Treated
	bad, err := json.Marshal(f)
	if err != nil || json.Unmarshal(bad, &restored) == nil {
		t.Fatal("accepted inconsistent allocation", err)
	}
}

func TestCommonBaseline(t *testing.T) {
	for _, offset := range []time.Duration{time.Nanosecond, -5 * time.Minute} {
		devices := roster(40)
		devices[1].Before.Window.Start = devices[1].Before.Window.Start.Add(offset)
		if _, _, err := Draw(devices, 20, metric, 0); err == nil {
			t.Fatal("accepted different baseline", offset)
		}
	}
	devices := roster(40)
	devices[1].Before.SealedAt = devices[1].Before.Window.End()
	if _, _, err := Draw(devices, 20, metric, 0); err == nil {
		t.Fatal("accepted unsealed baseline")
	}
}

func TestExposureWindow(t *testing.T) {
	p, e, after := trial(t, 20, metric)
	id := p.Pairs()[0].Treated.Before.Identity
	if p.Decide(e, after).Verdict != MayBeReviewed {
		t.Fatal("complete evidence held")
	}
	for _, tc := range []struct{ delay, start time.Duration }{
		{time.Hour + time.Second, 95 * time.Minute},
		{2 * time.Hour, 150 * time.Minute},
	} {
		e.Confirmed[id] = e.Dispatch.Add(tc.delay)
		w, err := p.AfterWindow(e)
		if err != nil || w.Start != e.Dispatch.Add(tc.start) || w.End().Sub(w.Start) != 8*time.Hour ||
			w.SealAfter().Sub(w.End()) != 15*time.Minute {
			t.Fatal(w, err)
		}
	}
	for _, delay := range []time.Duration{-1, 2*time.Hour + 1} {
		e.Confirmed[id] = e.Dispatch.Add(delay)
		if _, err := p.AfterWindow(e); err == nil {
			t.Fatal("accepted invalid confirmation", delay)
		}
	}
	delete(e.Confirmed, id)
	if _, err := p.AfterWindow(e); err == nil {
		t.Fatal("missing confirmation")
	}
	id.UnitGeneration++
	e.Confirmed[id] = e.Dispatch
	if _, err := p.AfterWindow(e); err == nil {
		t.Fatal("confirmed replacement")
	}
}
