// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/release"
	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/kubernetes/scheme"
	ktesting "k8s.io/client-go/testing"
)

func pauseFixture(t *testing.T, objects ...runtime.Object) (v2Pause, *corev1.ConfigMap, func(context.Context, bool) error) {
	t.Helper()
	entry := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "entry", Namespace: testClaimNS, UID: "entry-uid"},
		Data: map[string]string{"schema": "1"}}
	p := v2Pause{fake.NewClientset(append(objects, entry)...), dynamicfake.NewSimpleDynamicClient(scheme.Scheme, objects...), nil, nil}
	p.writers, _ = recoveryWriters(t)
	// Stand in for the Deployment controller, which reports the count it was given.
	dyn := p.dynamic.(*dynamicfake.FakeDynamicClient)
	dyn.PrependReactor("update", "deployments", func(a ktesting.Action) (bool, runtime.Object, error) {
		obj := a.(ktesting.UpdateAction).GetObject().(*unstructured.Unstructured)
		n, _, err := unstructured.NestedInt64(obj.Object, "spec", "replicas")
		require.NoError(t, err)
		for _, field := range []string{"replicas", "updatedReplicas", "readyReplicas", "availableReplicas"} {
			require.NoError(t, unstructured.SetNestedField(obj.Object, n, "status", field))
		}
		return true, obj, dyn.Tracker().Update(a.GetResource(), obj, a.GetNamespace())
	})
	return p, entry, func(ctx context.Context, restore bool) error {
		return p.reconcile(ctx, testInstance, entry.Namespace, entry.Name, entry.UID, restore, "")
	}
}

func pauseDeployment(name string, value int32) *appsv1.Deployment {
	return &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: InstanceNamespace(testInstance), UID: types.UID(name)},
		Spec:   appsv1.DeploymentSpec{Replicas: &value},
		Status: appsv1.DeploymentStatus{Replicas: 3, UpdatedReplicas: 3, ReadyReplicas: 3, AvailableReplicas: 3}}
}

func TestV2PauseRefusesBeforeWrites(t *testing.T) {
	ns := InstanceNamespace(testInstance)
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "leftover-writer", Namespace: ns}}
	hpa := &autoscalingv2.HorizontalPodAutoscaler{ObjectMeta: metav1.ObjectMeta{Name: "autoscaler", Namespace: ns}}
	for _, tc := range []struct {
		obj    runtime.Object
		reason string
	}{{pod, "pod leftover-writer"}, {hpa, "horizontalpodautoscalers autoscaler"}} {
		p, _, run := pauseFixture(t, pauseDeployment("event-sources", 3), tc.obj)
		require.ErrorContains(t, run(t.Context(), false), tc.reason)
		live, err := p.workloads(t.Context(), ns)
		require.NoError(t, err)
		require.EqualValues(t, 3, live[0].value)
	}
}

// The NATS chart puts a shell pod beside the broker in every instance.
func TestV2PauseLeavesTheNatsBoxRunning(t *testing.T) {
	ns := InstanceNamespace(testInstance)
	controller := func(kind, name string) []metav1.OwnerReference {
		return []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: kind, Name: name, UID: types.UID(name), Controller: new(true)}}
	}
	rs := &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Name: "dc-nats-box-1", Namespace: ns, UID: "dc-nats-box-1",
		OwnerReferences: controller("Deployment", "dc-nats-box")}, Spec: appsv1.ReplicaSetSpec{Replicas: new(int32(1))}}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "dc-nats-box-1-a", Namespace: ns, OwnerReferences: controller("ReplicaSet", rs.Name)}}
	p, _, _ := pauseFixture(t, pauseDeployment("dc-nats-box", 1), rs, pod)
	live, err := p.workloads(t.Context(), ns)
	require.NoError(t, err)
	require.Empty(t, live)
	pending, err := p.pausePods(t.Context(), ns, nil, true)
	require.NoError(t, err)
	require.Empty(t, pending)
}

func TestV2PauseSuspendsFirstAndRefreshes(t *testing.T) {
	ctx, ns := t.Context(), InstanceNamespace(testInstance)
	deploy := pauseDeployment("event-sources", 3)
	p, _, _ := pauseFixture(t, deploy, &batchv1.CronJob{ObjectMeta: metav1.ObjectMeta{Name: "sweep", Namespace: ns, UID: "sweep"}})
	live, err := p.workloads(ctx, ns)
	require.NoError(t, err)
	dyn := p.dynamic.(*dynamicfake.FakeDynamicClient)
	deployments := appsv1.SchemeGroupVersion.WithResource("deployments")
	jobs := batchv1.SchemeGroupVersion.WithResource("cronjobs")
	obj, err := dyn.Tracker().Get(deployments, ns, deploy.Name)
	require.NoError(t, err)
	liveDeploy := obj.(*unstructured.Unstructured)
	liveDeploy.SetResourceVersion("fresh")
	require.NoError(t, dyn.Tracker().Update(deployments, liveDeploy, ns))
	dyn.PrependReactor("update", "deployments", func(a ktesting.Action) (bool, runtime.Object, error) {
		require.Equal(t, "fresh", a.(ktesting.UpdateAction).GetObject().(metav1.Object).GetResourceVersion())
		obj, err := dyn.Tracker().Get(jobs, ns, "sweep")
		require.NoError(t, err)
		suspended, _, err := unstructured.NestedBool(obj.(*unstructured.Unstructured).Object, "spec", "suspend")
		require.NoError(t, err)
		require.True(t, suspended)
		return false, nil, nil
	})
	for _, w := range live {
		require.NoError(t, p.setPauseWorkload(ctx, w, w.stop))
	}
}

// The checks before the stop can take minutes. A scale-down made meanwhile must
// survive the restore, and a successful restore clears the record.
func TestV2PauseRestoresTheCountsAtTheStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, ns := t.Context(), InstanceNamespace(testInstance)
		p, entry, run := pauseFixture(t, pauseDeployment("event-sources", 3))
		old := pauseStores
		t.Cleanup(func() { pauseStores = old })
		scaled, scheduled := false, true
		sql := func(_ context.Context, queries ...string) (string, error) {
			if !scaled {
				scaled = true
				live, err := p.workloads(ctx, ns)
				require.NoError(t, err)
				require.NoError(t, p.setPauseWorkload(ctx, live[0], 2))
			}
			q, prefix := queries[len(queries)-1], ""
			if len(queries) > 1 {
				prefix = "db\n"
			}
			switch {
			case q == pauseIdentitySQL:
				return "db", nil
			case strings.Contains(q, "alter_job"):
				scheduled = strings.Contains(q, "scheduled => true")
			case strings.Contains(q, "json_build_object"):
				return fmt.Sprintf(`%s{"Jobs":{"1":%t}}`, prefix, scheduled), nil
			}
			return prefix, nil
		}
		pauseStores = func(v2Pause, context.Context, string, string) (pauseDatabases, error) {
			return pauseDatabases{sql, sql}, nil
		}
		count := func() int64 {
			live, err := p.workloads(ctx, ns)
			require.NoError(t, err)
			return live[0].value
		}
		record := func() string {
			live, err := p.kube.CoreV1().ConfigMaps(entry.Namespace).Get(ctx, entry.Name, metav1.GetOptions{})
			require.NoError(t, err)
			return live.Data[v2PauseKey]
		}
		require.NoError(t, run(ctx, false))
		require.Zero(t, count())
		require.False(t, scheduled)
		require.Contains(t, record(), `"Phase":"stopped"`)
		require.NoError(t, run(ctx, true))
		require.EqualValues(t, 2, count())
		require.True(t, scheduled)
		require.Empty(t, record())
	})
}

// A Deployment someone left with spec.paused=true takes a scale like any other: pausing stops
// rollouts of the template, not a change of replicas, so the pause stops it and the restore starts
// it again, leaving the field as it found it.
func TestV2PauseStopsAndRestoresAPausedDeployment(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, ns := t.Context(), InstanceNamespace(testInstance)
		held := pauseDeployment("device-management", 2)
		held.Spec.Paused = true
		p, _, run := pauseFixture(t, held)
		old := pauseStores
		t.Cleanup(func() { pauseStores = old })
		scheduled := true
		sql := func(_ context.Context, queries ...string) (string, error) {
			q, prefix := queries[len(queries)-1], ""
			if len(queries) > 1 {
				prefix = "db\n"
			}
			switch {
			case q == pauseIdentitySQL:
				return "db", nil
			case strings.Contains(q, "alter_job"):
				scheduled = strings.Contains(q, "scheduled => true")
			case strings.Contains(q, "json_build_object"):
				return fmt.Sprintf(`%s{"Jobs":{"1":%t}}`, prefix, scheduled), nil
			}
			return prefix, nil
		}
		pauseStores = func(v2Pause, context.Context, string, string) (pauseDatabases, error) {
			return pauseDatabases{sql, sql}, nil
		}
		live := func() (replicas int64, paused bool) {
			obj, err := p.dynamic.(*dynamicfake.FakeDynamicClient).Tracker().Get(appsv1.SchemeGroupVersion.WithResource("deployments"), ns, held.Name)
			require.NoError(t, err)
			u := obj.(*unstructured.Unstructured)
			replicas, _, err = unstructured.NestedInt64(u.Object, "spec", "replicas")
			require.NoError(t, err)
			paused, _, err = unstructured.NestedBool(u.Object, "spec", "paused")
			require.NoError(t, err)
			return replicas, paused
		}
		require.NoError(t, run(ctx, false))
		replicas, paused := live()
		require.Zero(t, replicas, "the paused Deployment was stopped")
		require.True(t, paused)
		require.NoError(t, run(ctx, true))
		replicas, paused = live()
		require.EqualValues(t, 2, replicas, "the paused Deployment was restarted at its count")
		require.True(t, paused, "the field is left as it was found")
	})
}

// A Recreate Deployment between its old and new pods has none, yet its
// controller is about to create one.
func TestV2PauseWaitsForTheDeploymentController(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for reason, d := range map[string]*appsv1.Deployment{"unseen": pauseDeployment("event-sources", 0), "pods left": pauseDeployment("event-sources", 0)} {
			d.Generation, d.Status = 2, appsv1.DeploymentStatus{ObservedGeneration: 2}
			if reason == "unseen" {
				d.Status.ObservedGeneration = 1
			} else {
				d.Status.Replicas = 1
			}
			saved := map[string]pauseSetting{"replicas/event-sources": {d.UID, 3}}
			p, _, _ := pauseFixture(t, d)
			require.ErrorContains(t, p.waitPausePods(t.Context(), d.Namespace, saved, true), "has not finished scaling down", reason)
			d.Status = appsv1.DeploymentStatus{ObservedGeneration: 2}
			p, _, _ = pauseFixture(t, d)
			require.NoError(t, p.waitPausePods(t.Context(), d.Namespace, saved, true))
		}
	})
}

func TestV2PauseRestoreRecovery(t *testing.T) {
	for scenario, failure := range map[string]string{"failed-update": "worker update failed", "final-drift": "worker has not reached its saved setting"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, ns := t.Context(), InstanceNamespace(testInstance)
			sweep := &batchv1.CronJob{ObjectMeta: metav1.ObjectMeta{Name: "sweep", Namespace: ns, UID: "sweep"},
				Spec: batchv1.CronJobSpec{Suspend: boolPtr(true)}}
			deploy, worker := pauseDeployment("event-sources", 0), pauseDeployment("worker", 0)
			p, entry, run := pauseFixture(t, deploy, worker, sweep)
			raw, err := json.Marshal(pauseRecord{Phase: "stopped", Workloads: map[string]pauseSetting{
				"replicas/event-sources": {deploy.UID, 3}, "replicas/worker": {worker.UID, 3}, "suspend/sweep": {sweep.UID, 0},
			}})
			require.NoError(t, err)
			entry.Data[v2PauseKey] = string(raw)
			api := p.kube.CoreV1().ConfigMaps(entry.Namespace)
			_, err = api.Update(ctx, entry, metav1.UpdateOptions{})
			require.NoError(t, err)

			dyn := p.dynamic.(*dynamicfake.FakeDynamicClient)
			dyn.PrependReactor("update", "deployments", func(a ktesting.Action) (bool, runtime.Object, error) {
				if scenario == "failed-update" && a.(ktesting.UpdateAction).GetObject().(metav1.Object).GetName() == worker.Name {
					return true, nil, errors.New(failure)
				}
				return false, nil, nil
			})
			dyn.PrependReactor("update", "cronjobs", func(ktesting.Action) (bool, runtime.Object, error) {
				if scenario == "final-drift" {
					gvr := appsv1.SchemeGroupVersion.WithResource("deployments")
					obj, err := dyn.Tracker().Get(gvr, ns, worker.Name)
					require.NoError(t, err)
					require.NoError(t, unstructured.SetNestedField(obj.(*unstructured.Unstructured).Object, int64(0), "spec", "replicas"))
					require.NoError(t, dyn.Tracker().Update(gvr, obj, ns))
				}
				return false, nil, nil
			})

			require.ErrorContains(t, run(ctx, true), failure)
			live, readErr := p.workloads(ctx, ns)
			require.NoError(t, readErr)
			require.Zero(t, live[0].value, "CronJob restored")
			require.EqualValues(t, 3, live[1].value, "surviving Deployment restored")
			entry, readErr = api.Get(ctx, entry.Name, metav1.GetOptions{})
			require.NoError(t, readErr)
			require.NotEmpty(t, entry.Data[v2PauseKey])
		})
	}
}

func TestV2PauseExecution(t *testing.T) {
	for _, phase := range []string{"preparing", "stopping", "stopped", "migration-started", "finalizing", "done", "restoring", "stop", "proof", "helm"} {
		for _, after := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/after=%t", phase, after), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) { testPauseInterruption(t, phase, after) })
			})
		}
	}
}

func testPauseInterruption(t *testing.T, fault string, after bool) {
	ctx, ns := t.Context(), InstanceNamespace(testInstance)
	base, secrets := helmLeaseFixture(t)
	base.ImageVersion = "v2.0.0"
	base.pauseTarget = pauseTarget{Replicas: map[string]int64{"event-sources": 3}}
	base.ValuesOverlay = map[string]any{"functionalAreas": map[string]any{"event-sources": map[string]any{"replicas": 3}}}
	for _, name := range []string{"automation", "user-management"} {
		_, err := secrets.AppsV1().Deployments(ns).Create(ctx, pauseDeployment(name, 3), metav1.CreateOptions{})
		require.NoError(t, err)
	}
	base.checkPauseWriterIsolation = true
	stubWriterIsolation(t)
	areas, err := functionalarea.ResolveProfileAreas(base.Profile, nil)
	require.NoError(t, err)
	stampBridgeTestReleases(t, areas, base.ImageVersion)
	p, entry, _ := pauseFixture(t, pauseDeployment("event-sources", 3), heldLease(testClaimNS, "ours", testInstance, time.Now(), "1"))
	inst := upgrading(t)
	inst.Name, inst.UID = testInstance, types.UID(base.InstanceUID)
	obj, err := instanceToUnstructured(inst)
	require.NoError(t, err)
	_, err = p.dynamic.Resource(instanceGVR).Create(ctx, obj, metav1.CreateOptions{})
	require.NoError(t, err)
	cs := p.kube.(*fake.Clientset)
	base.Claim = testClaim(cs, testClaimNS, "ours")
	entry.ResourceVersion = "1"
	entry.Data["helmRevision"] = "7"
	api := cs.CoreV1().ConfigMaps(entry.Namespace)
	name := helmReleaseNameFor(testInstance)
	cfg, store := inMemoryHelm(t, &release.Release{Name: name, Version: 7, Info: &release.Info{Status: release.StatusDeployed}})
	oldCfg, oldSQL, oldHelm := helmActionConfigFor, pauseStores, pauseHelm
	t.Cleanup(func() { helmActionConfigFor, pauseStores, pauseHelm = oldCfg, oldSQL, oldHelm })
	helmActionConfigFor = func(string) (*action.Configuration, error) { return cfg, nil }
	calls := resizeCalls(t, nil)
	killed := errors.New("interrupted")
	phase, dead, scheduled := "", false, true
	var phases []string
	var submitStarted bool
	cs.PrependReactor("update", "configmaps", func(a ktesting.Action) (bool, runtime.Object, error) {
		next := a.(ktesting.UpdateAction).GetObject().(*corev1.ConfigMap)
		var r pauseRecord
		if raw := next.Data[v2PauseKey]; raw != "" {
			require.NoError(t, json.Unmarshal([]byte(raw), &r))
		}
		if phase == "migration-started" {
			require.NotEqual(t, "restoring", r.Phase, "no source restore after the migration write, even on a lost reply")
		}
		if dead {
			return true, nil, killed
		}
		dead = fault != "" && r.Phase == fault
		if !dead || after {
			submitStarted = r.SubmitStarted
			require.NoError(t, cs.Tracker().Update(a.GetResource(), next, entry.Namespace))
			if phase != r.Phase {
				if phase == "migration-started" {
					require.False(t, scheduled, "schedules resume only after the migration is recorded")
				}
				phase = r.Phase
				phases = append(phases, phase)
			}
		}
		if dead {
			return true, nil, killed
		}
		return true, next, nil
	})
	proved := false
	sql := func(_ context.Context, queries ...string) (string, error) {
		q := queries[len(queries)-1]
		switch {
		case q == pauseIdentitySQL:
			return "db", nil
		case strings.Contains(q, "alter_job"):
			scheduled = strings.Contains(q, "scheduled => true")
		case strings.Contains(q, "json_build_object"):
			prefix := ""
			if len(queries) > 1 {
				prefix = "db\n"
			}
			return fmt.Sprintf(`%s{"Jobs":{"1":%t}}`, prefix, scheduled), nil
		case len(queries) > 1:
			if phase == "stopping" && (fault == "stop" || fault == "restoring") {
				return "", errors.New("stop failed")
			}
			if phase == "migration-started" {
				if fault == "proof" {
					return "", killed
				}
				proved = true
			}
			return "db\n", nil
		}
		return "", nil
	}
	pauseStores = func(v2Pause, context.Context, string, string) (pauseDatabases, error) {
		return pauseDatabases{sql, sql}, nil
	}
	submits := 0
	pauseHelm = func(ctx context.Context, st *State) error {
		require.Equal(t, "migration-started", phase)
		require.Equal(t, 3, valueAt2(st.ValuesOverlay, "functionalAreas", "event-sources", "replicas"))
		stamps, err := areaMintCredentialStamps(ctx, secrets, st)
		require.NoError(t, err)
		previous := map[string]any{}
		withAreaMintCredentialStamps(previous, stamps)
		return applyRelease(ctx, secrets, st, previous, nil, instanceConfigSecretSet{}, map[string]any{}, func(context.Context, map[string]any) error {
			require.True(t, proved, "Helm hook before final proof")
			require.True(t, submitStarted, "Helm hook before the submit marker was saved")
			require.False(t, scheduled)
			submits++
			require.NoError(t, store.Create(&release.Release{Name: name, Version: 8, Info: &release.Info{Status: release.StatusDeployed},
				Chart: &chart.Chart{Metadata: &chart.Metadata{AppVersion: st.ImageVersion, Annotations: map[string]string{chartReleaseManifest: DefaultReleaseManifest}}}}))
			for _, area := range areas {
				pod := bridgeTestPod(area, st.ImageVersion, "sha256:"+strings.Repeat("b", 64))
				pod.Namespace = ns
				_, err := cs.CoreV1().Pods(ns).Create(ctx, pod, metav1.CreateOptions{})
				require.NoError(t, err)
			}
			live, err := p.workloads(ctx, ns)
			require.NoError(t, err)
			require.NoError(t, p.setPauseWorkload(ctx, live[0], 3))
			if fault == "helm" {
				return killed
			}
			return nil
		})
	}
	run := func() error {
		st := *base
		if phase == "" {
			if err := recordMajorPausePlan(ctx, cs, st.Claim, entry, entry, st.pauseTarget); err != nil {
				return err
			}
		}
		live, err := api.Get(ctx, entry.Name, metav1.GetOptions{})
		require.NoError(t, err)
		st.pause = &upgradePause{entry: live}
		require.NoError(t, json.Unmarshal([]byte(live.Data[v2PauseKey]), &st.pause.record))
		return executeUpgradePause(ctx, p.dynamic, cs, &st)
	}
	err = run()
	require.Error(t, err)
	if fault == "stop" || fault == "restoring" {
		require.True(t, strings.Contains(strings.SplitN(err.Error(), "\n", 2)[0], "stop failed"), err.Error())
		if fault == "stop" {
			require.Empty(t, phase)
		}
		if phase == "restoring" {
			dead, fault = false, ""
			require.ErrorContains(t, run(), "previous stop")
		}
		if phase == "" {
			live, err := p.workloads(ctx, ns)
			require.NoError(t, err)
			require.EqualValues(t, 3, live[0].value)
			require.True(t, scheduled)
			require.Contains(t, phases, "restoring")
		}
	} else {
		require.NotContains(t, phases, "restoring")
		if fault == "proof" || fault == "helm" {
			require.Equal(t, "migration-started", phase)
		}
	}
	dead, fault = false, ""
	require.NoError(t, run())
	require.Equal(t, "done", phase)
	require.GreaterOrEqual(t, len(phases), 6)
	require.Equal(t, []string{"preparing", "stopping", "stopped", "migration-started", "finalizing", "done"}, phases[len(phases)-6:])
	require.Equal(t, 1, submits)
	require.True(t, scheduled)
	require.Contains(t, *calls, "grow")
	require.Equal(t, "shrink", (*calls)[len(*calls)-1])
	count := len(phases) + len(*calls)
	require.NoError(t, run())
	require.Equal(t, count, len(phases)+len(*calls))
}

func TestPauseRestoreSkipsReplacedSource(t *testing.T) {
	ctx := t.Context()
	d := pauseDeployment("event-sources", 0)
	p, entry, run := pauseFixture(t, d)
	entry.Data[v2PauseKey] = `{"Phase":"stopped","Workloads":{"replicas/event-sources":{"UID":"other","Value":3}}}`
	_, err := p.kube.CoreV1().ConfigMaps(entry.Namespace).Update(ctx, entry, metav1.UpdateOptions{})
	require.NoError(t, err)
	require.ErrorContains(t, run(ctx, true), "was replaced")
	live, err := p.workloads(ctx, d.Namespace)
	require.NoError(t, err)
	require.Zero(t, live[0].value)
}
