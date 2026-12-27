// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"slices"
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

// An unserved version and a missing CRD both give a 404. Only a named
// NotFound from the CRD API proves a pre-executor cluster has no ledger.
func checkExecutorAPI(ctx context.Context, dyn dynamic.Interface, resource schema.GroupVersionResource, err error) error {
	if !apierrors.IsNotFound(err) && !meta.IsNoMatchError(err) {
		return err
	}
	name := resource.GroupResource().String()
	_, crdErr := dyn.Resource(instanceCRDResource).Get(ctx, name, metav1.GetOptions{})
	if isNamedObjectNotFound(crdErr, instanceCRDResource.Group, name) {
		return nil
	}
	if crdErr != nil {
		return fmt.Errorf("cannot verify absence of CRD %s: %w. Check CRD read access", name, crdErr)
	}
	return fmt.Errorf("CRD %s exists but its %s API is unavailable: %w. Check served versions and use a matching dcctl", name, resource.Version, err)
}

func readExecutorEnrollment(ctx context.Context, dyn dynamic.Interface) (*unstructured.Unstructured, error) {
	enrollment, err := dyn.Resource(enrollmentGVR).Get(ctx, "cluster", metav1.GetOptions{})
	if isNamedObjectNotFound(err, enrollmentGVR.Group, "cluster") {
		return nil, nil
	}
	if err != nil {
		return nil, checkExecutorAPI(ctx, dyn, enrollmentGVR, err)
	}
	return enrollment, nil
}

func listExecutorResource(ctx context.Context, dyn dynamic.Interface, resource schema.GroupVersionResource) ([]unstructured.Unstructured, error) {
	var objects []unstructured.Unstructured
	options := metav1.ListOptions{}
	for {
		page, err := dyn.Resource(resource).List(ctx, options)
		if err != nil {
			if options.Continue != "" {
				// Even a 404 here means a partial ledger, not an absent definition.
				return nil, fmt.Errorf("incomplete %s list: %w", resource.Resource, err)
			}
			if resource == operationGVR {
				return nil, checkExecutorAPI(ctx, dyn, resource, err)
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
	executor, stamped, stampErr := unstructured.NestedInt64(op.Object, "status", "executorProtocolVersion")
	if stampErr != nil || (stamped && (executor < 1 || executor > 2)) {
		return operationProtected
	}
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
	summary := fmt.Sprintf("%s: instance %s, action %s, phase %s, age %s, protocol %d", op.GetName(), instance, action, phase, age, protocol)
	if executor, stamped, err := unstructured.NestedInt64(op.Object, "status", "executorProtocolVersion"); err != nil {
		summary += ", invalid executor protocol"
	} else if stamped {
		summary += fmt.Sprintf(", executor protocol %d", executor)
	}
	return summary
}

const operationRecovery = "Stop new requests. For an unknown request or executor protocol, use a matching dcctl even if the phase looks terminal. Wait for active work to finish. If the executor is gone, follow the fenced recovery steps in 'dcctl executor unenroll --help'."

// judgePendingOperations is deliberately independent of Kubernetes reads.
func judgePendingOperations(ops []unstructured.Unstructured, readErr error, instance, verb string, now time.Time) error {
	if readErr != nil {
		return fmt.Errorf("refusing %s: cannot read InstanceOperations: %w. Verify API availability and read access before retrying", verb, readErr)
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

type executingOperationKey struct{}

// withExecutingOperation marks ctx as the run of one request, by its UID.
func withExecutingOperation(ctx context.Context, uid string) context.Context {
	return context.WithValue(ctx, executingOperationKey{}, uid)
}

// executingOperation is the UID of the request ctx runs, or "".
func executingOperation(ctx context.Context) string {
	uid, _ := ctx.Value(executingOperationKey{}).(string)
	return uid
}

// RefuseForPendingOperation checks both records independently of enrollment.
// An empty instance selects the whole cluster for install, reclaim and unenrollment.
func RefuseForPendingOperation(ctx context.Context, dyn dynamic.Interface, instance, verb string) error {
	ops, err := listExecutorResource(ctx, dyn, operationGVR)
	// The run of a request does not stand in its own way. Every other request still does, one for
	// the same instance included, and the match is by UID: nothing else can name itself out.
	if own := executingOperation(ctx); own != "" {
		ops = slices.DeleteFunc(ops, func(op unstructured.Unstructured) bool { return string(op.GetUID()) == own })
	}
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
	binary, _, err := unstructured.NestedStringMap(record.Object, "binaryData")
	if err != nil || len(binary) != 0 {
		return fmt.Errorf("unsupported binaryData in infrastructure state custody record %s/%s; verify the record with the dcctl that wrote it", ns, custodyRecord)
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
