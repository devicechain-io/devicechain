// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/devicechain-io/dcctl/operator"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/duration"
	"k8s.io/client-go/dynamic"
)

var operationGVR = schema.GroupVersionResource{Group: "core.devicechain.io", Version: "v1beta1", Resource: "instanceoperations"}
var enrollmentGVR = schema.GroupVersionResource{Group: "core.devicechain.io", Version: "v1beta1", Resource: "executorenrollments"}

// These seams let upgrade and destroy exercise their real call paths without a cluster.
var refusePendingOperationFor = CheckPendingOperation
var pendingOperationForDestroy = CheckPendingOperation

func executorResourceAbsent(err error) bool {
	return meta.IsNoMatchError(err) || apierrors.IsNotFound(err)
}

func listExecutorResource(ctx context.Context, dyn dynamic.Interface, resource schema.GroupVersionResource) ([]unstructured.Unstructured, error) {
	var objects []unstructured.Unstructured
	options := metav1.ListOptions{}
	for {
		page, err := dyn.Resource(resource).List(ctx, options)
		if err != nil {
			if options.Continue != "" {
				// Even a 404 here means a partial ledger, not an absent definition.
				return nil, fmt.Errorf("incomplete %s list: %v", resource.Resource, err)
			}
			return nil, err
		}
		objects = append(objects, page.Items...)
		if page.GetContinue() == "" {
			return objects, nil
		}
		options.Continue = page.GetContinue()
	}
}

type operationState int

const (
	operationProtected operationState = iota
	operationUnstarted
	operationTerminal
)

// Only the refusal-only protocols have verdicts and pre-execution states this
// client understands. A future protocol may reuse even a terminal phase name.
func classifyOperation(op unstructured.Unstructured) operationState {
	protocol, _, _ := unstructured.NestedInt64(op.Object, "spec", "protocolVersion")
	phase, _, err := unstructured.NestedString(op.Object, "status", "phase")
	if protocol < 1 || protocol > 2 || err != nil {
		return operationProtected
	}
	switch phase {
	case "Refused", "Succeeded", "Failed":
		return operationTerminal
	case "", "Pending":
		return operationUnstarted
	default:
		return operationProtected
	}
}

func pendingExecutorOperations(ops []unstructured.Unstructured, instance string) []unstructured.Unstructured {
	var pending []unstructured.Unstructured
	for _, op := range ops {
		target, _, _ := unstructured.NestedString(op.Object, "spec", "instance")
		if (instance == "" || target == "" || target == instance) && classifyOperation(op) != operationTerminal {
			pending = append(pending, op)
		}
	}
	sort.Slice(pending, func(i, j int) bool { return pending[i].GetName() < pending[j].GetName() })
	return pending
}

func executorOperationSummary(op unstructured.Unstructured, now time.Time) string {
	instance, _, _ := unstructured.NestedString(op.Object, "spec", "instance")
	action, _, _ := unstructured.NestedString(op.Object, "spec", "action")
	phase, _, _ := unstructured.NestedString(op.Object, "status", "phase")
	if phase == "" {
		phase = "Pending (no verdict)"
	}
	age := "unknown"
	if created := op.GetCreationTimestamp(); !created.IsZero() {
		age = duration.HumanDuration(now.Sub(created.Time))
	}
	protocol, _, _ := unstructured.NestedInt64(op.Object, "spec", "protocolVersion")
	return fmt.Sprintf("%s: instance %s, action %s, phase %s, age %s, protocol %d", op.GetName(), instance, action, phase, age, protocol)
}

const operationRecovery = "Stop new requests and wait for a verdict. For a newer protocol, use a matching dcctl. If the executor is gone, follow the fenced recovery steps in 'dcctl executor unenroll --help'."

// judgePendingOperations is deliberately independent of Kubernetes reads.
func judgePendingOperations(ops []unstructured.Unstructured, readErr error, instance, verb string, now time.Time) error {
	if readErr != nil {
		if executorResourceAbsent(readErr) {
			return nil
		}
		return fmt.Errorf("refusing %s for instance %q: cannot read InstanceOperations: %w. This is detection, not a lock; restore read access and retry", verb, instance, readErr)
	}
	pending := pendingExecutorOperations(ops, instance)
	if len(pending) == 0 {
		return nil
	}
	lines := make([]string, 0, len(pending))
	recovery := "Wait for a verdict or run dcctl executor unenroll --force to refuse unstarted requests."
	for _, op := range pending {
		if classifyOperation(op) == operationProtected {
			recovery = operationRecovery
		}
		lines = append(lines, executorOperationSummary(op, now)+"; inspect with kubectl get instanceoperation "+op.GetName()+" -o yaml")
	}
	return fmt.Errorf("refusing %s while InstanceOperations may be live:\n  %s\n%s This is detection, not a lock", verb, strings.Join(lines, "\n  "), recovery)
}

// RefuseForPendingOperation checks both records independently of enrollment.
// An empty instance selects the whole cluster for reclaim and unenrollment.
func RefuseForPendingOperation(ctx context.Context, dyn dynamic.Interface, instance, verb string) error {
	ops, err := listExecutorResource(ctx, dyn, operationGVR)
	if err := judgePendingOperations(ops, err, instance, verb, time.Now()); err != nil {
		return err
	}
	return checkStateCustody(ctx, dyn, instance)
}

func CheckPendingOperation(ctx context.Context, kubeContext, instance, verb string) error {
	dyn, _, _, err := executorClients(kubeContext)
	if err != nil {
		return fmt.Errorf("checking executor operations before %s: %w", verb, err)
	}
	return RefuseForPendingOperation(ctx, dyn, instance, verb)
}

// The future handoff writer owns this ConfigMap outside the executor namespace.
// v1 data contains version="1" and one instance.<name>="target" per transferred
// instance. Only verified handback removes an entry. This build never writes it.
const custodyRecord = "dcctl-infra-custody"

func checkStateCustody(ctx context.Context, dyn dynamic.Interface, instance string) error {
	ns, err := operator.Namespace()
	if err != nil {
		return err
	}
	maps := dyn.Resource(schema.GroupVersionResource{Version: "v1", Resource: "configmaps"})
	record, err := maps.Namespace(ns).Get(ctx, custodyRecord, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("cannot verify infrastructure state custody in %s/%s: %w", ns, custodyRecord, err)
	}
	data, _, err := unstructured.NestedStringMap(record.Object, "data")
	if err != nil || data["version"] != "1" {
		return fmt.Errorf("invalid or unknown infrastructure state custody version in %s/%s; use the dcctl that recorded custody", ns, custodyRecord)
	}
	for key, owner := range data {
		if key == "version" {
			continue
		}
		name, ok := strings.CutPrefix(key, "instance.")
		if !ok || ValidateInstanceName(name) != nil || owner != "target" {
			return fmt.Errorf("invalid infrastructure state custody in %s/%s; verify the record with the dcctl that wrote it", ns, custodyRecord)
		}
		if instance == "" || instance == name {
			return fmt.Errorf("the target owns infrastructure state for %q; use the matching dcctl to hand back the latest verified state before retrying", name)
		}
	}
	return nil
}
