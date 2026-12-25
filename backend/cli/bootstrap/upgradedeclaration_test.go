// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"errors"
	"slices"
	"strings"
	"testing"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clienttesting "k8s.io/client-go/testing"
)

// upgradingTo is a test State with the image target already settled.
func upgradingTo(registry, version string) *State {
	return &State{
		Instance:      "prod",
		ImageRegistry: registry,
		ImageVersion:  version,
		DcctlVersion:  "v0.17.0",
		Values:        map[string]string{},
	}
}

func upgradingFrom(before *dcv1beta1.Instance, registry, version string) *State {
	st := upgradingTo(registry, version)
	st.upgradeInputs = upgradeInputsFrom(before.Spec)
	return st
}

// atVersion puts a declaration in the cluster recording the images it was built on.
func atVersion(t *testing.T, registry, version string) *dcv1beta1.Instance {
	t.Helper()
	inst := &dcv1beta1.Instance{}
	inst.Name = "prod"
	inst.Spec = dcv1beta1.InstanceSpec{
		Provider: "local", Cluster: "kind-devicechain", Managed: true,
		Profile: "default", Monitoring: true, CNPG: true, TLS: true,
		Host:          DefaultIngressHost,
		ImageRegistry: registry, ImageVersion: version,
	}
	// The UID is what separates this instance from a previous one of the same name,
	// and applyUpgradeDeclaration refuses a declaration without one — so a fixture
	// lacking it would fail for a reason that has nothing to do with the version.
	inst.SetUID(types.UID(testUID))
	setPhase(inst, dcv1beta1.PhaseReady)
	addFinalizer(inst)
	return inst
}

// 🔴 THE SILENT ROLLBACK, AND IT IS THE TEST THAT WOULD HAVE CAUGHT IT.
//
// WriteInstanceCR had exactly one caller — bootstrap's claim step — so an upgrade
// moved every image and left the declaration naming the version the instance was
// BUILT on. applyUpgradeDeclaration takes that declaration as the default and the
// flags as an override, so the next `dcctl upgrade` with no --version read the old
// value and rolled every service and the operator BACKWARDS, reporting success and
// correctly reporting that no credential had rotated.
//
// 🔑 This test is written as the two-run sequence rather than as "the CR was
// updated", because the single-run assertion is the weaker claim: it passes on a
// write that records the wrong field, and it does not describe the failure anyone
// would actually see. What matters is that the SECOND run inherits the version the
// FIRST one moved to.
func TestASecondUpgradeInheritsTheVersionTheFirstOneMovedTo(t *testing.T) {
	before := atVersion(t, "ghcr.io/devicechain-io", "v1.2.0")
	obj, err := instanceToUnstructured(before)
	if err != nil {
		t.Fatal(err)
	}
	dyn := declarationClient(obj)

	// Run one: an explicit --version, the way an operator upgrades.
	first := upgradingFrom(before, "ghcr.io/devicechain-io", "v1.3.0")
	if err := recordUpgradedVersion(t.Context(), dyn, "prod", first); err != nil {
		t.Fatalf("recording the version this upgrade moved to: %v", err)
	}

	// Run two: no flags at all, so every image comes from the declaration.
	inst := readBack(t, dyn, "prod")
	st := &State{Instance: "prod", Values: map[string]string{}}
	if err := applyUpgradeDeclaration(st, inst, UpgradeOptions{}); err != nil {
		t.Fatalf("settling what the declaration says: %v", err)
	}

	if st.ImageVersion != "v1.3.0" {
		t.Errorf("a flagless upgrade resolved %q, so it would roll every service and the "+
			"operator back to the version this instance was BUILT on rather than the one it "+
			"is running — reporting success while doing it", st.ImageVersion)
	}
	if st.ImageRegistry != "ghcr.io/devicechain-io" {
		t.Errorf("the registry did not survive: %q", st.ImageRegistry)
	}
}

// 🔴 ONE WRITE, SO THERE IS NO "BETWEEN". The overlay and the other annotation choices used to be
// written after the version. A run killed in between left the new version beside the old
// overlay, and the flagless re-run deployed that pair: the operator's setting was gone.
func TestAnUpgradeRecordsEveryChoiceInOneWrite(t *testing.T) {
	overlay := func(envelopes bool) map[string]interface{} {
		return map[string]interface{}{"instance": map[string]interface{}{"config": map[string]interface{}{"infrastructure": map[string]interface{}{
			"messaging": map[string]interface{}{"envelopes": map[string]interface{}{"resolved": envelopes}}}}}}
	}
	before := atVersion(t, "ghcr.io/devicechain-io", "v1.17.0")
	old, err := encodeValuesOverlay(overlay(false))
	if err != nil {
		t.Fatal(err)
	}
	before.Annotations[AnnotationValuesOverlay] = old
	before.Annotations[AnnotationIngressController] = frontEndNginx
	before.Annotations["someone.example.com/note"] = "mine"
	obj, err := instanceToUnstructured(before)
	if err != nil {
		t.Fatal(err)
	}
	planned := func(version string) *State {
		st := upgradingFrom(before, "ghcr.io/devicechain-io", version)
		st.upgradeInputs.annotations = planAnnotationsOf(before.Annotations)
		st.ValuesOverlayRecorded = overlay(false)
		return st
	}
	for _, version := range []string{"v1.18.0", "v1.17.0"} {
		t.Run("to "+version, func(t *testing.T) {
			dyn := declarationClient(obj.DeepCopy())
			st := planned(version)
			st.ValuesOverlay = overlay(true)
			st.DevAllowEgress, st.DevAllowEgressChange = []string{"10.0.0.0/8"}, true
			st.IngressControllerChange = true // back to the default: the record is removed
			if err := recordUpgradedVersion(t.Context(), dyn, "prod", st); err != nil {
				t.Fatal(err)
			}
			if n := countVerb(dyn, "update"); n != 1 {
				t.Errorf("the declaration was written %d times; a run can die between two writes", n)
			}

			// The flagless re-run of a run that died right here.
			inst := readBack(t, dyn, "prod")
			again := &State{Instance: "prod", Values: map[string]string{}}
			if err := applyUpgradeDeclaration(again, inst, UpgradeOptions{}); err != nil {
				t.Fatal(err)
			}
			if err := applyUpgradeValuesOverlay(again, inst, UpgradeOptions{}); err != nil {
				t.Fatal(err)
			}
			if again.ImageVersion != version || !overlayEnvelopesOn(again.ValuesOverlay) {
				t.Errorf("the re-run would deploy %s with overlay %v", again.ImageVersion, again.ValuesOverlay)
			}
			if got := DevAllowEgressOf(inst); !slices.Equal(got, st.DevAllowEgress) {
				t.Errorf("egress allowance = %v", got)
			}
			if got, has := inst.Annotations[AnnotationIngressController]; has {
				t.Errorf("the front-end choice was not cleared: %q", got)
			}
			if inst.Annotations[AnnotationEnvelopesEnabledAt] == "" {
				t.Error("turning envelopes on left no record")
			}
			if inst.Annotations["someone.example.com/note"] != "mine" || inst.Annotations[dcv1beta1.AnnotationPhase] != dcv1beta1.PhaseUpgrading {
				t.Errorf("annotations = %v", inst.Annotations)
			}
		})
	}

	// An overlay too large to record is refused with nothing written.
	dyn := declarationClient(obj.DeepCopy())
	st := planned("v1.18.0")
	st.ValuesOverlay = map[string]interface{}{"metrics": strings.Repeat("x", maxValuesOverlayBytes)}
	if err := recordUpgradedVersion(t.Context(), dyn, "prod", st); err == nil || countVerb(dyn, "update") != 0 {
		t.Errorf("an oversized overlay: err %v, %d writes", err, countVerb(dyn, "update"))
	}
}

// The counterweight: recording the new version must not disturb anything else in
// the declaration. An upgrade moves a version, not an instance's shape — and the
// immutable half of the spec would refuse the write outright, which is a failure
// mode worth seeing here rather than on a cluster.
func TestRecordingAVersionLeavesTheRestOfTheDeclarationAlone(t *testing.T) {
	before := atVersion(t, "localhost:5000", "my-build")
	before.Spec.HA = true
	before.Spec.ExtraFunctionalAreas = []string{"lwm2m-ingest"}
	obj, err := instanceToUnstructured(before)
	if err != nil {
		t.Fatal(err)
	}
	dyn := declarationClient(obj)

	if err := recordUpgradedVersion(t.Context(), dyn, "prod", upgradingFrom(before, "localhost:5000", "my-build-2")); err != nil {
		t.Fatalf("recording the version: %v", err)
	}

	after := readBack(t, dyn, "prod")
	if after.Spec.ImageVersion != "my-build-2" {
		t.Errorf("the version was not recorded: %q", after.Spec.ImageVersion)
	}
	if !after.Spec.HA || after.Spec.Provider != "local" || after.Spec.Cluster != "kind-devicechain" {
		t.Errorf("the declaration's shape moved: ha=%v provider=%q cluster=%q",
			after.Spec.HA, after.Spec.Provider, after.Spec.Cluster)
	}
	if len(after.Spec.ExtraFunctionalAreas) != 1 || after.Spec.ExtraFunctionalAreas[0] != "lwm2m-ingest" {
		t.Errorf("the enabled areas moved: %v", after.Spec.ExtraFunctionalAreas)
	}
}

func TestUpgradeRebuildsAfterConcurrentDeclarationEdit(t *testing.T) {
	for _, tc := range []struct {
		name    string
		edit    func(*testing.T, *unstructured.Unstructured)
		refusal string
	}{
		{name: "carried recovery policy", edit: func(t *testing.T, obj *unstructured.Unstructured) {
			withField(t, obj, map[string]interface{}{"name": "nightly", "version": "v1"}, "spec", "recovery", "backupPolicyRef")
		}},
		{name: "unknown field", edit: func(t *testing.T, obj *unstructured.Unstructured) {
			withField(t, obj, "keep", "spec", "futureSetting")
		}, refusal: "spec.futureSetting"},
		{name: "replacement", edit: func(_ *testing.T, obj *unstructured.Unstructured) {
			obj.SetUID("replacement")
		}, refusal: "was replaced"},
		{name: "missing resourceVersion", edit: func(_ *testing.T, obj *unstructured.Unstructured) {
			obj.SetResourceVersion("")
		}, refusal: "carries no resourceVersion"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inst := atVersion(t, "localhost:5000", "v1.15.0")
			before, err := instanceToUnstructured(inst)
			if err != nil {
				t.Fatal(err)
			}
			before.SetResourceVersion("10")
			concurrent := before.DeepCopy()
			concurrent.SetResourceVersion("11")
			tc.edit(t, concurrent)
			dyn := declarationClient(before)
			firstRead := true
			dyn.PrependReactor("get", "instances", func(clienttesting.Action) (bool, runtime.Object, error) {
				if !firstRead {
					return false, nil, nil
				}
				// The edit lands just after the upgrade's first GET. The old writer
				// used a second GET's version to submit the first GET's spec.
				firstRead = false
				if err := dyn.Tracker().Update(instanceGVR, concurrent, ""); err != nil {
					t.Fatal(err)
				}
				return true, before.DeepCopy(), nil
			})
			var versions []string
			dyn.PrependReactor("update", "instances", func(a clienttesting.Action) (bool, runtime.Object, error) {
				obj := a.(clienttesting.UpdateAction).GetObject().(*unstructured.Unstructured)
				rv := obj.GetResourceVersion()
				versions = append(versions, rv)
				if rv != concurrent.GetResourceVersion() {
					return true, nil, apierrors.NewConflict(instanceGVR.GroupResource(), "prod", errors.New("stale resourceVersion"))
				}
				return false, nil, nil
			})
			st := upgradingFrom(inst, "localhost:5000", "v1.16.0")
			st.InstanceUID = string(before.GetUID())
			err = recordUpgradedVersion(t.Context(), dyn, "prod", st)
			after := readBack(t, dyn, "prod")
			if tc.refusal != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refusal) {
					t.Fatalf("want refusal containing %q, got %v", tc.refusal, err)
				}
				if !slices.Equal(versions, []string{"10"}) || after.Spec.ImageVersion != "v1.15.0" {
					t.Fatalf("unsafe retry: update versions %v, image %q", versions, after.Spec.ImageVersion)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if after.Spec.Recovery == nil || after.Spec.Recovery.BackupPolicyRef == nil ||
				after.Spec.Recovery.BackupPolicyRef.Name != "nightly" || after.Spec.ImageVersion != "v1.16.0" {
				t.Fatalf("want the concurrent recovery policy edit and the new image, got recovery %v and image %q", after.Spec.Recovery, after.Spec.ImageVersion)
			}
			if !slices.Equal(versions, []string{"10", "11"}) {
				t.Fatalf("update resourceVersions = %v, want [10 11]", versions)
			}
		})
	}
}

func TestUpgradeDeclarationRetriesOnlyConflictsAndStops(t *testing.T) {
	for _, tc := range []struct {
		name     string
		err      error
		attempts int
	}{
		{"persistent conflict", apierrors.NewConflict(instanceGVR.GroupResource(), "prod", errors.New("concurrent edit")), 4},
		{"forbidden", apierrors.NewForbidden(instanceGVR.GroupResource(), "prod", errors.New("no permission")), 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inst := atVersion(t, "localhost:5000", "v1.15.0")
			obj, err := instanceToUnstructured(inst)
			if err != nil {
				t.Fatal(err)
			}
			dyn := declarationClient(obj)
			attempts := 0
			dyn.PrependReactor("update", "instances", func(clienttesting.Action) (bool, runtime.Object, error) {
				attempts++
				return true, nil, tc.err
			})
			err = recordUpgradedVersion(t.Context(), dyn, "prod", upgradingFrom(inst, "localhost:5000", "v1.16.0"))
			if !errors.Is(err, tc.err) || attempts != tc.attempts {
				t.Fatalf("got %d attempts and error %v, want %d attempts and %v", attempts, err, tc.attempts, tc.err)
			}
		})
	}
}

// A dry run must not write. It is the whole contract of --dry-run, and this write
// happens before the operator apply — early enough that a rehearsal reaching it
// would leave the declaration claiming a version nothing ever deployed.
func TestADryRunRecordsNothing(t *testing.T) {
	obj, err := instanceToUnstructured(atVersion(t, "ghcr.io/devicechain-io", "v1.2.0"))
	if err != nil {
		t.Fatal(err)
	}
	dyn := declarationClient(obj)

	st := upgradingTo("ghcr.io/devicechain-io", "v1.3.0")
	st.DryRun = true
	if err := recordUpgradedVersion(t.Context(), dyn, "prod", st); err != nil {
		t.Fatalf("a dry run reported an error: %v", err)
	}

	if got := readBack(t, dyn, "prod").Spec.ImageVersion; got != "v1.2.0" {
		t.Errorf("a dry run moved the declaration to %q", got)
	}
}

// 🔴 A DECLARATION THAT VANISHED IS NOT AN EMPTY ONE. hydrateUpgradeState already
// refused a missing declaration, so reaching this function with none means somebody
// deleted it between the two reads. Recreating it here would resurrect an instance
// record somebody had just removed, from a spec this verb never authored.
func TestAVanishedDeclarationIsRefusedRatherThanRecreated(t *testing.T) {
	dyn := declarationClient()

	err := recordUpgradedVersion(t.Context(), dyn, "prod", upgradingTo("ghcr.io/devicechain-io", "v1.3.0"))
	if err == nil {
		t.Fatal("a missing declaration was accepted, so this upgrade would have written a new one")
	}
	if readBack(t, dyn, "prod") != nil {
		t.Error("a declaration was created for an instance that had none")
	}
}
