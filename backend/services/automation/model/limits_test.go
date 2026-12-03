// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/intent"
)

func entries(n int, l intent.Lifecycle) []QuotaEntry {
	out := make([]QuotaEntry, n)
	for i := range out {
		out[i] = QuotaEntry{IntentID: int64(i + 1), Token: "t", Lifecycle: l}
	}
	return out
}

func TestCheckCreate(t *testing.T) {
	if err := CheckCreate(entries(intent.MaxIntentsPerTenant-1, intent.LifecycleShadow)); err != nil {
		t.Fatalf("the 50th create: %v", err)
	}
	e := wantCode(t, CheckCreate(entries(intent.MaxIntentsPerTenant, intent.LifecycleDraft)), CodeQuotaExceeded)
	if e.Extensions()["quota"] != QuotaIntents {
		t.Fatalf("extensions %v", e.Extensions())
	}
	// RETIRED is not counted; SUSPENDED is.
	mixed := append(entries(intent.MaxIntentsPerTenant-1, intent.LifecycleSuspended), entries(10, intent.LifecycleRetired)...)
	if err := CheckCreate(mixed); err != nil {
		t.Fatalf("retired intents counted: %v", err)
	}
	wantCode(t, CheckCreate(append(mixed, QuotaEntry{Lifecycle: intent.LifecycleSuspended})), CodeQuotaExceeded)
}

func TestObservedDevices(t *testing.T) {
	e := func(id int64, l intent.Lifecycle, max int64) QuotaEntry {
		q := QuotaEntry{IntentID: id, Token: "t", Lifecycle: l}
		if max > 0 {
			q.PublishedSpec = doc(spec{maxDevices: max})
		}
		return q
	}
	per := int64(intent.MaxDevicesPerIntent)
	next := parsed(t, spec{maxDevices: per})
	cases := []struct {
		name    string
		entries []QuotaEntry
		want    int64
	}{
		{"alone", nil, per},
		{"SHADOW and SUSPENDED counted", []QuotaEntry{e(1, intent.LifecycleShadow, per/2), e(2, intent.LifecycleSuspended, per/4)}, per + per/2 + per/4},
		{"RETIRED and DRAFT not counted", []QuotaEntry{e(1, intent.LifecycleRetired, per-1), e(2, intent.LifecycleDraft, 0)}, per},
		{"a republish does not count itself twice", []QuotaEntry{e(10, intent.LifecycleShadow, per), e(2, intent.LifecycleShadow, 1)}, per + 1},
	}
	for _, c := range cases {
		got, err := ObservedDevicesAfterPublish(c.entries, 10, next)
		if err != nil || got != c.want {
			t.Errorf("%s: %d, %v; want %d", c.name, got, err, c.want)
		}
	}
	// Exactly the tenant's budget, in ceiling-sized intents: the publishing intent (id 10, whose
	// current version is replaced by next) and enough others to fill the rest. At the launch
	// ceiling that is MaxIntentsPerTenant intents, so "over" below, one intent more, is a state
	// the API cannot reach (the intent count refuses it first); the function is checked on its
	// own arithmetic here, and observedQuota (api_suite_test.go) covers what the API can reach.
	full := intent.MaxObservedDevicesPerTenant / per
	at := []QuotaEntry{e(10, intent.LifecycleShadow, per)}
	for i := int64(1); i < full; i++ {
		l := intent.LifecycleShadow
		if i%3 == 0 {
			l = intent.LifecycleSuspended
		}
		at = append(at, e(100+i, l, per))
	}
	if err := CheckObservedDevices(at, 10, next); err != nil {
		t.Fatalf("exactly %d: %v", intent.MaxObservedDevicesPerTenant, err)
	}
	over := append(at, e(5, intent.LifecycleShadow, 1))
	q := wantCode(t, CheckObservedDevices(over, 10, next), CodeQuotaExceeded)
	if q.Extensions()["quota"] != QuotaObservedDevices {
		t.Fatalf("extensions %v", q.Extensions())
	}
	bad := e(7, intent.LifecycleSuspended, 1)
	bad.Token, bad.PublishedSpec = "broken", []byte(`{}`)
	s := wantCode(t, CheckObservedDevices([]QuotaEntry{bad}, 10, next), CodeStoredSpecInvalid)
	if s.OtherIntentToken != "broken" {
		t.Fatalf("named %q", s.OtherIntentToken)
	}
}

func TestAdmission(t *testing.T) {
	var a Admission
	release, err := a.Enter("t1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Enter("t1"); CodeOf(err) != CodeConflict {
		t.Fatalf("a second publish in the tenant: %v", err)
	}
	other, err := a.Enter("t2")
	if err != nil {
		t.Fatalf("another tenant: %v", err)
	}
	release()
	release()
	again, err := a.Enter("t1")
	if err != nil {
		t.Fatalf("after release: %v", err)
	}
	// The double release above did not free the slot taken since.
	if _, err := a.Enter("t1"); CodeOf(err) != CodeConflict {
		t.Fatalf("a stale release freed a held slot: %v", err)
	}
	again()
	other()
}
