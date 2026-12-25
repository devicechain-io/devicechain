// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package executor

import (
	"context"
	"fmt"
	"time"

	api "github.com/devicechain-io/dc-k8s/api/v1beta1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type SelfIdentity struct{ PodName, PodNamespace string }
type Verification struct {
	Ready                          bool
	Reason, Message                string
	ObservedImage, ObservedImageID string
	Capability                     *api.ExecutorCapability
	// Registry is what a live runner executes; RunnerErr that its lease could not be read, which
	// is not the same as there being none.
	Registry  Registry
	RunnerErr error
}

// liveRunner reads the runner's lease: nil when there is none, it was released, or it expired.
func liveRunner(ctx context.Context, reader client.Reader, namespace string) (*Runner, error) {
	var lease coordinationv1.Lease
	if err := reader.Get(ctx, client.ObjectKey{Name: api.ExecutorRunnerLease, Namespace: namespace}, &lease); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	s := lease.Spec
	release := lease.Annotations[api.ExecutorRunnerReleaseAnnotation]
	if s.HolderIdentity == nil || *s.HolderIdentity == "" || s.RenewTime == nil || s.LeaseDurationSeconds == nil || release == "" ||
		time.Since(s.RenewTime.Time) > time.Duration(*s.LeaseDurationSeconds)*time.Second {
		return nil, nil
	}
	return &Runner{Release: release}, nil
}

// reader must be the manager's uncached APIReader: get-only Pod authority cannot start an informer.
func VerifySelf(ctx context.Context, reader client.Reader, enrollment *api.ExecutorEnrollment, self SelfIdentity) Verification {
	result := Verification{Reason: api.ExecutorReasonNotObserved, Message: "Executor Pod has not been observed."}
	if enrollment == nil {
		return result
	}
	if enrollment.Spec.ProtocolVersion > CompiledProtocolVersion {
		result.Reason = api.ExecutorReasonProtocolUnsupported
		result.Message = "Enrollment protocol is newer than this executor."
		return result
	}
	if self.PodName == "" || self.PodNamespace == "" {
		return result
	}
	var pod corev1.Pod
	if err := reader.Get(ctx, client.ObjectKey{Name: self.PodName, Namespace: self.PodNamespace}, &pod); err != nil {
		return result
	}
	for _, c := range pod.Spec.Containers {
		if c.Name == "manager" {
			result.ObservedImage = c.Image
			break
		}
	}
	for _, c := range pod.Status.ContainerStatuses {
		if c.Name == "manager" {
			result.ObservedImageID = c.ImageID
			break
		}
	}
	if result.ObservedImage == "" {
		return result
	}
	if result.ObservedImage != enrollment.Spec.ExecutorImage {
		result.Reason = api.ExecutorReasonImageMismatch
		result.Message = "Executor Pod spec image differs from the enrolled image."
		return result
	}
	// A runtime observation is required, but its platform digest is never compared to the index pin.
	if result.ObservedImageID == "" {
		return result
	}
	result.Ready = true
	result.Reason = api.ExecutorReasonEnrolled
	result.Message = "Executor image verified; no runner is connected, so requests are refused (Preview)."
	runner, err := liveRunner(ctx, reader, self.PodNamespace)
	if err != nil {
		result.RunnerErr = fmt.Errorf("reading the runner's lease: %w", err)
		result.Message = "Executor image verified; the runner's lease could not be read (Preview)."
	}
	if runner != nil {
		result.Message = "Executor image verified; a runner of " + runner.Release + " executes accepted requests (Preview)."
	}
	result.Registry = registryOf(runner)
	result.Capability = &api.ExecutorCapability{ProtocolVersion: CompiledProtocolVersion, ExecutableActions: result.Registry.Actions()}
	return result
}
