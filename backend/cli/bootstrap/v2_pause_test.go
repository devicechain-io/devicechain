// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/kubernetes/scheme"
)

func TestV2PauseRefusesUnlabelledWriterAndRestores(t *testing.T) {
	ctx := t.Context()
	ns := InstanceNamespace(testInstance)
	entry := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "entry", Namespace: testClaimNS, UID: "entry-uid"}, Data: map[string]string{"schema": "1"}}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "leftover-writer", Namespace: ns}}
	kube := fake.NewClientset(entry, pod)
	replicas := int32(3)
	deploy := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "event-sources", Namespace: ns, UID: "deployment-uid"}, Spec: appsv1.DeploymentSpec{Replicas: &replicas}}
	schedule := &batchv1.CronJob{ObjectMeta: metav1.ObjectMeta{Name: "sweep", Namespace: ns, UID: "schedule-uid"}}
	p := v2Pause{kube, dynamicfake.NewSimpleDynamicClient(scheme.Scheme, deploy, schedule), nil}
	p.writers, _ = recoveryWriters(t)
	run := func(restore bool) error {
		return p.reconcile(ctx, testInstance, entry.Namespace, entry.Name, entry.UID, restore, nil, nil)
	}
	for range 2 {
		require.ErrorContains(t, run(false), "pod leftover-writer is still present")
		live, err := p.workloads(ctx, ns)
		require.NoError(t, err)
		require.Len(t, live, 2)
		require.Zero(t, live[0].value)
		require.EqualValues(t, 1, live[1].value)
	}
	require.NoError(t, run(true))
	require.NoError(t, run(true))
	live, err := p.workloads(ctx, ns)
	require.NoError(t, err)
	require.EqualValues(t, 3, live[0].value)
	require.Zero(t, live[1].value)
}
