// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/devicechain-io/dcctl/operator"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"
)

var instanceV1Resource = schema.GroupVersionResource{Group: instanceGVR.Group, Version: "v1", Resource: instanceGVR.Resource}

const storageRewriteAnnotation = "devicechain.io/storage-rewrite"

// RewriteInstanceStorage finishes the Instance storage move that `dcctl install` starts.
//
// There is ONE flip and ONE rewrite. `dcctl install` switches the CRD's storage version to
// v1 (refusing without a verified snapshot receipt); this rewrites every Instance stored
// before that switch through v1, proves the fresh inventory carries the rewrite, and only
// then retires v1beta1 from status.storedVersions. It does not flip storage itself: a CRD
// still storing v1beta1 is refused with the install that moves it. The checkpoint is bound
// to the cluster, the live CRD and the verified snapshot receipt, so an interrupted run
// resumes and a run against anything else is refused.
func RewriteInstanceStorage(ctx context.Context, kubeContext string) error {
	dyn, typed, err := installClients(kubeContext)
	if err != nil {
		return err
	}
	ns, err := operator.Namespace()
	if err != nil {
		return err
	}
	claim, err := AcquireClaim(ctx, typed, ns, "instance-storage", kubeContext)
	if err != nil {
		return err
	}
	defer giveBackUpgradeClaim(ctx, claim)
	return rewriteInstanceStorage(ctx, dyn, typed, ns, claim.ConfirmHeld)
}

func storageRewriteBinding(ctx context.Context, typed kubernetes.Interface, ns string,
	crd *apiextensionsv1.CustomResourceDefinition,
) (map[string]string, error) {
	clusterUID, err := ClusterUID(ctx, typed)
	if err != nil {
		return nil, err
	}
	snapshot, err := readInstanceSnapshotReceipt(ctx, typed, ns, crd)
	if err != nil {
		return nil, err
	}
	if snapshot.UID == "" || snapshot.DeletionTimestamp != nil {
		return nil, fmt.Errorf("the control-plane snapshot receipt has no live identity")
	}
	return map[string]string{
		"schema": "1", "clusterUID": clusterUID, "crdUID": string(crd.UID),
		"snapshotUID":     string(snapshot.UID),
		"snapshotRefHash": fmt.Sprintf("%x", sha256.Sum256([]byte(snapshot.Data["snapshotRef"]))),
	}, nil
}

// storageOriginFreshV1 marks a checkpoint `dcctl install` wrote for a CRD it created itself
// with v1 storage: there was never a beta object to rewrite, and so no snapshot to bind.
const storageOriginFreshV1 = "fresh-v1"

func freshV1StorageBinding(ctx context.Context, typed kubernetes.Interface,
	crd *apiextensionsv1.CustomResourceDefinition,
) (map[string]string, error) {
	clusterUID, err := ClusterUID(ctx, typed)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"schema": "1", "origin": storageOriginFreshV1, "state": "complete",
		"clusterUID": clusterUID, "crdUID": string(crd.UID), "rewriteID": "none",
	}, nil
}

// recordFreshV1Storage writes the completed checkpoint for an Instance CRD a first install
// made: v1 storage from birth and storedVersions [v1]. Anything else is left alone, so a
// CRD that ever stored v1beta1 still has to be rewritten and proven.
func recordFreshV1Storage(ctx context.Context, dyn dynamic.Interface, typed kubernetes.Interface, ns, expectUID string) error {
	crd, storage, err := readLiveInstanceCRD(ctx, dyn, false)
	if err != nil {
		return err
	}
	if expectUID != "" && string(crd.UID) != expectUID {
		return fmt.Errorf("Instance CRD %s was replaced while this install applied it (expected UID %s, found %s). Find what changed it, then rerun dcctl install", instanceCRDName, expectUID, crd.UID)
	}
	if storage != "v1" || !slices.Equal(crd.Status.StoredVersions, []string{"v1"}) {
		return nil
	}
	data, err := freshV1StorageBinding(ctx, typed, crd)
	if err != nil {
		return err
	}
	cms := typed.CoreV1().ConfigMaps(ns)
	cm, err := cms.Get(ctx, instanceStorageCheckpoint, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, err = cms.Create(ctx, &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Name: instanceStorageCheckpoint, Namespace: ns},
			Data:       data,
		}, metav1.CreateOptions{})
		return err
	}
	if err != nil {
		return err
	}
	// A checkpoint left by an earlier CRD (deleted and recreated by this install) names a
	// UID that no longer exists; it is replaced, never merged.
	if cm.Data["crdUID"] == string(crd.UID) {
		return nil
	}
	cm.Data = data
	_, err = cms.Update(ctx, cm, metav1.UpdateOptions{})
	return err
}

func checkpointMatches(cm *corev1.ConfigMap, binding map[string]string) bool {
	if cm.DeletionTimestamp != nil || cm.Data["rewriteID"] == "" {
		return false
	}
	for key, value := range binding {
		if cm.Data[key] != value {
			return false
		}
	}
	return true
}

// An absent or invalid record calls for recovery guidance. An unreadable one
// calls for checking access first. Keep the underlying API error for v2 callers.
type invalidStorageCheckpoint struct{ error }

func (e invalidStorageCheckpoint) Unwrap() error { return e.error }

func checkInstanceStorageProof(ctx context.Context, typed kubernetes.Interface, ns string,
	crd *apiextensionsv1.CustomResourceDefinition, storage string,
) (*corev1.ConfigMap, error) {
	if err := requireV1Storage(crd, storage); err != nil {
		return nil, err
	}
	cm, err := typed.CoreV1().ConfigMaps(ns).Get(ctx, instanceStorageCheckpoint, metav1.GetOptions{})
	if err != nil {
		missing := apierrors.IsNotFound(err)
		err = fmt.Errorf("Instance storage migration is incomplete: reading the rewrite checkpoint: %w. %s", err, rewriteStorageRemedy)
		if missing {
			return nil, invalidStorageCheckpoint{err}
		}
		return nil, err
	}
	if cm.Data["origin"] == storageOriginFreshV1 {
		// The installer created this CRD with v1 storage: nothing was ever stored as beta.
		fresh, err := freshV1StorageBinding(ctx, typed, crd)
		if err != nil {
			return nil, err
		}
		if !checkpointMatches(cm, fresh) {
			return nil, invalidStorageCheckpoint{fmt.Errorf("Instance storage migration is incomplete: the fresh-install storage record belongs to another cluster or CRD. %s", rewriteStorageRemedy)}
		}
		return cm, nil
	}
	// A completed rewrite is proof for its cluster and CRD alone. The snapshot receipt was the
	// rewrite's precondition, not part of what it proved: rotating or recreating the receipt
	// afterwards does not change how this CRD's objects are stored, and must not strand a
	// finished migration with no way to prove it again.
	clusterUID, err := ClusterUID(ctx, typed)
	if err != nil {
		return nil, err
	}
	binding := map[string]string{"schema": "1", "clusterUID": clusterUID, "crdUID": string(crd.UID)}
	if !checkpointMatches(cm, binding) || cm.Data["state"] != "complete" {
		return nil, invalidStorageCheckpoint{fmt.Errorf("Instance storage migration is incomplete: the rewrite checkpoint is unfinished or belongs to another cluster or CRD. %s", rewriteStorageRemedy)}
	}
	return cm, nil
}

// rewriteStorageRemedy is the next step for a cluster whose storage move is unproven. The
// rewrite runs under the dcctl that flipped storage or a later one; a CRD still storing
// v1beta1 is flipped first by a v1 install, never by a v2 one.
const rewriteStorageRemedy = "Run `dcctl instances rewrite-storage --kube-context <context>` (on a CRD still storing v1beta1, run the v1.18 `dcctl install` first), then retry"

var errStorageNotV1 = fmt.Errorf("Instance storage migration is incomplete: the CRD must store only v1 and report storedVersions [v1]. %s", rewriteStorageRemedy)

func requireV1Storage(crd *apiextensionsv1.CustomResourceDefinition, storage string) error {
	if storage != "v1" || !slices.Equal(crd.Status.StoredVersions, []string{"v1"}) {
		return errStorageNotV1
	}
	return nil
}

// storageRewriteSettle is how long v1 storage must have been in force, as this tool observed
// it, before Instances are rewritten. Every API server re-reads the CRD from its own watch,
// so a write right after the switch can still reach one that encodes v1beta1; no API reports
// per-server encoding, so a settle well past watch propagation stands in for that barrier.
var (
	storageRewriteSettle = time.Minute
	storageRewriteNow    = time.Now
	storageRewriteSleep  = func(ctx context.Context, d time.Duration) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d):
			return nil
		}
	}
)

func rewriteInstanceStorage(ctx context.Context, dyn dynamic.Interface, typed kubernetes.Interface,
	ns string, confirm func(context.Context) error,
) error {
	crd, storage, err := readLiveInstanceCRD(ctx, dyn, false)
	if err != nil {
		return err
	}
	if storage != "v1" {
		return fmt.Errorf("Instance storage still uses v1beta1. Run `dcctl install --kube-context <context>` from a v1 release (v1.16 or later; on the way to v2, the approved v1.18) first: it switches new writes to v1 after verifying the control-plane snapshot receipt. A v2 dcctl does not flip storage")
	}
	if len(crd.Status.StoredVersions) == 0 || slices.ContainsFunc(crd.Status.StoredVersions, func(v string) bool {
		return v != "v1" && v != "v1beta1"
	}) {
		return fmt.Errorf("Instance storage rewrite found unknown CRD storedVersions %v", crd.Status.StoredVersions)
	}
	mapsAPI := typed.CoreV1().ConfigMaps(ns)
	cp, err := mapsAPI.Get(ctx, instanceStorageCheckpoint, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		cp = nil
	} else if err != nil {
		return fmt.Errorf("reading the Instance storage rewrite checkpoint: %w", err)
	}
	generation := strconv.FormatInt(crd.Generation, 10)
	if !slices.Contains(crd.Status.StoredVersions, "v1beta1") {
		return finishRetiredInstanceStorage(ctx, typed, ns, crd, storage, cp, generation, confirm)
	}

	if err := requireInstanceStorageRewriteAccess(ctx, typed, ns); err != nil {
		return err
	}
	binding, err := storageRewriteBinding(ctx, typed, ns, crd)
	if err != nil {
		return err
	}
	resumable := cp != nil && checkpointMatches(cp, binding) && cp.Data["origin"] == "" &&
		(cp.Data["state"] == "rewriting" || cp.Data["state"] == "retiring")
	if !resumable {
		// No checkpoint, or one that cannot be resumed: a completed or fresh-install record
		// made obsolete by v1beta1 coming back into storedVersions (a storage marker reverted
		// and flipped again), or one bound to another CRD or snapshot. Nothing proven under it
		// carries over: a new rewrite ID invalidates every mark, and the settle starts again.
		data := maps.Clone(binding)
		data["rewriteID"], data["state"] = rand.Text(), "rewriting"
		data["v1ObservedAt"] = storageRewriteNow().UTC().Format(time.RFC3339Nano)
		data["v1ObservedGeneration"] = generation
		if err := confirm(ctx); err != nil {
			return err
		}
		if cp == nil {
			cp, err = mapsAPI.Create(ctx, &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{Name: instanceStorageCheckpoint, Namespace: ns},
				Data:       data,
			}, metav1.CreateOptions{})
		} else {
			cp.Data = data
			cp, err = mapsAPI.Update(ctx, cp, metav1.UpdateOptions{})
		}
		if err != nil {
			return fmt.Errorf("opening the Instance storage rewrite checkpoint: %w", err)
		}
	} else if cp.Data["v1ObservedGeneration"] != generation || cp.Data["state"] != "rewriting" {
		// The CRD was edited since this rewrite's settle began (its storage marker may have
		// gone back to v1beta1 and come forward again), or a retirement was cut short with
		// v1beta1 still listed: the earlier settle proves nothing about the CRD as it is now.
		if err := confirm(ctx); err != nil {
			return err
		}
		cp.Data["state"] = "rewriting"
		cp.Data["v1ObservedAt"] = storageRewriteNow().UTC().Format(time.RFC3339Nano)
		cp.Data["v1ObservedGeneration"] = generation
		if cp, err = mapsAPI.Update(ctx, cp, metav1.UpdateOptions{}); err != nil {
			return fmt.Errorf("restarting the Instance storage rewrite settle: %w", err)
		}
	}
	observed, err := time.Parse(time.RFC3339Nano, cp.Data["v1ObservedAt"])
	if err != nil {
		return fmt.Errorf("Instance storage rewrite checkpoint has no valid v1ObservedAt. Inspect the checkpoint before retrying")
	}
	settled := observed.Add(storageRewriteSettle)
	if wait := settled.Sub(storageRewriteNow()); wait > 0 {
		if err := storageRewriteSleep(ctx, wait); err != nil {
			return err
		}
	}
	live, storage, err := readLiveInstanceCRD(ctx, dyn, false)
	if err != nil {
		return err
	}
	if live.UID != crd.UID || live.Generation != crd.Generation || storage != "v1" {
		return fmt.Errorf("Instance CRD changed before the v1 storage rewrite. Rerun `dcctl instances rewrite-storage`; it waits the settle again")
	}

	// A paginated list taken after the settle covers everything that could still be stored
	// as beta: creations and concurrent updates from here on are encoded as v1. The mark
	// carries the CRD generation, so a CRD spec edit between attempts (which could have put
	// an already marked object back on beta) invalidates the progress made under it.
	rewriteID := fmt.Sprintf("%s/%d", cp.Data["rewriteID"], live.Generation)
	api := dyn.Resource(instanceV1Resource)
	if err := eachStorageInstance(ctx, api, func(item *unstructured.Unstructured) error {
		return rewriteStorageInstance(ctx, api, item, rewriteID, confirm)
	}); err != nil {
		return err
	}
	// The proof is a FRESH inventory, not the walk's own bookkeeping: every Instance either
	// carries this rewrite's mark or was created after the settle, when only v1 was written.
	if err := eachStorageInstance(ctx, api, func(item *unstructured.Unstructured) error {
		if item.GetAnnotations()[storageRewriteAnnotation] == rewriteID || item.GetCreationTimestamp().After(settled) {
			return nil
		}
		return fmt.Errorf("Instance %q was not rewritten through v1; rerun `dcctl instances rewrite-storage`", item.GetName())
	}); err != nil {
		return err
	}

	current, storage, err := readLiveInstanceCRD(ctx, dyn, false)
	if err != nil {
		return err
	}
	if current.UID != live.UID || current.Generation != live.Generation || storage != "v1" {
		return fmt.Errorf("Instance CRD changed during the v1 storage rewrite. Rerun `dcctl instances rewrite-storage`")
	}
	finalBinding, err := storageRewriteBinding(ctx, typed, ns, current)
	if err != nil {
		return err
	}
	if !maps.Equal(binding, finalBinding) {
		return fmt.Errorf("the cluster or verified snapshot changed during the Instance storage rewrite")
	}
	// Recorded BEFORE the status patch, so a run that dies after the patch (or loses its
	// response) can be finished by a rerun instead of reading as a hand-cleared history.
	if err := confirm(ctx); err != nil {
		return err
	}
	cp.Data["state"] = "retiring"
	if cp, err = mapsAPI.Update(ctx, cp, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("recording the Instance storage retirement: %w", err)
	}
	if err := patchStorageCRD(ctx, dyn, current, "status", "storedVersions", []string{"v1"}, confirm); err != nil {
		return fmt.Errorf("retiring v1beta1 from Instance storedVersions: %w", err)
	}
	return completeInstanceStorageCheckpoint(ctx, typed, ns, cp, confirm)
}

// finishRetiredInstanceStorage handles a CRD whose storedVersions is already [v1]: proven
// complete, a retirement this command recorded and was cut short after its status patch,
// or a history nothing here can account for.
func finishRetiredInstanceStorage(ctx context.Context, typed kubernetes.Interface, ns string,
	crd *apiextensionsv1.CustomResourceDefinition, storage string, cp *corev1.ConfigMap, generation string,
	confirm func(context.Context) error,
) error {
	switch {
	case cp != nil && cp.Data["state"] == "complete":
		_, err := checkInstanceStorageProof(ctx, typed, ns, crd, storage)
		return err
	case cp != nil && cp.Data["state"] == "retiring" && cp.Data["origin"] == "":
		binding, err := storageRewriteBinding(ctx, typed, ns, crd)
		if err != nil {
			return err
		}
		if !checkpointMatches(cp, binding) || cp.Data["v1ObservedGeneration"] != generation {
			return fmt.Errorf("Instance storedVersions is [v1], but the retirement recorded in the rewrite checkpoint belongs to another CRD, snapshot or CRD generation. Restore v1beta1 to the CRD's status.storedVersions and rerun `dcctl instances rewrite-storage`")
		}
		return completeInstanceStorageCheckpoint(ctx, typed, ns, cp, confirm)
	default:
		// storedVersions already says [v1], but no completed rewrite, recorded retirement or
		// fresh-install record stands behind it: it was cleared by hand, and nothing here can
		// prove what it hid.
		return fmt.Errorf("Instance storedVersions is [v1] without a completed rewrite record. Restore v1beta1 to the CRD's status.storedVersions and rerun `dcctl instances rewrite-storage`")
	}
}

func completeInstanceStorageCheckpoint(ctx context.Context, typed kubernetes.Interface, ns string,
	cp *corev1.ConfigMap, confirm func(context.Context) error,
) error {
	if err := confirm(ctx); err != nil {
		return err
	}
	cp.Data["state"] = "complete"
	if _, err := typed.CoreV1().ConfigMaps(ns).Update(ctx, cp, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("completing the Instance storage rewrite checkpoint: %w. Rerun `dcctl instances rewrite-storage` to finish it", err)
	}
	return nil
}

func patchStorageCRD(ctx context.Context, dyn dynamic.Interface, crd *apiextensionsv1.CustomResourceDefinition,
	field, key string, value any, confirm func(context.Context) error,
) error {
	if crd.ResourceVersion == "" {
		return fmt.Errorf("Instance CRD has no resourceVersion for a conditional write")
	}
	body, err := json.Marshal(map[string]any{
		"metadata": map[string]string{"resourceVersion": crd.ResourceVersion},
		field:      map[string]any{key: value},
	})
	if err != nil {
		return err
	}
	if err := confirm(ctx); err != nil {
		return err
	}
	var subresources []string
	if field == "status" {
		subresources = []string{"status"}
	}
	_, err = dyn.Resource(instanceCRDResource).Patch(ctx, instanceCRDName, types.MergePatchType, body, metav1.PatchOptions{}, subresources...)
	return err
}

func eachStorageInstance(ctx context.Context, api dynamic.ResourceInterface, visit func(*unstructured.Unstructured) error) error {
	opts := metav1.ListOptions{Limit: 500}
	for {
		page, err := api.List(ctx, opts)
		if err != nil {
			return fmt.Errorf("listing cluster-wide Instances: %w", err)
		}
		for i := range page.Items {
			if err := visit(&page.Items[i]); err != nil {
				return err
			}
		}
		opts.Continue = page.GetContinue()
		if opts.Continue == "" {
			return nil
		}
	}
}

func rewriteStorageInstance(ctx context.Context, api dynamic.ResourceInterface, listed *unstructured.Unstructured,
	rewriteID string, confirm func(context.Context) error,
) error {
	if listed.GetUID() == "" {
		return fmt.Errorf("Instance %q has no UID for the storage rewrite", listed.GetName())
	}
	err := retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		obj, err := api.Get(ctx, listed.GetName(), metav1.GetOptions{})
		if isInstanceNotFound(err, listed.GetName()) || (err == nil && obj.GetUID() != listed.GetUID()) {
			return nil // The listed object is gone. Any replacement was created after the flip.
		}
		if err != nil {
			return err
		}
		annotations := obj.GetAnnotations()
		if annotations[storageRewriteAnnotation] == rewriteID {
			return nil
		}
		if annotations == nil {
			annotations = map[string]string{}
		}
		// A real metadata change forces storage encoding even when spec and status
		// already look identical through both API endpoints.
		annotations[storageRewriteAnnotation] = rewriteID
		obj.SetAnnotations(annotations)
		if obj.GetResourceVersion() == "" {
			return fmt.Errorf("Instance has no resourceVersion for a conditional rewrite")
		}
		if err := confirm(ctx); err != nil {
			return err
		}
		_, err = api.Update(ctx, obj, metav1.UpdateOptions{})
		if isInstanceNotFound(err, listed.GetName()) {
			return nil
		}
		return err
	})
	if err != nil {
		return fmt.Errorf("rewriting Instance %q through v1: %w", listed.GetName(), err)
	}
	return nil
}

// requireInstanceStorageRewriteAccess confirms, before the first write, every permission
// the rewrite uses beyond the cluster lock: rewriting each Instance through v1, keeping its
// checkpoint (and reading the snapshot receipt) in the operator namespace, and retiring
// v1beta1 from the CRD's status. A run refused halfway would leave a checkpoint behind it
// for nothing; refusing up front names the missing verb instead.
func requireInstanceStorageRewriteAccess(ctx context.Context, typed kubernetes.Interface, ns string) error {
	for _, verb := range []string{"list", "get", "update"} {
		if err := requireInstanceStorageAccess(ctx, typed, authorizationv1.ResourceAttributes{
			Verb: verb, Group: instanceGVR.Group, Version: "v1", Resource: instanceGVR.Resource,
		}, "instances.core.devicechain.io (v1) across the cluster"); err != nil {
			return err
		}
	}
	if err := requireInstanceStorageAccess(ctx, typed, authorizationv1.ResourceAttributes{
		Verb: "get", Version: "v1", Resource: "configmaps", Namespace: ns, Name: instanceSnapshotReceipt,
	}, "the snapshot receipt ConfigMap "+ns+"/"+instanceSnapshotReceipt); err != nil {
		return err
	}
	for _, verb := range []string{"get", "create", "update"} {
		checkpoint := authorizationv1.ResourceAttributes{Verb: verb, Version: "v1", Resource: "configmaps", Namespace: ns}
		// Kubernetes authorizes a create before there is a resource name.
		if verb != "create" {
			checkpoint.Name = instanceStorageCheckpoint
		}
		if err := requireInstanceStorageAccess(ctx, typed, checkpoint, "the checkpoint ConfigMap "+ns+"/"+instanceStorageCheckpoint); err != nil {
			return err
		}
	}
	return requireInstanceStorageAccess(ctx, typed, authorizationv1.ResourceAttributes{
		Verb: "patch", Group: apiextensionsv1.GroupName, Version: "v1",
		Resource: "customresourcedefinitions", Subresource: "status", Name: instanceCRDName,
	}, "the CRD "+instanceCRDName+"/status")
}

func requireInstanceStorageAccess(ctx context.Context, typed kubernetes.Interface, resource authorizationv1.ResourceAttributes, target string) error {
	review, err := typed.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, &authorizationv1.SelfSubjectAccessReview{
		Spec: authorizationv1.SelfSubjectAccessReviewSpec{ResourceAttributes: &resource},
	}, metav1.CreateOptions{})
	if err != nil {
		return fmt.Errorf("Instance storage rewrite: cannot verify permission to %s %s: %w. Enable SelfSubjectAccessReview for your identity and retry", resource.Verb, target, err)
	}
	if !review.Status.Allowed || review.Status.Denied || review.Status.EvaluationError != "" {
		return fmt.Errorf("Instance storage rewrite: permission to %s %s is unconfirmed. Check RBAC for your identity and retry", resource.Verb, target)
	}
	return nil
}
