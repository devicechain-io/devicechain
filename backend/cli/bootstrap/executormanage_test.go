// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"
)

const managedPlan = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func managedTestInstance(uid string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]interface{}{"apiVersion": "core.devicechain.io/v1", "kind": "Instance",
		"metadata": map[string]interface{}{"name": "prod", "uid": uid}, "spec": map[string]interface{}{}}}
}

func managing(confirmed bool) ManageInstanceOptions {
	return ManageInstanceOptions{Instance: "prod", PlanDigest: managedPlan, Confirm: func(summary string) (bool, error) {
		return confirmed && strings.Contains(summary, `"ops"`) && strings.Contains(summary, managedPlan) && strings.Contains(summary, "uid-1"), nil
	}}
}

func TestManageInstanceRecordsOneApproval(t *testing.T) {
	dyn := executorTestDynamic(executorNamespaceObject(true), executorEnrollmentObject(), managedTestInstance("uid-1"))
	useExecutorDynamic(t, dyn)
	read := func() []string {
		enrollment, err := readExecutorEnrollment(t.Context(), dyn)
		if err != nil {
			t.Fatal(err)
		}
		managed, err := enrollmentManagedInstances(enrollment)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, m := range managed {
			if m.Name != "prod" || m.InstanceUID != "uid-1" || m.ApprovedAt.IsZero() {
				t.Fatalf("entry %+v", m)
			}
			ids = append(ids, m.ApprovalID)
		}
		return ids
	}
	var out bytes.Buffer
	if err := ManageInstance(t.Context(), managing(false), &out); err == nil || len(read()) != 0 {
		t.Fatalf("unconfirmed approval: %v", err)
	}
	if err := ManageInstance(t.Context(), managing(true), &out); err != nil {
		t.Fatal(err)
	}
	first := read()
	if len(first) != 1 {
		t.Fatalf("approvals %v", first)
	}
	// The same instance and plan again changes nothing, and asks nothing.
	if err := ManageInstance(t.Context(), managing(false), &out); err != nil || read()[0] != first[0] {
		t.Fatalf("repeat: %v %v", read(), err)
	}
	// Another plan is another approval, in place of the first.
	other := managing(true)
	other.PlanDigest = "sha256:" + strings.Repeat("b", 64)
	other.Confirm = func(string) (bool, error) { return true, nil }
	if err := ManageInstance(t.Context(), other, &out); err != nil {
		t.Fatal(err)
	}
	if second := read(); len(second) != 1 || second[0] == first[0] {
		t.Fatalf("approvals after another plan: %v", second)
	}
	if err := UnmanageInstance(t.Context(), "", "prod", false, &out); err != nil || len(read()) != 0 {
		t.Fatalf("withdrawal: %v", err)
	}
	if err := UnmanageInstance(t.Context(), "", "prod", false, &out); err != nil {
		t.Fatalf("second withdrawal: %v", err)
	}
}

func TestManageInstanceRefusals(t *testing.T) {
	yes := managing(true)
	yes.Confirm = func(string) (bool, error) { return true, nil }
	badPlan := yes
	badPlan.PlanDigest = "sha256:abc"
	silent := yes
	silent.Confirm = nil
	for _, tc := range []struct {
		name    string
		opts    ManageInstanceOptions
		objects []runtime.Object
		want    string
	}{
		{"no enrollment", yes, []runtime.Object{managedTestInstance("uid-1")}, "no executor is enrolled"},
		{"no instance", yes, []runtime.Object{executorNamespaceObject(true), executorEnrollmentObject()}, "not declared"},
		{"protocol 1", yes, []runtime.Object{executorNamespaceObject(true), protocolOneEnrollment(), managedTestInstance("uid-1")}, "protocol 1"},
		{"malformed plan", badPlan, []runtime.Object{executorNamespaceObject(true), executorEnrollmentObject(), managedTestInstance("uid-1")}, "--plan"},
		{"nobody to confirm", silent, []runtime.Object{executorNamespaceObject(true), executorEnrollmentObject(), managedTestInstance("uid-1")}, "confirmation"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dyn := executorTestDynamic(tc.objects...)
			useExecutorDynamic(t, dyn)
			err := ManageInstance(t.Context(), tc.opts, &bytes.Buffer{})
			if err == nil || !strings.Contains(err.Error(), tc.want) || countUpdates(dyn) != 0 {
				t.Fatalf("err = %v, updates %d", err, countUpdates(dyn))
			}
		})
	}
}

// A definition from before this field accepts the write and drops it; that is not an approval.
func TestManageInstanceNoticesAPrunedApproval(t *testing.T) {
	dyn := executorTestDynamic(executorNamespaceObject(true), executorEnrollmentObject(), managedTestInstance("uid-1"))
	useExecutorDynamic(t, dyn)
	dyn.PrependReactor("update", "executorenrollments", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, executorEnrollmentObject(), nil
	})
	err := ManageInstance(t.Context(), managing(true), &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "dcctl install") {
		t.Fatalf("err = %v", err)
	}
}
