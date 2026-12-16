// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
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
			stubKubeContexts(t, "")
			err := precheckPendingRelease(&State{Instance: "i"})
			if !tc.refused {
				if err != nil {
					t.Fatalf("precheck = %v, want no refusal", err)
				}
				return
			}
			// These revisions record no version, so the refusal is the forward recovery (see below).
			if err == nil || !strings.Contains(err.Error(), "Recover forward") || !strings.Contains(err.Error(), "Nothing has been changed") {
				t.Fatalf("precheck over a pending release = %v, want a refusal naming the forward recovery", err)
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

// stubKubeContexts stands in for the kubeconfig's current context, so no test reads the developer's.
func stubKubeContexts(t *testing.T, current string) {
	t.Helper()
	restore := kubeContextsFor
	t.Cleanup(func() { kubeContextsFor = restore })
	kubeContextsFor = func() ([]string, string, error) { return []string{current}, current, nil }
}

// An interrupted upgrade is recovered FORWARD unless a rollback provably stays below v1.17: from v1.17 a
// rollback brings back the old notification-management rollout settings while the database may already
// have moved, and the release notes forbid both `helm rollback` and `--atomic` for a stalled upgrade.
//
// The revisions are shaped as dcctl writes them: the EMBEDDED chart, whose appVersion is the "0.0.1"
// placeholder, with the real release in the image.tag value (helmValues). A check reading appVersion
// alone sees no v1.17 anywhere in such a history.
func TestPendingUpgradeIsRecoveredForwardUnlessARollbackStaysBelowV117(t *testing.T) {
	embedded, err := loadEmbeddedChart()
	if err != nil {
		t.Fatal(err)
	}
	if embedded.Metadata.AppVersion != "0.0.1" {
		t.Fatalf("the embedded chart's appVersion is %q; this test's premise is that dcctl's v1 releases do not stamp it", embedded.Metadata.AppVersion)
	}
	name := helmReleaseNameFor("i")
	// dcctl: the embedded chart, the release in image.tag ("" = no tag supplied at all).
	dcctl := func(version int, status release.Status, tag string) *release.Release {
		ch, err := loadEmbeddedChart()
		if err != nil {
			t.Fatal(err)
		}
		cfg := map[string]interface{}{"instance": map[string]interface{}{"id": "i"}}
		if tag != "" {
			cfg["image"] = map[string]interface{}{"registry": DefaultImageRegistry, "tag": tag}
		}
		return &release.Release{Name: name, Version: version, Namespace: helmReleaseNamespace,
			Info: &release.Info{Status: status}, Chart: ch, Config: cfg}
	}
	// packaged: the published chart, stamped with --app-version and installed with no image.tag.
	packaged := func(version int, status release.Status, app string) *release.Release {
		rel := dcctl(version, status, "")
		rel.Chart.Metadata.AppVersion = app
		return rel
	}
	const (
		deployed   = release.StatusDeployed
		superseded = release.StatusSuperseded
		failed     = release.StatusFailed
		pending    = release.StatusPendingUpgrade
	)
	for _, tc := range []struct {
		name     string
		rels     []*release.Release
		rollback int // the revision a rollback is offered to; 0 = recovered forward
	}{
		{"dcctl v1.16 to v1.17", []*release.Release{dcctl(1, deployed, "v1.16.3"), dcctl(2, pending, "v1.17.0")}, 0},
		{"dcctl v1.16 to a v1.17 rc", []*release.Release{dcctl(1, deployed, "v1.16.3"), dcctl(2, pending, "v1.17.0-rc.1")}, 0},
		{"a failed v1.17 try, then a pending retry", []*release.Release{dcctl(1, deployed, "v1.16.3"), dcctl(2, failed, "v1.17.0"), dcctl(3, pending, "v1.17.0")}, 0},
		{"v1.17 to v1.17", []*release.Release{dcctl(1, superseded, "v1.16.3"), dcctl(2, deployed, "v1.17.0"), dcctl(3, pending, "v1.17.1")}, 0},
		{"v1.17 to v2", []*release.Release{dcctl(1, deployed, "v1.17.0"), dcctl(2, pending, "v2.0.0")}, 0},
		{"a predecessor recording no version", []*release.Release{dcctl(1, deployed, ""), dcctl(2, pending, "v1.16.0")}, 0},
		{"a target recording no version", []*release.Release{dcctl(1, deployed, "v1.15.0"), dcctl(2, pending, "")}, 0},
		{"a local build's tag", []*release.Release{dcctl(1, deployed, "v1.15.0"), dcctl(2, pending, "dev")}, 0},
		{"no settled predecessor", []*release.Release{dcctl(1, failed, "v1.15.0"), dcctl(2, pending, "v1.16.0")}, 0},
		{"a first install", []*release.Release{dcctl(1, release.StatusPendingInstall, "v1.16.0")}, 0},
		{"packaged v1.16 to v1.17", []*release.Release{packaged(1, deployed, "v1.16.3"), packaged(2, pending, "v1.17.0")}, 0},
		{"dcctl v1.15 to v1.16", []*release.Release{dcctl(1, deployed, "v1.15.0"), dcctl(2, pending, "v1.16.0")}, 1},
		{"a digest-pinned tag", []*release.Release{dcctl(1, deployed, "v1.15.0@sha256:0123"), dcctl(2, pending, "v1.16.0@sha256:4567")}, 1},
		{"a failed v1.16 try is skipped as the target", []*release.Release{dcctl(1, deployed, "v1.15.0"), dcctl(2, failed, "v1.16.0"), dcctl(3, pending, "v1.16.0")}, 1},
		{"packaged v1.15 to v1.16", []*release.Release{packaged(1, superseded, "v1.14.0"), packaged(2, deployed, "v1.15.0"), packaged(3, pending, "v1.16.0")}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, _ := inMemoryHelm(t, tc.rels...)
			restore := helmActionConfigFor
			t.Cleanup(func() { helmActionConfigFor = restore })
			helmActionConfigFor = func(string) (*action.Configuration, error) { return cfg, nil }
			stubKubeContexts(t, "the-operators-current-context")
			err := precheckPendingRelease(&State{Instance: "i", KubeContext: "kind-i"})
			if err == nil {
				t.Fatal("a pending release was not refused")
			}
			msg := err.Error()
			stuck := tc.rels[len(tc.rels)-1].Version
			if !strings.Contains(msg, fmt.Sprintf("at revision %d", stuck)) || !strings.Contains(msg, "Nothing has been changed") {
				t.Errorf("refusal does not name the stuck revision %d: %s", stuck, msg)
			}
			if tc.rollback != 0 {
				want := fmt.Sprintf("`helm rollback %s %d -n %s --kube-context kind-i`", name, tc.rollback, helmReleaseNamespace)
				if !strings.Contains(msg, want) {
					t.Errorf("refusal lacks %s: %s", want, msg)
				}
				return
			}
			for _, want := range []string{
				"Recover forward",
				"Make sure no other dcctl run is applying it",
				fmt.Sprintf("`kubectl --context kind-i -n %s delete secret sh.helm.release.v1.%s.v%d`", helmReleaseNamespace, name, stuck),
				"rerun `dcctl upgrade`",
			} {
				if !strings.Contains(msg, want) {
					t.Errorf("refusal lacks %q: %s", want, msg)
				}
			}
			// It may NAME the two commands only to forbid them: every mention is the prohibition itself.
			if n := strings.Count(msg, "helm rollback"); n != 1 || strings.Count(msg, "Do NOT run `helm rollback`") != 1 {
				t.Errorf("refusal mentions `helm rollback` other than to forbid it: %s", msg)
			}
			if n := strings.Count(msg, "--atomic"); n != 1 || strings.Count(msg, "do not use `--atomic`") != 1 {
				t.Errorf("refusal mentions `--atomic` other than to forbid it: %s", msg)
			}
			if strings.Contains(msg, "roll it back") {
				t.Errorf("refusal advises a rollback: %s", msg)
			}
		})
	}
}

// With no --kube-context the printed commands still name the cluster dcctl read: the kubeconfig's
// current context at the time, not whatever the operator's shell points at later.
func TestPendingRecoveryNamesTheCurrentContextWhenNoneWasGiven(t *testing.T) {
	name := helmReleaseNameFor("i")
	revision := func(version int, status release.Status, tag string) *release.Release {
		rel := deviceChainRelease(name, "i")
		rel.Version = version
		rel.Info = &release.Info{Status: status}
		rel.Config["image"] = map[string]interface{}{"tag": tag}
		return rel
	}
	for _, tc := range []struct {
		tags [2]string
		want string
	}{
		{[2]string{"v1.16.3", "v1.17.0"}, "`kubectl --context ctx-a -n "},
		{[2]string{"v1.15.0", "v1.16.0"}, " --kube-context ctx-a`"},
	} {
		cfg, _ := inMemoryHelm(t, revision(1, release.StatusDeployed, tc.tags[0]), revision(2, release.StatusPendingUpgrade, tc.tags[1]))
		restore := helmActionConfigFor
		t.Cleanup(func() { helmActionConfigFor = restore })
		helmActionConfigFor = func(string) (*action.Configuration, error) { return cfg, nil }
		stubKubeContexts(t, "ctx-a")
		err := precheckPendingRelease(&State{Instance: "i"})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: refusal lacks %q: %v", tc.tags, tc.want, err)
		}
	}
}
