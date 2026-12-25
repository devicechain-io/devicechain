// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package control

import (
	"database/sql"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const enforcedIsConstant = Enforced

// The two files behind the claims_dormant build tag, each with the only value it may hold.
var enforcedFiles = map[string]string{"enforced.go": "true", "enforced_dormant.go": "false"}

func TestEnforcedCannotBeToggled(t *testing.T) {
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	declared := map[string]string{}
	uses := 0
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range f.Decls {
			if gen, ok := decl.(*ast.GenDecl); ok {
				for _, spec := range gen.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for i, id := range vs.Names {
						if id.Name != "Enforced" {
							continue
						}
						if gen.Tok != token.CONST || i >= len(vs.Values) {
							t.Fatal("Enforced must be a literal constant")
						}
						lit, ok := vs.Values[i].(*ast.Ident)
						if !ok {
							t.Fatal("Enforced must be a literal constant")
						}
						declared[name] = lit.Name
					}
				}
			}
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok && id.Name == "Enforced" {
					uses++
					if fn.Name.Name != "ResolveActionAt" || fn.Recv != nil {
						t.Error("only ResolveActionAt may read Enforced")
					}
				}
				return true
			})
		}
	}
	if !maps.Equal(declared, enforcedFiles) || uses != 1 {
		t.Fatalf("Enforced declared=%v, uses=%d; want %v, 1", declared, uses, enforcedFiles)
	}
}

func admissionFixture() (time.Time, Effect, Claim) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	return now, Effect{Stamp: Stamp{Class: ClassSchedule, Writer: "service:writer"}, Kind: KindDirect},
		Claim{Token: "hold", Holder: "principal:crew", Class: ClassManual, Purpose: PurposeHold,
			LeaseUntil: now.Add(time.Hour), AcquiredGeneration: 10}
}

// G3: literal matrix, rows are effect classes, columns are covering claim
// classes, both ordered EMERGENCY, SAFETY, MANUAL, SCHEDULE, OPTIMIZATION.
// A=admitted, R=would refuse, H=shared human admission. Expectations are pinned,
// not computed from Rank or the implementation's comparison rules.
func TestAdmitPinnedClassVectors(t *testing.T) {
	classes := []Class{ClassEmergency, ClassSafety, ClassManual, ClassSchedule, ClassOptimization}
	direct := [5][5]string{
		{"H", "A", "A", "A", "A"},
		{"R", "R", "A", "A", "A"},
		{"R", "R", "H", "A", "A"},
		{"R", "R", "R", "R", "A"},
		{"R", "R", "R", "R", "R"},
	}
	bulk := [5][5]string{
		{"R", "A", "A", "A", "A"},
		{"R", "R", "A", "A", "A"},
		{"R", "R", "R", "A", "A"},
		{"R", "R", "R", "R", "A"},
		{"R", "R", "R", "R", "R"},
	}
	// Equal-class human bulk effects share every purpose except HOLD.
	bulkShared := [5][5]string{
		{"A", "A", "A", "A", "A"},
		{"R", "R", "A", "A", "A"},
		{"R", "R", "A", "A", "A"},
		{"R", "R", "R", "R", "A"},
		{"R", "R", "R", "R", "R"},
	}
	// A matching writer is exempt only at or above the claim's class.
	ownHolder := [5][5]string{
		{"A", "A", "A", "A", "A"},
		{"R", "A", "A", "A", "A"},
		{"R", "R", "A", "A", "A"},
		{"R", "R", "R", "A", "A"},
		{"R", "R", "R", "R", "A"},
	}
	outcomes := map[string]Outcome{"A": OutcomeAdmitted, "R": OutcomeWouldRefuse, "H": OutcomeManualOverHold}
	for i, effectClass := range classes {
		for j, claimClass := range classes {
			for _, kind := range []Kind{KindDirect, KindBulk} {
				for _, purpose := range []Purpose{PurposeHold, PurposeStanding, PurposeOverride, PurposeProtective, PurposeEmergency} {
					name := string(effectClass) + "/" + string(claimClass) + "/" + string(kind) + "/" + string(purpose)
					t.Run(name, func(t *testing.T) {
						now, effect, claim := admissionFixture()
						effect.Stamp.Class, effect.Kind = effectClass, kind
						claim.Class, claim.Purpose = claimClass, purpose
						want := outcomes[direct[i][j]]
						if kind == KindBulk {
							want = outcomes[bulk[i][j]]
							if purpose != PurposeHold {
								want = outcomes[bulkShared[i][j]]
							}
						}
						wantVerdict := Verdict{Outcome: want}
						if want != OutcomeAdmitted {
							wantVerdict.Claim = claim
						}
						if want == OutcomeWouldRefuse {
							wantVerdict.Code = CodeControlClaim
							if purpose == PurposeHold {
								wantVerdict.Code = CodeControlHold
							}
						}
						if got := Admit(effect, []Claim{claim}, now); got != wantVerdict {
							t.Fatalf("Admit = %+v, want %+v", got, wantVerdict)
						}
						effect.Stamp.Writer = "principal:crew"
						claim.Holder = effect.Stamp.Writer
						wantVerdict = Verdict{Outcome: outcomes[ownHolder[i][j]]}
						if kind == KindBulk && purpose == PurposeHold && effectClass == claimClass &&
							(effectClass == ClassManual || effectClass == ClassEmergency) {
							wantVerdict.Outcome = OutcomeWouldRefuse
						}
						if wantVerdict.Outcome == OutcomeWouldRefuse {
							wantVerdict.Claim, wantVerdict.Code = claim, CodeControlClaim
							if purpose == PurposeHold {
								wantVerdict.Code = CodeControlHold
							}
						}
						if got := Admit(effect, []Claim{claim}, now); got != wantVerdict {
							t.Fatalf("own holder: %+v, want %+v", got, wantVerdict)
						}
					})
				}
			}
		}
	}
}

func TestAdmitLeaseAndMissingClassVectors(t *testing.T) {
	now, effect, claim := admissionFixture()
	for _, offset := range []time.Duration{-time.Nanosecond, 0, time.Nanosecond} {
		c := claim
		c.LeaseUntil = now.Add(offset)
		want := Verdict{Outcome: OutcomeAdmitted}
		if offset > 0 {
			want = Verdict{Outcome: OutcomeWouldRefuse, Code: CodeControlHold, Claim: c}
		}
		if got := Admit(effect, []Claim{c}, now); got != want {
			t.Errorf("lease offset %s: %+v, want %+v", offset, got, want)
		}
	}
	if got := Admit(effect, nil, now); got != (Verdict{Outcome: OutcomeAdmitted}) {
		t.Errorf("no covering claims: %+v", got)
	}
	for _, class := range []Class{"", "future", ClassOptimization} {
		effect.Stamp.Class = class
		if got := Admit(effect, []Claim{claim}, now); got.Outcome != OutcomeWouldRefuse || got.Code != CodeControlHold {
			t.Errorf("unreadable class %q gained human privilege: %+v", class, got)
		}
	}
	for _, stored := range []sql.NullString{{}, {Valid: true}, {String: "future", Valid: true}} {
		effect.Stamp.Class, _ = Parse(stored)
		if got := Admit(effect, []Claim{claim}, now); got.Outcome != OutcomeWouldRefuse {
			t.Errorf("missing stored class gained human privilege: %+v", got)
		}
	}
}

func TestAdmitDecisiveClaim(t *testing.T) {
	now, effect, claim := admissionFixture()
	claim.Class, claim.Purpose = ClassSchedule, PurposeStanding
	early := claim
	early.Token, early.AcquiredGeneration = "early", 2
	tied := early
	tied.Token = "a"
	for _, claims := range [][]Claim{{claim, early, tied}, {tied, early, claim}, {early, claim, tied}} {
		before := append([]Claim(nil), claims...)
		if got := Admit(effect, claims, now); got != (Verdict{Outcome: OutcomeWouldRefuse, Code: CodeControlClaim, Claim: tied}) {
			t.Errorf("same-class acquisition tie: %+v", got)
		}
		for i := range claims {
			if claims[i] != before[i] {
				t.Fatal("Admit mutated covering claims")
			}
		}
	}
	// Acquisition order decides before the token: an earlier claim whose token sorts LAST still
	// wins, so a token-only ordering cannot pass this.
	first, later := early, early
	first.Token, first.AcquiredGeneration = "z", 2
	later.Token, later.AcquiredGeneration = "a", 10
	for _, claims := range [][]Claim{{first, later}, {later, first}} {
		if got := Admit(effect, claims, now); got.Claim != first {
			t.Errorf("earliest acquisition must decide over token order: %+v", got)
		}
	}
	higher := claim
	higher.Class, higher.Token = ClassSafety, "higher"
	for _, claims := range [][]Claim{{early, higher}, {higher, early}} {
		if got := Admit(effect, claims, now); got.Claim != higher {
			t.Errorf("highest class must decide: %+v", got)
		}
	}
	effect.Stamp.Class = ClassManual
	claim.Class, claim.Purpose = ClassManual, PurposeHold
	for _, claims := range [][]Claim{{claim, higher}, {higher, claim}} {
		if got := Admit(effect, claims, now); got.Outcome != OutcomeWouldRefuse || got.Claim != higher {
			t.Errorf("refusal must outrank shared human admission: %+v", got)
		}
	}
}

func TestAdmitInvalidValuesFailClosed(t *testing.T) {
	t.Run("empty writer and holder", func(t *testing.T) {
		now, effect, claim := admissionFixture()
		effect.Stamp.Writer, claim.Holder = "", ""
		// Cover both a higher-class claim and an equal-class claim: the latter
		// isolates the nonempty-writer guard from the holder's class check.
		for _, class := range []Class{ClassManual, ClassSchedule} {
			claim.Class = class
			want := Verdict{Outcome: OutcomeWouldRefuse, Code: CodeControlHold, Claim: claim}
			if got := Admit(effect, []Claim{claim}, now); got != want {
				t.Fatalf("empty writer against %s became holder: %+v, want %+v", class, got, want)
			}
		}
	})
	now, effect, claim := admissionFixture()
	effect.Stamp.Class = ClassManual
	for _, kind := range []Kind{"", "direct", "future"} {
		effect.Kind = kind
		if got := Admit(effect, []Claim{claim}, now); got.Outcome != OutcomeWouldRefuse {
			t.Errorf("unknown kind %q gained direct-write privilege: %+v", kind, got)
		}
	}
	effect.Kind = KindDirect
	for _, class := range []Class{"", "future"} {
		claim.Class = class
		if got := Admit(effect, []Claim{claim}, now); got.Outcome != OutcomeWouldRefuse {
			t.Errorf("invalid covering class %q was ignored: %+v", class, got)
		}
	}
	claim.Class, claim.LeaseUntil = ClassManual, time.Time{}
	if got := Admit(effect, []Claim{claim}, now); got.Outcome != OutcomeAdmitted {
		t.Errorf("zero lease was honoured: %+v", got)
	}
}

// Behavioural control independent of the constant guard: a real raw refusal
// and a real shared-human verdict must both remain effective admissions.
func TestVerdictEffectiveAlwaysAdmits(t *testing.T) {
	now, effect, claim := admissionFixture()
	for _, class := range []Class{ClassSchedule, ClassManual, ClassEmergency} {
		effect.Stamp.Class = class
		got := Admit(effect, []Claim{claim}, now)
		wantRaw := map[Class]Outcome{ClassSchedule: OutcomeWouldRefuse, ClassManual: OutcomeManualOverHold, ClassEmergency: OutcomeAdmitted}[class]
		if got.Outcome != wantRaw {
			t.Fatalf("baseline raw outcome = %s, want %s", got.Outcome, wantRaw)
		}
		if effective := got.Effective(); effective != OutcomeAdmitted {
			t.Errorf("raw %s became effective %s; this build must admit", got.Outcome, effective)
		}
		if got.Outcome != wantRaw {
			t.Fatal("Effective changed raw evidence")
		}
	}
}

func TestKindOf(t *testing.T) {
	for _, tc := range []struct {
		writer string
		want   Kind
	}{
		{"fleetop:op", KindBulk}, {"fleetop:", KindBulk},
		{"principal:ada", KindDirect}, {"service:ep", KindDirect},
		{"", KindDirect}, {"Fleetop:op", KindDirect}, {"principal:fleetop:op", KindDirect},
	} {
		if got := KindOf(Stamp{Writer: tc.writer}); got != tc.want {
			t.Errorf("KindOf(%q) = %s, want %s", tc.writer, got, tc.want)
		}
	}
}

func TestPointPatterns(t *testing.T) {
	for _, tc := range []struct {
		point   Point
		valid   bool
		matches bool
	}{
		{Point{Kind: PointAll}, true, true},
		{Point{Kind: PointKey, Name: "valve"}, true, true},
		{Point{Kind: PointKey, Name: "other"}, true, false},
		{Point{Kind: "FAMILY", Name: "valve"}, false, false},
		{Point{Kind: "FAMILY"}, false, false},
		{Point{}, false, false},
		{Point{Kind: PointKey}, false, false},
		{Point{Kind: PointAll, Name: "valve"}, false, false},
		{Point{Kind: "key", Name: "valve"}, false, false},
	} {
		if err := tc.point.Validate(); (err == nil) != tc.valid {
			t.Errorf("%+v: Validate = %v", tc.point, err)
		}
		if got := tc.point.Matches("valve"); got != tc.matches {
			t.Errorf("%+v: Matches = %v, want %v", tc.point, got, tc.matches)
		}
		if tc.point.Matches("") {
			t.Errorf("%+v matched an empty key", tc.point)
		}
	}
}

func TestAdmitAllocations(t *testing.T) {
	now, effect, claim := admissionFixture()
	claims := []Claim{claim}
	if got := testing.AllocsPerRun(1000, func() { Admit(effect, claims, now) }); got != 0 {
		t.Fatalf("Admit allocated %v times, want 0", got)
	}
}

func BenchmarkAdmit(b *testing.B) {
	now, effect, claim := admissionFixture()
	for _, size := range []int{0, 1, 100} {
		claims := make([]Claim, size)
		for i := range claims {
			claims[i] = claim
			claims[i].AcquiredGeneration = int64(i)
		}
		name := map[int]string{0: "empty", 1: "one", 100: "hundred"}[size]
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				Admit(effect, claims, now)
			}
		})
	}
}

func TestAdmitUnknownKindCannotBypassOwnHumanHold(t *testing.T) {
	for _, class := range []Class{ClassManual, ClassEmergency} {
		now, effect, hold := admissionFixture()
		effect.Stamp.Writer = hold.Holder
		effect.Stamp.Class, hold.Class = class, class
		for _, kind := range []Kind{"", "BULKK", "FUTURE", KindBulk, KindDirect} {
			effect.Kind = kind
			want := Verdict{Outcome: OutcomeWouldRefuse, Code: CodeControlHold, Claim: hold}
			if kind == KindDirect {
				want = Verdict{Outcome: OutcomeAdmitted}
			}
			if got := Admit(effect, []Claim{hold}, now); got != want {
				t.Errorf("%s holder, kind %q: got %+v, want %+v", class, kind, got, want)
			}
		}
	}
}
