// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package assets

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// v2.0 keeps the ingress-nginx module only so an install that already runs it can remove it. A
// raw apply with enable_ingress_nginx=true on a cluster that has no ingress-nginx release would
// install a controller this release no longer serves anything through, so the cluster root refuses
// it at plan time, by the same release probe the removal guard uses.
func TestAFirstTimeIngressNginxEnablementIsRefusedByTheClusterRoot(t *testing.T) {
	raw, err := os.ReadFile("opentofu/cluster/main.tf")
	if err != nil {
		t.Fatal(err)
	}
	main := string(raw)
	block := regexp.MustCompile(`(?s)resource "terraform_data" "ingress_nginx_first_enable_guard" \{.*?\n\}\n`).FindString(main)
	if block == "" {
		t.Fatal("the cluster root has no ingress_nginx_first_enable_guard")
	}
	if !regexp.MustCompile(`condition\s*=\s*!var\.enable_ingress_nginx \|\| local\.ingress_nginx_installed`).MatchString(block) {
		t.Errorf("the guard does not refuse enabling ingress-nginx where no release exists:\n%s", block)
	}
	for _, want := range []string{"no longer installs", "enable_ingress_nginx"} {
		if !strings.Contains(block, want) {
			t.Errorf("the refusal does not say %q:\n%s", want, block)
		}
	}
	if !strings.Contains(main, "ingress_nginx_installed = length(data.kubernetes_resources.ingress_nginx_release.objects) > 0") {
		t.Error("the release probe the removal guard uses has changed; the first-enable guard must use the same one")
	}
}
