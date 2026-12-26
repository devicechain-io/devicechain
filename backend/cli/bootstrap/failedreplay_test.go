// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/devicechain-io/dc-microservice/config"
)

func replayDeployment(area string, activation int64, replicas int32) *appsv1.Deployment {
	labels := map[string]string{"area": area}
	d := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: area, Namespace: InstanceNamespace("dctest")},
		Spec: appsv1.DeploymentSpec{Replicas: &replicas, Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: area}}}}},
	}
	if activation != 0 {
		d.Spec.Template.Spec.Containers[0].Env = []corev1.EnvVar{{
			Name: config.EnvFailedReplayActivation, Value: strconv.FormatInt(activation, 10)}}
	}
	return d
}

func replayPod(area string, phase corev1.PodPhase) *corev1.Pod {
	return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: area + "-0", Namespace: InstanceNamespace("dctest"),
		Labels: map[string]string{"area": area}}, Status: corev1.PodStatus{Phase: phase}}
}

// The number is kept only while both live Deployments run it. Everything else, every place a
// run can have stopped included, takes a new one.
func TestFailedReplayActivationIsKeptOnlyWhileBothWritersRunIt(t *testing.T) {
	on, off := true, false
	future := time.Now().Add(time.Hour).UnixMilli()
	for _, tc := range []struct {
		name     string
		recorded int64
		dm, em   int64
		missing  bool
		given    *bool
		want     string // off, kept, new
		change   bool
	}{
		{name: "never chosen", want: "off"},
		{name: "switched on", given: &on, want: "new", change: true},
		{name: "ordinary upgrade", recorded: 100, dm: 100, em: 100, want: "kept"},
		{name: "on again while on", recorded: 100, dm: 100, em: 100, given: &on, want: "kept"},
		{name: "stopped after the record", recorded: 100, want: "new", change: true},
		{name: "one Deployment updated", recorded: 100, dm: 100, want: "new", change: true},
		{name: "the other updated", recorded: 100, em: 100, want: "new", change: true},
		{name: "a Deployment is gone", recorded: 100, dm: 100, em: 100, missing: true, want: "new", change: true},
		{name: "switched off", recorded: 100, dm: 100, em: 100, given: &off, want: "off", change: true},
		{name: "off while off", given: &off, want: "off"},
		{name: "a clock behind the recorded number", recorded: future, want: "new", change: true},
		{name: "a clock behind a live number", dm: future, given: &on, want: "new", change: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			objs := []runtime.Object{replayDeployment("device-management", tc.dm, 1)}
			if !tc.missing {
				objs = append(objs, replayDeployment("event-management", tc.em, 1))
			}
			st := &State{Instance: "dctest"}
			require.NoError(t, settleFailedReplay(context.Background(), fake.NewSimpleClientset(objs...), st, tc.recorded, tc.given))
			require.Equal(t, tc.change, st.FailedReplayChange)
			switch tc.want {
			case "off":
				require.Zero(t, st.FailedReplayActivation)
			case "kept":
				require.Equal(t, tc.recorded, st.FailedReplayActivation)
			default:
				require.Greater(t, st.FailedReplayActivation, max(tc.recorded, tc.dm, tc.em))
			}
		})
	}
}

func TestFailedReplayAnnotationMustBeANumberDcctlIssued(t *testing.T) {
	for raw, ok := range map[string]bool{"12": true, "0": false, "-1": false, "true": false, "": false} {
		_, err := recordedFailedReplay(map[string]string{AnnotationFailedReplayActivation: raw})
		require.Equal(t, ok, err == nil, raw)
	}
	n, err := recordedFailedReplay(nil)
	require.NoError(t, err)
	require.Zero(t, n)
}

func TestFailedReplaySwitchStopsBothWritersFirst(t *testing.T) {
	ctx := context.Background()
	ns := InstanceNamespace("dctest")
	replicas := func(client *fake.Clientset, area string) int32 {
		d, err := client.AppsV1().Deployments(ns).Get(ctx, area, metav1.GetOptions{})
		require.NoError(t, err)
		return *d.Spec.Replicas
	}
	drain := func(client *fake.Clientset, want int64) error {
		st := &State{Instance: "dctest", FailedReplayActivation: want}
		return drainForFailedReplay(ctx, client, st, 50*time.Millisecond, time.Millisecond)
	}

	client := fake.NewSimpleClientset(replayDeployment("device-management", 7, 2), replayDeployment("event-management", 7, 2),
		replayPod("device-management", corev1.PodRunning), replayPod("event-management", corev1.PodRunning))
	require.NoError(t, drain(client, 7), "an ordinary release leaves the pods alone")
	require.EqualValues(t, 2, replicas(client, "event-management"))

	// Switching either way with a pod still there is refused, and both are stopped.
	require.ErrorContains(t, drain(client, 8), "did not stop")
	require.Zero(t, replicas(client, "device-management"))
	require.Zero(t, replicas(client, "event-management"))
	require.NoError(t, client.CoreV1().Pods(ns).Delete(ctx, "device-management-0", metav1.DeleteOptions{}))
	require.ErrorContains(t, drain(client, 0), "event-management-0")
	require.NoError(t, client.CoreV1().Pods(ns).Delete(ctx, "event-management-0", metav1.DeleteOptions{}))
	require.NoError(t, drain(client, 8))

	// One Deployment off the number is enough, and an evicted pod is not a running writer.
	client = fake.NewSimpleClientset(replayDeployment("device-management", 8, 1), replayDeployment("event-management", 7, 1),
		replayPod("event-management", corev1.PodFailed))
	require.NoError(t, drain(client, 8))
	require.Zero(t, replicas(client, "device-management"))
	require.NoError(t, drain(fake.NewSimpleClientset(), 8), "a first install has nothing to stop")
}

func TestFailedReplayNeedsItsBrokerStep(t *testing.T) {
	st := &State{FailedReplayActivation: 5, FailedReplayChange: true, SkipInfrastructure: true, Values: map[string]string{}}
	require.ErrorContains(t, refuseFailedReplayWithoutItsBroker(st), "--skip-infrastructure")
	st.SkipInfrastructure = false
	require.NoError(t, refuseFailedReplayWithoutItsBroker(st))
	st.Values["natsServicePassword"] = "x"
	require.ErrorContains(t, refuseFailedReplayWithoutItsBroker(st), "own broker login")
	st.FailedReplayChange = false
	require.NoError(t, refuseFailedReplayWithoutItsBroker(st), "an instance that already has replay is left alone")
}

func TestFailedReplayIsRecordedWithTheVersion(t *testing.T) {
	a := map[string]string{}
	require.NoError(t, setUpgradeAnnotations(a, &State{FailedReplayActivation: 5, FailedReplayChange: true}))
	require.Equal(t, "5", a[AnnotationFailedReplayActivation])
	require.NoError(t, setUpgradeAnnotations(a, &State{FailedReplayActivation: 5}))
	require.Equal(t, "5", a[AnnotationFailedReplayActivation])
	require.NoError(t, setUpgradeAnnotations(a, &State{FailedReplayChange: true}))
	require.NotContains(t, a, AnnotationFailedReplayActivation)
	require.Contains(t, planAnnotationKeys, AnnotationFailedReplayActivation)
}

// No pod is listed while a ReplicaSet the controllers have not scaled down yet can still make one.
func TestFailedReplaySwitchWaitsForTheControllers(t *testing.T) {
	ctx := context.Background()
	st := &State{Instance: "dctest", FailedReplayActivation: 8}
	one, zero := int32(1), int32(0)
	unobserved := replayDeployment("device-management", 7, 1)
	unobserved.Generation, unobserved.Status.ObservedGeneration = 2, 1
	set := func(spec *int32, status int32, seen int64) *appsv1.ReplicaSet {
		return &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Name: "em-old", Namespace: InstanceNamespace("dctest"),
			Labels: map[string]string{"area": "event-management"}, Generation: 2},
			Spec: appsv1.ReplicaSetSpec{Replicas: spec}, Status: appsv1.ReplicaSetStatus{Replicas: status, ObservedGeneration: seen}}
	}
	for name, tc := range map[string]struct {
		obj  runtime.Object
		left string
	}{
		"the Deployment has not seen it": {unobserved, "Deployment device-management"},
		"the ReplicaSet still wants one": {set(&one, 0, 2), "ReplicaSet em-old"},
		"the ReplicaSet reports one":     {set(&zero, 1, 2), "ReplicaSet em-old"},
		"the ReplicaSet has not seen it": {set(&zero, 0, 1), "ReplicaSet em-old"},
		"all at zero":                    {set(&zero, 0, 2), ""},
	} {
		t.Run(name, func(t *testing.T) {
			objs := []runtime.Object{tc.obj, replayDeployment("event-management", 7, 1)}
			if tc.obj != unobserved {
				objs = append(objs, replayDeployment("device-management", 7, 1))
			}
			err := drainForFailedReplay(ctx, fake.NewSimpleClientset(objs...), st, 30*time.Millisecond, time.Millisecond)
			if tc.left == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.left+" did not stop")
		})
	}
}
