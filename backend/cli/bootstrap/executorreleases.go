// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	dcapi "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dcctl/releasemanifest"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
)

// executorReleasesFieldManager is not executorFieldManager on purpose. Enrollment applies the
// ExecutorEnrollment server-side as dcctl-executor and never declares approvedReleases; were the
// approvals written under the same manager, the next `dcctl executor enroll` would own the field
// and drop it. Under their own manager, a re-enroll leaves them alone.
const executorReleasesFieldManager = "dcctl-executor-releases"

// approvedReleaseFrom binds the executor to the instance chart digest and every
// image published by the release. The fleet chart has no role in this approval.
func approvedReleaseFrom(m releasemanifest.Manifest) dcapi.ApprovedRelease {
	entry := dcapi.ApprovedRelease{Release: m.Release, ChartDigest: m.Chart().Digest}
	for _, image := range m.Images() {
		entry.Images = append(entry.Images, dcapi.ApprovedImage{Name: image.Name, Digest: image.Digest})
	}
	return entry
}

// AllowExecutorRelease approves THIS dcctl's release on the cluster's executor enrollment, by
// the digests the release manifest stamped into this binary. There is no argument naming a
// release: a dcctl knows the digests of its own release only, so approving another one is done
// with that release's dcctl. A build without a manifest refuses rather than approve by tag.
//
// An approval is append-only (the CRD refuses an edit or a removal). Approving a release that is
// already approved with the same digests is a no-op; with different digests it is refused, since
// it means this binary and the earlier approval disagree about what the release published.
func AllowExecutorRelease(ctx context.Context, kubeContext string, dryRun bool, out io.Writer) error {
	if out == nil {
		out = io.Discard
	}
	m, err := StampedReleaseManifest()
	if errors.Is(err, releasemanifest.ErrNotStamped) {
		return errors.New("refusing to approve a release: this dcctl carries no release manifest (it is not a release build), so it cannot name a release's chart and images by digest; run the dcctl of the release you are approving")
	}
	if err != nil {
		return fmt.Errorf("refusing to approve a release: %w", err)
	}
	entry := approvedReleaseFrom(m)
	dyn, enrollment, err := readEnrolledExecutor(ctx, kubeContext, "approve a release")
	if err != nil {
		return err
	}
	// An enrollment below this release's protocol is still decided by an executor that has no
	// allowlist: an approval written there would be recorded and never consulted.
	protocol, _, err := unstructured.NestedInt64(enrollment.Object, "spec", "protocolVersion")
	if err != nil {
		return fmt.Errorf("reading ExecutorEnrollment/cluster spec.protocolVersion: %w", err)
	}
	if protocol < int64(dcapi.ExecutorProtocolVersion) {
		return fmt.Errorf("refusing to approve release %s: the enrollment is at executor protocol %d, which has no release allowlist; enroll this release's executor first (dcctl executor enroll)", entry.Release, protocol)
	}
	current, err := enrollmentApprovedReleases(enrollment)
	if err != nil {
		return err
	}
	for _, approved := range current {
		if approved.Release != entry.Release {
			continue
		}
		if sameApproval(approved, entry) {
			fmt.Fprintf(out, "Release %s is already approved on this enrollment.\n", entry.Release)
			return nil
		}
		return fmt.Errorf("refusing to approve release %s: it is already approved with different digests, and an approval cannot be edited; check that this dcctl is the release's own build, or unenroll and enroll again to start over", entry.Release)
	}
	raw, err := toUnstructuredList(append(current, entry))
	if err != nil {
		return err
	}
	if err := unstructured.SetNestedSlice(enrollment.Object, raw, "spec", "approvedReleases"); err != nil {
		return err
	}
	fmt.Fprintln(out, executorPreview)
	if dryRun {
		fmt.Fprintf(out, "[dry-run] would approve release %s (chart %s, %d images)\n", entry.Release, entry.ChartDigest, len(entry.Images))
		return nil
	}
	// Update, not apply: the resourceVersion read above makes a concurrent approval a conflict
	// rather than a lost write.
	// Strict field validation: a cluster whose ExecutorEnrollment definition predates approvals
	// would otherwise prune spec.approvedReleases and accept the update without it. The read-back
	// below catches the same thing on a server that ignores the option.
	updated, err := dyn.Resource(enrollmentGVR).Update(ctx, enrollment, metav1.UpdateOptions{
		FieldManager: executorReleasesFieldManager, FieldValidation: metav1.FieldValidationStrict})
	if err != nil {
		// Only strict validation refusing the field itself points at an old definition; a
		// conflict, a permission, a bound or a rule of the current definition is reported as it is.
		if apierrors.IsBadRequest(err) && strings.Contains(err.Error(), `unknown field "spec.approvedReleases"`) {
			return fmt.Errorf("approving release %s: %w (if the cluster's ExecutorEnrollment definition predates approved releases, run this release's dcctl install first)", entry.Release, err)
		}
		return fmt.Errorf("approving release %s: %w", entry.Release, err)
	}
	stored, err := enrollmentApprovedReleases(updated)
	if err != nil {
		return err
	}
	recorded := false
	for _, approved := range stored {
		recorded = recorded || (approved.Release == entry.Release && sameApproval(approved, entry))
	}
	if !recorded {
		return fmt.Errorf("approving release %s: the cluster accepted the update but did not store the approval; its ExecutorEnrollment definition predates approved releases, so run this release's dcctl install first", entry.Release)
	}
	fmt.Fprintf(out, "Approved release %s (chart %s, %d images).\n", entry.Release, entry.ChartDigest, len(entry.Images))
	return nil
}

// readEnrolledExecutor returns the cluster's enrollment for an owner's change to it, refusing a
// cluster that has none. doing completes "refusing to ...".
func readEnrolledExecutor(ctx context.Context, kubeContext, doing string) (dynamic.Interface, *unstructured.Unstructured, error) {
	dyn, _, _, err := executorClients(kubeContext)
	if err != nil {
		return nil, nil, err
	}
	ns, err := readOwnedExecutorNamespace(ctx, dyn)
	if err != nil {
		return nil, nil, err
	}
	enrollment, err := readExecutorEnrollment(ctx, dyn)
	if err != nil {
		return nil, nil, fmt.Errorf("reading ExecutorEnrollment/cluster: %w", err)
	}
	if ns == nil || enrollment == nil {
		return nil, nil, fmt.Errorf("refusing to %s: no executor is enrolled on this cluster; run dcctl executor enroll first", doing)
	}
	return dyn, enrollment, nil
}

func enrollmentApprovedReleases(enrollment *unstructured.Unstructured) ([]dcapi.ApprovedRelease, error) {
	raw, found, err := unstructured.NestedSlice(enrollment.Object, "spec", "approvedReleases")
	if err != nil || !found {
		return nil, err
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var out []dcapi.ApprovedRelease
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("reading ExecutorEnrollment/cluster spec.approvedReleases: %w", err)
	}
	return out, nil
}

func toUnstructuredList(releases []dcapi.ApprovedRelease) ([]interface{}, error) {
	b, err := json.Marshal(releases)
	if err != nil {
		return nil, err
	}
	var out []interface{}
	return out, json.Unmarshal(b, &out)
}

// sameApproval compares two approvals of one release as the API server does: images are a map
// keyed by name, so their order is not part of the approval. A list that names an image twice
// is never the same approval as anything.
func sameApproval(a, b dcapi.ApprovedRelease) bool {
	if a.Release != b.Release || a.ChartDigest != b.ChartDigest || len(a.Images) != len(b.Images) {
		return false
	}
	digests := make(map[string]string, len(a.Images))
	for _, image := range a.Images {
		digests[image.Name] = image.Digest
	}
	if len(digests) != len(a.Images) {
		return false
	}
	seen := make(map[string]bool, len(b.Images))
	for _, image := range b.Images {
		if d, ok := digests[image.Name]; !ok || d != image.Digest || seen[image.Name] {
			return false
		}
		seen[image.Name] = true
	}
	return true
}
