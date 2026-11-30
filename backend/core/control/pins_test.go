// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package control

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/intent"
)

// TestIntentClassesAreControlClasses pins core/intent's Class, which exists ahead of this package,
// to the same spellings: an intent's class is the class its effects will be stamped with.
func TestIntentClassesAreControlClasses(t *testing.T) {
	if string(intent.ClassSchedule) != string(ClassSchedule) {
		t.Errorf("intent.ClassSchedule = %q, control.ClassSchedule = %q", intent.ClassSchedule, ClassSchedule)
	}
	if string(intent.ClassOptimization) != string(ClassOptimization) {
		t.Errorf("intent.ClassOptimization = %q, control.ClassOptimization = %q", intent.ClassOptimization, ClassOptimization)
	}
	// Every spelling intent accepts is a control class. The probe set holds every control class,
	// their lower-case forms and the near-misses a careless addition would use.
	probes := []string{"", "PROTECTION", "HUMAN_DIRECT", "OPTIMISATION"}
	for _, c := range Classes() {
		probes = append(probes, string(c), strings.ToLower(string(c)))
	}
	accepted := 0
	for _, p := range probes {
		if intent.Class(p).Valid() {
			accepted++
			if !Class(p).Valid() {
				t.Errorf("intent accepts class %q, which is not a control class", p)
			}
		}
	}
	if accepted != 2 {
		t.Errorf("intent accepts %d of the probed classes, want 2 (SCHEDULE, OPTIMIZATION); "+
			"a new intent class needs a matching control class and this pin updated", accepted)
	}
	// The probes only see spellings this package already knows. A class added to core/intent
	// under a new spelling is caught by reading intent's own declarations: every constant of
	// type Class in its sources must be valid there and be a control class.
	declared := intentClassConstants(t)
	if len(declared) < 2 {
		t.Fatalf("found %d Class constants in core/intent's sources (%v); the pin is not reading the package",
			len(declared), declared)
	}
	for _, v := range declared {
		if !intent.Class(v).Valid() {
			t.Errorf("core/intent declares Class %q but its Valid rejects it", v)
		}
		if !Class(v).Valid() {
			t.Errorf("core/intent declares Class %q, which is not a control class", v)
		}
	}
	// An intent never carries a protection or manual class.
	for _, c := range []Class{ClassEmergency, ClassSafety, ClassManual} {
		if intent.Class(c).Valid() {
			t.Errorf("intent accepts %s", c)
		}
	}
}

// intentClassConstants returns the value of every constant of type Class declared in core/intent's
// non-test sources, including one that inherits the type from the spec above it in a const block.
// A Class constant whose value is not a string literal fails the test rather than being skipped.
func intentClassConstants(t *testing.T) []string {
	t.Helper()
	names, err := filepath.Glob(filepath.Join("..", "intent", "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	var values []string
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range f.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST {
				continue
			}
			var typ ast.Expr
			for _, spec := range gen.Specs {
				vs := spec.(*ast.ValueSpec)
				if vs.Type != nil || len(vs.Values) > 0 {
					typ = vs.Type
				}
				id, ok := typ.(*ast.Ident)
				if !ok || id.Name != "Class" {
					continue
				}
				if len(vs.Values) != len(vs.Names) {
					t.Fatalf("%s: Class constant %v has no literal value per name; read it by hand", name, vs.Names)
				}
				for i, v := range vs.Values {
					lit, ok := v.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						t.Fatalf("%s: Class constant %s is not a string literal; read it by hand", name, vs.Names[i])
					}
					s, err := strconv.Unquote(lit.Value)
					if err != nil {
						t.Fatal(err)
					}
					values = append(values, s)
				}
			}
		}
	}
	return values
}

// TestIntentDoesNotImportControl pins the direction of the dependency: this package's tests read
// core/intent, and core/intent (whose own purity test admits only the pure standard library and
// core/ledger) never imports this package.
func TestIntentDoesNotImportControl(t *testing.T) {
	names, err := filepath.Glob(filepath.Join("..", "intent", "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, src, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		seen++
		for _, imp := range f.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if path == "github.com/devicechain-io/dc-microservice/control" {
				t.Errorf("%s imports core/control; the import must run from control's tests to intent, never back", name)
			}
		}
	}
	if seen < 5 {
		t.Fatalf("read only %d core/intent source files; the pin is not looking at the package", seen)
	}
}

// TestServiceTokenCeilingGrantsCommandWriteOnlyToEventProcessing is TABLE-DRIFT DETECTION: it
// fails when the service-token ceiling table (auth.ServiceCeiling) grants command:write to a
// second caller. FromClaims stamps a service token with a cause SCHEDULE on the premise that the
// only service issuing commands today is event-processing (REACT), whose causes are rules and
// alarms; a ceiling row granting another caller command:write would extend SCHEDULE to it without
// anyone deciding that.
//
// It does NOT show that only event-processing can obtain such a token. The shared-secret mint
// endpoint observes the ceiling and mints whatever it says, so a secret holder can mint any
// caller a command:write token, and FromClaims answers SCHEDULE for it.
// user-management's TestASharedSecretTokenOutsideTheCeilingStillDerivesSchedule
// (services/user-management/identity/service_token_control_test.go) follows that token from the
// mint through verification to its class, and is where the boundary is pinned when it is enforced.
//
// The expected first newcomer is "automation", the intent-layer area (already an area-bound
// caller, with no ceiling row yet). When it gains command:write, decide its class in
// core/control/derive.go and then update this pin (core/control/pins_test.go).
func TestServiceTokenCeilingGrantsCommandWriteOnlyToEventProcessing(t *testing.T) {
	names := auth.ServiceCallerNames()
	if len(names) < 10 {
		t.Fatalf("the ceiling lists only %d callers; the pin is not reading it", len(names))
	}
	var writers []string
	for _, name := range names {
		ceiling, ok := auth.ServiceCeiling(name)
		if !ok {
			t.Fatalf("ServiceCeiling(%q) is not in the table ServiceCallerNames listed", name)
		}
		if slices.Contains(ceiling, auth.CommandWrite) || slices.Contains(ceiling, auth.AuthorityAll) {
			writers = append(writers, name)
		}
	}
	if !slices.Equal(writers, []string{"event-processing"}) {
		t.Fatalf("callers holding %s in the service-token ceiling table: %v, want [event-processing]. "+
			"FromClaims stamps any service token with a cause as SCHEDULE; a new command writer "+
			"(the expected first is \"automation\") needs its class decided in core/control/derive.go "+
			"before this pin in core/control/pins_test.go is updated",
			auth.CommandWrite, writers)
	}
}
