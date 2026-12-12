// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package approval

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/ledger"
)

func TestCompare(t *testing.T) {
	const (
		same   = ledger.PolicySame
		narrow = ledger.PolicyNarrower
		wide   = ledger.PolicyWider
		incomp = ledger.PolicyIncomparable
	)
	cases := []struct {
		name string
		edit func(*Terms)
		want Change
	}{
		{"identical", func(*Terms) {}, same},
		{"reordered sets", func(x *Terms) { x.Scope.Points = []string{"mode", "brightness"} }, same},
		{"new token and version", func(x *Terms) { x.Token, x.Version = "env-2", 2 }, same},
		{"fewer devices", func(x *Terms) { x.Scope.MaxDevices = 40 }, narrow},
		{"more devices", func(x *Terms) { x.Scope.MaxDevices = 60 }, wide},
		{"fewer points", func(x *Terms) {
			x.Scope.Points = []string{"brightness"}
			delete(x.Bounds.Values, "mode")
		}, narrow},
		{"another point", func(x *Terms) { x.Scope.Points = []string{"brightness", "mode", "x"} }, wide},
		{"swapped point", func(x *Terms) {
			x.Scope.Points = []string{"brightness", "x"}
			delete(x.Bounds.Values, "mode")
		}, incomp},
		{"lower origin class", func(x *Terms) { x.OriginClassMax = control.ClassOptimization }, narrow},
		{"higher origin class", func(x *Terms) { x.OriginClassMax = control.ClassManual }, wide},
		{"destructive", func(x *Terms) { x.Impact, x.Approvers.Required = ImpactDestructive, 2 }, incomp},
		{"tighter range", func(x *Terms) { x.Bounds.Values["brightness"] = ValueBound{Min: str("10"), Max: str("80")} }, narrow},
		{"looser max", func(x *Terms) { x.Bounds.Values["brightness"] = ValueBound{Min: str("0"), Max: str("81")} }, wide},
		{"open min", func(x *Terms) { x.Bounds.Values["brightness"] = ValueBound{Max: str("80.5")} }, wide},
		{"shifted range", func(x *Terms) { x.Bounds.Values["brightness"] = ValueBound{Min: str("1"), Max: str("90")} }, incomp},
		{"same range written differently", func(x *Terms) {
			x.Bounds.Values["brightness"] = ValueBound{Min: str("0.0"), Max: str("80.50")}
		}, same},
		{"bound dropped", func(x *Terms) { delete(x.Bounds.Values, "mode") }, wide},
		{"smaller enum", func(x *Terms) { x.Bounds.Values["mode"] = ValueBound{Enum: []string{"auto"}} }, narrow},
		{"enum became range", func(x *Terms) { x.Bounds.Values["mode"] = ValueBound{Min: str("0")} }, incomp},
		{"another effect kind", func(x *Terms) { x.Bounds.Kinds = []string{"config.set", "facets.set"} }, wide},
		{"lower post rate", func(x *Terms) { x.Bounds.Safety.MaxPostsPerSecond = i64(10) }, narrow},
		{"no post rate", func(x *Terms) { x.Bounds.Safety.MaxPostsPerSecond = nil }, wide},
		{"other settle deadline", func(x *Terms) { x.Bounds.Safety.SettleDeadlineSeconds = 60 }, incomp},
		{"fewer lines", func(x *Terms) { x.Bounds.MaxLinesPerOperation = 10 }, narrow},
		{"more open operations", func(x *Terms) { x.Bounds.MaxOperationsOpen = 3 }, wide},
		{"lower rate", func(x *Terms) { x.Rate.MaxLinesPerPeriod = i64(100) }, narrow},
		{"unlimited rate", func(x *Terms) { x.Rate.MaxOperationsPerPeriod = nil }, wide},
		{"other rate period", func(x *Terms) { x.Rate.PeriodSeconds = 60 }, incomp},
		{"earlier expiry", func(x *Terms) { x.Expiry.ExpiresAt = x.Expiry.ExpiresAt.Add(-time.Hour) }, narrow},
		{"later expiry", func(x *Terms) { x.Expiry.ExpiresAt = x.Expiry.ExpiresAt.Add(time.Hour) }, wide},
		{"later start", func(x *Terms) { x.Expiry.NotBefore = at(time.Hour) }, narrow},
		{"two approvers", func(x *Terms) { x.Approvers.Required = 2 }, incomp},
		{"more authorities", func(x *Terms) { x.Approvers.Authorities = []string{"intent:approve", "x"} }, incomp},
		{"younger step-up", func(x *Terms) { x.Approvers.StepUpMaxAgeSeconds = 300 }, incomp},
		{"older step-up", func(x *Terms) { x.Approvers.StepUpMaxAgeSeconds = 1800 }, wide},
		{"self-approval allowed", func(x *Terms) { x.Approvers.SelfRule = SelfSoleAdminCoolingOff }, wide},
		{"another condition", func(x *Terms) { x.Conditions = append(x.Conditions, Condition{"no-hold", 30}) }, narrow},
		{"condition dropped", func(x *Terms) { x.Conditions = nil }, wide},
		{"older condition evidence", func(x *Terms) { x.Conditions[0].MaxAgeSeconds = 120 }, wide},
		{"more evidence", func(x *Terms) { x.Evidence.Required = []string{"plan", "shadow"} }, incomp},
		{"less evidence", func(x *Terms) { x.Evidence.Required = nil }, wide},
		{"other shown digest", func(x *Terms) { x.Evidence.ShownDigest = "sha256:ff" }, incomp},
		{"other subject digest", func(x *Terms) { x.Subject.Digest = "sha256:ff" }, incomp},
		{"other tenant", func(x *Terms) { x.Tenant = "provider-b" }, incomp},
		{"other proposer", func(x *Terms) { x.Proposer.Principal = "bob@example.com" }, incomp},
		{"group at another version", func(x *Terms) { x.Scope.Target.Ref = "lobby@4" }, incomp},
		{"narrower and wider at once", func(x *Terms) {
			x.Scope.MaxDevices = 40
			x.Bounds.MaxLinesPerOperation = 60
		}, incomp},
		{"invalid requested terms", func(x *Terms) { x.Kind = "AUTO" }, incomp},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := intentTerms()
			c.edit(&req)
			if got := Compare(intentTerms(), req); got != c.want {
				t.Fatalf("Compare = %s, want %s", got, c.want)
			}
			if Reusable(Compare(intentTerms(), req)) != (c.want == same || c.want == narrow) {
				t.Fatal("Reusable disagrees with the order")
			}
		})
	}
}

// Explicit member sets compare as sets; without them a target compares only by identity.
func TestCompareMembers(t *testing.T) {
	withMembers := func(m ...string) Terms {
		x := intentTerms()
		x.Scope.Target = Target{Kind: TargetList, MemberDigest: "sha256:" + m[0], Members: m}
		x.Scope.Count = int64(len(m))
		return x
	}
	if got := Compare(withMembers("a", "b", "c"), withMembers("a", "b")); got != ledger.PolicyNarrower {
		t.Fatalf("subset: %s", got)
	}
	if got := Compare(withMembers("a", "b"), withMembers("a", "b", "c")); got != ledger.PolicyWider {
		t.Fatalf("superset: %s", got)
	}
	if got := Compare(withMembers("a", "b"), withMembers("a", "c")); got != ledger.PolicyIncomparable {
		t.Fatalf("overlap: %s", got)
	}
}

func TestCompareMemberTargetIdentity(t *testing.T) {
	for _, c := range []struct {
		name string
		edit func(*Target)
	}{
		{"different kind", func(x *Target) { x.Kind = TargetSnapshot }},
		{"different reference", func(x *Target) { x.Ref = "lobby@4" }},
	} {
		t.Run(c.name, func(t *testing.T) {
			approved := intentTerms()
			approved.Scope.Target.Members = devices(int(approved.Scope.Count))
			requested := approved
			c.edit(&requested.Scope.Target)
			if err := Validate(requested); err != nil {
				t.Fatalf("requested terms must be valid: %v", err)
			}
			if got := Compare(approved, requested); got != ledger.PolicyIncomparable || Reusable(got) {
				t.Errorf("Compare = %s, want incomparable and unusable", got)
			}
		})
	}
}

func TestCompareDisallowsPreviouslyAllowedSelfApproval(t *testing.T) {
	approved := intentTerms()
	approved.Approvers.SelfRule = SelfSoleAdminCoolingOff
	requested := intentTerms()
	if err := Validate(approved); err != nil {
		t.Fatalf("approved terms must be valid: %v", err)
	}
	if got := Compare(approved, requested); got != ledger.PolicyIncomparable || Reusable(got) {
		t.Errorf("Compare = %s, want incomparable and unusable", got)
	}
}

func TestReusable(t *testing.T) {
	for c, want := range map[Change]bool{
		ledger.PolicySame: true, ledger.PolicyNarrower: true,
		ledger.PolicyWider: false, ledger.PolicyIncomparable: false, "": false,
	} {
		if Reusable(c) != want {
			t.Errorf("Reusable(%q) = %v", c, !want)
		}
	}
}
