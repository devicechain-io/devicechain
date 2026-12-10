// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package approval

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/ledger"
)

func mustDigest(t *testing.T, terms Terms) string {
	t.Helper()
	d, err := Digest(terms)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// Pinned vectors: the digest of a fixed envelope is part of every stored approval, so it may
// never move. A change here is a change to what every recorded approval meant.
func TestPinnedDigestVectors(t *testing.T) {
	for name, c := range map[string]struct {
		terms Terms
		want  string
	}{
		"executor step":   {stepTerms(), "sha256:3914be2cc8e5ef52fbe05fc1acd0700f91b2310af79e2979a3b899cfbc23ed09"},
		"standing intent": {intentTerms(), "sha256:f2c1c3c65dece120139cabadf6df38e69d82fab4c89f24444bccb6556c2e6d53"},
	} {
		if got := mustDigest(t, c.terms); got != c.want {
			t.Errorf("%s: digest %s, want %s", name, got, c.want)
		}
	}
}

// How the terms were written down does not move the digest.
func TestDigestIsCanonical(t *testing.T) {
	base := mustDigest(t, intentTerms())
	x := intentTerms()
	x.Scope.Points = []string{"mode", "brightness"}
	x.Bounds.Values["mode"] = ValueBound{Enum: []string{"night", "auto"}}
	x.Bounds.Values["brightness"] = ValueBound{Min: str("0.000"), Max: str("80.50")}
	ny := time.FixedZone("ET", -5*3600)
	x.Expiry.RequestedAt = x.Expiry.RequestedAt.In(ny)
	x.Expiry.ExpiresAt = x.Expiry.ExpiresAt.In(ny)
	x.Expiry.ApproveBy = x.Expiry.ApproveBy.In(ny)
	if got := mustDigest(t, x); got != base {
		t.Fatalf("a reordered or rezoned copy digests %s, want %s", got, base)
	}

	step := stepTerms()
	empty := stepTerms()
	empty.Conditions, empty.Evidence.Required, empty.Scope.Target.Members = []Condition{}, []string{}, []string{}
	step.Conditions, step.Evidence.Required = nil, nil
	if mustDigest(t, empty) != mustDigest(t, step) {
		t.Fatal("an empty set and an absent one digest differently")
	}
	noValues, emptyValues := stepTerms(), stepTerms()
	noValues.Bounds.Values, emptyValues.Bounds.Values = nil, map[string]ValueBound{}
	if mustDigest(t, noValues) != mustDigest(t, emptyValues) {
		t.Fatal("an empty map and an absent one digest differently")
	}
}

// The canonical bytes of the executor-step vector, so a reader can see exactly what is digested.
func TestPinnedCanonicalForm(t *testing.T) {
	c, err := canonicalTerms(stepTerms())
	if err != nil {
		t.Fatal(err)
	}
	got, err := ledger.Canonical(c)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"approvers":{"authorities":["cluster:approve"],"policy":{"source":"platform","version":"1"},"required":1,"selfRule":"NEVER","stepUpMaxAgeSeconds":300},"area":"fleet-manager","bounds":{"kinds":["instance.upgrade"],"maxLinesPerOperation":1,"maxOperationsOpen":1,"safety":{"ambiguityThreshold":null,"failureThreshold":null,"maxPostsPerSecond":null,"settleDeadlineSeconds":600},"values":{"release":{"enum":["1.16.0"],"max":null,"min":null}}},"conditions":[{"maxAgeSeconds":60,"name":"enrollment-verified"}],"evidence":{"required":["plan"],"shownDigest":"sha256:bb"},"expiry":{"approveBy":"2026-12-11T12:00:00Z","expiresAt":"2026-12-11T12:00:00Z","notBefore":null,"requestedAt":"2026-12-10T12:00:00Z"},"impact":"ROUTINE","kind":"EXECUTOR_STEP","originClassMax":"MANUAL","proposer":{"class":"PERSON","principal":"ada@example.com"},"rate":null,"scope":{"count":1,"maxDevices":0,"points":["release"],"target":{"kind":"SINGLE","memberDigest":"","members":null,"ref":"instance/prod-1"}},"subject":{"digest":"sha256:aa","ref":"op-123/step-1"},"tenant":"provider-a","token":"env-1","version":1}`
	if string(got) != want {
		t.Fatalf("canonical form moved:\n got %s\nwant %s", got, want)
	}
}

// Every digest-covered field moves the digest.
func TestDigestCoversEveryField(t *testing.T) {
	// Two approvers in the base, so the impact edit moves impact alone.
	baseTerms := intentTerms()
	baseTerms.Approvers.Required = 2
	base := mustDigest(t, baseTerms)
	edits := map[string]func(*Terms){
		"token":           func(x *Terms) { x.Token = "env-2" },
		"tenant":          func(x *Terms) { x.Tenant = "provider-b" },
		"area":            func(x *Terms) { x.Area = "command-delivery" },
		"version":         func(x *Terms) { x.Version = 2 },
		"subject ref":     func(x *Terms) { x.Subject.Ref = "lights@5" },
		"subject digest":  func(x *Terms) { x.Subject.Digest = "sha256:ce" },
		"proposer":        func(x *Terms) { x.Proposer.Principal = "bob@example.com" },
		"impact":          func(x *Terms) { x.Impact = ImpactDestructive },
		"origin class":    func(x *Terms) { x.OriginClassMax = control.ClassManual },
		"target":          func(x *Terms) { x.Scope.Target.Ref = "lobby@4" },
		"member digest":   func(x *Terms) { x.Scope.Target.MemberDigest = "sha256:de" },
		"count":           func(x *Terms) { x.Scope.Count = 49 },
		"max devices":     func(x *Terms) { x.Scope.MaxDevices = 49 },
		"points":          func(x *Terms) { x.Scope.Points = []string{"brightness", "mode", "x"} },
		"kinds":           func(x *Terms) { x.Bounds.Kinds = []string{"config.set", "facets.set"} },
		"value range":     func(x *Terms) { x.Bounds.Values["brightness"] = ValueBound{Min: str("0"), Max: str("80.6")} },
		"value enum":      func(x *Terms) { x.Bounds.Values["mode"] = ValueBound{Enum: []string{"auto"}} },
		"safety":          func(x *Terms) { x.Bounds.Safety.MaxPostsPerSecond = i64(51) },
		"lines":           func(x *Terms) { x.Bounds.MaxLinesPerOperation = 49 },
		"open operations": func(x *Terms) { x.Bounds.MaxOperationsOpen = 1 },
		"rate":            func(x *Terms) { x.Rate.MaxLinesPerPeriod = i64(499) },
		"rate period":     func(x *Terms) { x.Rate.PeriodSeconds = 60 },
		"requested at":    func(x *Terms) { x.Expiry.RequestedAt = t0.Add(-time.Second) },
		"approve by":      func(x *Terms) { x.Expiry.ApproveBy = t0.Add(time.Hour) },
		"not before":      func(x *Terms) { x.Expiry.NotBefore = at(time.Hour) },
		"expires at":      func(x *Terms) { x.Expiry.ExpiresAt = x.Expiry.ExpiresAt.Add(-time.Second) },
		"required":        func(x *Terms) { x.Approvers.Required = 1 },
		"authorities":     func(x *Terms) { x.Approvers.Authorities = []string{"intent:approve", "x"} },
		"step-up":         func(x *Terms) { x.Approvers.StepUpMaxAgeSeconds = 899 },
		"self rule":       func(x *Terms) { x.Approvers.SelfRule, x.Approvers.Required = SelfSoleAdminCoolingOff, 1 },
		"policy":          func(x *Terms) { x.Approvers.Policy.Version = "2" },
		"conditions":      func(x *Terms) { x.Conditions[0].MaxAgeSeconds = 59 },
		"evidence":        func(x *Terms) { x.Evidence.Required = []string{"plan", "shadow"} },
		"shown digest":    func(x *Terms) { x.Evidence.ShownDigest = "sha256:bc" },
	}
	for name, edit := range edits {
		x := intentTerms()
		x.Approvers.Required = 2
		edit(&x)
		if got := mustDigest(t, x); got == base {
			t.Errorf("%s: the digest did not move", name)
		}
	}
}
