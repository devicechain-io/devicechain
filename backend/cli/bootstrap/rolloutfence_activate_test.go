// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"testing"

	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
)

// The chart marks every area's pod template, so a Pod of this release is told apart from one of a
// release that cannot run beside the fence's database objects.
func TestTheChartMarksEveryAreaPodAsFenceReady(t *testing.T) {
	marked := 0
	for _, d := range renderChartDocs(t, shippedChart(t), helmValues(automationChartState(t, "full"))) {
		if d["kind"] != "Deployment" {
			continue
		}
		name, _ := d["metadata"].(map[string]interface{})["name"].(string)
		if !functionalarea.Known(functionalarea.FunctionalArea(name)) {
			continue
		}
		meta, _ := d["spec"].(map[string]interface{})["template"].(map[string]interface{})["metadata"].(map[string]interface{})
		annotations, _ := meta["annotations"].(map[string]interface{})
		require.Equal(t, fenceReadyValue, annotations[fenceReadyAnnotation], "Deployment %s", name)
		marked++
	}
	require.GreaterOrEqual(t, marked, 10, "the full profile renders every area")
}

func fenceActivationCluster(instance string, oldPodPhase corev1.PodPhase, oldPodStatus ...func(*corev1.PodStatus)) *fake.Clientset {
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
			p.Annotations = map[string]string{fenceReadyAnnotation: fenceReadyValue}
		}
		return p
	}
	oldSet, newSet := rs("automation-v112", "rs-old", deployment), rs("automation-v113", "rs-new", deployment)
	esSet, esNew := rs("event-sources-v112", "rs-es", other), rs("event-sources-v113", "rs-es-new", other)
	notArea := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "frontend", Namespace: ns, UID: "dep-frontend"}}
	frontendSet := rs("frontend-v112", "rs-frontend", notArea)
	objects := []runtime.Object{deployment, other, notArea, oldSet, newSet, esSet, esNew, frontendSet,
		pod("frontend-old", frontendSet, false, corev1.PodRunning, nil),
		pod("automation-new", newSet, true, corev1.PodRunning, nil),
		pod("event-sources-new", esNew, true, corev1.PodRunning, nil),
		pod("automation-migrate", nil, false, corev1.PodRunning,
			map[string]string{"devicechain.io/area": "automation", "devicechain.io/component": "area-migrate"}),
		pod("automation-finished", oldSet, false, corev1.PodSucceeded, nil),
	}
	if oldPodPhase != "" {
		for _, p := range []*corev1.Pod{
			pod("automation-old", oldSet, false, oldPodPhase, nil),
			pod("event-sources-old", esSet, false, oldPodPhase, nil),
		} {
			for _, mutate := range oldPodStatus {
				mutate(&p.Status)
			}
			objects = append(objects, p)
		}
	}
	return fake.NewSimpleClientset(objects...)
}

// 🔴 THE MIXED STATE. While an area Pod of an earlier release is live — Running, Pending, or of
// unknown phase — the first raise refuses to create the fence and never opens the provisioner
// session; once every such Pod is gone, the raise creates it. An area's migration Job and a
// finished Pod do not hold it back.
func TestTheFenceWaitsForEveryAreaPodToBeReady(t *testing.T) {
	const instance = "fenceact"
	sentinel := errors.New("provisioner session opened")
	opened := 0
	prev := fenceProvisionerSession
	t.Cleanup(func() { fenceProvisionerSession = prev })
	fenceProvisionerSession = func(context.Context, *State, ClusterRdb, string, func(instanceDBQuerier) error) error {
		opened++
		return sentinel
	}

	for _, phase := range []corev1.PodPhase{corev1.PodRunning, corev1.PodPending, corev1.PodUnknown} {
		t.Run("an earlier release's Pod "+string(phase), func(t *testing.T) {
			opened = 0
			kube := fenceActivationCluster(instance, phase)
			pods, err := earlierReleaseFencePods(t.Context(), kube, instance)
			require.NoError(t, err)
			require.Equal(t, []string{"automation-old", "event-sources-old"}, pods)
			err = activateRolloutFence(t.Context(), kube, instance, "kind-"+instance, ClusterRdb{}, nil)
			var refused *ErrRolloutFenceEarlierPods
			require.ErrorAs(t, err, &refused)
			require.Equal(t, []string{"automation-old", "event-sources-old"}, refused.Pods)
			require.Zero(t, opened, "nothing is installed beside a Pod that would refuse it")
		})
	}

	// Failed is not finished when the control plane failed the Pod for a lost node: the
	// process may still be running there. Either signal keeps the Pod counted as live.
	for name, mark := range map[string]func(*corev1.PodStatus){
		"NodeLost": func(s *corev1.PodStatus) { s.Reason = "NodeLost" },
		"DeletionByPodGC": func(s *corev1.PodStatus) {
			s.Conditions = append(s.Conditions, corev1.PodCondition{
				Type: corev1.DisruptionTarget, Status: corev1.ConditionTrue, Reason: "DeletionByPodGC"})
		},
	} {
		t.Run("an earlier release's Pod Failed with "+name, func(t *testing.T) {
			opened = 0
			kube := fenceActivationCluster(instance, corev1.PodFailed, mark)
			err := activateRolloutFence(t.Context(), kube, instance, "kind-"+instance, ClusterRdb{}, nil)
			var refused *ErrRolloutFenceEarlierPods
			require.ErrorAs(t, err, &refused)
			require.Equal(t, []string{"automation-old", "event-sources-old"}, refused.Pods)
			require.Zero(t, opened, "nothing is installed beside a Pod whose node was lost")
		})
	}

	t.Run("every live Pod approves them", func(t *testing.T) {
		opened = 0
		kube := fenceActivationCluster(instance, corev1.PodFailed)
		pods, err := earlierReleaseFencePods(t.Context(), kube, instance)
		require.NoError(t, err)
		require.Empty(t, pods)
		require.ErrorIs(t, activateRolloutFence(t.Context(), kube, instance, "kind-"+instance, ClusterRdb{}, nil), sentinel)
		require.NotZero(t, opened, "the routines are installed")
	})
}
