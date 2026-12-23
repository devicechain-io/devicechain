// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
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
	p := v2Pause{fake.NewClientset(append(objects, entry)...), dynamicfake.NewSimpleDynamicClient(scheme.Scheme, objects...), nil}
	p.writers, _ = recoveryWriters(t)
	return p, entry, func(ctx context.Context, restore bool) error {
		return p.reconcile(ctx, testInstance, entry.Namespace, entry.Name, entry.UID, restore, nil, nil)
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

func TestV2PauseRestoreRecovery(t *testing.T) {
	for scenario, failure := range map[string]string{"failed-update": "worker update failed", "final-drift": "worker has not reached its saved setting"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, ns := t.Context(), InstanceNamespace(testInstance)
			sweep := &batchv1.CronJob{ObjectMeta: metav1.ObjectMeta{Name: "sweep", Namespace: ns, UID: "sweep"},
				Spec: batchv1.CronJobSpec{Suspend: boolPtr(true)}}
			deploy, worker := pauseDeployment("event-sources", 0), pauseDeployment("worker", 0)
			p, entry, run := pauseFixture(t, deploy, worker, sweep)
			raw, err := json.Marshal(pauseRecord{Phase: "stopped", Workloads: map[string]pauseSetting{
				"replicas/event-sources": {"prior-deployment", 3}, "replicas/worker": {worker.UID, 3}, "suspend/sweep": {sweep.UID, 0},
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
