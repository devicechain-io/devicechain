// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// ReplayConfigSecretInvalid: the instance config Secret, judged with both entries against
// the digest the running workloads were rolled with, would stop pods or leave them on stale
// configuration (checkInstanceConfigSecret).
const ReplayConfigSecretInvalid ReplayPreflightReason = "INSTANCE_CONFIG_SECRET_INVALID"

// instanceSecretChecksumAnnotation is the pod-template annotation the chart stamps with
// instance.existingSecretChecksum.
const instanceSecretChecksumAnnotation = "checksum/instance-secret"

// ReplayConfigMount is the versioned mount activation would stage first: the instance
// config Secret passed, but still carries a key a restarting pod of an older release
// refuses. The preflight stages nothing; it names the copy.
type ReplayConfigMount struct {
	// Secret is the versioned copy, the value for instance.configMountSecret.
	Secret string `json:"secret"`
	Detail string `json:"detail"`
}

// replayConfigSecret judges the instance config Secret for the preflight, read-only. The digest
// it is judged against is the one the required workloads were rolled with, read off their pod
// templates; they must all state the same one. A refusal is a blocker; an API failure is an
// error.
func replayConfigSecret(ctx context.Context, kube kubernetes.Interface, instance string, required []string) (*ReplayConfigMount, *ReplayPreflightBlocker, error) {
	ns := InstanceNamespace(instance)
	declared := ""
	for _, area := range required {
		d, err := kube.AppsV1().Deployments(ns).Get(ctx, area, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			continue // already a WORKLOAD_MISSING blocker
		}
		if err != nil {
			return nil, nil, fmt.Errorf("reading Deployment %s/%s: %w", ns, area, err)
		}
		sum := d.Spec.Template.Annotations[instanceSecretChecksumAnnotation]
		switch {
		case sum == "":
			return nil, &ReplayPreflightBlocker{Area: area, Reason: ReplayConfigSecretInvalid,
				Detail: fmt.Sprintf("Deployment %s/%s states no %s annotation, so the instance config Secret cannot be judged against the digest its pods were rolled with", ns, area, instanceSecretChecksumAnnotation)}, nil
		case declared == "":
			declared = sum
		case sum != declared:
			return nil, &ReplayPreflightBlocker{Area: area, Reason: ReplayConfigSecretInvalid,
				Detail: fmt.Sprintf("Deployment %s/%s was rolled with instance config digest %s and another required area with %s: the instance is between two configurations", ns, area, sum, declared)}, nil
		}
	}
	if declared == "" {
		return nil, nil, nil // no required workload exists; each is already a blocker
	}
	check, err := readInstanceConfigSecret(ctx, kube, instance, declared)
	var status apierrors.APIStatus
	switch {
	case apierrors.IsNotFound(err):
		return nil, &ReplayPreflightBlocker{Reason: ReplayConfigSecretInvalid, Detail: err.Error()}, nil
	case errors.As(err, &status):
		return nil, nil, err
	case err != nil:
		return nil, &ReplayPreflightBlocker{Reason: ReplayConfigSecretInvalid, Detail: err.Error()}, nil
	}
	if !check.Sanitise {
		return nil, nil, nil
	}
	return &ReplayConfigMount{Secret: check.MountSecret,
		Detail: fmt.Sprintf("Secret %s/%s still carries infrastructure.messaging.failedEventReplay, which a restarting pod of an older release refuses. Activation stages %s, the same documents without that key, and points the pods at it with instance.configMountSecret; the canonical Secret is not changed", ns, instanceConfigSecretName(instance), check.MountSecret)}, nil, nil
}
