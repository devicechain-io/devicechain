// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"sort"
	"strings"
	"testing"
)

// mentionsOfAutomation lists the rendered objects that name the area, the way the existing
// "renders nothing of it" test does.
func mentionsOfAutomation(t *testing.T, st *State) []string {
	t.Helper()
	var out []string
	for _, d := range renderChartDocs(t, shippedChart(t), helmValues(st)) {
		if d["kind"] == "PrometheusRule" {
			continue // the area-mint alert's text names the Secret pattern for every area-bound area
		}
		b, _ := json.Marshal(d)
		s := string(b)
		if strings.Contains(s, `"automation"`) || strings.Contains(s, "/api/automation") ||
			strings.Contains(s, "mint-automation") || strings.Contains(s, `\"automation\"`) {
			name, _ := d["metadata"].(map[string]interface{})["name"].(string)
			out = append(out, d["kind"].(string)+"/"+name)
		}
	}
	return out
}

// 🔴 WHAT THE RUN RENDERS AFTER IT TOOK THE AREA OUT. The values a disable-area run composes (through
// the declaration, as the command does) render no Deployment, route, config key or mint volume of
// the area, and in particular user-management no longer mounts the area's credential. The control is
// the same instance with the area enabled, which does render them.
func TestADisableRendersNothingOfTheArea(t *testing.T) {
	stateFor := func(disable bool) *State {
		st := mintState(t)
		st.Instance, st.Provider = "guide", "local"
		st.Values["ingressHost"] = "localhost"
		st.Values["secretsRootKey"] = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
		opts := UpgradeOptions{Options: Options{Instance: "guide"}}
		if disable {
			opts.DisableArea = "automation"
		} else {
			opts.EnableAreas = []string{"automation"}
		}
		inst := automationEnabledGuide("Ready")
		if !disable {
			inst.Spec.ExtraFunctionalAreas = nil
		}
		if err := applyUpgradeDeclaration(st, inst, opts); err != nil {
			t.Fatal(err)
		}
		st.ImageRegistry, st.ImageVersion = DefaultImageRegistry, "v0.0.0-test"
		return st
	}
	if got := mentionsOfAutomation(t, stateFor(false)); len(got) == 0 {
		t.Fatal("control: an instance with automation enabled renders nothing naming it")
	}
	if got := mentionsOfAutomation(t, stateFor(true)); len(got) != 0 {
		t.Fatalf("after disable-area the release still renders: %v", got)
	}
}

// ---- the order of Upgrade, asserted on the source because Upgrade needs a cluster ----------------

func disableCallPositions(t *testing.T, fn *ast.FuncDecl) map[string][]int {
	t.Helper()
	positions := map[string][]int{}
	ast.Inspect(fn, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			if id, ok := call.Fun.(*ast.Ident); ok {
				positions[id.Name] = append(positions[id.Name], int(call.Pos()))
			}
		}
		return true
	})
	for _, p := range positions {
		sort.Ints(p)
	}
	return positions
}

func disableFuncDeclIn(t *testing.T, file, name string) *ast.FuncDecl {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Name.Name == name && fd.Recv == nil {
			return fd
		}
	}
	t.Fatalf("%s declares no %s", file, name)
	return nil
}

// 🔴 THE ORDER IS THE SAFETY. The refusals that can be made while the area is deployed come before the
// lock and the first write; what the area held outside the release goes only after the release
// rolled over (its pods are gone), and the login goes before the Secrets that hold its password.
func TestTheDisableOrderIsBeforeTheFirstWriteThenTheRolloutThenTheCleanup(t *testing.T) {
	upgrade, _ := upgradeFuncDecl(t)
	pos := disableCallPositions(t, upgrade)
	one := func(name string) int {
		t.Helper()
		if len(pos[name]) != 1 {
			t.Fatalf("Upgrade calls %s %d times, want once", name, len(pos[name]))
		}
		return pos[name][0]
	}
	begin, take, record, rollout, cleanup := one("beginAreaRemoval"), one("takeUpgradeClaim"),
		one("recordUpgradedVersion"), one("upgradeRollout"), one("cleanupDisabledArea")
	if !(begin < take && take < record && record < rollout && rollout < cleanup) {
		t.Errorf("Upgrade's order is begin=%d claim=%d record=%d rollout=%d cleanup=%d, want strictly increasing",
			begin, take, record, rollout, cleanup)
	}

	opening := disableCallPositions(t, disableFuncDeclIn(t, "disablearea_cleanup.go", "beginAreaRemoval"))
	if len(opening["precheckAreaRemoval"]) != 1 || len(opening["runSettledAreaRemoval"]) != 1 ||
		opening["precheckAreaRemoval"][0] > opening["runSettledAreaRemoval"][0] {
		t.Errorf("beginAreaRemoval does not precheck before it runs the settled cleanup: %v", opening)
	}

	cleaning := disableCallPositions(t, disableFuncDeclIn(t, "disablearea_cleanup.go", "cleanupDisabledArea"))
	hooks, login, secrets := cleaning["removeFailedAreaHooks"], cleaning["upgradeLoginSession"], cleaning["removeAreaSecrets"]
	if len(hooks) != 1 || len(login) != 1 || len(secrets) != 1 || !(hooks[0] < login[0] && login[0] < secrets[0]) {
		t.Errorf("the cleanup is not hooks -> login -> Secrets: %v", cleaning)
	}
	if first := cleaning["presentAreaSecrets"]; len(first) == 0 || first[0] > login[0] {
		t.Errorf("the cleanup does not judge the Secrets' ownership before it touches the login: %v", cleaning)
	}
}
