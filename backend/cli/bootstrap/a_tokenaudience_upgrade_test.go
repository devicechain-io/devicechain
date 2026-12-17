// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"testing"

	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestUpgradeStagesUnscopedClientCredentials(t *testing.T) {
	const old, next = "v1.17.0", "v1.18.0"
	const area = "user-management"
	areas, err := functionalarea.ResolveProfileAreas("default", nil)
	require.NoError(t, err)
	manifest := pinTestManifest(next, append([]string{brokerImageName, brokerAdminImageName, "frontend"}, areas...)...)
	stampPinTestManifest(t, manifest)
	current := pinnedImageRef(DefaultImageRegistry, next, releaseImageArtifacts(manifest)[area])
	previous := DefaultImageRegistry + "/" + area + ":" + old
	enforce := map[string]interface{}{"instance": map[string]interface{}{"config": map[string]interface{}{
		"infrastructure": map[string]interface{}{"tokenAudience": map[string]interface{}{"unscopedClientCredentials": "enforce"}},
	}}}
	encoded, err := encodeValuesOverlay(enforce)
	require.NoError(t, err)
	provider, err := Get("local")
	require.NoError(t, err)
	stubOperatorCheck(t, nil)
	deployed, creds, _ := deployedInstance(t)
	deployed.Infrastructure.Nats.Auth.SysPassword = creds.SysPassword
	stubDeployedInstance(t, deployed)

	for _, tc := range []struct {
		name, declared, live string
		opts                 Options
		images               []string
		recorded, refuse     bool
	}{
		{"combined", old, "", Options{ImageVersion: next, ValuesOverlay: enforce}, []string{previous}, false, true},
		// Without --version the run stays on the declared release, whose pods refuse the value.
		{"setting only before v1.18", old, "", Options{ValuesOverlay: enforce}, []string{previous}, false, true},
		{"stored overlay before v1.18", old, "observe", Options{}, []string{previous}, true, true},
		{"setting only", next, "observe", Options{ValuesOverlay: enforce}, []string{current}, false, false},
		{"same version explicit", next, "", Options{ImageVersion: "1.18.0", ValuesOverlay: enforce}, []string{current}, false, false},
		{"version only", old, "", Options{ImageVersion: next}, []string{previous}, false, false},
		{"already enforcing", next, "enforce", Options{ImageRegistry: "mirror.example.org"}, []string{current}, true, false},
		{"registry change", next, "observe", Options{ImageRegistry: "mirror.example.org", ValuesOverlay: enforce}, []string{current}, false, true},
		{"stored overlay", old, "observe", Options{ImageVersion: next, DryRun: true}, []string{previous}, true, true},
		{"reset stored overlay", old, "", Options{ImageVersion: next, ResetValues: true}, []string{previous}, true, false},
		{"interrupted rollout", next, "", Options{ValuesOverlay: enforce}, []string{current, previous}, false, true},
		{"different digest", next, "", Options{ValuesOverlay: enforce}, []string{DefaultImageRegistry + "/" + area + ":" + next + "@" + pinTestDigest("other")}, false, true},
		{"cannot verify rollout", next, "", Options{ValuesOverlay: enforce}, nil, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inst := atVersion(t, DefaultImageRegistry, tc.declared)
			if tc.recorded {
				inst.Annotations[AnnotationValuesOverlay] = encoded
			}
			stubDeclaration(t, inst)
			deployed.Infrastructure.TokenAudience.UnscopedClientCredentials = tc.live
			client := fake.NewSimpleClientset(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "kube-system", UID: testClusterUID}})
			written := aWritableState()
			written.Instance = inst.Name
			writeInstallThenBootstrapSecrets(t, client, written)
			settleStringDataLikeAnAPIServer(t, client)
			require.NoError(t, writeInstalled(t.Context(), client, aCompleteInstall(), installClock))
			for i, image := range tc.images {
				pod := skipAreaPod([]string{"first", "second"}[i], area, image, corev1.PodRunning)
				pod.Namespace = InstanceNamespace(inst.Name)
				require.NoError(t, client.Tracker().Add(pod))
			}
			client.ClearActions()
			tc.opts.Instance = inst.Name
			st, err := hydrateUpgradeState(t.Context(), client, provider, ClusterBinding{KubeContext: "kind-c", Cluster: "c"},
				UpgradeOptions{Options: tc.opts})
			if tc.refuse {
				for _, want := range []string{"tokenAudience.unscopedClientCredentials", "observe", "wait", "dcctl upgrade", "--version", "--values", "v1.18.0 or later", "enforce", "same version", "Nothing has been changed"} {
					require.ErrorContains(t, err, want)
				}
			} else {
				require.NoError(t, err)
				require.Equal(t, next, st.ImageVersion)
				require.Equal(t, tc.opts.ValuesOverlay != nil || tc.recorded && !tc.opts.ResetValues, len(st.ValuesOverlay) > 0)
			}
			for _, action := range client.Actions() {
				require.Contains(t, []string{"get", "list", "watch"}, action.GetVerb())
			}
		})
	}
}

func TestPredatesUnscopedEnforce(t *testing.T) {
	const mirror = "mirror.example.org"
	for _, tc := range []struct {
		registry, version string
		want              bool
	}{
		{DefaultImageRegistry, "v1.17.9", true},
		{DefaultImageRegistry, "1.17.0", true},
		{DefaultImageRegistry, "v1.17.0@" + pinTestDigest("old"), true},
		{mirror, "v1.17.0-rc.1", true},
		{DefaultImageRegistry, "v1.18.0-rc.1", false},
		{DefaultImageRegistry, "v1.18.0", false},
		{mirror, "v2.0.0", false},
		{mirror, "0.24.0-drill.1", false}, // the operator's own tag, not a release
		{DefaultImageRegistry, "dev", false},
	} {
		require.Equal(t, tc.want, predatesUnscopedEnforce(tc.registry, tc.version), "%s:%s", tc.registry, tc.version)
	}
}
