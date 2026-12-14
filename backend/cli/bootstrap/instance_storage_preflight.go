// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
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
	crd, storage, err := readLiveInstanceCRD(ctx, dyn, newInstall)
	if err != nil || crd == nil {
		return crd, err
	}
	stored := crd.Status.StoredVersions
	if storage == "v1beta1" {
		// [v1beta1] is a cluster that never flipped. [v1beta1, v1] is one whose storage marker
		// was put back after a flip (an older manifest applied over it): the next install flips
		// it forward again, behind the same receipt, and keeps both history entries.
		if !slices.Equal(stored, []string{"v1beta1"}) &&
			!(len(stored) == 2 && slices.Contains(stored, "v1beta1") && slices.Contains(stored, "v1")) {
			return nil, fmt.Errorf("Instance storage preflight: CRD %s with v1beta1 storage must report v1beta1, optionally with v1, in storedVersions. Check the cluster's storage migration history; leave storedVersions intact", instanceCRDName)
		}
	} else if !slices.Equal(stored, []string{"v1"}) &&
		!(len(stored) == 2 && slices.Contains(stored, "v1beta1") && slices.Contains(stored, "v1")) {
		return nil, fmt.Errorf("Instance storage preflight: CRD %s with v1 storage must report v1 with optional v1beta1 in storedVersions. Check the cluster's storage migration history; leave storedVersions intact", instanceCRDName)
	}
	return crd, nil
}

var instanceCRDResource = apiextensionsv1.SchemeGroupVersion.WithResource("customresourcedefinitions")

func readLiveInstanceCRD(ctx context.Context, dyn dynamic.Interface, newInstall bool) (*apiextensionsv1.CustomResourceDefinition, string, error) {
	crds := dyn.Resource(instanceCRDResource)
	live, err := crds.Get(ctx, instanceCRDName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) && newInstall {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", fmt.Errorf("Instance storage preflight: read CRD %s: %w. Check the kube-context and CRD read access; if missing, recover the installed CRD before retrying", instanceCRDName, err)
	}
	var crd apiextensionsv1.CustomResourceDefinition
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(live.Object, &crd); err != nil {
		return nil, "", fmt.Errorf("Instance storage preflight: decode CRD %s: %w. Inspect and repair the live CRD before retrying", instanceCRDName, err)
	}

	established := false
	for _, condition := range crd.Status.Conditions {
		if condition.Type == apiextensionsv1.Established && condition.Status == apiextensionsv1.ConditionTrue {
			established = true
		}
	}
	if !established || crd.DeletionTimestamp != nil || crd.UID == "" {
		return nil, "", fmt.Errorf("Instance storage preflight: CRD %s must be established and outside deletion. Check its status and restore the installed CRD if needed", instanceCRDName)
	}
	if crd.Spec.Conversion != nil && crd.Spec.Conversion.Strategy != apiextensionsv1.NoneConverter {
		return nil, "", fmt.Errorf("Instance storage preflight: CRD %s must use None conversion. Restore the installed operator's Instance CRD before retrying", instanceCRDName)
	}
	var servesV1, servesBeta bool
	var storage string
	for _, version := range crd.Spec.Versions {
		switch version.Name {
		case "v1":
			servesV1 = version.Served
		case "v1beta1":
			servesBeta = version.Served
		}
		if version.Storage {
			if storage != "" || (version.Name != "v1" && version.Name != "v1beta1") {
				return nil, "", fmt.Errorf("Instance storage preflight: CRD %s must have exactly one storage version, v1 or v1beta1. Check the installed release and use its matching dcctl; leave storage markers intact", instanceCRDName)
			}
			storage = version.Name
		}
	}
	if !servesV1 || !servesBeta || len(crd.Spec.Versions) != 2 {
		return nil, "", fmt.Errorf("Instance storage preflight: CRD %s must serve both v1 and v1beta1 and declare only those versions. Recover the dual-served CRD before retrying", instanceCRDName)
	}
	if storage == "" {
		return nil, "", fmt.Errorf("Instance storage preflight: CRD %s must have exactly one storage version, v1 or v1beta1. Check the installed release and use its matching dcctl; leave storage markers intact", instanceCRDName)
	}
	return &crd, storage, nil
}

// preflightInstanceStorage refuses an install or upgrade whose live Instance CRD could
// not carry the storage migration. An install that will flip a CRD still storing v1beta1
// also needs a recovery receipt for that CRD's UID.
//
// It asks for no write permission. An upgrade writes no checkpoint and no CRD status, and an
// install's CRD apply is its own proof of access: demanding, up front, the permissions only
// the later storage rewrite uses refused upgrades by accounts that could do everything the
// upgrade itself does.
func preflightInstanceStorage(ctx context.Context, dyn dynamic.Interface, typed kubernetes.Interface, operatorNS string, newInstall, appliesCRD bool) error {
	_, err := preflightInstanceStorageCRD(ctx, dyn, typed, operatorNS, newInstall, appliesCRD)
	return err
}

// preflightInstanceStorageCRD is preflightInstanceStorage returning the CRD it judged (nil
// when a first install found none), so the install can hold its recheck to the same object.
func preflightInstanceStorageCRD(ctx context.Context, dyn dynamic.Interface, typed kubernetes.Interface, operatorNS string, newInstall, appliesCRD bool) (*apiextensionsv1.CustomResourceDefinition, error) {
	crd, err := readInstanceStorageCRD(ctx, dyn, newInstall)
	if err != nil || crd == nil {
		return nil, err
	}
	if appliesCRD && instanceStorageVersion(crd) == "v1beta1" {
		if err := checkInstanceSnapshotReceipt(ctx, typed, operatorNS, crd); err != nil {
			return nil, err
		}
	}
	return crd, nil
}

// instanceStorageVersion names the CRD's storage version; readInstanceStorageCRD has
// already refused a CRD without exactly one.
func instanceStorageVersion(crd *apiextensionsv1.CustomResourceDefinition) string {
	for _, version := range crd.Spec.Versions {
		if version.Storage {
			return version.Name
		}
	}
	return ""
}

// checkInstanceSnapshotReceipt reads the snapshot owner's record of a verified restore,
// kept in the operator namespace. Kubernetes exposes no portable API for verifying the
// snapshot artifact itself.
func checkInstanceSnapshotReceipt(ctx context.Context, typed kubernetes.Interface, operatorNS string,
	crd *apiextensionsv1.CustomResourceDefinition) error {
	_, err := readInstanceSnapshotReceipt(ctx, typed, operatorNS, crd)
	return err
}

func readInstanceSnapshotReceipt(ctx context.Context, typed kubernetes.Interface, operatorNS string,
	crd *apiextensionsv1.CustomResourceDefinition) (*corev1.ConfigMap, error) {
	snapshot, err := typed.CoreV1().ConfigMaps(operatorNS).Get(ctx, instanceSnapshotReceipt, metav1.GetOptions{})
	remedy := fmt.Sprintf("have the snapshot owner verify recovery from an off-cluster Kubernetes control-plane snapshot, then record its snapshotRef, crdUID and restoreVerified=true in ConfigMap %s/%s", operatorNS, instanceSnapshotReceipt)
	if err != nil {
		return nil, fmt.Errorf("Instance storage preflight: cannot read the control-plane snapshot receipt: %w. Check ConfigMap read access and %s", err, remedy)
	}
	if snapshot.Data["crdUID"] != string(crd.UID) || strings.TrimSpace(snapshot.Data["snapshotRef"]) == "" || snapshot.Data["restoreVerified"] != "true" {
		return nil, fmt.Errorf("Instance storage preflight: no verified control-plane snapshot receipt for the live Instance CRD UID %s; %s", crd.UID, remedy)
	}
	return snapshot, nil
}
