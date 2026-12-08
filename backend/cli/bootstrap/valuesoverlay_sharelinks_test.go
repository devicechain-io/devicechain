// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import "testing"

// Removing a tenant from functionalAreas.dashboard-management.shareLinks.tenants with a
// replacing `dcctl upgrade --values` removes it from DC_DASHBOARD_SHARE_LINK_TENANTS in the
// dashboard-management Deployment the upgrade renders. The changed pod template is what rolls
// the pods, and a pod started on the shorter list refuses the removed tenant's existing links
// (TestARestartedPodRefusesATenantRemovedFromTheShareLinkList in dashboard-management starts one
// on exactly the "tenant-b" pinned here).
func TestUpgradeValuesRemovingAShareLinkTenantRendersTheShorterList(t *testing.T) {
	t.Parallel()
	load := func(name, tenants string) map[string]interface{} {
		t.Helper()
		overlay, err := LoadValuesOverlay([]string{writeOverlayFile(t, name,
			"functionalAreas:\n  dashboard-management:\n    shareLinks:\n      tenants: ["+tenants+"]\n")})
		if err != nil {
			t.Fatal(err)
		}
		return overlay
	}
	ch := chartForTest(t)
	render := func(st *State) string {
		t.Helper()
		vals, _, err := releaseValues(t.Context(), ch, st, nil)
		if err != nil {
			t.Fatal(err)
		}
		manifest, err := renderChartClientSide(t.Context(), ch, vals)
		if err != nil {
			t.Fatal(err)
		}
		return manifest
	}
	recorded := load("both.yaml", "tenant-a, tenant-b")

	st := persistenceState(false, false, "default")
	st.Evolving = true
	st.TrustedProxies = []string{"10.244.0.0/16"}
	if err := applyUpgradeValuesOverlay(st, declarationWithOverlay(t, recorded), UpgradeOptions{}); err != nil {
		t.Fatal(err)
	}
	checkShareLinkTenantEnv(t, render(st), "tenant-a,tenant-b")

	st = persistenceState(false, false, "default")
	st.Evolving = true
	st.TrustedProxies = []string{"10.244.0.0/16"}
	replacement := load("only-b.yaml", "tenant-b")
	if err := applyUpgradeValuesOverlay(st, declarationWithOverlay(t, recorded),
		UpgradeOptions{Options: Options{ValuesOverlay: replacement}}); err != nil {
		t.Fatal(err)
	}
	if !valuesOverlayChanges(st) {
		t.Error("removing a share-link tenant was not reported as a change, so the declaration would keep the old list")
	}
	checkShareLinkTenantEnv(t, render(st), "tenant-b")
}
