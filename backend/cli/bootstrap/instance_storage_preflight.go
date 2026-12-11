// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"slices"
	"strings"

	authorizationv1 "k8s.io/api/authorization/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

const (
	instanceCRDName           = "instances.core.devicechain.io"
	instanceSnapshotReceipt   = "dc-instance-storage-snapshot"
	instanceStorageCheckpoint = "dc-instance-storage-checkpoint"
)

// readInstanceStorageCRD checks the API server's own CRD. The operator stamp
// describes the rendered definitions and cannot detect live drift.
func readInstanceStorageCRD(ctx context.Context, dyn dynamic.Interface, newInstall bool) (*apiextensionsv1.CustomResourceDefinition, error) {
	crds := dyn.Resource(apiextensionsv1.SchemeGroupVersion.WithResource("customresourcedefinitions"))
	live, err := crds.Get(ctx, instanceCRDName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) && newInstall {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("Instance storage preflight: read CRD %s: %w. Check the kube-context and CRD read access; if missing, recover the installed CRD before retrying", instanceCRDName, err)
	}
	var crd apiextensionsv1.CustomResourceDefinition
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(live.Object, &crd); err != nil {
		return nil, fmt.Errorf("Instance storage preflight: decode CRD %s: %w. Inspect and repair the live CRD before retrying", instanceCRDName, err)
	}

	established := false
	for _, condition := range crd.Status.Conditions {
		if condition.Type == apiextensionsv1.Established && condition.Status == apiextensionsv1.ConditionTrue {
			established = true
		}
	}
	if !established || crd.DeletionTimestamp != nil || crd.UID == "" {
		return nil, fmt.Errorf("Instance storage preflight: CRD %s must be established and outside deletion. Check its status and restore the installed CRD if needed", instanceCRDName)
	}
	if crd.Spec.Conversion != nil && crd.Spec.Conversion.Strategy != apiextensionsv1.NoneConverter {
		return nil, fmt.Errorf("Instance storage preflight: CRD %s must use None conversion. Restore the installed operator's Instance CRD before retrying", instanceCRDName)
	}
	var servesV1, servesBeta bool
	var storageVersions []string
	for _, version := range crd.Spec.Versions {
		switch version.Name {
		case "v1":
			servesV1 = version.Served
		case "v1beta1":
			servesBeta = version.Served
		}
		if version.Storage {
			storageVersions = append(storageVersions, version.Name)
		}
	}
	if !servesV1 || !servesBeta || len(crd.Spec.Versions) != 2 {
		return nil, fmt.Errorf("Instance storage preflight: CRD %s must serve both v1 and v1beta1 and declare only those versions. Recover the dual-served CRD before retrying", instanceCRDName)
	}
	if len(storageVersions) != 1 {
		return nil, fmt.Errorf("Instance storage preflight: CRD %s must have exactly one storage version. Check the installed release and use its matching dcctl; leave storage markers intact", instanceCRDName)
	}
	stored := crd.Status.StoredVersions
	if storageVersions[0] == "v1beta1" {
		if !slices.Equal(stored, []string{"v1beta1"}) {
			return nil, fmt.Errorf("Instance storage preflight: CRD %s with v1beta1 storage must report v1beta1 as its sole stored version. Check the cluster's storage migration history; leave storedVersions intact", instanceCRDName)
		}
	} else if !slices.Equal(stored, []string{"v1"}) &&
		!(len(stored) == 2 && slices.Contains(stored, "v1beta1") && slices.Contains(stored, "v1")) {
		return nil, fmt.Errorf("Instance storage preflight: CRD %s with v1 storage must report v1 with optional v1beta1 in storedVersions. Check the cluster's storage migration history; leave storedVersions intact", instanceCRDName)
	}
	return &crd, nil
}

// preflightInstanceStorage refuses an install or upgrade whose live Instance CRD or
// installer permissions could not carry the storage migration. An install that
// will flip an existing CRD also needs a recovery receipt for that CRD's UID.
func preflightInstanceStorage(ctx context.Context, dyn dynamic.Interface, typed kubernetes.Interface, operatorNS string, newInstall, appliesCRD bool) error {
	crd, err := readInstanceStorageCRD(ctx, dyn, newInstall)
	if err != nil || crd == nil {
		return err
	}
	if appliesCRD && slices.Equal(crd.Status.StoredVersions, []string{"v1beta1"}) {
		if err := checkInstanceSnapshotReceipt(ctx, typed, operatorNS, crd); err != nil {
			return err
		}
	}

	for _, verb := range []string{"list", "get", "update"} {
		if err := requireInstanceStorageAccess(ctx, typed, authorizationv1.ResourceAttributes{
			Verb: verb, Group: instanceGVR.Group, Version: "v1", Resource: instanceGVR.Resource,
		}, "instances.core.devicechain.io (v1) across the cluster"); err != nil {
			return err
		}
	}
	// The later sweep will write its checkpoint in the operator namespace.
	for _, verb := range []string{"get", "create", "update"} {
		checkpoint := authorizationv1.ResourceAttributes{
			Verb: verb, Version: "v1", Resource: "configmaps", Namespace: operatorNS,
		}
		// Kubernetes authorizes a create before there is a resource name.
		if verb != "create" {
			checkpoint.Name = instanceStorageCheckpoint
		}
		if err := requireInstanceStorageAccess(ctx, typed, checkpoint, "the checkpoint ConfigMap "+operatorNS+"/"+instanceStorageCheckpoint); err != nil {
			return err
		}
	}
	return requireInstanceStorageAccess(ctx, typed, authorizationv1.ResourceAttributes{
		Verb: "patch", Group: apiextensionsv1.GroupName, Version: "v1",
		Resource: "customresourcedefinitions", Subresource: "status", Name: instanceCRDName,
	}, "the CRD "+instanceCRDName+"/status")
}

// checkInstanceSnapshotReceipt reads the snapshot owner's record of a verified restore,
// kept in the operator namespace. Kubernetes exposes no portable API for verifying the
// snapshot artifact itself.
func checkInstanceSnapshotReceipt(ctx context.Context, typed kubernetes.Interface, operatorNS string,
	crd *apiextensionsv1.CustomResourceDefinition) error {
	snapshot, err := typed.CoreV1().ConfigMaps(operatorNS).Get(ctx, instanceSnapshotReceipt, metav1.GetOptions{})
	remedy := fmt.Sprintf("have the snapshot owner verify recovery from an off-cluster Kubernetes control-plane snapshot, then record its snapshotRef, crdUID and restoreVerified=true in ConfigMap %s/%s", operatorNS, instanceSnapshotReceipt)
	if err != nil {
		return fmt.Errorf("Instance storage preflight: cannot read the control-plane snapshot receipt: %w. Check ConfigMap read access and %s", err, remedy)
	}
	if snapshot.Data["crdUID"] != string(crd.UID) || strings.TrimSpace(snapshot.Data["snapshotRef"]) == "" || snapshot.Data["restoreVerified"] != "true" {
		return fmt.Errorf("Instance storage preflight: no verified control-plane snapshot receipt for the live Instance CRD UID %s; %s", crd.UID, remedy)
	}
	return nil
}

func requireInstanceStorageAccess(ctx context.Context, typed kubernetes.Interface, resource authorizationv1.ResourceAttributes, target string) error {
	review, err := typed.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, &authorizationv1.SelfSubjectAccessReview{
		Spec: authorizationv1.SelfSubjectAccessReviewSpec{ResourceAttributes: &resource},
	}, metav1.CreateOptions{})
	if err != nil {
		return fmt.Errorf("Instance storage preflight: cannot verify permission to %s %s: %w. Enable SelfSubjectAccessReview for the installer identity and retry", resource.Verb, target, err)
	}
	if !review.Status.Allowed || review.Status.Denied || review.Status.EvaluationError != "" {
		return fmt.Errorf("Instance storage preflight: installer permission to %s %s is unconfirmed. Check RBAC for the installer identity and retry", resource.Verb, target)
	}
	return nil
}
