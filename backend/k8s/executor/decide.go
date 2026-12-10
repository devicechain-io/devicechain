// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package executor

import (
	"regexp"
	"slices"

	api "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-k8s/functionalarea"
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
	// InputDigest is the digest of an accepted Bootstrap block, to be recorded in
	// status.inputDigest beside the verdict. Empty for anything else.
	InputDigest string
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
	// The Bootstrap block, after the release (it is the release's areas a block may name) and
	// before the registry, so it is refused while this build executes nothing.
	var digest string
	if op.Spec.Action == api.ActionBootstrap {
		var reason, message string
		digest, reason, message = bootstrapRefusal(op)
		if reason != "" {
			v := refuse(reason, message)
			v.InputDigest = digest
			return v
		}
	}
	if _, ok := in.Registry[op.Spec.Action]; !ok {
		v := refuse("NotExecutableInThisBuild", "The action is recognised, but this Preview build executes no operations. See the release notes.")
		v.InputDigest = digest
		return v
	}
	return Verdict{Write: true, Phase: api.OperationRunning, Reason: "Executable", InputDigest: digest}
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

// Closed vocabularies of the Bootstrap block. Checked here as well as by the definition, so a
// block this executor would act on is one it recognises, whatever the definition in the cluster
// says. The profiles are the functional-area catalogue's; the sizes are dcctl's --size names,
// which have no home in this module, so a test pins both lists to the definition's enums and
// dcctl pins its sizes to the same enum.
var (
	bootstrapProfiles = functionalarea.ProfileNames()
	bootstrapSizes    = []string{"base", "compact", "perf-12k", "perf-16k", "perf-20k"}
)

// bootstrapRefusal checks a Bootstrap's block. It returns the block's digest whenever the block
// is well formed (so a digest mismatch still records what the executor computed), and the reason
// and message of a refusal, or "" when the block is accepted.
func bootstrapRefusal(op *api.InstanceOperation) (digest, reason, message string) {
	b := op.Spec.Bootstrap
	if b == nil {
		return "", "BootstrapInputInvalid", "A Bootstrap must state its choices in spec.bootstrap (profile, size and any extra areas); the executor fills in none."
	}
	if !slices.Contains(bootstrapProfiles, b.Profile) {
		return "", "BootstrapInputInvalid", "spec.bootstrap.profile " + b.Profile + " is not a profile this executor knows."
	}
	if !slices.Contains(bootstrapSizes, b.Size) {
		return "", "BootstrapInputInvalid", "spec.bootstrap.size " + b.Size + " is not a size this executor knows."
	}
	extra := make([]string, len(b.ExtraAreas))
	for i, a := range b.ExtraAreas {
		extra[i] = string(a)
	}
	// An area this release does not know, or one whose hard dependencies the profile and the
	// other extras do not bring, is refused here.
	if _, err := functionalarea.ResolveProfileAreas(b.Profile, extra); err != nil {
		return "", "BootstrapInputInvalid", "spec.bootstrap.extraAreas: " + err.Error()
	}
	digest = b.Digest()
	if op.Spec.BootstrapDigest != "" && op.Spec.BootstrapDigest != digest {
		return digest, "BootstrapDigestMismatch", "spec.bootstrapDigest " + op.Spec.BootstrapDigest + " is not the digest of spec.bootstrap, " + digest + "; the choices are not the ones the requester reviewed."
	}
	return digest, "", ""
}
