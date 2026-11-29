// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package publish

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
	next := parsed(t, spec{maxDevices: 100_000})
	cases := []struct {
		name    string
		entries []QuotaEntry
		want    int64
	}{
		{"alone", nil, 100_000},
		{"SHADOW and SUSPENDED counted", []QuotaEntry{e(1, intent.LifecycleShadow, 50_000), e(2, intent.LifecycleSuspended, 70_000)}, 220_000},
		{"RETIRED and DRAFT not counted", []QuotaEntry{e(1, intent.LifecycleRetired, 90_000), e(2, intent.LifecycleDraft, 0)}, 100_000},
		{"a republish does not count itself twice", []QuotaEntry{e(10, intent.LifecycleShadow, 100_000), e(2, intent.LifecycleShadow, 1)}, 100_001},
	}
	for _, c := range cases {
		got, err := ObservedDevicesAfterPublish(c.entries, 10, next)
		if err != nil || got != c.want {
			t.Errorf("%s: %d, %v; want %d", c.name, got, err, c.want)
		}
	}
	at := []QuotaEntry{e(1, intent.LifecycleShadow, 100_000), e(2, intent.LifecycleShadow, 100_000),
		e(3, intent.LifecycleSuspended, 100_000), e(4, intent.LifecycleShadow, 100_000), e(10, intent.LifecycleShadow, 100_000)}
	if err := CheckObservedDevices(at, 10, next); err != nil {
		t.Fatalf("exactly 500,000: %v", err)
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
