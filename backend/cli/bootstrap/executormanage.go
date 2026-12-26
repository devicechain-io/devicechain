// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	dcapi "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/google/uuid"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
)

// executorManageFieldManager owns spec.managedInstances, for the reason
// executorReleasesFieldManager gives: a re-enroll must leave the owner's approvals alone.
const executorManageFieldManager = "dcctl-executor-managed"

var planDigestForm = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

// ManageInstanceOptions names one instance and the adoption plan its owner approves.
type ManageInstanceOptions struct {
	Instance    string
	PlanDigest  string
	KubeContext string
	DryRun      bool
	// Confirm shows the owner what they are about to approve and returns whether they typed the
	// instance's name. Nil refuses: an approval nobody read is not one.
	Confirm func(summary string) (bool, error)
}

// ManageInstance records the owner's approval that the enrolled provider may change one instance.
// It is the instance side of the provider's management request, so it is written by whoever
// administers the cluster, through the enrollment the provider's own role cannot write.
//
// Approving an instance again under another plan, or after it was recreated, replaces its entry
// with a new approval; the same instance and plan again is a no-op.
func ManageInstance(ctx context.Context, opts ManageInstanceOptions, out io.Writer) error {
	if !planDigestForm.MatchString(opts.PlanDigest) {
		return errors.New("--plan must be the adoption plan's digest, sha256:<64 lowercase hex digits>, as the provider console shows it")
	}
	if err := ValidateInstanceName(opts.Instance); err != nil {
		return err
	}
	dyn, enrollment, managed, err := readManagedInstances(ctx, opts.KubeContext, "approve management")
	if err != nil {
		return err
	}
	instance, err := readInstanceCR(ctx, dyn, opts.Instance)
	if err != nil {
		return err
	}
	if instance == nil || instance.UID == "" {
		return fmt.Errorf("refusing to approve management: instance %q is not declared on this cluster", opts.Instance)
	}
	for _, m := range managed {
		if m.Name == opts.Instance && m.InstanceUID == string(instance.UID) && m.PlanDigest == opts.PlanDigest {
			fmt.Fprintf(out, "Instance %s is already approved under this plan (approval %s).\n", m.Name, m.ApprovalID)
			return nil
		}
	}
	owner, _, _ := unstructured.NestedString(enrollment.Object, "spec", "owner")
	summary := fmt.Sprintf("The provider %q will be able to request upgrades and area changes of instance %q (UID %s) under plan %s.\n"+
		"Each request still needs its own approval there, a release you approved, and a runner you start here.",
		owner, opts.Instance, instance.UID, opts.PlanDigest)
	if opts.DryRun {
		fmt.Fprintf(out, "[dry-run] would record this approval:\n%s\n", summary)
		return nil
	}
	if opts.Confirm == nil {
		return errors.New("refusing to approve management without a confirmation")
	}
	if ok, err := opts.Confirm(summary); err != nil {
		return err
	} else if !ok {
		return errors.New("not confirmed; nothing was approved")
	}
	entry := dcapi.ManagedInstance{Name: opts.Instance, InstanceUID: string(instance.UID), PlanDigest: opts.PlanDigest,
		ApprovalID: uuid.NewString(), ApprovedAt: metav1.NewTime(time.Now().UTC().Truncate(time.Second))}
	managed = append(slices.DeleteFunc(managed, func(m dcapi.ManagedInstance) bool { return m.Name == opts.Instance }), entry)
	if err := writeManagedInstances(ctx, dyn, enrollment, managed); err != nil {
		return fmt.Errorf("approving management of %s: %w", opts.Instance, err)
	}
	fmt.Fprintf(out, "Approved management of %s (approval %s). The provider can now turn management on for it.\n", opts.Instance, entry.ApprovalID)
	return nil
}

// UnmanageInstance withdraws the approval. The executor refuses every later request for the
// instance, and one it accepted that no runner has taken. A run in progress is not interrupted.
func UnmanageInstance(ctx context.Context, kubeContext, instance string, dryRun bool, out io.Writer) error {
	dyn, enrollment, managed, err := readManagedInstances(ctx, kubeContext, "withdraw management")
	if err != nil {
		return err
	}
	kept := slices.DeleteFunc(slices.Clone(managed), func(m dcapi.ManagedInstance) bool { return m.Name == instance })
	if len(kept) == len(managed) {
		fmt.Fprintf(out, "Instance %s is not approved for management; nothing was changed.\n", instance)
		return nil
	}
	if dryRun {
		fmt.Fprintf(out, "[dry-run] would withdraw management of %s\n", instance)
		return nil
	}
	if err := writeManagedInstances(ctx, dyn, enrollment, kept); err != nil {
		return fmt.Errorf("withdrawing management of %s: %w", instance, err)
	}
	fmt.Fprintf(out, "Withdrew management of %s. A run already in progress finishes.\n", instance)
	return nil
}

func readManagedInstances(ctx context.Context, kubeContext, doing string) (dynamic.Interface, *unstructured.Unstructured, []dcapi.ManagedInstance, error) {
	dyn, enrollment, err := readEnrolledExecutor(ctx, kubeContext, doing)
	if err != nil {
		return nil, nil, nil, err
	}
	protocol, _, err := unstructured.NestedInt64(enrollment.Object, "spec", "protocolVersion")
	if err != nil {
		return nil, nil, nil, fmt.Errorf("reading ExecutorEnrollment/cluster spec.protocolVersion: %w", err)
	}
	if protocol < int64(dcapi.ExecutorProtocolVersion) {
		return nil, nil, nil, fmt.Errorf("refusing to %s: the enrollment is at executor protocol %d; enroll this release's executor first (dcctl executor enroll)", doing, protocol)
	}
	managed, err := enrollmentManagedInstances(enrollment)
	return dyn, enrollment, managed, err
}

func enrollmentManagedInstances(enrollment *unstructured.Unstructured) ([]dcapi.ManagedInstance, error) {
	raw, _, err := unstructured.NestedSlice(enrollment.Object, "spec", "managedInstances")
	if err != nil {
		return nil, fmt.Errorf("reading ExecutorEnrollment/cluster spec.managedInstances: %w", err)
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var out []dcapi.ManagedInstance
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("reading ExecutorEnrollment/cluster spec.managedInstances: %w", err)
	}
	return out, nil
}

// writeManagedInstances writes the list and proves the cluster kept it, as AllowExecutorRelease
// does for an approved release: a definition that predates the field prunes it.
func writeManagedInstances(ctx context.Context, dyn dynamic.Interface, enrollment *unstructured.Unstructured, managed []dcapi.ManagedInstance) error {
	b, err := json.Marshal(managed)
	if err != nil {
		return err
	}
	var raw []interface{}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	unstructured.RemoveNestedField(enrollment.Object, "spec", "managedInstances")
	if len(raw) > 0 {
		if err := unstructured.SetNestedSlice(enrollment.Object, raw, "spec", "managedInstances"); err != nil {
			return err
		}
	}
	const old = "the cluster's ExecutorEnrollment definition predates managed instances; run this release's dcctl install first"
	updated, err := dyn.Resource(enrollmentGVR).Update(ctx, enrollment, metav1.UpdateOptions{
		FieldManager: executorManageFieldManager, FieldValidation: metav1.FieldValidationStrict})
	if apierrors.IsBadRequest(err) && strings.Contains(err.Error(), `unknown field "spec.managedInstances"`) {
		return fmt.Errorf("%w (%s)", err, old)
	}
	if err != nil {
		return err
	}
	stored, err := enrollmentManagedInstances(updated)
	if err != nil {
		return err
	}
	if !slices.EqualFunc(stored, managed, func(a, b dcapi.ManagedInstance) bool { return a.Name == b.Name && a.ApprovalID == b.ApprovalID }) {
		return errors.New("the cluster accepted the update but did not store it: " + old)
	}
	return nil
}
