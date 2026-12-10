// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

// An extraSecrets entry that would overwrite a copy dcctl staged of the instance configuration
// is refused from the live Secret, before the first write: the chart refuses it too, but only in
// the release, after dcctl has written the credentials and the configuration. An operator Secret
// of the same shape (unlabelled), one not in the cluster, and a name only starting like a copy
// pass; a read the API refuses is an error, never a pass.
func TestRefuseStagedMountCopyWrites(t *testing.T) {
	const instance = "acme"
	ns := InstanceNamespace(instance)
	staged := instanceConfigMountSecretName(instance, strings.Repeat("a", 64))
	operator := instanceConfigMountSecretName(instance, strings.Repeat("b", 64))
	absent := instanceConfigMountSecretName(instance, strings.Repeat("c", 64))
	live := func(name string, labels map[string]string) runtime.Object {
		return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Labels: labels}}
	}
	vals := func(names ...string) map[string]interface{} {
		var entries []interface{}
		for _, n := range names {
			entries = append(entries, map[string]interface{}{"name": n, "stringData": map[string]interface{}{"k": "v"}})
		}
		return map[string]interface{}{"extraSecrets": entries}
	}
	objects := []runtime.Object{
		live(staged, map[string]string{instanceConfigMountLabel: "true"}),
		live(operator, nil),
		live("dci-acme-config-mount-monitoring", map[string]string{instanceConfigMountLabel: "true"}),
	}
	for _, tc := range []struct {
		name   string
		vals   map[string]interface{}
		refuse string
	}{
		{"a staged copy", vals("operator-credential", staged), "extraSecrets cannot write the reserved Secret " + staged},
		{"an operator Secret of the shape", vals(operator), ""},
		{"not in the cluster", vals(absent), ""},
		{"a name only starting like a copy", vals("dci-acme-config-mount-monitoring"), ""},
		{"no extraSecrets", map[string]interface{}{}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := fake.NewSimpleClientset(objects...)
			err := refuseStagedMountCopyWrites(t.Context(), c, instance, tc.vals)
			if tc.refuse == "" {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.refuse) || !strings.Contains(err.Error(), "Nothing has been changed") {
				t.Fatalf("want the refusal %q, got %v", tc.refuse, err)
			}
		})
	}
	t.Run("the read fails", func(t *testing.T) {
		c := fake.NewSimpleClientset(objects...)
		c.PrependReactor("get", "secrets", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, errors.New("planted failure")
		})
		if err := refuseStagedMountCopyWrites(t.Context(), c, instance, vals(operator)); err == nil || !strings.Contains(err.Error(), "planted failure") {
			t.Fatalf("a failed read was not an error: %v", err)
		}
	})
}

// helmInstall makes that check before its first write to the cluster: before it creates the
// namespace, takes over a chart-written Secret, or writes any credential or configuration
// (applyRelease). A check made after them would refuse with the writes already done.
func TestHelmInstallRefusesStagedCopyWritesBeforeAnyWrite(t *testing.T) {
	raw, err := os.ReadFile("helm.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	start := strings.Index(src, "\nfunc helmInstall(")
	if start < 0 {
		t.Fatal("helmInstall not found")
	}
	end := strings.Index(src[start+1:], "\n}\n")
	body := src[start : start+1+end]
	check := strings.Index(body, "refuseStagedMountCopyWrites(ctx, typed, st.Instance, vals)")
	if check < 0 {
		t.Fatal("helmInstall does not call refuseStagedMountCopyWrites")
	}
	for _, write := range []string{"ensureNamespaceForRelease(", "adoptChartWrittenSecret(", "applyRelease("} {
		at := strings.Index(body, write)
		if at < 0 {
			t.Fatalf("helmInstall no longer calls %s: re-check this test's premise", write)
		}
		if at < check {
			t.Errorf("helmInstall calls %s before refuseStagedMountCopyWrites", write)
		}
	}
}

// Upgrade judges what the release carries forward before ITS first write: the cluster lock, the
// declaration's version, the infrastructure. A dry run judges it too, so the check is not behind
// the dry-run branch.
func TestUpgradeJudgesTheCarriedReleaseBeforeAnyWrite(t *testing.T) {
	raw, err := os.ReadFile("upgrade.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	start := strings.Index(src, "\nfunc Upgrade(")
	if start < 0 {
		t.Fatal("Upgrade not found")
	}
	end := strings.Index(src[start+1:], "\n}\n")
	body := src[start : start+1+end]
	// At the top level of Upgrade's body (one tab), so no condition (a dry run, an option)
	// can leave it out.
	const call = "\n\tif err := precheckCarriedRelease(ctx, typed, st); err != nil {"
	check := strings.Index(body, call)
	if check < 0 {
		t.Fatal("Upgrade does not call precheckCarriedRelease unconditionally, at the top level of its body")
	}
	if dry := strings.Index(body, "if !opts.DryRun {"); dry >= 0 && dry < check {
		t.Error("precheckCarriedRelease runs after the dry-run branch opens")
	}
	for _, write := range []string{"takeUpgradeClaim(", "recordUpgradedVersion(ctx", "renewBrokerCertificate(ctx"} {
		at := strings.Index(body, write)
		if at < 0 {
			t.Fatalf("Upgrade no longer calls %s: re-check this test's premise", write)
		}
		if at < check {
			t.Errorf("Upgrade calls %s before precheckCarriedRelease", write)
		}
	}
}

// The preflight judges a key-free area by the chart's list of the areas that use the root key;
// the two lists must not drift.
func TestAreasUsingRootKeyMatchesTheChart(t *testing.T) {
	raw, err := os.ReadFile("../../../deploy/helm/devicechain/templates/_helpers.tpl")
	if err != nil {
		t.Fatal(err)
	}
	const define = `{{- define "devicechain.areasUsingRootKey" -}}`
	src := string(raw)
	at := strings.Index(src, define)
	if at < 0 {
		t.Fatal("the chart no longer defines devicechain.areasUsingRootKey")
	}
	body := strings.TrimSpace(strings.SplitN(src[at+len(define):], "{{", 2)[0])
	chart := strings.Split(body, ",")
	if !slices.Equal(chart, areasUsingRootKey) {
		t.Fatalf("areasUsingRootKey = %v, the chart says %v", areasUsingRootKey, chart)
	}
}
