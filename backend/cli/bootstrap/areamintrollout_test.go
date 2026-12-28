// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

// rolledDeployment is a Deployment of one replica with maxUnavailable 1, the shape on which Helm's
// own readiness threshold is zero, at the given status.
func rolledDeployment(ns, name string, generation int64, status appsv1.DeploymentStatus) *appsv1.Deployment {
	one := int32(1)
	maxUnavailable := intstr.FromInt32(1)
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Generation: generation},
		Spec: appsv1.DeploymentSpec{
			Replicas: &one,
			Strategy: appsv1.DeploymentStrategy{
				Type:          appsv1.RollingUpdateDeploymentStrategyType,
				RollingUpdate: &appsv1.RollingUpdateDeployment{MaxUnavailable: &maxUnavailable},
			},
		},
		Status: status,
	}
}

// rolloutDone is the status of a one-replica Deployment that has finished rolling onto generation 2.
var rolloutDone = appsv1.DeploymentStatus{ObservedGeneration: 2, Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1}

func shortRolloutPoll(t *testing.T) {
	t.Helper()
	prev := areaMintRolloutPoll
	t.Cleanup(func() { areaMintRolloutPoll = prev })
	areaMintRolloutPoll = 5 * time.Millisecond
}

// 🔴 SUCCESS WAITS FOR THE ROLLOUT, NOT FOR HELM'S THRESHOLD. One replica, maxUnavailable 1: the new
// ReplicaSet is observed and has its replica, none of it ready, which is where Helm would already
// report success. The check must hold until the replacement is ready, fail (not hang) when it never
// is, and hold just the same while an old replica is still running beside a ready new one.
func TestAMintRolloutIsAwaitedToCompletionAndBounded(t *testing.T) {
	ctx := context.Background()
	shortRolloutPoll(t)
	st := mintState(t)
	ns := InstanceNamespace(st.Instance)
	unready := appsv1.DeploymentStatus{ObservedGeneration: 2, Replicas: 1, UpdatedReplicas: 1}
	oldLeft := appsv1.DeploymentStatus{ObservedGeneration: 2, Replicas: 2, UpdatedReplicas: 1, ReadyReplicas: 2, AvailableReplicas: 2}
	notObserved := rolloutDone
	notObserved.ObservedGeneration = 1

	for name, stuck := range map[string]appsv1.DeploymentStatus{
		"no ready replacement": unready, "an old replica left": oldLeft, "template not observed": notObserved,
	} {
		t.Run(name+" blocks, then fails in time", func(t *testing.T) {
			c := fake.NewSimpleClientset(rolledDeployment(ns, "user-management", 2, stuck), rolledDeployment(ns, "automation", 2, rolloutDone))
			start := time.Now()
			err := awaitAreaMintRollouts(ctx, c, st, []string{"automation"}, time.Now().Add(60*time.Millisecond))
			if err == nil {
				t.Fatal("success was reported while user-management had not finished rolling onto the new credential")
			}
			if time.Since(start) > 5*time.Second {
				t.Fatalf("the check ran %v past a 60ms deadline", time.Since(start))
			}
			if !strings.Contains(err.Error(), "rollout status deployment/user-management") || strings.Contains(err.Error(), "deployment/automation") {
				t.Fatalf("the failure does not name exactly the unfinished Deployment: %v", err)
			}
		})
	}

	t.Run("blocks until the replacement is ready, then succeeds", func(t *testing.T) {
		c := fake.NewSimpleClientset(rolledDeployment(ns, "user-management", 2, unready), rolledDeployment(ns, "automation", 2, unready))
		gets := 0
		c.PrependReactor("get", "deployments", func(k8stesting.Action) (bool, runtime.Object, error) {
			gets++
			if gets == 6 { // three polls in, both replacements become ready
				for _, n := range []string{"user-management", "automation"} {
					if err := c.Tracker().Update(appsv1.SchemeGroupVersion.WithResource("deployments"), rolledDeployment(ns, n, 2, rolloutDone), ns); err != nil {
						t.Error(err)
					}
				}
			}
			return false, nil, nil
		})
		if err := awaitAreaMintRollouts(ctx, c, st, []string{"automation"}, time.Now().Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		if gets < 6 {
			t.Fatalf("success after %d reads, before either replacement was ready", gets)
		}
	})

	t.Run("no changed stamp, nothing read", func(t *testing.T) {
		c := fake.NewSimpleClientset()
		if err := awaitAreaMintRollouts(ctx, c, st, nil, time.Now()); err != nil || len(c.Actions()) != 0 {
			t.Fatalf("got %v after %d calls", err, len(c.Actions()))
		}
	})
}

func TestChangedAreaMintStampsIsWhatTheReleaseChanges(t *testing.T) {
	prev := map[string]interface{}{"instance": map[string]interface{}{
		"areaMintCredentialStamps": map[string]interface{}{"automation": "s1"}}}
	if got := changedAreaMintStamps(prev, map[string]string{"automation": "s1"}); len(got) != 0 {
		t.Fatalf("an unchanged stamp counted as changed: %v", got)
	}
	if got := changedAreaMintStamps(prev, map[string]string{"automation": "s2"}); !slices.Equal(got, []string{"automation"}) {
		t.Fatalf("a changed stamp gave %v", got)
	}
	if got := changedAreaMintStamps(nil, map[string]string{"automation": "s1"}); !slices.Equal(got, []string{"automation"}) {
		t.Fatalf("a release with no stamps gave %v", got)
	}
}

// 🔴 THE INTEGRATION POINT: what the release is actually handed. This drives applyRelease, the
// production path from the first credential write to the end of the release, on a fake cluster,
// with the Helm call replaced by one that records its values. A mint Secret lost between two runs
// must reach the release as a NEW stamp, and the run must then watch the re-stamped Deployments; a
// run that changed nothing must hand over the same stamp and watch nothing.
func TestTheReleaseIsHandedTheStampOfAReMintedCredential(t *testing.T) {
	checkMintReleaseRollout(t, "automation", "automation")
}

func TestFleetOTACredentialRolloutRetriesWithSameStamp(t *testing.T) {
	checkMintReleaseRollout(t, auth.FleetOTACaller, "device-management")
}

func TestBoardReportCredentialRolloutRetriesWithSameStamp(t *testing.T) {
	checkMintReleaseRollout(t, auth.BoardReportCaller, "notification-management")
}

func TestFleetCommandsCredentialRolloutRetriesWithSameStamp(t *testing.T) {
	checkMintReleaseRollout(t, auth.FleetCommandsCaller, "device-management")
}

func checkMintReleaseRollout(t *testing.T, subject, callerDeployment string) {
	t.Helper()
	ctx := context.Background()
	shortRolloutPoll(t)
	st := mintState(t)
	st.EnabledAreas = []string{"user-management", "device-management", "update-management"}
	switch subject {
	case "automation":
		st.EnabledAreas[2] = "automation"
	case auth.BoardReportCaller:
		st.EnabledAreas[2] = "notification-management"
	case auth.FleetCommandsCaller:
		st.EnabledAreas[2] = "command-delivery"
	}
	st.ImageRegistry, st.ImageVersion = DefaultImageRegistry, "v0.0.0-test"
	st.Values["ingressHost"] = "localhost"
	st.Values["secretsRootKey"] = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	ns := InstanceNamespace(st.Instance)
	c := uidAssigningClientset()
	for _, n := range []string{"user-management", callerDeployment} {
		if _, err := c.AppsV1().Deployments(ns).Create(ctx, rolledDeployment(ns, n, 2, rolloutDone), metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	need, err := instanceConnectionNeed(st)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ensureAreaDatabaseSecrets(ctx, c, st, need.Areas); err != nil {
		t.Fatal(err)
	}
	mintPurgeSecret(t, c, st)

	run := func(t *testing.T, previous map[string]interface{}) (submitted map[string]interface{}, deploymentReads int) {
		t.Helper()
		vals, doc, err := releaseValues(ctx, shippedChart(t), st, previous)
		if err != nil {
			t.Fatal(err)
		}
		set, err := prepareInstanceConfigSecrets(st, doc)
		if err != nil {
			t.Fatal(err)
		}
		before := len(c.Actions())
		err = applyRelease(ctx, c, st, previous, nil, set, vals, func(_ context.Context, v map[string]interface{}) error {
			sec, err := c.CoreV1().Secrets(ns).Get(ctx, rootKeySecretName(st.Instance), metav1.GetOptions{})
			if err != nil || string(sec.Data[rootKeySecretKey]) != st.Values["secretsRootKey"] {
				t.Fatalf("the rollout started without the instance root-key Secret: %v", err)
			}
			submitted = v
			before = len(c.Actions()) // only what the run watches once the release is in
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range c.Actions()[before:] {
			if a.GetResource().Resource == "deployments" && a.GetVerb() == "get" {
				deploymentReads++
			}
		}
		return submitted, deploymentReads
	}
	liveStamp := func(t *testing.T) string {
		t.Helper()
		s, err := c.CoreV1().Secrets(ns).Get(ctx, areaMintSecretName(st.Instance, subject), metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return credentialsStamp("area-mint-stamp", st.InstanceUID, s)
	}

	first, _ := run(t, nil)
	installed := mintStampsOf(t, first)[subject]
	if installed != liveStamp(t) {
		t.Fatalf("the release was handed stamp %v, the Secret's is %v", installed, liveStamp(t))
	}

	// A hosted caller's retry must still witness both Deployments with the same stamp.
	again, reads := run(t, first)
	wantReads := 0
	if subject != "automation" {
		wantReads = 2
	}
	if got := mintStampsOf(t, again)[subject]; got != installed || reads != wantReads {
		t.Fatalf("retry handed stamp %v (want %v) and read %d Deployments (want %d)", got, installed, reads, wantReads)
	}

	// Lost, then re-minted by the run: the release is handed the NEW stamp and the run watches both.
	if err := c.CoreV1().Secrets(ns).Delete(ctx, areaMintSecretName(st.Instance, subject), metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	remint, reads := run(t, first)
	got := mintStampsOf(t, remint)[subject]
	if got == installed || got != liveStamp(t) {
		t.Fatalf("after a re-mint the release was handed stamp %v; the old was %v and the new Secret's is %v", got, installed, liveStamp(t))
	}
	if reads < 2 {
		t.Fatalf("after a re-mint the run read %d Deployments; it must confirm user-management and %s rolled", reads, callerDeployment)
	}
}
