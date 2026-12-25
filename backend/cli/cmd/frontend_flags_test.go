// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/devicechain-io/dcctl/bootstrap"
)

// The three front-end flags are bound to the variables the option builders read, and the option
// builders carry them into the options the engine is handed. Driven through the cobra flag set
// itself, so a flag registered on the wrong variable, or a field dropped from the literal, fails.
func TestTheFrontEndFlagsReachTheOptions(t *testing.T) {
	t.Cleanup(func() {
		upgradeIngressController, upgradeDropLegacyIngress, installRemoveLegacy = "", false, false
	})
	if err := upgradeCmd.Flags().Set("ingress-controller", "nginx"); err != nil {
		t.Fatal(err)
	}
	if err := upgradeCmd.Flags().Set("drop-legacy-ingress", "true"); err != nil {
		t.Fatal(err)
	}
	up := upgradeOptions("prod", nil, nil, nil)
	if up.IngressController != "nginx" || !up.DropLegacyIngress {
		t.Errorf("upgrade options = %q drop=%v", up.IngressController, up.DropLegacyIngress)
	}
	if err := installCmd.Flags().Set("remove-legacy-ingress", "true"); err != nil {
		t.Fatal(err)
	}
	in, err := installOptions(nil, bootstrap.RestorePlan{}, bootstrap.ImageSource{})
	if err != nil {
		t.Fatal(err)
	}
	if !in.RemoveLegacyIngress {
		t.Error("--remove-legacy-ingress did not reach InstallOptions")
	}
	// And off by default, in all three.
	upgradeIngressController, upgradeDropLegacyIngress, installRemoveLegacy = "", false, false
	if up := upgradeOptions("prod", nil, nil, nil); up.IngressController != "" || up.DropLegacyIngress {
		t.Errorf("the front-end flags default to %q/%v", up.IngressController, up.DropLegacyIngress)
	}
	if in, _ := installOptions(nil, bootstrap.RestorePlan{}, bootstrap.ImageSource{}); in.RemoveLegacyIngress {
		t.Error("--remove-legacy-ingress is on by default")
	}
}

func TestTheFrontEndFlagUsageNamesTheReplacement(t *testing.T) {
	f := upgradeCmd.Flags().Lookup("ingress-controller")
	if f == nil || !strings.Contains(f.Usage, "gateway") || !strings.Contains(f.Usage, "auto") || !strings.Contains(f.Usage, "nginx was removed") {
		t.Errorf("--ingress-controller help does not say nginx was removed and what replaces it: %v", f)
	}
}

// The cutover flags keep working exactly as before, are declared deprecated in the command tree
// (which is what lets a later major remove them), and stay visible in the help.
func TestTheCutoverFlagsAreDeprecatedButWork(t *testing.T) {
	for _, tc := range []struct {
		cmd  *cobra.Command
		flag string
	}{{upgradeCmd, "drop-legacy-ingress"}, {installCmd, "remove-legacy-ingress"}} {
		f := tc.cmd.Flags().Lookup(tc.flag)
		if f == nil {
			t.Fatalf("%s lost --%s: a kept flag may not be removed in a minor", tc.cmd.Name(), tc.flag)
		}
		if f.Deprecated == "" {
			t.Errorf("--%s is not declared deprecated", tc.flag)
		}
		if f.Hidden {
			t.Errorf("--%s is hidden from the help; an operator finishing a cutover has to find it", tc.flag)
		}
	}
	nlb := installCmd.Flags().Lookup("aws-nlb")
	if nlb == nil || !strings.Contains(nlb.Usage, "nginx") || !strings.Contains(nlb.Usage, "DEPRECATED") {
		t.Errorf("--aws-nlb help does not say the nginx and all values are deprecated: %v", nlb)
	}
	if err := bootstrap.ValidateAWSNLB("nginx"); err != nil {
		t.Errorf("--aws-nlb nginx stopped being accepted: %v", err)
	}
}
