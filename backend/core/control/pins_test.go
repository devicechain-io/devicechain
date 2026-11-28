// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package control

import (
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
	// An intent never carries a protection or manual class.
	for _, c := range []Class{ClassEmergency, ClassSafety, ClassManual} {
		if intent.Class(c).Valid() {
			t.Errorf("intent accepts %s", c)
		}
	}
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

// TestOnlyEventProcessingMayCauseScheduledCommands pins the premise of FromClaims' SCHEDULE arm.
// A service token with a cause is SCHEDULE because the only service that can issue a command
// today is event-processing (REACT), whose causes are rules and alarms. A second service gaining
// command:write in the service-token ceiling would inherit SCHEDULE for every command it sends
// with a cause, without anyone deciding that.
//
// The expected first newcomer is "automation", the intent-layer area (already an area-bound
// caller, with no ceiling row yet). When it gains command:write, decide its class in
// core/control/derive.go and then update this pin (core/control/pins_test.go).
func TestOnlyEventProcessingMayCauseScheduledCommands(t *testing.T) {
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
		t.Fatalf("callers holding %s in the service-token ceiling: %v, want [event-processing]. "+
			"FromClaims stamps any service token with a cause as SCHEDULE; a new command writer "+
			"(the expected first is \"automation\") needs its class decided in core/control/derive.go "+
			"before this pin in core/control/pins_test.go is updated",
			auth.CommandWrite, writers)
	}
}
