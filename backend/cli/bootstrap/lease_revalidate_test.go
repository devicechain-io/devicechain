// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"strings"
	"testing"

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
	if err := markInstallApplying(ctx, c, testClusterUID, "v9.9.9", installClock, nil); err != nil {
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
