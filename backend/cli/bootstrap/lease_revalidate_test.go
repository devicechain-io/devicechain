// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"strings"
	"testing"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

// 🔴 A SETTING THE PLAN CARRIED FORWARD, EDITED AFTER THE PLAN WAS MADE, IS REFUSED, not recorded
// as kept while the release applies the earlier value. The MQTT fail-closed choice stands for the
// settings outside the image source and areas. Negative control: with only the four fields compared
// the write goes through and the edit is overwritten.
func TestAnMQTTChoiceEditedAfterThePlanRefusesTheWrite(t *testing.T) {
	inst := atVersion(t, "localhost:5000", "v1.15.0")
	inst.SetResourceVersion("10")
	opts := UpgradeOptions{Options: Options{Instance: "prod"}}
	st := upgradingTo("", "")
	if err := applyUpgradeDeclaration(st, inst, opts); err != nil {
		t.Fatal(err)
	}
	edited := inst.DeepCopy()
	edited.SetResourceVersion("11")
	yes := true
	edited.Spec.MQTTFailClosed = &yes
	dyn := declaring(t, edited)
	updates := 0
	dyn.PrependReactor("update", "instances", func(clienttesting.Action) (bool, runtime.Object, error) {
		updates++
		return false, nil, nil
	})
	err := recordUpgradedVersion(context.Background(), dyn, "prod", st)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "re-run") || updates != 0 {
		t.Fatalf("err %v after %d updates; want a refusal to re-plan with no write", err, updates)
	}
}

// An install that rewrote its record between hydration and the lock leaves the plan describing a
// cluster that is no longer there; the same record passes.
func TestTheInstallRecordIsJudgedAgainUnderTheLock(t *testing.T) {
	ctx := context.Background()
	c := fake.NewSimpleClientset()
	rec := aCompleteInstall()
	if err := writeInstalled(ctx, c, rec, installClock); err != nil {
		t.Fatal(err)
	}
	read, err := readInstallRecord(ctx, c, testClusterUID)
	if err != nil {
		t.Fatal(err)
	}
	st := &State{ClusterUID: testClusterUID, Install: read}
	if err := recheckInstallRecord(ctx, c, st, "dcctl install kind"); err != nil {
		t.Fatalf("an unchanged record was refused: %v", err)
	}
	moved := aCompleteInstall()
	moved.DcctlVersion = "v9.9.9"
	if err := writeInstalled(ctx, c, moved, installClock); err != nil {
		t.Fatal(err)
	}
	err = recheckInstallRecord(ctx, c, st, "dcctl install kind")
	if err == nil || !strings.Contains(err.Error(), "changed while this upgrade was starting") {
		t.Fatalf("an install that rewrote the record under the plan was not refused: %v", err)
	}
	if _, err := markInstallApplying(ctx, c, &State{ClusterUID: testClusterUID, DcctlVersion: "v9.9.9"}, clusterArchiveState{}, installClock); err != nil {
		t.Fatal(err)
	}
	if err := recheckInstallRecord(ctx, c, st, "dcctl install kind"); err == nil {
		t.Fatal("an install that restarted under the plan was not refused")
	}
}

// A lock that cannot be deleted is said, with the reclaim remedy, instead of left in silence.
func TestALockThatCannotBeGivenBackSaysHowToReclaimIt(t *testing.T) {
	cs := fake.NewClientset()
	c, err := AcquireClaim(context.Background(), cs, testClaimNS, "prod", testKubeContext)
	if err != nil {
		t.Fatal(err)
	}
	broken := breakVerb(cs, "delete")
	broken.Store(true)
	var said string
	c.ReleaseSaying(context.Background(), func(f string, a ...any) { said = strings.ReplaceAll(f, "%v", a[0].(error).Error()) })
	if !strings.Contains(said, "dcctl instances reclaim") {
		t.Fatalf("said %q; want the reclaim remedy", said)
	}
	broken.Store(false)
	c.Release(context.Background())
}

// A cluster with no Instance definition is told what prepares it, not just a storage error.
func TestAMissingInstanceDefinitionNamesTheInstallCommand(t *testing.T) {
	missing := apierrors.NewNotFound(schema.GroupResource{Group: "apiextensions.k8s.io", Resource: "customresourcedefinitions"}, "instances")
	err := refuseNoInstanceDefinition(errors.Join(errors.New("Instance storage preflight"), missing), "dcctl install kind")
	if !strings.Contains(err.Error(), "dcctl install kind") {
		t.Fatalf("err %v lacks the install command", err)
	}
	other := errors.New("forbidden")
	if got := refuseNoInstanceDefinition(other, "dcctl install kind"); got != other {
		t.Fatalf("a different error was rewritten: %v", got)
	}
}

// 🔴 THE SHARD GROUPS AND ANNOTATIONS THE RELEASE IS RENDERED FROM ARE JUDGED UNDER THE LOCK
// TOO. A run that finished in between with a new values overlay leaves the image and profile
// alone; this one would otherwise deploy the overlay it read while the declaration kept the
// newer one. Negative control: an edit to an annotation the plan does not read goes through.
func TestAnOverlayOrShardGroupEditAfterThePlanRefusesTheWrite(t *testing.T) {
	for _, tc := range []struct {
		name    string
		edit    func(*dcv1beta1.Instance)
		refused bool
	}{
		{"values overlay", func(i *dcv1beta1.Instance) { i.Annotations[AnnotationValuesOverlay] = "e30=" }, true},
		{"front-end choice", func(i *dcv1beta1.Instance) { i.Annotations[AnnotationIngressController] = frontEndGateway }, true},
		{"shard groups", func(i *dcv1beta1.Instance) { i.Spec.ShardGroups = &dcv1beta1.ShardGroupsSpec{} }, true},
		{"an unrelated annotation", func(i *dcv1beta1.Instance) { i.Annotations["example.com/note"] = "x" }, false},
		// The plan's own annotations, unchanged, are not an edit.
		{"nothing the plan read", func(*dcv1beta1.Instance) {}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inst := atVersion(t, "localhost:5000", "v1.15.0")
			inst.SetResourceVersion("10")
			inst.Annotations = map[string]string{AnnotationIngressController: frontEndNginx}
			st := upgradingTo("", "")
			if err := applyUpgradeDeclaration(st, inst, UpgradeOptions{Options: Options{Instance: "prod"}}); err != nil {
				t.Fatal(err)
			}
			edited := inst.DeepCopy()
			edited.SetResourceVersion("11")
			if edited.Annotations == nil {
				edited.Annotations = map[string]string{}
			}
			tc.edit(edited)
			dyn := declaring(t, edited)
			updates := 0
			dyn.PrependReactor("update", "instances", func(clienttesting.Action) (bool, runtime.Object, error) {
				updates++
				return false, nil, nil
			})
			err := recordUpgradedVersion(context.Background(), dyn, "prod", st)
			if !tc.refused {
				if err != nil {
					t.Fatalf("an unrelated edit refused the write: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "re-run to plan from the new declaration") || updates != 0 {
				t.Fatalf("err %v after %d updates; want a refusal to re-plan with no write", err, updates)
			}
		})
	}
}
