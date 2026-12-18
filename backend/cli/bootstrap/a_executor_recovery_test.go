// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dcctl/operator"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	kubefake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func TestPendingRecoveryNamesEachRequestWithoutOfferingUnsafeOverrides(t *testing.T) {
	a := executorTestOperation("request-a", "prod", "Pending")
	b := executorTestOperation("request-b", "prod", "Running")
	dyn := executorTestDynamic(&a, &b)
	err := RefuseForPendingOperation(t.Context(), dyn, "prod", "an upgrade")
	if err == nil || strings.Contains(err.Error(), "delete") || strings.Contains(err.Error(), "--force") || !strings.Contains(err.Error(), "unenroll --help") {
		t.Fatalf("unsafe recovery guidance: %v", err)
	}
	for _, name := range []string{"request-a", "request-b"} {
		if !strings.Contains(err.Error(), "kubectl get instanceoperation "+name) {
			t.Errorf("no recovery command for %s: %v", name, err)
		}
	}
}

func TestForceUnenrollWithoutEnrollmentClosesOnlyPending(t *testing.T) {
	var objects []runtime.Object
	for _, phase := range []string{"", "Pending", "Refused", "Succeeded", "Failed"} {
		op := executorTestOperation("request-"+strings.ToLower(phase)+"x", "prod", phase)
		objects = append(objects, &op)
	}
	canary := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "ClusterRole",
		"metadata": map[string]interface{}{"name": executorName, "uid": "canary"},
	}}
	objects = append(objects, canary)
	dyn := executorTestDynamic(objects...)
	stubExecutorClients(t, dyn, kubefake.NewSimpleClientset(), nil)
	var out bytes.Buffer
	if err := UnenrollExecutor(t.Context(), "", true, &out); err != nil {
		t.Fatal(err)
	}
	for i, original := range objects[:5] {
		op := original.(*unstructured.Unstructured)
		got, err := dyn.Resource(operationGVR).Get(t.Context(), op.GetName(), metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		phase, _, _ := unstructured.NestedString(got.Object, "status", "phase")
		reason, _, _ := unstructured.NestedString(got.Object, "status", "reason")
		if i < 2 {
			if phase != "Refused" || reason != "Unenrolled" {
				t.Errorf("unclosed request %s: %s/%s", op.GetName(), phase, reason)
			}
			conditions, _, _ := unstructured.NestedSlice(got.Object, "status", "conditions")
			if len(conditions) != 1 {
				t.Fatalf("missing forced decision condition: %+v", got.Object)
			}
			condition := conditions[0].(map[string]interface{})
			if condition["type"] != "Decided" || condition["status"] != "True" || condition["reason"] != "Unenrolled" {
				t.Errorf("forced condition: %+v", condition)
			}
		} else if classifyOperation(*got) != operationTerminal || reason != "" {
			t.Errorf("terminal verdict changed: %+v", got.Object)
		}
	}
	if !strings.Contains(out.String(), "2 non-terminal InstanceOperations") {
		t.Errorf("missing closed-request count: %s", out.String())
	}
	for _, action := range dyn.Actions() {
		if action.GetVerb() == "delete" || (action.GetVerb() == "update" && (action.GetResource() != operationGVR || action.GetSubresource() != "status")) {
			t.Errorf("unrelated mutation while not enrolled: %v", action)
		}
	}
}

func TestForceProtectsLiveWork(t *testing.T) {
	for _, tc := range []struct {
		phase    string
		protocol int64
	}{
		{"Running", 2}, {"Unknown", 2}, {"Pending", 3}, {"Running", 3}, {"Succeeded", 3}, {"Pending", 0},
	} {
		for _, enrolled := range []bool{false, true} {
			op := executorTestOperation("protected", "prod", tc.phase)
			_ = unstructured.SetNestedField(op.Object, tc.protocol, "spec", "protocolVersion")
			objects := []runtime.Object{&op}
			if enrolled {
				objects = append(objects, ownedExecutorNamespace(), executorReadyEnrollment())
			}
			dyn := executorTestDynamic(objects...)
			stubExecutorClients(t, dyn, kubefake.NewSimpleClientset(), nil)
			err := UnenrollExecutor(t.Context(), "", true, &bytes.Buffer{})
			if err == nil || !strings.Contains(err.Error(), "unenroll --help") {
				t.Fatalf("protocol %d %s enrolled=%t: %v", tc.protocol, tc.phase, enrolled, err)
			}
			for _, a := range dyn.Actions() {
				if a.GetVerb() != "get" && a.GetVerb() != "list" {
					t.Fatalf("modified a protected operation or executor: %v", a)
				}
			}
		}
	}
}

func TestExecutorProtocolOnOlderRequest(t *testing.T) {
	for _, phase := range []string{"", "Pending", "Refused", "Succeeded", "Failed"} {
		for _, version := range []any{int64(3), int64(0), "2"} {
			op := executorTestOperation("old-request", "prod", phase)
			require.NoError(t, unstructured.SetNestedField(op.Object, version, "status", "executorProtocolVersion"))
			dyn := executorTestDynamic(&op)
			err := RefuseForPendingOperation(t.Context(), dyn, "prod", "an upgrade")
			require.ErrorContains(t, err, "matching dcctl")
			require.ErrorContains(t, err, "executor protocol")
			require.NotContains(t, err.Error(), "--force")
			require.Error(t, prepareExecutorUnenroll(t.Context(), dyn, true))
			require.Zero(t, countUpdates(dyn))
		}
	}
	op := executorTestOperation("old-request", "prod", "Succeeded")
	require.NoError(t, unstructured.SetNestedField(op.Object, int64(1), "spec", "protocolVersion"))
	require.NoError(t, unstructured.SetNestedField(op.Object, int64(2), "status", "executorProtocolVersion"))
	require.Equal(t, operationTerminal, classifyOperation(op))
}

func TestExecutorUnavailableAPI(t *testing.T) {
	for _, resource := range []schema.GroupVersionResource{operationGVR, enrollmentGVR} {
		for _, scenario := range []string{"v1 only", "forbidden", "ambiguous 404"} {
			t.Run(resource.Resource+"/"+scenario, func(t *testing.T) {
				dyn := executorTestDynamic(ownedExecutorNamespace())
				stubExecutorClients(t, dyn, kubefake.NewSimpleClientset(), nil)
				dyn.PrependReactor("*", resource.Resource, func(k8stesting.Action) (bool, runtime.Object, error) {
					return true, nil, apierrors.NewNotFound(resource.GroupResource(), "")
				})
				name := resource.GroupResource().String()
				dyn.PrependReactor("get", "customresourcedefinitions", func(a k8stesting.Action) (bool, runtime.Object, error) {
					require.Equal(t, name, a.(k8stesting.GetAction).GetName())
					switch scenario {
					case "forbidden":
						return true, nil, errors.New("forbidden")
					case "ambiguous 404":
						return true, nil, apierrors.NewNotFound(instanceCRDResource.GroupResource(), "")
					}
					return true, &unstructured.Unstructured{Object: map[string]any{
						"metadata": map[string]any{"name": name},
						"spec":     map[string]any{"versions": []any{map[string]any{"name": "v1", "served": true}}},
					}}, nil
				})
				if resource == operationGVR {
					require.ErrorContains(t, RefuseForPendingOperation(t.Context(), dyn, "prod", "a destroy"), name)
				}
				require.ErrorContains(t, UnenrollExecutor(t.Context(), "", true, &bytes.Buffer{}), name)
				require.ErrorContains(t, ExecutorStatus(t.Context(), "", &bytes.Buffer{}), name)
				assertV2EntryReadOnly(t, dyn.Actions())
			})
		}
	}
}

func TestExecutorUnservedAfterInitialRead(t *testing.T) {
	t.Run("operation reread", func(t *testing.T) {
		op := executorTestOperation("pending", "prod", "Pending")
		dyn := executorTestDynamic(&op)
		dyn.PrependReactor("get", "instanceoperations", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewNotFound(operationGVR.GroupResource(), "")
		})
		require.Error(t, prepareExecutorUnenroll(t.Context(), dyn, true))
		assertV2EntryReadOnly(t, dyn.Actions())
	})
	t.Run("second page", func(t *testing.T) {
		dyn := executorTestDynamic()
		first := true
		dyn.PrependReactor("list", "instanceoperations", func(k8stesting.Action) (bool, runtime.Object, error) {
			if first {
				first = false
				page := &unstructured.UnstructuredList{}
				page.SetContinue("more")
				return true, page, nil
			}
			return true, nil, apierrors.NewNotFound(operationGVR.GroupResource(), "")
		})
		require.ErrorContains(t, RefuseForPendingOperation(t.Context(), dyn, "", "an install"), "incomplete")
	})
}

func TestForceRechecksAfterConflict(t *testing.T) {
	op := executorTestOperation("request", "prod", "Pending")
	dyn := executorTestDynamic(&op)
	writes := 0
	dyn.PrependReactor("update", "instanceoperations", func(k8stesting.Action) (bool, runtime.Object, error) {
		writes++
		if writes > 1 {
			return false, nil, nil
		}
		replacement := executorTestOperation("request", "prod", "Running")
		_ = unstructured.SetNestedField(replacement.Object, int64(3), "spec", "protocolVersion")
		replacement.SetResourceVersion("8")
		if err := dyn.Tracker().Update(operationGVR, &replacement, ""); err != nil {
			t.Fatal(err)
		}
		return true, nil, apierrors.NewConflict(operationGVR.GroupResource(), "request", errors.New("replaced"))
	})
	if err := prepareExecutorUnenroll(t.Context(), dyn, true); err == nil || writes != 1 {
		t.Fatalf("force retried over a running future operation: writes=%d err=%v", writes, err)
	}
}

func TestExecutorStateCustody(t *testing.T) {
	ns, err := operator.Namespace()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		version, owner, instance string
		refuse                   bool
	}{
		{"1", "target", "prod", true}, {"1", "target", "", true},
		{"1", "target", "other", false}, {"2", "target", "other", true},
		{"", "target", "other", true}, {"1", "unknown", "other", true},
	} {
		record := &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "v1", "kind": "ConfigMap",
			"metadata": map[string]interface{}{"name": "dcctl-infra-custody", "namespace": ns},
			"data":     map[string]interface{}{"version": tc.version, "instance.prod": tc.owner},
		}}
		dyn := executorTestDynamic(record)
		err := RefuseForPendingOperation(t.Context(), dyn, tc.instance, "an upgrade")
		if (err != nil) != tc.refuse {
			t.Fatalf("%+v: %v", tc, err)
		}
		if _, err := closeExecutorOperations(t.Context(), dyn, true); err == nil {
			t.Fatal("force ignored custody")
		}
	}
	dyn := executorTestDynamic()
	dyn.PrependReactor("get", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("forbidden")
	})
	if RefuseForPendingOperation(t.Context(), dyn, "prod", "a destroy") == nil {
		t.Fatal("unreadable custody passed")
	}
}

func TestExecutorCustodyBinaryData(t *testing.T) {
	ns, err := operator.Namespace()
	require.NoError(t, err)
	for _, binary := range []any{map[string]any{"instance.prod": "dGFyZ2V0"}, "invalid", map[string]any{}} {
		record := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "v1", "kind": "ConfigMap",
			"metadata":   map[string]any{"name": custodyRecord, "namespace": ns},
			"data":       map[string]any{"version": "1"},
			"binaryData": binary,
		}}
		dyn := executorTestDynamic(record)
		err := RefuseForPendingOperation(t.Context(), dyn, "prod", "an upgrade")
		if data, ok := binary.(map[string]any); ok && len(data) == 0 {
			require.NoError(t, err)
			continue
		}
		require.ErrorContains(t, err, "binaryData")
		require.Error(t, prepareExecutorUnenroll(t.Context(), dyn, true))
	}
}

func TestNoExecutorOrOperations(t *testing.T) {
	dyn := executorTestDynamic()
	stubExecutorClients(t, dyn, kubefake.NewSimpleClientset(), nil)
	for _, verb := range []string{"bootstrap", "upgrade", "enable-area", "disable-area", "destroy", "release", "reclaim"} {
		if err := CheckPendingOperation(t.Context(), "", "prod", verb); err != nil {
			t.Fatalf("%s: %v", verb, err)
		}
	}
	for _, force := range []bool{false, true} {
		var out bytes.Buffer
		if err := UnenrollExecutor(t.Context(), "", force, &out); err != nil || !strings.Contains(out.String(), "not enrolled") {
			t.Fatalf("force=%t: %v %s", force, err, out.String())
		}
	}
	for _, a := range dyn.Actions() {
		if a.GetVerb() != "get" && a.GetVerb() != "list" {
			t.Fatalf("unexpected mutation: %v", a)
		}
	}
}

func TestManualReleaseAndReclaimRecheckLiveWork(t *testing.T) {
	inst := declaredInstance(t, "prod", nil)
	inst.SetResourceVersion("1")
	dyn := executorTestDynamic(inst)
	cs := kubefake.NewClientset(heldLease(testClaimNS, "old", "other", time.Now(), "100"))
	sleep, _ := reclaimWindow(func() {
		op := executorTestOperation("late", "prod", "Running")
		if err := dyn.Tracker().Create(operationGVR, &op, ""); err != nil {
			t.Fatal(err)
		}
	})
	if c, err := reclaim(t.Context(), cs, dyn, testClaimNS, testKubeContext, confirmedLease(t, cs), sleep); c != nil || err == nil || !strings.Contains(err.Error(), "late") {
		t.Fatalf("operation appeared during reclaim: %v", err)
	}
	if released, err := releaseInstanceDeclaration(t.Context(), dyn, "prod"); released || err == nil || !strings.Contains(err.Error(), "late") {
		t.Fatalf("release over running operation: %v", err)
	}
	for _, a := range append(dyn.Actions(), cs.Actions()...) {
		if a.GetVerb() != "get" && a.GetVerb() != "list" {
			t.Fatalf("unexpected write: %v", a)
		}
	}
}

func TestUnenrollClusterRBACOwnershipAndUID(t *testing.T) {
	for _, scenario := range []string{"owned", "unlabelled", "foreign", "missing UID", "replacement", "read error"} {
		t.Run(scenario, func(t *testing.T) {
			objects := []runtime.Object{ownedExecutorNamespace()}
			for _, target := range []struct{ kind, name string }{{"ClusterRole", executorName}, {"ClusterRole", "dc-executor-requester"}, {"ClusterRoleBinding", executorName}} {
				obj := &unstructured.Unstructured{Object: map[string]interface{}{
					"apiVersion": "rbac.authorization.k8s.io/v1", "kind": target.kind,
					"metadata": map[string]interface{}{"name": target.name, "uid": "original-" + target.name, "labels": map[string]interface{}{executorManagedByLabel: executorFieldManager}},
				}}
				if scenario == "unlabelled" {
					obj.SetLabels(nil)
				}
				if scenario == "foreign" {
					obj.SetLabels(map[string]string{executorManagedByLabel: "someone-else"})
				}
				if scenario == "missing UID" {
					obj.SetUID("")
				}
				objects = append(objects, obj)
			}
			dyn := executorTestDynamic(objects...)
			stubExecutorClients(t, dyn, kubefake.NewSimpleClientset(), nil)
			if scenario == "replacement" {
				dyn.PrependReactor("delete", "clusterrolebindings", func(a k8stesting.Action) (bool, runtime.Object, error) {
					options := a.(k8stesting.DeleteAction).GetDeleteOptions()
					if options.Preconditions == nil || options.Preconditions.UID == nil || *options.Preconditions.UID != "original-"+executorName {
						t.Error("replacement deletion lost original UID")
					}
					return true, nil, apierrors.NewConflict(schema.GroupResource{Group: "rbac.authorization.k8s.io", Resource: "clusterrolebindings"}, executorName, errors.New("UID changed"))
				})
			}
			if scenario == "read error" {
				dyn.PrependReactor("get", "clusterrolebindings", func(k8stesting.Action) (bool, runtime.Object, error) { return true, nil, errors.New("forbidden") })
			}
			var out bytes.Buffer
			err := UnenrollExecutor(t.Context(), "", true, &out)
			if (err != nil) != (scenario == "replacement" || scenario == "read error") {
				t.Fatalf("%s: %v", scenario, err)
			}
			deleted := 0
			for _, action := range dyn.Actions() {
				if action.GetVerb() != "delete" || (action.GetResource().Resource != "clusterroles" && action.GetResource().Resource != "clusterrolebindings") {
					continue
				}
				deleted++
				if scenario != "owned" && scenario != "replacement" {
					t.Errorf("unsafe RBAC deletion: %v", action)
				}
				options := action.(k8stesting.DeleteAction).GetDeleteOptions()
				name := action.(k8stesting.DeleteAction).GetName()
				if options.Preconditions == nil || options.Preconditions.UID == nil || string(*options.Preconditions.UID) != "original-"+name {
					t.Errorf("RBAC deletion lost UID: %+v", options)
				}
			}
			if scenario == "owned" && deleted != 3 {
				t.Errorf("deleted %d RBAC objects, want 3", deleted)
			}
			if scenario == "unlabelled" || scenario == "foreign" || scenario == "missing UID" {
				for _, target := range objects[1:] {
					obj := target.(*unstructured.Unstructured)
					if !strings.Contains(out.String(), "skipped "+obj.GetKind()+"/"+obj.GetName()) {
						t.Errorf("missing skipped-object report: %s", out.String())
					}
				}
			}
		})
	}
}

func TestUnenrolledWithoutForceLeavesPendingAlone(t *testing.T) {
	op := executorTestOperation("pending", "prod", "Pending")
	dyn := executorTestDynamic(&op)
	stubExecutorClients(t, dyn, kubefake.NewSimpleClientset(), nil)
	if err := UnenrollExecutor(t.Context(), "", false, &bytes.Buffer{}); err == nil {
		t.Fatal("missing enrollment hid pending operation")
	}
	for _, action := range dyn.Actions() {
		if action.GetVerb() != "get" && action.GetVerb() != "list" {
			t.Errorf("unenrolled without force performed %s", action.GetVerb())
		}
	}
}

func TestUnenrolledForceReadAndWriteErrors(t *testing.T) {
	for _, verb := range []string{"list", "update", "absent definition"} {
		t.Run(verb, func(t *testing.T) {
			op := executorTestOperation("pending", "prod", "Pending")
			dyn := executorTestDynamic(&op)
			if verb == "absent definition" {
				dyn.PrependReactor("list", "instanceoperations", func(k8stesting.Action) (bool, runtime.Object, error) {
					return true, nil, apierrors.NewNotFound(operationGVR.GroupResource(), "")
				})
			} else {
				dyn.PrependReactor(verb, "instanceoperations", func(k8stesting.Action) (bool, runtime.Object, error) { return true, nil, errors.New("forbidden") })
			}
			stubExecutorClients(t, dyn, kubefake.NewSimpleClientset(), nil)
			var out bytes.Buffer
			err := UnenrollExecutor(t.Context(), "", true, &out)
			if (err != nil) != (verb != "absent definition") {
				t.Fatalf("%s: %v", verb, err)
			}
			if verb == "absent definition" && !strings.Contains(out.String(), "0 non-terminal InstanceOperations") {
				t.Error(out.String())
			}
			for _, action := range dyn.Actions() {
				if action.GetVerb() == "delete" {
					t.Error("deleted after a closure error or absent definition")
				}
			}
		})
	}
}

func TestUnenrolledForceCountsConcurrentTerminalAsUnchanged(t *testing.T) {
	op := executorTestOperation("pending", "prod", "Pending")
	dyn := executorTestDynamic(&op)
	dyn.PrependReactor("update", "instanceoperations", func(k8stesting.Action) (bool, runtime.Object, error) {
		terminal := op.DeepCopy()
		_ = unstructured.SetNestedField(terminal.Object, "Succeeded", "status", "phase")
		terminal.SetResourceVersion("8")
		if err := dyn.Tracker().Update(operationGVR, terminal, ""); err != nil {
			t.Fatal(err)
		}
		return true, nil, apierrors.NewConflict(operationGVR.GroupResource(), op.GetName(), errors.New("concurrent verdict"))
	})
	stubExecutorClients(t, dyn, kubefake.NewSimpleClientset(), nil)
	var out bytes.Buffer
	if err := UnenrollExecutor(t.Context(), "", true, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "0 non-terminal InstanceOperations") {
		t.Errorf("counted another writer's verdict: %s", out.String())
	}
}

// Forced unenrollment closes a request that recorded its input digest without dropping it: the
// definition refuses a status that loses the digest, so the close would otherwise fail.
func TestForceUnenrollKeepsARecordedInputDigest(t *testing.T) {
	digest := "sha256:" + strings.Repeat("e", 64)
	with := executorTestOperation("request-with", "prod", "Pending")
	_ = unstructured.SetNestedField(with.Object, digest, "status", "inputDigest")
	without := executorTestOperation("request-without", "prod", "Pending")
	dyn := executorTestDynamic(&with, &without)
	for name, want := range map[string]string{"request-with": digest, "request-without": ""} {
		if _, err := refuseOperationOnUnenroll(t.Context(), dyn, name); err != nil {
			t.Fatal(err)
		}
		got, err := dyn.Resource(operationGVR).Get(t.Context(), name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		reason, _, _ := unstructured.NestedString(got.Object, "status", "reason")
		kept, found, _ := unstructured.NestedString(got.Object, "status", "inputDigest")
		if reason != "Unenrolled" || kept != want || found != (want != "") {
			t.Errorf("%s: reason %q, inputDigest %q (present %v)", name, reason, kept, found)
		}
	}
}
