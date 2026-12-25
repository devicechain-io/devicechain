// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"io"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/util/retry"
)

func prepareExecutorUnenroll(ctx context.Context, dyn dynamic.Interface, force bool) error {
	_, err := closeExecutorOperations(ctx, dyn, force)
	return err
}

func closeExecutorOperations(ctx context.Context, dyn dynamic.Interface, force bool) (int, error) {
	if err := checkStateCustody(ctx, dyn, ""); err != nil {
		return 0, err
	}
	operations, err := listExecutorResource(ctx, dyn, operationGVR)
	if err != nil {
		return 0, fmt.Errorf("refusing executor unenrollment: cannot read InstanceOperations: %w", err)
	}
	pending := pendingExecutorOperations(operations, "")
	for _, op := range pending {
		if !force || classifyOperation(op) != operationUnstarted {
			return 0, judgePendingOperations(pending, nil, "", "executor unenrollment", time.Now())
		}
	}
	closed := 0
	for _, op := range pending {
		changed, err := refuseOperationOnUnenroll(ctx, dyn, op.GetName())
		if err != nil {
			return closed, err
		}
		if changed {
			closed++
		}
	}
	return closed, nil
}

// Forced unenrollment is the one non-executor writer of operation status. An
// administrator closes outstanding requests before removing the writer that
// could decide them. UpdateStatus carries resourceVersion; on a conflict, reread
// and preserve any terminal verdict the executor has already written.
func refuseOperationOnUnenroll(ctx context.Context, dyn dynamic.Interface, name string) (bool, error) {
	changed := false
	err := retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		op, err := dyn.Resource(operationGVR).Get(ctx, name, metav1.GetOptions{})
		if isNamedObjectNotFound(err, operationGVR.Group, name) {
			return nil
		}
		if err != nil {
			return err
		}
		switch classifyOperation(*op) {
		case operationTerminal:
			return nil
		case operationProtected:
			return fmt.Errorf("operation may be running or use an unknown protocol. %s", operationRecovery)
		}
		now := time.Now().UTC().Format(time.RFC3339)
		status := map[string]interface{}{
			"phase": "Refused", "reason": "Unenrolled",
			"message":            "A provider administrator forcibly unenrolled the executor; submit a new request after enrollment.",
			"observedGeneration": op.GetGeneration(),
			"decidedAt":          now,
			"conditions": []interface{}{map[string]interface{}{
				"type": "Decided", "status": "True", "reason": "Unenrolled",
				"message":            "A provider administrator forcibly unenrolled the executor.",
				"observedGeneration": op.GetGeneration(), "lastTransitionTime": now,
			}},
		}
		// An input digest the executor recorded stays: the definition refuses a status that
		// drops it.
		if digest, ok, _ := unstructured.NestedString(op.Object, "status", "inputDigest"); ok && digest != "" {
			status["inputDigest"] = digest
		}
		if err := unstructured.SetNestedMap(op.Object, status, "status"); err != nil {
			return err
		}
		_, err = dyn.Resource(operationGVR).UpdateStatus(ctx, op, metav1.UpdateOptions{})
		changed = err == nil
		return err
	})
	if err != nil {
		return false, fmt.Errorf("marking InstanceOperation/%s Refused/Unenrolled before removing executor: %w", name, err)
	}
	return changed, nil
}

func UnenrollExecutor(ctx context.Context, kubeContext string, force bool, out io.Writer) error {
	if out == nil {
		out = io.Discard
	}
	dyn, _, typed, err := executorClients(kubeContext)
	if err != nil {
		return err
	}
	ns, err := readOwnedExecutorNamespace(ctx, dyn)
	if err != nil {
		return err
	}
	enrollment, err := readExecutorEnrollment(ctx, dyn)
	if err != nil {
		return fmt.Errorf("refusing executor unenrollment: cannot read ExecutorEnrollment/cluster: %w", err)
	}
	if ns != nil && ns.GetUID() == "" {
		return fmt.Errorf("refusing executor unenrollment: Namespace/%s has no UID; no resources were changed", executorNamespace)
	}
	closed, err := closeExecutorOperations(ctx, dyn, force)
	if err != nil {
		return err
	}
	if ns == nil && enrollment == nil {
		if force {
			fmt.Fprintf(out, "Executor not enrolled; marked %d non-terminal InstanceOperations Refused/Unenrolled. No resources were deleted.\n", closed)
		} else {
			fmt.Fprintln(out, "Executor not enrolled; no resources were changed.")
		}
		return nil
	}
	// Don't remove the executor over a request dispatched during the status writes.
	if err := RefuseForPendingOperation(ctx, dyn, "", "executor unenrollment"); err != nil {
		return err
	}
	if force {
		fmt.Fprintf(out, "Marked %d non-terminal InstanceOperations Refused/Unenrolled.\n", closed)
	}
	targets := []struct {
		resource        schema.GroupVersionResource
		namespace, name string
	}{
		{enrollmentGVR, "", "cluster"},
		{schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}, executorNamespace, executorName},
		{schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterrolebindings"}, "", executorName},
		{schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "rolebindings"}, executorNamespace, executorName},
		{schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterroles"}, "", executorName},
		{schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "roles"}, executorNamespace, executorName},
		{schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterroles"}, "", "dc-executor-requester"},
		{schema.GroupVersionResource{Version: "v1", Resource: "namespaces"}, "", executorNamespace},
	}
	for _, target := range targets {
		options := metav1.DeleteOptions{}
		if target.resource == executorNamespaceGVR {
			if ns == nil {
				continue
			}
			uid := ns.GetUID()
			options.Preconditions = &metav1.Preconditions{UID: &uid}
		}
		var resource dynamic.ResourceInterface = dyn.Resource(target.resource)
		if target.namespace != "" {
			resource = dyn.Resource(target.resource).Namespace(target.namespace)
		}
		if target.resource.Group == "rbac.authorization.k8s.io" && target.namespace == "" {
			object, err := resource.Get(ctx, target.name, metav1.GetOptions{})
			if apierrors.IsNotFound(err) {
				continue
			}
			if err != nil {
				return fmt.Errorf("executor removal stopped reading %s/%s: %w; earlier deletions have already completed", target.resource.Resource, target.name, err)
			}
			if object.GetLabels()[executorManagedByLabel] != executorFieldManager {
				fmt.Fprintf(out, "skipped %s/%s: missing %s=%s ownership label\n", object.GetKind(), target.name, executorManagedByLabel, executorFieldManager)
				continue
			}
			uid := object.GetUID()
			if uid == "" {
				fmt.Fprintf(out, "skipped %s/%s: object has no UID\n", object.GetKind(), target.name)
				continue
			}
			options.Preconditions = &metav1.Preconditions{UID: &uid}
		}
		err := resource.Delete(ctx, target.name, options)
		if target.resource == enrollmentGVR && err != nil && !isNamedObjectNotFound(err, enrollmentGVR.Group, target.name) {
			if err := checkExecutorAPI(ctx, dyn, enrollmentGVR, err); err != nil {
				return fmt.Errorf("executor removal stopped deleting ExecutorEnrollment/cluster: %w", err)
			}
		} else if err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("executor removal stopped deleting %s/%s/%s: %w; earlier deletions have already completed", target.resource.Resource, target.namespace, target.name, err)
		}
		fmt.Fprintf(out, "removed %s/%s/%s\n", target.resource.Resource, target.namespace, target.name)
	}
	err = wait.PollUntilContextTimeout(ctx, time.Second, 5*time.Minute, true, func(ctx context.Context) (bool, error) {
		_, err := typed.CoreV1().Namespaces().Get(ctx, executorNamespace, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return true, nil
		}
		return false, err
	})
	if err != nil {
		return fmt.Errorf("waiting for executor namespace %s to disappear: %w", executorNamespace, err)
	}
	fmt.Fprintln(out, "Executor unenrolled; its namespace is gone. InstanceOperation history and resource definitions remain.")
	return nil
}
