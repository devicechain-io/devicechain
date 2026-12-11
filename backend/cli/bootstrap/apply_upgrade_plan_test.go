// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"errors"
	"strings"
	"testing"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	clienttesting "k8s.io/client-go/testing"
)

func TestUpgradeDeclarationRequiresAPlan(t *testing.T) {
	before := atVersion(t, "localhost:5000", "v1.15.0")
	dyn := declaring(t, before)

	err := recordUpgradedVersion(t.Context(), dyn, "prod", upgradingTo("localhost:5000", "v1.16.0"))
	after := readBack(t, dyn, "prod")
	if err == nil || after.Spec.ImageVersion != before.Spec.ImageVersion {
		t.Fatalf("write without a plan: error %v, recorded image %s", err, after.Spec.ImageVersion)
	}
}

func TestUpgradeRefusesChangedPlanInputs(t *testing.T) {
	for _, tc := range []struct {
		name string
		plan func(*dcv1beta1.Instance, *UpgradeOptions)
		edit func(*dcv1beta1.InstanceSpec)
	}{
		{
			name: "image tag skips a minor",
			edit: func(spec *dcv1beta1.InstanceSpec) {
				spec.ImageVersion = "v1.16.0"
			},
		},
		{
			name: "image registry",
			edit: func(spec *dcv1beta1.InstanceSpec) {
				spec.ImageRegistry = "registry.example/dc"
			},
		},
		{
			name: "profile",
			edit: func(spec *dcv1beta1.InstanceSpec) {
				spec.Profile = "telemetry"
			},
		},
		{
			name: "plain upgrade",
			edit: func(spec *dcv1beta1.InstanceSpec) {
				spec.ExtraFunctionalAreas = []string{"lwm2m-ingest"}
			},
		},
		{
			name: "enable area",
			plan: func(_ *dcv1beta1.Instance, opts *UpgradeOptions) {
				opts.EnableAreas = []string{"sparkplug-ingest"}
			},
			edit: func(spec *dcv1beta1.InstanceSpec) {
				spec.ExtraFunctionalAreas = []string{"lwm2m-ingest"}
			},
		},
		{
			name: "disable area",
			plan: func(inst *dcv1beta1.Instance, opts *UpgradeOptions) {
				inst.Spec.ExtraFunctionalAreas = []string{"automation"}
				opts.DisableArea = "automation"
			},
			edit: func(spec *dcv1beta1.InstanceSpec) {
				spec.ExtraFunctionalAreas = append(spec.ExtraFunctionalAreas, "lwm2m-ingest")
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, timing := range []string{"before write read", "after update conflict"} {
				t.Run(timing, func(t *testing.T) {
					inst := atVersion(t, "localhost:5000", "v1.15.0")
					inst.SetResourceVersion("10")
					opts := UpgradeOptions{Options: Options{Instance: "prod"}}
					if timing == "after update conflict" {
						// Force an Update even when the image and areas match the declaration.
						opts.BrokerMaxConnections = BrokerMaxConnectionsFromFlag(true, 500)
					}
					if tc.plan != nil {
						tc.plan(inst, &opts)
					}
					st := upgradingTo("", "")
					if err := applyUpgradeDeclaration(st, inst, opts); err != nil {
						t.Fatal(err)
					}
					if err := checkSkippedMinor("v1.14.0", st.ImageVersion, false); err != nil {
						t.Fatalf("the original plan must pass the skipped-minor check: %v", err)
					}
					edited := inst.DeepCopy()
					edited.SetResourceVersion("11")
					tc.edit(&edited.Spec)
					obj, err := instanceToUnstructured(edited)
					if err != nil {
						t.Fatal(err)
					}

					dyn := declaring(t, edited)
					var wantAttempts, attempts int
					if timing == "after update conflict" {
						dyn = declaring(t, inst)
						wantAttempts = 1
					}
					dyn.PrependReactor("update", "instances", func(clienttesting.Action) (bool, runtime.Object, error) {
						attempts++
						if timing == "after update conflict" && attempts == 1 {
							if err := dyn.Tracker().Update(instanceGVR, obj, ""); err != nil {
								t.Fatal(err)
							}
							return true, nil, apierrors.NewConflict(instanceGVR.GroupResource(), "prod", errors.New("stale resourceVersion"))
						}
						return false, nil, nil
					})

					err = recordUpgradedVersion(t.Context(), dyn, "prod", st)
					after := readBack(t, dyn, "prod")
					if err == nil || !strings.Contains(strings.ToLower(err.Error()), "re-run") {
						vals := helmValues(st)
						t.Fatalf("want a refusal to re-plan, got %v. Helm image %v, profile %v, areas %v. Declaration image %s:%s, profile %s, extras %v",
							err, vals["image"], vals["profile"], vals["enabledFunctionalAreas"],
							after.Spec.ImageRegistry, after.Spec.ImageVersion, after.Spec.Profile, after.Spec.ExtraFunctionalAreas)
					}
					if attempts != wantAttempts || after.Annotations[dcv1beta1.AnnotationPhase] != dcv1beta1.PhaseReady || after.Spec.BrokerMaxConnections != 0 {
						t.Fatalf("upgrade wrote after the edit: %d update attempts (want %d), phase %q, connections %d",
							attempts, wantAttempts, after.Annotations[dcv1beta1.AnnotationPhase], after.Spec.BrokerMaxConnections)
					}
				})
			}
		})
	}
}

func TestExplicitUpgradeVersionStillRejectsSourceDrift(t *testing.T) {
	for _, tc := range []struct {
		name     string
		attempts int
	}{
		{"before write read", 0},
		{"after update conflict", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inst := atVersion(t, "localhost:5000", "v1.15.0")
			inst.SetResourceVersion("10")
			opts := UpgradeOptions{Options: Options{Instance: "prod", ImageVersion: "v1.16.0"}}
			st := upgradingTo("", "")
			if err := applyUpgradeDeclaration(st, inst, opts); err != nil {
				t.Fatal(err)
			}
			if st.ImageVersion != opts.ImageVersion {
				t.Fatalf("planned target %q, want %q", st.ImageVersion, opts.ImageVersion)
			}
			if err := checkSkippedMinor(inst.Spec.ImageVersion, st.ImageVersion, false); err != nil {
				t.Fatalf("the original plan must pass the skipped-minor check: %v", err)
			}

			concurrent := inst.DeepCopy()
			concurrent.Spec.ImageVersion = "v1.17.0"
			concurrent.SetResourceVersion("11")
			obj, err := instanceToUnstructured(concurrent)
			if err != nil {
				t.Fatal(err)
			}
			dyn := declaring(t, concurrent)
			if tc.attempts == 1 {
				dyn = declaring(t, inst)
			}
			attempts := 0
			dyn.PrependReactor("update", "instances", func(clienttesting.Action) (bool, runtime.Object, error) {
				attempts++
				if tc.attempts == 1 && attempts == 1 {
					if err := dyn.Tracker().Update(instanceGVR, obj, ""); err != nil {
						t.Fatal(err)
					}
					return true, nil, apierrors.NewConflict(instanceGVR.GroupResource(), "prod", errors.New("stale resourceVersion"))
				}
				return false, nil, nil
			})

			err = recordUpgradedVersion(t.Context(), dyn, "prod", st)
			after := readBack(t, dyn, "prod")
			if err == nil || !strings.Contains(err.Error(), "Re-run to plan from the new declaration") ||
				attempts != tc.attempts || after.Spec.ImageVersion != concurrent.Spec.ImageVersion {
				t.Fatalf("error %v, %d updates, image %q; want a replan error, %d updates, and image %q",
					err, attempts, after.Spec.ImageVersion, tc.attempts, concurrent.Spec.ImageVersion)
			}
		})
	}
}
