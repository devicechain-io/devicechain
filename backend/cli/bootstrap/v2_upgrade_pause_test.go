// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dcctl/operator"
	"github.com/devicechain-io/dcctl/releasemanifest"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/release"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/kubernetes/scheme"
	ktesting "k8s.io/client-go/testing"
)

func TestMajorPausePlanNeedsExplicitConsent(t *testing.T) {
	plan := &corev1.ConfigMap{Data: map[string]string{
		"bridgeRelease": "v1.18.2", "helmRevision": "7", "targetVersion": "v2.0.0",
	}}
	for _, tc := range []struct {
		name               string
		dry, accept, agree bool
		asked, refused     bool
	}{
		{name: "declined", asked: true, refused: true},
		{name: "prompt confirmed", agree: true, asked: true},
		{name: "flag", accept: true},
		{name: "dry run", dry: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			asked := false
			var err error
			printed := captureOutput(t, func() {
				err = acceptMajorPausePlan(t.Context(), plan, UpgradeOptions{
					Options: Options{DryRun: tc.dry, AssumeYes: true}, AcceptMajorPause: tc.accept,
				}, func(string) bool {
					asked = true
					return tc.agree
				})
			})
			require.Equal(t, tc.asked, asked)
			if tc.refused {
				require.ErrorContains(t, err, "declined")
			} else {
				require.NoError(t, err)
			}
			require.Contains(t, printed, "v1.18.2 at Helm revision 7 → v2.0.0")
			require.Contains(t, printed, "HTTP ingest and LoRaWAN webhooks are not accepted or stored")
			require.Contains(t, printed, "LwM2M, external MQTT or Sparkplug")
		})
	}
}

func TestMajorPauseRecordsOnlyTheAcceptedEntry(t *testing.T) {
	ctx := t.Context()
	plan := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "entry", Namespace: testClaimNS},
		Data: map[string]string{"targetVersion": "v2.0.0", "helmRevision": "7"}}
	cs := fake.NewClientset(heldLease(testClaimNS, "ours", "prod", time.Now(), "1"))
	claim := testClaim(cs, testClaimNS, "ours")
	changed := plan.DeepCopy()
	changed.Data["helmRevision"] = "8"
	require.ErrorContains(t, recordMajorPausePlan(ctx, cs, claim, plan, changed, pauseTarget{}), "plan changed")
	entries := cs.CoreV1().ConfigMaps(testClaimNS)
	list, err := entries.List(ctx, metav1.ListOptions{})
	require.NoError(t, err)
	require.Empty(t, list.Items)

	require.NoError(t, recordMajorPausePlan(ctx, cs, claim, plan, plan, pauseTarget{}))
	live, err := entries.Get(ctx, plan.Name, metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, "7", live.Data["helmRevision"])
	require.Equal(t, "v2.0.0", live.Data["targetVersion"])
	require.Contains(t, live.Data[v2PauseKey], `"Phase":"preparing"`)
}

func TestMajorPauseFindsPinnedRecordAfterDeclarationMoves(t *testing.T) {
	target := testReleaseManifest("v2.0.0", 'a')
	stampRelease(t, target)
	digest, err := releasemanifest.Digest(target)
	require.NoError(t, err)
	ns, err := operator.Namespace()
	require.NoError(t, err)
	inst := atVersion(t, target.Registry, target.Release)
	dyn := declaring(t, inst)
	entry := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: v2EntryName(string(inst.UID)), UID: "pause-entry"},
		Data: map[string]string{
			"schema": "1", "instanceUID": string(inst.UID), "helmRevision": "7",
			"targetVersion": target.Release, "targetRegistry": target.Registry, "targetManifest": digest,
			v2PauseKey: `{"Phase":"migration-started"}`,
		},
	}
	cs := fake.NewClientset(entry)
	opts := UpgradeOptions{Options: Options{Instance: inst.Name, ImageVersion: target.Release}}
	p, err := findUpgradePause(t.Context(), dyn, cs, opts, true)
	require.NoError(t, err)
	require.NotNil(t, p)
	require.Equal(t, "migration-started", p.record.Phase)
	require.Equal(t, "7", p.entry.Data["helmRevision"])

	opts.ImageVersion = "v2.0.1"
	_, err = findUpgradePause(t.Context(), dyn, cs, opts, true)
	require.ErrorContains(t, err, "for v2.0.0")

	entry.Data[v2PauseKey] = `{"Phase":"done"}`
	_, err = cs.CoreV1().ConfigMaps(ns).Update(t.Context(), entry, metav1.UpdateOptions{})
	require.NoError(t, err)
	opts.ImageVersion = target.Release
	p, err = findUpgradePause(t.Context(), dyn, cs, opts, true)
	require.NoError(t, err)
	require.Nil(t, p, "a finished pause must not hold back later upgrades of the same version")
}

func TestMajorPauseDoesNotChangeRollingSelection(t *testing.T) {
	require.False(t, majorPauseUpgradeEnabled)
	require.False(t, selectsMajorPause(majorPauseUpgradeEnabled, true), "the v1.18 crossing still rolls with the switch off")
	require.False(t, selectsMajorPause(true, false), "rolling minors and patches must still roll with the switch on")
	require.True(t, selectsMajorPause(true, true))
	// Nil clients prove the switch-off path performs no Instance or ConfigMap read.
	p, err := findUpgradePause(t.Context(), nil, nil, UpgradeOptions{}, majorPauseUpgradeEnabled)
	require.NoError(t, err)
	require.Nil(t, p)
}

func TestMajorPauseRecoveryPrecedesPendingAndDeployedChecks(t *testing.T) {
	data, err := os.ReadFile("upgrade.go")
	require.NoError(t, err)
	order := regexp.MustCompile(`(?s)findUpgradePause\(.*?upgradeHydrateState\(.*?precheckPendingRelease\(st\).*?resumeUpgradePauseAdmission\(.*?precheckV2Upgrade\(`)
	require.True(t, order.Match(data),
		"find the pause before pending Helm, keep pending Helm refusal, and route the pause before v2 entry")
}

func TestPausePreparationOrder(t *testing.T) {
	data, err := os.ReadFile("upgrade.go")
	require.NoError(t, err)
	order := regexp.MustCompile(`(?s)planUpgradeInfra\(.*?if paused && xkeyPending\(st\).*?return fmt.Errorf\(".*?v1.18 dcctl.*?recordMajorPausePlan\(.*?renewBrokerCertificate\(.*?waitForBrokerRollout\(.*?applyUpgradeInfra\(.*?if paused .*?runBrokerRebalance\(.*?return executeUpgradePause\(.*?upgradeRollout\(`)
	require.True(t, order.Match(data), "refuse a second broker apply before admission and finish broker work before stopping")
}

func TestPauseUpgradeCommand(t *testing.T) {
	for _, mode := range []string{"pending", "failed", "deployed", "pool", "zero-area", "zero-frontend", "removed", "cron", "ready", "shrink", "withdraw", "not-submitted", "source-back"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { testPauseCommand(t, mode) })
		})
	}
}

func testPauseCommand(t *testing.T, mode string) {
	ctx := t.Context()
	base, typed := helmLeaseFixture(t)
	ns, err := operator.Namespace()
	require.NoError(t, err)
	workNS := InstanceNamespace(base.Instance)
	base.SkipInfrastructure, base.NoMonitoring = true, true
	base.Values["ingressHost"] = "acme.local"
	base.ImageRegistry, base.ImageVersion = DefaultImageRegistry, "v2.0.0"
	areas, err := functionalarea.ResolveProfileAreas(base.Profile, nil)
	require.NoError(t, err)
	stampBridgeTestReleases(t, areas, base.ImageVersion)
	base.ValuesOverlay = map[string]any{"replicas": 2, "frontend": map[string]any{"enabled": false}}
	base.SparkplugSourcesGiven = mode != "withdraw"
	require.NoError(t, planPauseTarget(ctx, base))
	require.EqualValues(t, 2, base.pauseTarget.Replicas["device-management"], "chart global replica override")
	require.NoError(t, writeInstalled(ctx, typed, aCompleteInstall(), installClock))
	base.Install, err = readInstallRecord(ctx, typed, base.ClusterUID)
	require.NoError(t, err)
	_, err = typed.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: identityNamespace, UID: types.UID(base.ClusterUID),
	}}, metav1.CreateOptions{})
	require.NoError(t, err)
	crd := bridgeTestCRD()
	require.NoError(t, typed.Tracker().Add(bridgeTestReceipt(ns)))
	addBridgeTestCheckpoint(t, typed, ns, crd)
	inst := bridgeTestInstance(t, base.ImageVersion)
	inst.SetName(base.Instance)
	inst.SetUID(types.UID(base.InstanceUID))
	crdRaw, err := runtime.DefaultUnstructuredConverter.ToUnstructured(crd)
	require.NoError(t, err)
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(scheme.Scheme, map[schema.GroupVersionResource]string{
		instanceGVR: "InstanceList", operationGVR: "InstanceOperationList",
	}, inst, &unstructured.Unstructured{Object: crdRaw})
	deploy := typed.AppsV1().Deployments(workNS)
	dyn.PrependReactor("list", "deployments", func(ktesting.Action) (bool, runtime.Object, error) {
		list, err := deploy.List(ctx, metav1.ListOptions{})
		require.NoError(t, err)
		raw, err := runtime.DefaultUnstructuredConverter.ToUnstructured(list)
		require.NoError(t, err)
		result, err := (&unstructured.Unstructured{Object: raw}).ToList()
		return true, result, err
	})
	runBridgeUpgradeToEntry(t, dyn, typed, base)
	upgradeHydrateState = func(_ context.Context, _ kubernetes.Interface, _ Provider, binding ClusterBinding, opts UpgradeOptions) (*State, error) {
		st := *base
		st.KubeContext, st.ValuesOverlay = binding.KubeContext, opts.ValuesOverlay
		return &st, nil
	}
	oldOn, oldCfg, oldHelm, oldSQL := majorPauseAvailable, helmActionConfigFor, pauseHelm, pauseStores
	oldClients, oldRequire, oldLogin := claimClientsFor, requireOperatorFor, upgradeLoginSession
	t.Cleanup(func() {
		majorPauseAvailable, helmActionConfigFor, pauseHelm, pauseStores = oldOn, oldCfg, oldHelm, oldSQL
		claimClientsFor, requireOperatorFor, upgradeLoginSession = oldClients, oldRequire, oldLogin
	})
	majorPauseAvailable = func() bool { return true }
	requireOperatorFor = func(context.Context, string, string, string) error { return nil }
	claimClientsFor = func(string) (string, kubernetes.Interface, error) { return ns, typed, nil }
	pauseStores = func(v2Pause, context.Context, string, string) (pauseDatabases, error) {
		return pauseDatabases{}, errors.New("source stop proof unexpectedly repeated")
	}

	name := helmReleaseNameFor(base.Instance)
	cfg, store := inMemoryHelm(t, &release.Release{Name: name, Version: 7, Info: &release.Info{Status: release.StatusDeployed}})
	helmActionConfigFor = func(string) (*action.Configuration, error) { return cfg, nil }
	stamps, err := areaMintCredentialStamps(ctx, typed, base)
	require.NoError(t, err)
	targetVals := map[string]any{}
	withAreaMintCredentialStamps(targetVals, stamps)
	makeRevision := func(status release.Status) *release.Release {
		return &release.Release{Name: name, Version: 8, Info: &release.Info{Status: status}, Config: targetVals,
			Chart: &chart.Chart{Metadata: &chart.Metadata{AppVersion: base.ImageVersion,
				Annotations: map[string]string{chartReleaseManifest: DefaultReleaseManifest}}}}
	}
	status := release.StatusDeployed
	switch mode {
	case "pending":
		status = release.StatusPendingUpgrade
	case "failed":
		status = release.StatusFailed
	}
	if mode != "not-submitted" && mode != "source-back" {
		require.NoError(t, store.Create(makeRevision(status)))
	}
	record := pauseRecord{Phase: "migration-started", Target: base.pauseTarget, SubmitStarted: true,
		Workloads: map[string]pauseSetting{"replicas/device-management": {UID: "source", Value: 1}},
		Servers:   [2]string{"relational", "timescale"}}
	switch mode {
	case "removed":
		record.Phase, record.Workloads = "stopping", nil
		_, err := deploy.Create(ctx, pauseDeployment("frontend", 1), metav1.CreateOptions{})
		require.NoError(t, err)
	case "cron":
		record.Phase, record.Workloads = "stopping", nil
		require.NoError(t, dyn.Tracker().Add(&batchv1.CronJob{
			ObjectMeta: metav1.ObjectMeta{Name: "nightly", Namespace: workNS},
		}))
	}
	raw, err := json.Marshal(record)
	require.NoError(t, err)
	manifest, err := StampedReleaseManifest()
	require.NoError(t, err)
	digest, err := releasemanifest.Digest(manifest)
	require.NoError(t, err)
	cms := typed.CoreV1().ConfigMaps(ns)
	entry, err := cms.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
		Name: v2EntryName(base.InstanceUID), UID: "pause-record", Namespace: ns,
	}, Data: map[string]string{"schema": "1", "instanceUID": base.InstanceUID, "helmRevision": "7",
		"targetManifest": digest, "targetVersion": base.ImageVersion, "targetRegistry": base.ImageRegistry,
		"crdUID": string(crd.UID), "clusterUID": base.ClusterUID, "rewriteID": "rewrite-01", v2PauseKey: string(raw)}}, metav1.CreateOptions{})
	require.NoError(t, err)
	overlay := deepCopyValues(base.ValuesOverlay)
	switch mode {
	case "zero-area":
		mergeFunctionalArea(overlay, "device-management", map[string]any{"replicas": 0})
	case "zero-frontend":
		mergeOverlay(overlay, map[string]any{"frontend": map[string]any{"replicas": 0}})
	case "pool":
		mergeFunctionalArea(overlay, "device-management", map[string]any{"config": map[string]any{
			"rdbConfiguration": map[string]any{"maxOpenConnections": 50},
		}})
	}
	run := func() error {
		opts := UpgradeOptions{Options: Options{Instance: base.Instance, KubeContext: testKubeContext},
			DcctlVersion: "2.0.0", SkipInfrastructure: true}
		opts.ValuesOverlay = overlay
		return Upgrade(ctx, localProvider{}, opts)
	}
	if refusal, ok := map[string]string{"pool": "target settings changed", "zero-area": "zero at functionalAreas.device-management.replicas",
		"zero-frontend": "zero at frontend.replicas", "removed": "replicas/frontend", "cron": "suspend/nightly"}[mode]; ok {
		require.ErrorContains(t, run(), refusal)
		return
	}

	base.SparkplugSourcesGiven = true
	base.SparkplugSources = []SparkplugSource{{Tenant: "plant", Broker: SparkplugBroker{URL: "tcp://broker:1883", Password: "obsolete"}}}
	_, _, err = syncSparkplugBrokerSecret(ctx, typed, base)
	require.NoError(t, err)
	base.SparkplugSources = nil
	submits := 0
	pauseHelm = func(ctx context.Context, st *State) error {
		return applyRelease(ctx, typed, st, targetVals, nil, instanceConfigSecretSet{}, map[string]any{},
			func(context.Context, map[string]any) error {
				submits++
				if mode == "pending" {
					return store.Create(makeRevision(release.StatusDeployed))
				}
				return nil
			})
	}
	if refusal, ok := map[string]string{"withdraw": "target settings changed",
		"not-submitted": "source stop proof unexpectedly repeated", "source-back": "without the target image"}[mode]; ok {
		if mode != "withdraw" {
			d := pauseDeployment("device-management", 0)
			d.UID, d.Labels, d.Status = "source", map[string]string{areaLabel: d.Name}, appsv1.DeploymentStatus{}
			if mode == "source-back" {
				*d.Spec.Replicas = 1
			}
			_, err := deploy.Create(ctx, d, metav1.CreateOptions{})
			require.NoError(t, err)
		}
		require.ErrorContains(t, run(), refusal)
		require.Zero(t, submits)
		_, err := typed.CoreV1().Secrets(workNS).Get(ctx, sparkplugBrokerSecretName(base.Instance), metav1.GetOptions{})
		require.NoError(t, err, "a refused retry must keep the Secret the deployed release names")
		return
	}

	// Live target controllers can already have replaced the source controllers.
	for area, count := range base.pauseTarget.Replicas {
		d := pauseDeployment(area, int32(count))
		d.UID, d.Labels = types.UID("target-"+area), map[string]string{areaLabel: area}
		d.Spec.Template = corev1.PodTemplateSpec{Spec: bridgeTestPod(area, base.ImageVersion, "").Spec}
		d.Status = appsv1.DeploymentStatus{UpdatedReplicas: int32(count), Replicas: int32(count),
			ReadyReplicas: int32(count), AvailableReplicas: int32(count)}
		_, err = deploy.Create(ctx, d, metav1.CreateOptions{})
		require.NoError(t, err)
		for i := range count {
			pod := bridgeTestPod(area, base.ImageVersion, "sha256:"+strings.Repeat("b", 64))
			pod.Name, pod.Namespace = fmt.Sprintf("%s-%d", area, i), workNS
			_, err = typed.CoreV1().Pods(workNS).Create(ctx, pod, metav1.CreateOptions{})
			require.NoError(t, err)
		}
	}
	typed.ClearActions()
	readyFail := mode == "ready"
	dyn.PrependReactor("patch", "instances", func(ktesting.Action) (bool, runtime.Object, error) {
		if readyFail {
			return true, nil, errors.New("Ready write refused")
		}
		return false, nil, nil
	})
	shrinkFail := mode == "shrink"
	upgradeLoginSession = func(context.Context, *State, func(instanceDBQuerier) error) error {
		if shrinkFail {
			return errors.New("login shrink refused")
		}
		return nil
	}
	if mode == "pending" {
		require.ErrorContains(t, run(), helmReleaseSecretName(name, 8))
		_, err := store.Delete(name, 8)
		require.NoError(t, err)
	}
	if readyFail || shrinkFail {
		require.ErrorContains(t, run(), "refused")
		live, err := cms.Get(ctx, entry.Name, metav1.GetOptions{})
		require.NoError(t, err)
		require.Contains(t, live.Data[v2PauseKey], "\"Phase\":\"finalizing\"")
		readyFail, shrinkFail = false, false
	}
	require.NoError(t, run())
	live, err := cms.Get(ctx, entry.Name, metav1.GetOptions{})
	require.NoError(t, err)
	require.Contains(t, live.Data[v2PauseKey], "\"Phase\":\"done\"")
	_, err = typed.CoreV1().Secrets(workNS).Get(ctx, sparkplugBrokerSecretName(base.Instance), metav1.GetOptions{})
	require.True(t, apierrors.IsNotFound(err), "post-release Secret work must run on resume")
	require.NotEqual(t, -1, slices.IndexFunc(typed.Actions(), func(a ktesting.Action) bool {
		return a.Matches("get", "deployments") && a.(ktesting.GetAction).GetName() == "user-management"
	}), "the mint credential rollout wait must run on resume")
	require.Equal(t, map[string]int{"pending": 1, "failed": 1}[mode], submits)
}
