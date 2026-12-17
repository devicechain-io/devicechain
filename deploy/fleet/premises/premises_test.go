// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package premises

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func fixture() Record {
	r := Record{SchemaVersion: 1}
	for i, bind := range []string{"provider", "tofu", "kubernetes", "cloud"} {
		r.Experiments = append(r.Experiments, Premise{
			ID: []string{"E-b", "E-j-1", "E-l", "E-a"}[i], Verdict: Holds,
			Measured: map[string]any{"observed": true}, TofuVersion: "1.10.10",
			ProviderVersion: "6.49.0", KubernetesVersion: "1.34.1",
			Date: "2026-11-21", TranscriptSHA256: strings.Repeat("a", 64),
			Binds: []string{bind},
		})
	}
	return r
}

func TestStalenessScopesMismatch(t *testing.T) {
	base := Pins{Provider: "6.49.0", Tofu: "1.10.10", Kubernetes: "1.34.1"}
	now := time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC)
	for _, component := range []string{"provider", "tofu", "kubernetes", ""} {
		pins := base
		switch component {
		case "provider":
			pins.Provider = "changed"
		case "tofu":
			pins.Tofu = "changed"
		case "kubernetes":
			pins.Kubernetes = "changed"
		}
		result := Staleness(fixture(), pins, now)
		for _, p := range fixture().Experiments {
			want := OK
			if p.Binds[0] == component {
				want = Stale
			}
			if result[p.ID] != want {
				t.Errorf("%s mismatch: %s = %s, want %s", component, p.ID, result[p.ID], want)
			}
		}
	}
	r := fixture()
	r.Experiments[0].Binds = []string{"provider", "tofu", "cloud"}
	r.Experiments[0].TofuVersion = "changed"
	if Staleness(r, base, now)["E-b"] != Stale {
		t.Fatal("second bound version ignored")
	}
	for _, age := range []int{-1, 180, 181} {
		want := OK
		if age < 0 || age > 180 {
			want = Stale
		}
		if Staleness(fixture(), base, now.AddDate(0, 0, age))["E-a"] != want {
			t.Errorf("cloud age %d accepted incorrectly", age)
		}
	}
	for _, bindings := range [][]string{nil, {"unknown"}} {
		r.Experiments[0].Binds = bindings
		if Staleness(r, base, now)["E-b"] != Stale {
			t.Fatal("invalid bindings accepted")
		}
	}
	r = fixture()
	r.Experiments[3].Date = "bad"
	if Staleness(r, base, now)["E-a"] != Stale {
		t.Fatal("invalid cloud date accepted")
	}
}

func TestRequireHolds(t *testing.T) {
	r := fixture()
	if err := r.requireHolds("E-b", "E-a"); err != nil {
		t.Fatal(err)
	}
	if err := r.requireHolds("absent"); !errors.Is(err, ErrPremiseNotHeld) {
		t.Fatalf("absent id accepted: %v", err)
	}
	for _, v := range []Verdict{Fails, Inconclusive, ""} {
		r.Experiments[0].Verdict = v
		if err := r.RequireHolds("E-b"); !errors.Is(err, ErrPremiseNotHeld) {
			t.Fatalf("non-HOLDS accepted: %v", err)
		}
	}
}

func TestValidation(t *testing.T) {
	for _, edit := range []func(*Record){
		func(r *Record) { r.SchemaVersion = 2 },
		func(r *Record) { r.Experiments = append(r.Experiments, r.Experiments[0]) },
		func(r *Record) { r.Experiments[0].ID = "unknown" },
		func(r *Record) { r.Experiments[0].Verdict = "OK" },
		func(r *Record) { r.Experiments[0].Binds = nil },
		func(r *Record) { r.Experiments[0].Binds = []string{"unknown"} },
		func(r *Record) { r.Experiments[0].Binds = []string{"cloud", "cloud"} },
		func(r *Record) { r.Experiments[0].Date = "yesterday" },
		func(r *Record) { r.Experiments[0].TranscriptSHA256 = "missing" },
		func(r *Record) { r.Experiments[0].Measured = nil },
		func(r *Record) { r.Experiments[0].TofuVersion = "" },
	} {
		r := fixture()
		edit(&r)
		if err := r.Validate(); !errors.Is(err, ErrInvalidRecord) {
			t.Fatalf("invalid record accepted: %v", err)
		}
	}
	if err := fixture().Validate(); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		`{"schema_version":1,"experiments":[],"unknown":1}`,
		`{"schema_version":1,"experiments":[]} {}`,
	} {
		if _, err := Parse(strings.NewReader(raw)); !errors.Is(err, ErrInvalidRecord) {
			t.Fatalf("invalid envelope accepted: %v", err)
		}
	}
}

func writeRoot(t *testing.T, base, name, provider string) {
	t.Helper()
	dir := base + "/" + name
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "terraform {\n  required_version = \">= 1.10\"\n  required_providers {\n    google = {\n      source  = \"hashicorp/google\"\n      version = \"" + provider + "\"\n    }\n  }\n}\n"
	if err := os.WriteFile(dir+"/versions.tf", []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestProviderPinFromRoots(t *testing.T) {
	base := t.TempDir()
	if _, err := ProviderPinFromRoots(base); !errors.Is(err, ErrNoFleetRoots) {
		t.Fatalf("no roots must be reported, not guessed: %v", err)
	}
	writeRoot(t, base, "gke-gcs", "8.4.0")
	writeRoot(t, base, "gke-pg", "8.4.0")
	pin, err := ProviderPinFromRoots(base)
	if err != nil || pin != "8.4.0" {
		t.Fatalf("pin = %q, %v", pin, err)
	}
	// The roots must agree: one premise record cannot bind to two providers.
	writeRoot(t, base, "gke-pg", "8.5.0")
	if _, err := ProviderPinFromRoots(base); err == nil {
		t.Fatal("disagreeing roots accepted")
	}
	// A range is not a pin.
	writeRoot(t, base, "gke-pg", "~> 8.4")
	writeRoot(t, base, "gke-gcs", "~> 8.4")
	if _, err := ProviderPinFromRoots(base); err == nil {
		t.Fatal("a version range was accepted as an exact pin")
	}
}

// The negative control the spec asks for: a recorded version that moves must turn the premise STALE.
func TestRecordedVersionMovingMarksPremiseStale(t *testing.T) {
	base := t.TempDir()
	writeRoot(t, base, "gke-gcs", "8.4.0")
	writeRoot(t, base, "gke-pg", "8.4.0")
	r := Record{SchemaVersion: 1, Experiments: []Premise{{
		ID: "E-j-3", Verdict: Holds, Measured: map[string]any{"x": true}, TofuVersion: "1.10.10",
		ProviderVersion: "8.4.0", Date: "2026-11-21", TranscriptSHA256: strings.Repeat("b", 64),
		Binds: []string{"tofu", "provider"},
	}}}
	now := time.Date(2026, 11, 22, 0, 0, 0, 0, time.UTC)
	pin, err := ProviderPinFromRoots(base)
	if err != nil {
		t.Fatal(err)
	}
	if got := Staleness(r, Pins{Provider: pin, Tofu: "1.10.10"}, now)["E-j-3"]; got != OK {
		t.Fatalf("matching pins reported %s", got)
	}
	writeRoot(t, base, "gke-gcs", "8.5.0")
	writeRoot(t, base, "gke-pg", "8.5.0")
	pin, _ = ProviderPinFromRoots(base)
	if got := Staleness(r, Pins{Provider: pin, Tofu: "1.10.10"}, now)["E-j-3"]; got != Stale {
		t.Fatalf("a moved provider pin left the premise %s", got)
	}
	if got := Staleness(r, Pins{Provider: "8.4.0", Tofu: "1.10.11"}, now)["E-j-3"]; got != Stale {
		t.Fatalf("a moved tofu pin left the premise %s", got)
	}
}

func TestDroppedPremisesNeverPass(t *testing.T) {
	r := fixture()
	r.Experiments[3].Verdict = Dropped
	r.Experiments[3].Measured = map[string]any{}
	if err := r.Validate(); !errors.Is(err, ErrInvalidRecord) {
		t.Fatalf("a DROPPED premise without a ruling was accepted: %v", err)
	}
	r.Experiments[3].Measured = map[string]any{"ruling": "2026-12-16: removed", "blocked": "U2"}
	if err := r.Validate(); !errors.Is(err, ErrInvalidRecord) {
		t.Fatalf("a DROPPED premise that is also blocked was accepted: %v", err)
	}
	r.Experiments[3].Measured = map[string]any{"ruling": "2026-12-16: removed"}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := r.RequireHolds("E-a"); !errors.Is(err, ErrPremiseNotHeld) {
		t.Fatalf("a dropped premise satisfied a gate: %v", err)
	}
}

func TestBlockedPremisesNeverPass(t *testing.T) {
	r := fixture()
	r.Experiments[3].Verdict = Holds
	r.Experiments[3].Measured = map[string]any{"blocked": "U2"}
	if err := r.Validate(); !errors.Is(err, ErrInvalidRecord) {
		t.Fatalf("a BLOCKED premise claiming HOLDS was accepted: %v", err)
	}
	r.Experiments[3].Verdict = Inconclusive
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := r.RequireHolds("E-a"); !errors.Is(err, ErrPremiseNotHeld) {
		t.Fatalf("a blocked premise satisfied a gate: %v", err)
	}
}

// The committed record is what the held PRs' gates read.
// truthfulness judges a record against what the cloud probes actually measured, and returns each way it
// claims more. Tier C experiments need a throwaway cloud project. One was authorized on 2026-12-16 (a
// single sandbox project swept by a scheduled reaper), and every Tier C experiment was approved to run
// in it. A cloud premise either carries a measured verdict, or stays INCONCLUSIVE naming its own cause
// (ATTEMPTED: it ran and produced no verdict). Never a pass without a measurement, and no longer U2.
// E-b and E-e (IAM deny policies) were DROPPED by the 2026-12-16 ruling, because the deny-policy role is
// organization-level only and will not be granted. Their allow-side replacement is E-b2.
func truthfulness(r Record) []string {
	var problems []string
	bad := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	cloud := map[string]bool{"E-a": true, "E-b2": true, "E-c": true, "E-d": true, "E-f": true, "E-f2": true,
		"E-g-gcs": true, "E-h": true, "E-i": true, "E-k": true}
	dropped := map[string]bool{"E-b": true, "E-e": true}
	seen := map[string]bool{}
	for _, p := range r.Experiments {
		seen[p.ID] = true
		blocked, _ := p.Measured["blocked"].(string)
		switch {
		case dropped[p.ID]:
			if p.Verdict != Dropped {
				bad("%s was dropped by ruling but is recorded as %s", p.ID, p.Verdict)
			}
			if ruling, _ := p.Measured["ruling"].(string); !strings.Contains(ruling, "2026-12-16") || !strings.Contains(ruling, "E-b2") {
				bad("%s does not name the 2026-12-16 ruling and its replacement E-b2", p.ID)
			}
		case p.Verdict == Dropped:
			bad("%s is DROPPED, but no ruling dropped it", p.ID)
		case !cloud[p.ID]:
		case p.Verdict == Inconclusive:
			if blocked == "" || blocked == "U2" || p.Measured["reason"] == nil {
				bad("%s is INCONCLUSIVE without naming its own cause (U2 no longer applies)", p.ID)
			}
		default:
			if p.Measured["blocked"] != nil {
				bad("%s carries a verdict and a block", p.ID)
			}
			if len(p.Measured) == 0 {
				bad("%s carries a verdict with no measurement", p.ID)
			}
		}
		switch p.ID {
		case "E-b2":
			// The probe asks testIamPermissions for three permissions and grants delete through a
			// condition on the cluster NAME: it measures neither the identity's whole role set nor a
			// grant confined to one cluster, so the record may claim neither.
			if p.Verdict != Holds && p.Verdict != Fails {
				break
			}
			if _, ok := p.Measured["identity_roles"]; ok {
				bad("E-b2 claims the identity's role set, which the probe does not measure")
			}
			if checked, _ := p.Measured["permissions_checked"].([]any); len(checked) == 0 {
				bad("E-b2 does not name the permissions it checked")
			}
			if cond, _ := p.Measured["grant_condition"].(string); !strings.Contains(cond, "resource.name") {
				bad("E-b2 does not record the grant's actual condition")
			}
			for key, v := range p.Measured {
				if text, ok := v.(string); ok && key != "corrected" && strings.Contains(text, "cluster only") {
					bad("E-b2 %s claims a single-cluster grant the condition does not enforce", key)
				}
			}
		case "E-h":
			// Provider-specific behaviour (create timeouts, deletion_protection) is under test: a provider
			// move must stale it.
			if !contains(p.Binds, "provider") {
				bad("E-h measures provider behaviour but does not bind the provider")
			}
			points, _ := p.Measured["points"].([]any)
			for _, raw := range points {
				point, _ := raw.(map[string]any)
				attempted, known := point["import_attempted"].(bool)
				if !known {
					bad("E-h point %v does not say whether an import ran", point["point"])
					continue
				}
				if inState, _ := point["cluster_in_state"].(bool); inState && attempted {
					bad("E-h point %v claims an import although the cluster was already in state", point["point"])
				}
				if !attempted && point["import_succeeded"] != nil {
					bad("E-h point %v reports an import result for an import that never ran", point["point"])
				}
			}
		}
	}
	for id := range cloud {
		if !seen[id] {
			bad("%s is absent from the record", id)
		}
	}
	for id := range dropped {
		if !seen[id] {
			bad("%s (dropped by ruling) is absent from the record", id)
		}
	}
	if err := r.RequireHolds("E-j-1", "E-j-2", "E-j-4"); err != nil {
		bad("the S1-6 premises: %v", err)
	}
	return problems
}

func contains(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

func committedRecord(t *testing.T) Record {
	t.Helper()
	f, err := os.Open("gke.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r, err := Parse(f)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestCommittedRecordTruthfulness(t *testing.T) {
	for _, problem := range truthfulness(committedRecord(t)) {
		t.Error(problem)
	}
}

// Each overclaim a review found in the first assembly must turn the judge red when planted back into
// the committed record, and an empty measurement must not validate at all.
func TestTruthfulnessCatchesOverclaims(t *testing.T) {
	premise := func(r Record, id string) *Premise {
		for i := range r.Experiments {
			if r.Experiments[i].ID == id {
				return &r.Experiments[i]
			}
		}
		t.Fatalf("%s missing from the committed record", id)
		return nil
	}
	cases := []struct {
		name  string
		plant func(r *Record)
	}{
		{"E-b2 claims the identity's role set", func(r *Record) {
			premise(*r, "E-b2").Measured["identity_roles"] = "the console's candidate apply role only"
		}},
		{"E-b2 claims a single-cluster grant", func(r *Record) {
			premise(*r, "E-b2").Measured["grant_scope"] = "delete granted on this cluster only"
		}},
		{"E-b2 drops its grant condition", func(r *Record) { delete(premise(*r, "E-b2").Measured, "grant_condition") }},
		{"E-h reports a skipped import as a success", func(r *Record) {
			for _, raw := range premise(*r, "E-h").Measured["points"].([]any) {
				point := raw.(map[string]any)
				if point["cluster_in_state"] == true {
					point["import_attempted"], point["import_succeeded"] = true, true
				}
			}
		}},
		{"E-h hides whether an import ran", func(r *Record) {
			for _, raw := range premise(*r, "E-h").Measured["points"].([]any) {
				delete(raw.(map[string]any), "import_attempted")
			}
		}},
		{"E-h does not bind the provider", func(r *Record) { premise(*r, "E-h").Binds = []string{"cloud", "tofu"} }},
		{"a dropped premise is missing", func(r *Record) {
			var kept []Premise
			for _, p := range r.Experiments {
				if p.ID != "E-e" {
					kept = append(kept, p)
				}
			}
			r.Experiments = kept
		}},
		{"a dropped premise names no ruling", func(r *Record) { premise(*r, "E-b").Measured["ruling"] = "dropped" }},
	}
	for _, c := range cases {
		r := committedRecord(t)
		c.plant(&r)
		if len(truthfulness(r)) == 0 {
			t.Errorf("planted %q, and the record still reads as truthful", c.name)
		}
	}
	r := committedRecord(t)
	premise(r, "E-b2").Measured = map[string]any{}
	if err := r.Validate(); !errors.Is(err, ErrInvalidRecord) {
		t.Errorf("a HOLDS premise with an empty measurement validated: %v", err)
	}
}

// The committed record, against synthetic fleet roots: moving the roots' pin must stale the
// provider-bound E-j premise and nothing that is not bound to the provider.
func TestCommittedRecordGoesStaleWhenRootPinMoves(t *testing.T) {
	f, err := os.Open("gke.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r, err := Parse(f)
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	writeRoot(t, base, "gke-gcs", "8.4.0")
	writeRoot(t, base, "gke-pg", "8.4.0")
	now := time.Date(2026, 11, 22, 0, 0, 0, 0, time.UTC)
	pins := func() Pins {
		p, err := ProviderPinFromRoots(base)
		if err != nil {
			t.Fatal(err)
		}
		return Pins{Provider: p, Tofu: "1.10.10", Kubernetes: "1.37.0"}
	}
	if got := Staleness(r, pins(), now); got["E-j-3"] != OK || got["E-j-1"] != OK || got["E-l"] != OK {
		t.Fatalf("freshly measured premises already stale: %v", got)
	}
	writeRoot(t, base, "gke-gcs", "8.4.1")
	writeRoot(t, base, "gke-pg", "8.4.1")
	got := Staleness(r, pins(), now)
	if got["E-j-3"] != Stale {
		t.Fatal("E-j-3 binds the provider and must go stale when the roots' pin moves")
	}
	for _, id := range []string{"E-j-1", "E-j-2", "E-j-4", "E-j-5", "E-l"} {
		if got[id] != OK {
			t.Errorf("%s does not bind the provider but went %s", id, got[id])
		}
	}
}

func TestProviderPinIgnoresComments(t *testing.T) {
	base := t.TempDir()
	writeRoot(t, base, "gke-gcs", "8.4.0")
	body := "terraform {\n  required_providers {\n    # google = {\n    #   version = \"8.4.0\"\n    # }\n    /* google = { version = \"8.3.0\" } */\n    google = {\n      source  = \"hashicorp/google\" # was 8.4.0\n      version = \"8.5.0\"\n    }\n  }\n}\n"
	if err := os.WriteFile(base+"/gke-gcs/versions.tf", []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	pin, err := ProviderPinFromRoots(base)
	if err != nil || pin != "8.5.0" {
		t.Fatalf("a commented-out pin masked the live one: %q, %v", pin, err)
	}
}

func TestIsExactVersion(t *testing.T) {
	for v, want := range map[string]bool{"1.10.10": true, "1.10.10-rc1": true, "1.10": false, ">= 1.10": false, "": false, "1.10.10 ": false} {
		if IsExactVersion(v) != want {
			t.Errorf("IsExactVersion(%q) = %v, want %v", v, !want, want)
		}
	}
}
