// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"

	dcapi "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dcctl/releasemanifest"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// executorReleasesFieldManager is not executorFieldManager on purpose. Enrollment applies the
// ExecutorEnrollment server-side as dcctl-executor and never declares approvedReleases; were the
// approvals written under the same manager, the next `dcctl executor enroll` would own the field
// and drop it. Under their own manager, a re-enroll leaves them alone.
const executorReleasesFieldManager = "dcctl-executor-releases"

// approvedReleaseFrom is the enrollment entry for a release manifest: the release, its chart's
// digest and every image it published, by digest.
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
	dyn, _, _, err := executorClients(kubeContext)
	if err != nil {
		return err
	}
	ns, err := readOwnedExecutorNamespace(ctx, dyn)
	if err != nil {
		return err
	}
	enrollment, err := dyn.Resource(enrollmentGVR).Get(ctx, "cluster", metav1.GetOptions{})
	if ns == nil || apierrors.IsNotFound(err) || executorResourceAbsent(err) {
		return errors.New("refusing to approve a release: no executor is enrolled on this cluster; run dcctl executor enroll first")
	}
	if err != nil {
		return fmt.Errorf("reading ExecutorEnrollment/cluster: %w", err)
	}
	current, err := enrollmentApprovedReleases(enrollment)
	if err != nil {
		return err
	}
	for _, approved := range current {
		if approved.Release != entry.Release {
			continue
		}
		if reflect.DeepEqual(approved, entry) {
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
	if _, err := dyn.Resource(enrollmentGVR).Update(ctx, enrollment, metav1.UpdateOptions{FieldManager: executorReleasesFieldManager}); err != nil {
		return fmt.Errorf("approving release %s: %w", entry.Release, err)
	}
	fmt.Fprintf(out, "Approved release %s (chart %s, %d images).\n", entry.Release, entry.ChartDigest, len(entry.Images))
	return nil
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
