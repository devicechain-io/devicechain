// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package executor

import (
	"regexp"

	api "github.com/devicechain-io/dc-k8s/api/v1beta1"
)

// approvedDigest is the only digest form an approval holds, as its definition requires.
var approvedDigest = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

type DecideInput struct {
	Enrollment   *api.ExecutorEnrollment
	Verification Verification
	Operation    *api.InstanceOperation
	Instance     *api.Instance
	Registry     Registry
}

type Verdict struct {
	Write         bool
	Phase         api.OperationPhase
	Reason        string
	Message       string
	SkippedReason string
}

func Decide(in DecideInput) Verdict {
	op := in.Operation
	if Terminal(op.Status.Phase) {
		return Verdict{}
	}
	if op.Spec.ProtocolVersion > CompiledProtocolVersion {
		return Verdict{SkippedReason: "protocol"}
	}
	switch op.Spec.Action {
	case api.ActionInstall, api.ActionBootstrap, api.ActionUpgrade, api.ActionTeardown:
	default:
		return Verdict{SkippedReason: "action"}
	}
	if in.Enrollment == nil || !in.Verification.Ready || in.Enrollment.Status.ObservedGeneration != in.Enrollment.Generation {
		return Verdict{}
	}
	refuse := func(reason, message string) Verdict {
		return Verdict{Write: true, Phase: api.OperationRefused, Reason: reason, Message: message}
	}
	if op.Spec.EnrollmentUID != string(in.Enrollment.UID) {
		return refuse("StaleEnrollment", "Enrollment identity changed; submit a new operation.")
	}
	if op.Spec.Action == api.ActionBootstrap {
		if in.Instance != nil {
			return refuse("InstanceExists", "An Instance with this name already exists.")
		}
	} else if op.Spec.Action != api.ActionInstall {
		if in.Instance == nil {
			return refuse("InstanceNotFound", "The target Instance does not exist.")
		}
		if op.Spec.InstanceUID != string(in.Instance.UID) {
			return refuse("StaleTarget", "Instance identity changed; submit a new operation.")
		}
	}
	// Checked before the registry, so the refusal is reachable (and its control provable) while
	// this build executes nothing, and an approval is never consulted after the fact.
	if op.Spec.Action == api.ActionBootstrap || op.Spec.Action == api.ActionUpgrade {
		if message := releaseRefusal(op, in.Enrollment); message != "" {
			return refuse("ReleaseNotAllowed", message)
		}
	}
	if _, ok := in.Registry[op.Spec.Action]; !ok {
		return refuse("NotExecutableInThisBuild", "The action is recognised, but this Preview build executes no operations. See the release notes.")
	}
	return Verdict{Write: true, Phase: api.OperationRunning, Reason: "Executable"}
}

// releaseRefusal is why a Bootstrap or Upgrade may not deploy its release, or "" when the release
// is approved on the enrollment. A missing release is refused, never defaulted: an operation that
// names no release has not said what it would deploy.
func releaseRefusal(op *api.InstanceOperation, enrollment *api.ExecutorEnrollment) string {
	release := op.Spec.Release
	if release == "" {
		return "Bootstrap and Upgrade must name the release they deploy (spec.release)."
	}
	if op.Spec.ImageVersion != "" && op.Spec.ImageVersion != release {
		return "spec.imageVersion " + op.Spec.ImageVersion + " is not spec.release " + release + "."
	}
	for _, approved := range enrollment.Spec.ApprovedReleases {
		if approved.Release == release {
			// The definition admits nothing else; checked here too, so an approval that names no
			// chart or image by digest is never one this executor deploys from.
			if !wellFormedApproval(approved) {
				return "The approval of release " + release + " does not name its chart and every image by digest; unenroll and enroll again, then approve it with dcctl executor releases allow."
			}
			return ""
		}
	}
	return "Release " + release + " is not approved on this enrollment; approve it with dcctl executor releases allow, run from a dcctl of that release."
}

// wellFormedApproval reports whether an approval names its chart and at least one image, each by
// a sha256 digest, with no image named twice.
func wellFormedApproval(approved api.ApprovedRelease) bool {
	if !approvedDigest.MatchString(approved.ChartDigest) || len(approved.Images) == 0 {
		return false
	}
	seen := make(map[string]bool, len(approved.Images))
	for _, image := range approved.Images {
		if image.Name == "" || seen[image.Name] || !approvedDigest.MatchString(image.Digest) {
			return false
		}
		seen[image.Name] = true
	}
	return true
}
