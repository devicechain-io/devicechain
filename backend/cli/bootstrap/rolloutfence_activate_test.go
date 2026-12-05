// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
)

// The chart marks exactly the verify-only areas' pods, so a Pod of this release is told apart from
// one of a release whose startup check would refuse the fence's routines.
func TestTheChartMarksVerifyOnlyAreaPodsAsApprovingTheFenceRoutines(t *testing.T) {
	marked := map[string]bool{}
	for _, d := range renderChartDocs(t, shippedChart(t), helmValues(automationChartState(t, "full"))) {
		if d["kind"] != "Deployment" {
			continue
		}
		name, _ := d["metadata"].(map[string]interface{})["name"].(string)
		meta, _ := d["spec"].(map[string]interface{})["template"].(map[string]interface{})["metadata"].(map[string]interface{})
		annotations, _ := meta["annotations"].(map[string]interface{})
		value, ok := annotations[fenceDefinerApprovalAnnotation]
		if slices.Contains(config.AreaDatabaseLoginAreas(), name) {
			require.Equal(t, fenceDefinerApprovalValue, value, "Deployment %s", name)
			marked[name] = true
		} else {
			require.False(t, ok, "Deployment %s is not a verify-only area", name)
		}
	}
	require.Equal(t, len(config.AreaDatabaseLoginAreas()), len(marked), "every verify-only area was rendered: %v", marked)
}

func fenceActivationCluster(instance string, oldPodPhase corev1.PodPhase) *fake.Clientset {
	ns := InstanceNamespace(instance)
	controller := true
	deployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "automation", Namespace: ns, UID: "dep-automation"}}
	other := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "event-sources", Namespace: ns, UID: "dep-es"}}
	rs := func(name string, uid types.UID, owner *appsv1.Deployment) *appsv1.ReplicaSet {
		return &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, UID: uid,
			OwnerReferences: []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "Deployment", Name: owner.Name, UID: owner.UID, Controller: &controller}}}}
	}
	pod := func(name string, set *appsv1.ReplicaSet, marked bool, phase corev1.PodPhase, labels map[string]string) *corev1.Pod {
		p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, UID: types.UID("uid-" + name), Labels: labels},
			Status: corev1.PodStatus{Phase: phase}}
		if set != nil {
			p.OwnerReferences = []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "ReplicaSet", Name: set.Name, UID: set.UID, Controller: &controller}}
		}
		if marked {
			p.Annotations = map[string]string{fenceDefinerApprovalAnnotation: fenceDefinerApprovalValue}
		}
		return p
	}
	oldSet, newSet := rs("automation-v112", "rs-old", deployment), rs("automation-v113", "rs-new", deployment)
	esSet := rs("event-sources-v112", "rs-es", other)
	objects := []runtime.Object{deployment, other, oldSet, newSet, esSet,
		pod("automation-new", newSet, true, corev1.PodRunning, nil),
		pod("event-sources-old", esSet, false, corev1.PodRunning, nil),
		pod("automation-migrate", nil, false, corev1.PodRunning,
			map[string]string{"devicechain.io/area": "automation", "devicechain.io/component": "area-migrate"}),
		pod("automation-finished", oldSet, false, corev1.PodSucceeded, nil),
	}
	if oldPodPhase != "" {
		objects = append(objects, pod("automation-old", oldSet, false, oldPodPhase, nil))
	}
	return fake.NewSimpleClientset(objects...)
}

// 🔴 THE MIXED STATE. While a Pod of a verify-only area from an earlier release is live — Running,
// Pending, or terminating — the first raise refuses to install the fence's routines and never opens
// the provisioner session; once it is gone, the raise installs them. Other areas' Pods, the area's
// migration Job and a finished Pod do not hold it back.
func TestTheFenceRoutinesWaitForEveryVerifyOnlyPodToApproveThem(t *testing.T) {
	const instance = "fenceact"
	sentinel := errors.New("provisioner session opened")
	opened := 0
	prev := fenceProvisionerSession
	t.Cleanup(func() { fenceProvisionerSession = prev })
	fenceProvisionerSession = func(context.Context, string, ClusterRdb, string, func(instanceDBQuerier) error) error {
		opened++
		return sentinel
	}

	for _, phase := range []corev1.PodPhase{corev1.PodRunning, corev1.PodPending, corev1.PodUnknown} {
		t.Run("an earlier release's Pod "+string(phase), func(t *testing.T) {
			opened = 0
			kube := fenceActivationCluster(instance, phase)
			pods, err := unapprovingFencePods(t.Context(), kube, instance)
			require.NoError(t, err)
			require.Equal(t, []string{"automation-old"}, pods)
			err = activateRolloutFence(t.Context(), kube, instance, "kind-"+instance, ClusterRdb{})
			var refused *ErrFenceRoutinesUnapproved
			require.ErrorAs(t, err, &refused)
			require.Equal(t, []string{"automation-old"}, refused.Pods)
			require.Zero(t, opened, "nothing is installed beside a Pod that would refuse it")
		})
	}

	t.Run("every live Pod approves them", func(t *testing.T) {
		opened = 0
		kube := fenceActivationCluster(instance, corev1.PodFailed)
		pods, err := unapprovingFencePods(t.Context(), kube, instance)
		require.NoError(t, err)
		require.Empty(t, pods)
		require.ErrorIs(t, activateRolloutFence(t.Context(), kube, instance, "kind-"+instance, ClusterRdb{}), sentinel)
		require.NotZero(t, opened, "the routines are installed")
	})
}
