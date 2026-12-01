// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

// One area, named; the others are refused from the command line, before any cluster is read,
// with the reason an area that is not area-bound has always had.
func TestDisableAreaJudgesTheNameBeforeAnyCluster(t *testing.T) {
	for _, args := range [][]string{{"local", "prod"}, {"local", "prod", "automation", "mcp"}} {
		if err := disableAreaCmd.Args(disableAreaCmd, args); err == nil {
			t.Errorf("disable-area %v was accepted", args)
		}
	}
	if err := disableAreaCmd.Args(disableAreaCmd, []string{"local", "prod", "automation"}); err != nil {
		t.Errorf("disable-area local prod automation was refused: %v", err)
	}

	err := disableAreaCmd.RunE(disableAreaCmd, []string{"local", "prod", "mcp"})
	if err == nil || !strings.Contains(err.Error(), "cannot be disabled") ||
		!strings.Contains(err.Error(), "leave that data with nothing serving it") {
		t.Fatalf("an area that is not area-bound returned %v, want the data reason", err)
	}
	if !strings.Contains(err.Error(), "automation") {
		t.Errorf("the refusal does not name the area that can be disabled: %v", err)
	}

	err = disableAreaCmd.RunE(disableAreaCmd, []string{"local", "prod", "automatoin"})
	if err == nil || !strings.Contains(err.Error(), `unknown functional area "automatoin"`) {
		t.Fatalf("a misspelled area returned %v, want the catalog refusal", err)
	}
}

// 🔑 DISABLE-AREA IS THE UPGRADE WITH THE AREA TAKEN OUT, so the refusals about reaching the
// instance are upgrade's. What makes that true is the RunE's composition, so it is read off the
// source, the way enable-area's is.
func TestDisableAreaIsTheUpgradeWithTheAreaAndTheContext(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "disablearea.go", nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	threads := map[string]string{
		"KubeContext": "disableAreaKubeContext",
		"DryRun":      "disableAreaDryRun",
		"EscrowFile":  "disableAreaEscrowFile",
		"DisableArea": "area",
	}
	found := map[string]bool{}
	callsUpgrade := false
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.KeyValueExpr:
			k, kok := n.Key.(*ast.Ident)
			v, vok := n.Value.(*ast.Ident)
			if kok && vok && threads[k.Name] == v.Name {
				found[k.Name] = true
			}
		case *ast.SelectorExpr:
			if x, ok := n.X.(*ast.Ident); ok && x.Name == "bootstrap" && n.Sel.Name == "Upgrade" {
				callsUpgrade = true
			}
		}
		return true
	})
	if !callsUpgrade {
		t.Error("disable-area does not run bootstrap.Upgrade, so it does not share its binding refusals")
	}
	for k, v := range threads {
		if !found[k] {
			t.Errorf("disable-area does not pass %s to UpgradeOptions.%s", v, k)
		}
	}
	if f := disableAreaCmd.Flags().Lookup("kube-context"); f == nil || f.DefValue != "" {
		t.Errorf("--kube-context missing or defaulted: %+v", f)
	}
	if f := disableAreaCmd.Flags().Lookup("dry-run"); f == nil {
		t.Error("--dry-run is missing")
	}
}

// The help of the verb that "has no disable" no longer says so, and points to the one that does.
func TestEnableAreaHelpNoLongerSaysThereIsNoDisable(t *testing.T) {
	if strings.Contains(enableAreaCmd.Long, "There is no command that disables an area") {
		t.Error("enable-area still says there is no command that disables an area")
	}
	if !strings.Contains(enableAreaCmd.Long, "dcctl disable-area") {
		t.Error("enable-area's help does not point to disable-area")
	}
}
