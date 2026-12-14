// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

func TestTerminalStampDoesNotOverwriteConcurrentDestroying(t *testing.T) {
	obj := declaredInstance(t, "prod", func(inst *dcv1beta1.Instance) {
		setPhase(inst, dcv1beta1.PhaseUpgrading)
		inst.ResourceVersion = "12"
	})
	dyn := declarationClient(obj)
	dyn.PrependReactor("patch", "instances", func(a clienttesting.Action) (bool, runtime.Object, error) {
		destroying := obj.DeepCopy()
		destroying.SetResourceVersion("13")
		destroying.SetAnnotations(map[string]string{dcv1beta1.AnnotationPhase: dcv1beta1.PhaseDestroying})
		if err := dyn.Tracker().Update(instanceGVR, destroying, ""); err != nil {
			t.Fatal(err)
		}
		// The dynamic fake applies the patch but does not enforce resourceVersion.
		var patch unstructured.Unstructured
		if err := json.Unmarshal(a.(clienttesting.PatchAction).GetPatch(), &patch.Object); err != nil {
			t.Fatal(err)
		}
		if version := patch.GetResourceVersion(); version != "" && version != destroying.GetResourceVersion() {
			return true, nil, apierrors.NewConflict(instanceGVR.GroupResource(), "prod", errors.New("stale declaration"))
		}
		return false, nil, nil
	})
	rolloutErr := errors.New("rollout failed")
	if err := finishUpgradePhase(t.Context(), dyn, "prod", &State{}, nil, rolloutErr); !errors.Is(err, rolloutErr) {
		t.Fatalf("finalizing returned %v, want the rollout error", err)
	}
	if got := phaseOf(t, dyn); got != dcv1beta1.PhaseDestroying {
		t.Fatalf("terminal stamp left phase %q after a concurrent teardown", got)
	}
}

func TestProvisionerRetryStopsOnLeaseTakeover(t *testing.T) {
	st, steal := heldState(t, &State{})
	attempts := 0
	err := retryProvisionerSession(t.Context(), st, 0, func() error {
		attempts++
		if attempts == 1 {
			steal()
			return notReady("port-forward interrupted")
		}
		return nil
	})
	if !errors.Is(err, ErrClaimLost) || attempts != 1 {
		t.Fatalf("session returned %v after %d attempts, want Lease loss after one attempt", err, attempts)
	}
}

func TestFailedHookDeletesUseTheListedObjectRevision(t *testing.T) {
	job := areaHookJobFixture("failed", "automation", true)
	job.UID, job.ResourceVersion = "listed-job", "2"
	pod := areaHookPodFixture("failed-pod", "automation", corev1.PodFailed)
	pod.UID, pod.ResourceVersion = "listed-pod", "3"
	c := fake.NewSimpleClientset(job, pod)
	for resource, listed := range map[string]metav1.Object{"jobs": job, "pods": pod} {
		c.PrependReactor("delete", resource, func(a clienttesting.Action) (bool, runtime.Object, error) {
			p := a.(clienttesting.DeleteAction).GetDeleteOptions().Preconditions
			if p == nil || p.UID == nil || *p.UID != listed.GetUID() ||
				p.ResourceVersion == nil || *p.ResourceVersion != listed.GetResourceVersion() {
				t.Errorf("delete of %s %s did not carry its listed UID and resourceVersion", resource, listed.GetName())
			}
			return false, nil, nil
		})
	}
	actions, err := removeFailedAreaHooks(t.Context(), c, cleanupState(), "automation")
	if err != nil || len(actions) != 2 {
		t.Fatalf("hook cleanup returned %v with actions %v", err, actions)
	}
}

func TestAlertPublicationStopsBetweenInstancesOnLeaseTakeover(t *testing.T) {
	dyn := declarationClient(declaredInstance(t, "first", nil), declaredInstance(t, "second", nil))
	st, steal := heldState(t, &State{})
	dyn.PrependReactor("patch", "instances", func(a clienttesting.Action) (bool, runtime.Object, error) {
		if a.(clienttesting.PatchAction).GetName() == "first" {
			steal()
		}
		return false, nil, nil
	})
	routing := dcv1beta1.AlertRouting{Receivers: []string{"webhook"}}
	errs := publishAlertRoutingForInstances(t.Context(), fake.NewSimpleClientset(alertConfigSecret("config", routing)), dyn, st, []string{"first", "second"}, routing)
	if got := readBack(t, dyn, "first").Annotations[dcv1beta1.AnnotationAlertRouting]; got != routing.Format() {
		t.Fatalf("first instance got routing %q, want %q", got, routing.Format())
	}
	if got := readBack(t, dyn, "second").Annotations[dcv1beta1.AnnotationAlertRouting]; got != "" || !errors.Is(errors.Join(errs...), ErrClaimLost) {
		t.Fatalf("second instance got routing %q and errors %v after Lease takeover", got, errs)
	}
}

func TestUpgradePlanCleanupWarnsAndPreservesTheResult(t *testing.T) {
	dir := t.TempDir()
	// Removing a non-empty directory fails even when tests run as root.
	if err := os.WriteFile(filepath.Join(dir, "entry"), []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	plan := &upgradeInfraPlan{planPath: dir}
	for _, runErr := range []error{nil, errors.New("rollout failed")} {
		if output := captureStdout(t, func() {
			if got := plan.closeAfterUpgrade(context.Background(), runErr); got != runErr {
				t.Errorf("plan cleanup changed result %v to %v", runErr, got)
			}
		}); !strings.Contains(output, "cleaning up the saved infrastructure plan") {
			t.Errorf("plan cleanup failure was not printed: %q", output)
		}
	}
}
