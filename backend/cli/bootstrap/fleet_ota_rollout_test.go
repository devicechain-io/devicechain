// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	kt "k8s.io/client-go/testing"
)

func TestFleetOTAReleaseWaitsForTerminatingOldPod(t *testing.T) {
	st := &State{Instance: "fw", BuildImages: true}
	ns := InstanceNamespace(st.Instance)
	deployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "device-management", Namespace: ns, UID: "dm"}}
	rs := &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Name: "old-rs", Namespace: ns, UID: "rs",
		OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(deployment, appsv1.SchemeGroupVersion.WithKind("Deployment"))}}}
	old := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Name: "old", Namespace: ns, OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(rs, appsv1.SchemeGroupVersion.WithKind("ReplicaSet"))},
		DeletionTimestamp: &metav1.Time{Time: time.Now()},
	}, Status: corev1.PodStatus{Phase: corev1.PodRunning}}
	objects := []runtime.Object{old, rs}
	for _, name := range fleetOTARolloutAreas {
		objects = append(objects, &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
			Status: appsv1.DeploymentStatus{Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1}})
	}
	kube := fake.NewSimpleClientset(objects...)
	attempts := 0
	kube.PrependReactor("list", "pods", func(kt.Action) (bool, runtime.Object, error) {
		attempts++
		out := &corev1.PodList{}
		if attempts == 1 {
			out.Items = append(out.Items, *old)
		}
		return true, out, nil
	})
	poll := areaMintRolloutPoll
	areaMintRolloutPoll = time.Millisecond
	t.Cleanup(func() { areaMintRolloutPoll = poll })
	inst := map[string]interface{}{"areaMintCredentialStamps": map[string]interface{}{auth.FleetOTACaller: "stamp"}}
	vals := map[string]interface{}{"instance": inst}
	var phases []string
	submit := func(_ context.Context, vals map[string]interface{}) error {
		phase, _ := asMap(vals["instance"])[fleetOTAAdmissionKey].(string)
		if phase == fleetOTAOpen {
			require.GreaterOrEqual(t, attempts, 2, "opened while the previous pod was still running")
		}
		phases = append(phases, phase)
		return nil
	}
	require.NoError(t, submitFleetOTARelease(context.Background(), kube, st, nil, vals, submit))
	require.Equal(t, []string{fleetOTAPrepared, fleetOTAOpen}, phases)
	phases = nil
	previous := map[string]interface{}{"instance": map[string]interface{}{fleetOTAAdmissionKey: fleetOTAOpen}}
	require.NoError(t, submitFleetOTARelease(context.Background(), kube, st, previous, vals, submit))
	require.Equal(t, []string{fleetOTAOpen}, phases)
	phases = nil
	st.BuildImages, st.ImageVersion = false, "previous-release"
	require.NoError(t, submitFleetOTARelease(context.Background(), kube, st, previous, vals, submit))
	require.Equal(t, []string{""}, phases, "an older image cannot advertise protocol compatibility")
}

// dcctl dying between the two submissions leaves the release prepared, which keeps admission closed:
// nothing opens it but a run that has seen the workloads ready and the old pods gone. The next run,
// whose previous release says prepared rather than open, goes through both steps again and opens it.
func TestFleetOTAReleaseDyingBetweenSubmitsLeavesAdmissionClosed(t *testing.T) {
	st := &State{Instance: "fw", BuildImages: true}
	ns := InstanceNamespace(st.Instance)
	var objects []runtime.Object
	for _, name := range fleetOTARolloutAreas {
		objects = append(objects, &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
			Status: appsv1.DeploymentStatus{Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1}})
	}
	kube := fake.NewSimpleClientset(objects...)
	poll := areaMintRolloutPoll
	areaMintRolloutPoll = time.Millisecond
	t.Cleanup(func() { areaMintRolloutPoll = poll })
	vals := func() map[string]interface{} {
		return map[string]interface{}{"instance": map[string]interface{}{
			"areaMintCredentialStamps": map[string]interface{}{auth.FleetOTACaller: "stamp"}}}
	}
	var phases []string
	killed := true
	kube.PrependReactor("list", "pods", func(kt.Action) (bool, runtime.Object, error) {
		if killed { // the run is gone before it can census the pods that must drain
			return true, nil, errors.New("connection lost")
		}
		return false, nil, nil
	})
	submit := func(_ context.Context, vals map[string]interface{}) error {
		phase, _ := asMap(vals["instance"])[fleetOTAAdmissionKey].(string)
		phases = append(phases, phase)
		return nil
	}
	require.Error(t, submitFleetOTARelease(context.Background(), kube, st, nil, vals(), submit))
	require.Equal(t, []string{fleetOTAPrepared}, phases, "admission must not open from a run that died")
	phases, killed = nil, false
	previous := map[string]interface{}{"instance": map[string]interface{}{fleetOTAAdmissionKey: fleetOTAPrepared}}
	require.NoError(t, submitFleetOTARelease(context.Background(), kube, st, previous, vals(), submit))
	require.Equal(t, []string{fleetOTAPrepared, fleetOTAOpen}, phases)
}

func pausedOTAFixture(t *testing.T) (*fake.Clientset, func() map[string]interface{}) {
	t.Helper()
	ns := InstanceNamespace("fw")
	var objects []runtime.Object
	for _, name := range fleetOTARolloutAreas {
		objects = append(objects, &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
			Status: appsv1.DeploymentStatus{Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1}})
	}
	poll := areaMintRolloutPoll
	areaMintRolloutPoll = time.Millisecond
	t.Cleanup(func() { areaMintRolloutPoll = poll })
	return fake.NewSimpleClientset(objects...), func() map[string]interface{} {
		return map[string]interface{}{"instance": map[string]interface{}{
			"areaMintCredentialStamps": map[string]interface{}{auth.FleetOTACaller: "stamp"}}}
	}
}

// Crossing the v2 pause, the submit inside the pause's "migration-started" phase only prepares:
// admission opens after the pause has restored schedules and recorded "done".
func TestFleetOTAOpensAfterThePauseIsDone(t *testing.T) {
	kube, vals := pausedOTAFixture(t)
	st := &State{Instance: "fw", BuildImages: true, pause: &upgradePause{}}
	var events []string
	submit := func(_ context.Context, v map[string]interface{}) error {
		phase, _ := asMap(v["instance"])[fleetOTAAdmissionKey].(string)
		events = append(events, "submit:"+phase)
		return nil
	}
	require.NoError(t, submitFleetOTARelease(context.Background(), kube, st, nil, vals(), submit))
	require.Equal(t, []string{"submit:" + fleetOTAPrepared}, events, "the pause's own step must not open admission")
	events = append(events, "schedules-restored", "done")
	require.NoError(t, finishFleetOTAAfterPause(context.Background(), st, nil))
	require.Equal(t, []string{"submit:prepared", "schedules-restored", "done", "submit:open"}, events)
	events = nil
	require.NoError(t, finishFleetOTAAfterPause(context.Background(), st, nil))
	require.Empty(t, events, "opening happens once")
}

// A pause that failed opens nothing, and a run killed after the prepared submit leaves admission
// closed until the next ordinary upgrade, which finds "prepared" and opens it.
func TestFleetOTAPauseFailureOrKillLeavesItPrepared(t *testing.T) {
	kube, vals := pausedOTAFixture(t)
	var phases []string
	submit := func(_ context.Context, v map[string]interface{}) error {
		phase, _ := asMap(v["instance"])[fleetOTAAdmissionKey].(string)
		phases = append(phases, phase)
		return nil
	}
	st := &State{Instance: "fw", BuildImages: true, pause: &upgradePause{}}
	require.NoError(t, submitFleetOTARelease(context.Background(), kube, st, nil, vals(), submit))
	boom := errors.New("pause failed")
	require.ErrorIs(t, finishFleetOTAAfterPause(context.Background(), st, boom), boom)
	require.Equal(t, []string{fleetOTAPrepared}, phases)

	phases = nil
	next := &State{Instance: "fw", BuildImages: true} // the next dcctl upgrade is ordinary
	previous := map[string]interface{}{"instance": map[string]interface{}{fleetOTAAdmissionKey: fleetOTAPrepared}}
	require.NoError(t, submitFleetOTARelease(context.Background(), kube, next, previous, vals(), submit))
	require.Equal(t, []string{fleetOTAPrepared, fleetOTAOpen}, phases)
}

// Both places that run the pause hand its result to the opener, so opening cannot come before it.
func TestFleetOTAOpensOnlyThroughThePauseResult(t *testing.T) {
	for _, f := range []string{"upgrade.go", "v2_upgrade_pause.go"} {
		src, err := os.ReadFile(f)
		require.NoError(t, err)
		code := string(src)
		require.Equal(t, strings.Count(code, "executeUpgradePause(ctx, dyn, typed, st)"),
			strings.Count(code, "finishFleetOTAAfterPause(ctx, st, executeUpgradePause(ctx, dyn, typed, st))"), f)
		require.Contains(t, code, "finishFleetOTAAfterPause(", f)
	}
}

// The protocol mark on the pods says the credential behind it is wired, so it follows the fleet-ota mint
// stamp: with admission prepared but no stamp, no pod carries it.
func TestFleetOTAProtocolMarkNeedsTheMintStamp(t *testing.T) {
	st := withComposeBasics(mintState(t))
	st.Profile = "default"
	marked := func(stamped bool) []string {
		vals := helmValues(st)
		vals["service"] = map[string]interface{}{"port": 8091}
		asMap(vals["instance"])[fleetOTAAdmissionKey] = fleetOTAPrepared
		if stamped {
			withAreaMintCredentialStamps(vals, map[string]string{auth.FleetOTACaller: "revision"})
		}
		var out []string
		for _, doc := range renderChartDocsAndHooks(t, shippedChart(t), vals) {
			if doc["kind"] != "Deployment" {
				continue
			}
			raw, err := json.Marshal(doc)
			require.NoError(t, err)
			var d appsv1.Deployment
			require.NoError(t, json.Unmarshal(raw, &d))
			if d.Spec.Template.Annotations[fleetOTAPodProtocol] == "4" {
				out = append(out, d.Name)
			}
		}
		slices.Sort(out)
		return out
	}
	require.Empty(t, marked(false))
	require.Equal(t, []string{"device-management", "update-management", "user-management"}, marked(true))
}
