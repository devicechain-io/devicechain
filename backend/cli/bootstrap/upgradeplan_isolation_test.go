// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	tfjson "github.com/hashicorp/terraform-json"
)

// Two runs on one instance plan before either holds the cluster lock, so a rehearsal can sit
// beside a real upgrade. Each run's saved plan is its own file: the second run's planning and its
// cleanup must neither replace nor delete the plan the first reviewed and is about to apply.
func TestTwoRunsOnOneInstanceKeepSeparateSavedPlans(t *testing.T) {
	root := t.TempDir()
	a, err := planGated(context.Background(), &fakeUpgradeTofu{plans: []*tfjson.Plan{{}}}, root, nil, "prod")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a.planPath, []byte("reviewed by A"), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := planGated(context.Background(), &fakeUpgradeTofu{plans: []*tfjson.Plan{{}}}, root, nil, "prod")
	if err != nil {
		t.Fatal(err)
	}
	if a.planPath == b.planPath {
		t.Fatalf("both runs saved their plan to %s", a.planPath)
	}
	if err := os.WriteFile(b.planPath, []byte("B's replacement"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(a.planPath)
	if err != nil || string(got) != "reviewed by A" {
		t.Fatalf("run A's reviewed plan is %q (%v) after run B planned and cleaned up", got, err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
}

// The re-plan after a webhook wait replaces the plan this run reviewed; the file it replaced is
// this run's own and must not be left behind.
func TestTheReplanAfterTheAdmissionWaitLeavesOneSavedPlan(t *testing.T) {
	root := t.TempDir()
	p, err := planGated(context.Background(), &fakeUpgradeTofu{plans: []*tfjson.Plan{{}}, applyErrs: []error{errors.New(webhookDown)}}, root, nil, "prod")
	if err != nil {
		t.Fatal(err)
	}
	var b, s int
	if err := applyUpgradeInfra(context.Background(), &State{Values: map[string]string{}}, p, noopWaits(&b, &s)); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	var plans int
	for _, e := range entries {
		if matched, _ := filepath.Match(upgradePlanPattern, e.Name()); matched {
			plans++
		}
	}
	if plans != 1 {
		t.Fatalf("%d saved plans after the re-plan, want only the one being applied", plans)
	}
}
