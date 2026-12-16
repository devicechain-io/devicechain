// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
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

// Every pending release is recovered FORWARD, whatever its history says: a rollback across v1.17
// brings back the old notification-management rollout settings while the database may already have
// moved, and the release notes forbid both `helm rollback` and `--atomic` for a stalled upgrade.
// No history, however old its endpoints look, earns rollback advice — a revision does not reliably
// say which release it runs, so there is nothing to compare.
//
// The revisions are shaped as dcctl writes them: the EMBEDDED chart (appVersion "0.0.1") with the
// release in the image.tag value, plus a packaged chart stamped with --app-version and an area
// running an image of its own.
func TestPendingReleaseIsAlwaysRecoveredForward(t *testing.T) {
	name := helmReleaseNameFor("i")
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
	packaged := func(version int, status release.Status, app string) *release.Release {
		rel := dcctl(version, status, "")
		rel.Chart.Metadata.AppVersion = app
		return rel
	}
	ownImage := func(rel *release.Release, image string) *release.Release {
		rel.Config["functionalAreas"] = map[string]interface{}{"notification-management": map[string]interface{}{"image": image}}
		return rel
	}
	const (
		deployed   = release.StatusDeployed
		superseded = release.StatusSuperseded
		failed     = release.StatusFailed
		pending    = release.StatusPendingUpgrade
	)
	for _, tc := range []struct {
		name string
		rels []*release.Release
	}{
		{"dcctl v1.16 to v1.17", []*release.Release{dcctl(1, deployed, "v1.16.3"), dcctl(2, pending, "v1.17.0")}},
		{"dcctl v1.16 to a v1.17 rc", []*release.Release{dcctl(1, deployed, "v1.16.3"), dcctl(2, pending, "v1.17.0-rc.1")}},
		{"a failed v1.17 try, then a pending retry", []*release.Release{dcctl(1, deployed, "v1.16.3"), dcctl(2, failed, "v1.17.0"), dcctl(3, pending, "v1.17.0")}},
		{"pre-v1.17 endpoints around a failed v1.17 try", []*release.Release{dcctl(1, deployed, "v1.16.3"), dcctl(2, failed, "v1.17.0"), dcctl(3, pending, "v1.16.4")}},
		{"an area on an image of its own", []*release.Release{dcctl(1, deployed, "v1.16.3"), ownImage(dcctl(2, pending, "v1.16.3"), DefaultImageRegistry+"/notification-management:v1.17.0-rc.1")}},
		{"an area pinned by digest only", []*release.Release{dcctl(1, deployed, "v1.16.3"), ownImage(dcctl(2, pending, "v1.16.3"), DefaultImageRegistry+"/notification-management@sha256:0123")}},
		{"a pending rollback over a failed v1.17 try", []*release.Release{dcctl(1, deployed, "v1.16.3"), dcctl(2, failed, "v1.17.0-rc.1"), dcctl(3, release.StatusPendingRollback, "v1.16.3")}},
		{"v1.17 to v1.17", []*release.Release{dcctl(1, superseded, "v1.16.3"), dcctl(2, deployed, "v1.17.0"), dcctl(3, pending, "v1.17.1")}},
		{"v1.17 to v2", []*release.Release{dcctl(1, deployed, "v1.17.0"), dcctl(2, pending, "v2.0.0")}},
		{"dcctl v1.15 to v1.16", []*release.Release{dcctl(1, deployed, "v1.15.0"), dcctl(2, pending, "v1.16.0")}},
		{"a digest-pinned tag", []*release.Release{dcctl(1, deployed, "v1.15.0@sha256:0123"), dcctl(2, pending, "v1.16.0@sha256:4567")}},
		{"versions not recorded", []*release.Release{dcctl(1, deployed, ""), dcctl(2, pending, "")}},
		{"a local build's tag", []*release.Release{dcctl(1, deployed, "v1.15.0"), dcctl(2, pending, "dev")}},
		{"no settled predecessor", []*release.Release{dcctl(1, failed, "v1.15.0"), dcctl(2, pending, "v1.16.0")}},
		{"packaged v1.15 to v1.16", []*release.Release{packaged(1, superseded, "v1.14.0"), packaged(2, deployed, "v1.15.0"), packaged(3, pending, "v1.16.0")}},
		{"packaged v1.16 to v1.17", []*release.Release{packaged(1, deployed, "v1.16.3"), packaged(2, pending, "v1.17.0")}},
		{"a first install", []*release.Release{dcctl(1, release.StatusPendingInstall, "v1.16.0")}},
		{"a pending rollback", []*release.Release{dcctl(1, superseded, "v1.15.0"), dcctl(2, deployed, "v1.16.0"), dcctl(3, release.StatusPendingRollback, "v1.15.0")}},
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
			for _, want := range []string{
				fmt.Sprintf("at revision %d", stuck),
				"Recover forward",
				"Make sure no other dcctl run is applying it",
				fmt.Sprintf("`kubectl --context kind-i -n %s delete secret sh.helm.release.v1.%s.v%d`", helmReleaseNamespace, name, stuck),
				"rerun `dcctl upgrade`",
				"Nothing has been changed",
			} {
				if !strings.Contains(msg, want) {
					t.Errorf("refusal lacks %q: %s", want, msg)
				}
			}
			// It may NAME the two commands only to forbid them: every mention is the prohibition itself.
			if strings.Count(msg, "helm rollback") != 1 || strings.Count(msg, "Do NOT run `helm rollback`") != 1 {
				t.Errorf("refusal mentions `helm rollback` other than to forbid it: %s", msg)
			}
			if strings.Count(msg, "--atomic") != 1 || strings.Count(msg, "do not use `--atomic`") != 1 {
				t.Errorf("refusal mentions `--atomic` other than to forbid it: %s", msg)
			}
			if strings.Contains(msg, "roll it back") || strings.Contains(msg, "--kube-context") {
				t.Errorf("refusal advises a rollback: %s", msg)
			}
		})
	}
}

// With no --kube-context the printed command still names the cluster dcctl read: the kubeconfig's
// current context at the time, not whatever the operator's shell points at later. A context that
// cannot be named FAILS CLOSED to a placeholder, never to a bare command, and a name a shell would
// split is quoted.
func TestPendingRecoveryNamesTheContextItReadTheReleaseThrough(t *testing.T) {
	name := helmReleaseNameFor("i")
	revision := func(version int, status release.Status) *release.Release {
		rel := deviceChainRelease(name, "i")
		rel.Version = version
		rel.Info = &release.Info{Status: status}
		return rel
	}
	cfg, _ := inMemoryHelm(t, revision(1, release.StatusDeployed), revision(2, release.StatusPendingUpgrade))
	restore := helmActionConfigFor
	t.Cleanup(func() { helmActionConfigFor = restore })
	helmActionConfigFor = func(string) (*action.Configuration, error) { return cfg, nil }
	restoreContexts := kubeContextsFor
	t.Cleanup(func() { kubeContextsFor = restoreContexts })
	for _, tc := range []struct {
		name, given, current string
		lookupErr            error
		want                 string
	}{
		{"the current context", "", "ctx-a", nil, "`kubectl --context ctx-a -n "},
		{"the given context wins", "kind-i", "ctx-a", nil, "`kubectl --context kind-i -n "},
		{"an EKS ARN", "arn:aws:eks:us-east-1:1:cluster/prod", "", nil, "`kubectl --context arn:aws:eks:us-east-1:1:cluster/prod -n "},
		{"a name with a space", "my cluster", "", nil, "`kubectl --context 'my cluster' -n "},
		{"a name with a quote", "it's", "", nil, `kubectl --context 'it'"'"'s' -n `},
		{"no current context", "", "", nil, "`kubectl --context <the context of the cluster this instance runs in> -n "},
		{"an unreadable kubeconfig", "", "ctx-a", errors.New("unreadable"), "`kubectl --context <the context of the cluster this instance runs in> -n "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kubeContextsFor = func() ([]string, string, error) { return nil, tc.current, tc.lookupErr }
			err := precheckPendingRelease(&State{Instance: "i", KubeContext: tc.given})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("refusal lacks %q: %v", tc.want, err)
			}
		})
	}
}
