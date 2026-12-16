// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"os"
	"strings"
	"testing"

	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/release"
)

// An upgrade over a release an earlier run left pending is refused before anything moves; a
// release whose latest revision settled, or no release at all, is not.
func TestUpgradeRefusesAPendingReleaseBeforeWriting(t *testing.T) {
	name := helmReleaseNameFor("i")
	revision := func(version int, status release.Status) *release.Release {
		rel := deviceChainRelease(name, "i")
		rel.Version = version
		rel.Info = &release.Info{Status: status}
		return rel
	}
	for _, tc := range []struct {
		name    string
		rels    []*release.Release
		refused bool
	}{
		{"no release", nil, false},
		{"deployed", []*release.Release{revision(1, release.StatusDeployed)}, false},
		{"failed then deployed", []*release.Release{revision(1, release.StatusFailed), revision(2, release.StatusDeployed)}, false},
		{"pending upgrade", []*release.Release{revision(1, release.StatusDeployed), revision(2, release.StatusPendingUpgrade)}, true},
		{"pending rollback", []*release.Release{revision(2, release.StatusPendingRollback), revision(1, release.StatusSuperseded)}, true},
		{"pending install", []*release.Release{revision(1, release.StatusPendingInstall)}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, _ := inMemoryHelm(t, tc.rels...)
			restore := helmActionConfigFor
			t.Cleanup(func() { helmActionConfigFor = restore })
			helmActionConfigFor = func(string) (*action.Configuration, error) { return cfg, nil }
			err := precheckPendingRelease(&State{Instance: "i"})
			if !tc.refused {
				if err != nil {
					t.Fatalf("precheck = %v, want no refusal", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "helm rollback "+name) || !strings.Contains(err.Error(), "Nothing has been changed") {
				t.Fatalf("precheck over a pending release = %v, want a refusal naming the rollback", err)
			}
		})
	}
}

// The precheck sits at the top level of Upgrade, before the cluster lock is taken, so no
// option can skip it and it refuses while nothing has been written.
func TestUpgradeAsksForAPendingReleaseBeforeTheLock(t *testing.T) {
	raw, err := os.ReadFile("upgrade.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	start := strings.Index(src, "\nfunc Upgrade(")
	if start < 0 {
		t.Fatal("Upgrade not found")
	}
	body := src[start:]
	check := strings.Index(body, "\n\tif err := precheckPendingRelease(st); err != nil {")
	claim := strings.Index(body, "takeUpgradeClaim(")
	if check < 0 || claim < 0 || check > claim {
		t.Fatalf("precheckPendingRelease is not called at the top level of Upgrade before the lock (at %d, lock at %d)", check, claim)
	}
}

// A run that lost the cluster lock while it wrote the release's credentials and configuration
// does not submit the release.
func TestApplyReleaseAsksTheLockBeforeSubmitting(t *testing.T) {
	ctx := context.Background()
	st := mintState(t)
	st.ImageRegistry, st.ImageVersion = DefaultImageRegistry, "v0.0.0-test"
	st.Values["ingressHost"] = "localhost"
	st.Values["secretsRootKey"] = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	c := uidAssigningClientset()
	need, err := instanceConnectionNeed(st)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ensureAreaDatabaseSecrets(ctx, c, st, need.Areas); err != nil {
		t.Fatal(err)
	}
	vals, doc, err := releaseValues(ctx, shippedChart(t), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	set, err := prepareInstanceConfigSecrets(st, doc)
	if err != nil {
		t.Fatal(err)
	}
	// Keep the earlier credential creation fence out of this submission test.
	if err := ensureAreaMintSecrets(ctx, c, st); err != nil {
		t.Fatal(err)
	}
	st.Claim = lostClaim(t)
	submitted := false
	err = applyRelease(ctx, c, st, nil, nil, set, vals, func(context.Context, map[string]interface{}) error {
		submitted = true
		return nil
	})
	if submitted || err == nil || !strings.Contains(err.Error(), "stopping before submitting the release") {
		t.Fatalf("a run without the lock: submitted=%v, err=%v", submitted, err)
	}
}

// An interrupted v1.16 to v1.17 upgrade is recovered FORWARD: the release note says a rollback would bring
// back the old notification-management rollout settings, so the refusal must not advise one.
func TestPendingNotificationUpgradeNeverRecommendsRollback(t *testing.T) {
	name := helmReleaseNameFor("i")
	revision := func(version int, status release.Status, app string) *release.Release {
		rel := deviceChainRelease(name, "i")
		rel.Version = version
		rel.Info = &release.Info{Status: status}
		rel.Chart.Metadata.AppVersion = app
		return rel
	}
	cfg, _ := inMemoryHelm(t, revision(1, release.StatusDeployed, "v1.16.3"), revision(2, release.StatusPendingUpgrade, "v1.17.0"))
	restore := helmActionConfigFor
	t.Cleanup(func() { helmActionConfigFor = restore })
	helmActionConfigFor = func(string) (*action.Configuration, error) { return cfg, nil }
	err := precheckPendingRelease(&State{Instance: "i"})
	if err == nil {
		t.Fatal("a pending v1.16 to v1.17 upgrade was not refused")
	}
	msg := err.Error()
	for _, want := range []string{"revision 2", "pending-upgrade", "Recover forward", "rerun `dcctl upgrade`", "sh.helm.release.v1." + name + ".v2", "Nothing has been changed"} {
		if !strings.Contains(msg, want) {
			t.Errorf("refusal lacks %q: %s", want, msg)
		}
	}
	// It may NAME the commands to warn against them, but must never tell the operator to run one.
	for _, bad := range []string{"roll it back", "helm rollback " + name, "--atomic)"} {
		if strings.Contains(msg, bad) {
			t.Errorf("refusal advises %q: %s", bad, msg)
		}
	}
	if !strings.Contains(msg, "Do NOT run `helm rollback`") {
		t.Errorf("refusal does not warn against a rollback: %s", msg)
	}
	// The counterweights keep the generic guidance: an upgrade between releases that both predate v1.17, and a
	// v1.17 to v1.17 one.
	for _, tc := range [][2]string{{"v1.15.0", "v1.16.0"}, {"v1.17.0", "v1.17.1"}, {"", ""}} {
		cfg, _ = inMemoryHelm(t, revision(1, release.StatusDeployed, tc[0]), revision(2, release.StatusPendingUpgrade, tc[1]))
		err = precheckPendingRelease(&State{Instance: "i"})
		if err == nil || !strings.Contains(err.Error(), "helm rollback "+name) {
			t.Errorf("upgrade %v lost the generic rollback guidance: %v", tc, err)
		}
	}
}
