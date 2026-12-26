// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package executor

import (
	"regexp"
	"slices"
	"strconv"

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
	// A Running request belongs to the runner that took it: only a runner knows how it ended.
	if Terminal(op.Status.Phase) || op.Status.Phase == api.OperationRunning {
		return Verdict{}
	}
	if op.Spec.ProtocolVersion > CompiledProtocolVersion {
		return Verdict{SkippedReason: "protocol"}
	}
	switch op.Spec.Action {
	case api.ActionInstall, api.ActionBootstrap, api.ActionUpgrade, api.ActionTeardown, api.ActionAreaChange:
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
	var approved *api.ApprovedRelease
	if op.Spec.Action == api.ActionBootstrap || op.Spec.Action == api.ActionUpgrade || op.Spec.Action == api.ActionAreaChange {
		var message string
		if approved, message = releaseRefusal(op, in.Enrollment); message != "" {
			return refuse("ReleaseNotAllowed", message)
		}
	}
	// A block or its digest on another action is refused, not ignored: the definition admits
	// neither, so one that arrives says the definition in the cluster is not this executor's.
	if op.Spec.Action != api.ActionBootstrap && (op.Spec.Bootstrap != nil || op.Spec.BootstrapDigest != "") {
		return refuse("BootstrapInputInvalid", "spec.bootstrap and spec.bootstrapDigest are for a Bootstrap request only.")
	}
	// The Bootstrap block, after the release (it is the release's areas a block may name) and
	// before the registry, so it is refused while this build executes nothing.
	var digest string
	if op.Spec.Action == api.ActionBootstrap {
		var reason, message string
		digest, reason, message = bootstrapRefusal(op, approved)
		if reason != "" {
			v := refuse(reason, message)
			v.InputDigest = digest
			return v
		}
	}
	if (op.Spec.AreaChange != nil) != (op.Spec.Action == api.ActionAreaChange) {
		return refuse("AreaChangeInvalid", "spec.areaChange is for an AreaChange request, which needs one.")
	}
	if op.Spec.AreaChange != nil {
		if message := areaChangeRefusal(op.Spec.AreaChange, approved); message != "" {
			return refuse("AreaChangeInvalid", message)
		}
	}
	runner := in.Registry[op.Spec.Action]
	if runner == nil {
		v := refuse("NotExecutableInThisBuild", "The action is recognised, but nothing executes it here: this is a Preview, and no runner that performs it is running (dcctl executor run). See the release notes.")
		v.InputDigest = digest
		return v
	}
	// The owner's approval for this instance. Asked last of the refusals about authority, so it
	// is never consulted for a request that could not run anyway.
	if op.Spec.Action != api.ActionBootstrap && op.Spec.Action != api.ActionInstall &&
		in.Enrollment.Spec.ManagementOf(op.Spec.Instance, op.Spec.InstanceUID) == nil {
		return refuse("NotManaged", "The owner of this cluster has not approved changes to "+op.Spec.Instance+" by a provider; approve it with dcctl executor manage.")
	}
	if op.Spec.Release != "" && op.Spec.Release != runner.Release {
		return refuse("RunnerReleaseMismatch", "The runner deploys "+runner.Release+", not "+op.Spec.Release+"; run dcctl executor run from a dcctl of that release.")
	}
	// Accepted once: a later look that still accepts it writes nothing.
	if op.Status.Phase == api.OperationPending && op.Status.Reason == api.OperationReasonAccepted {
		return Verdict{}
	}
	return Verdict{Write: true, Phase: api.OperationPending, Reason: api.OperationReasonAccepted, Message: "Accepted; waiting for the runner to take it.", InputDigest: digest}
}

// areaChangeRefusal checks an area change against the catalogue and, for areas it would deploy,
// against the approved release's images. What the change does to this instance (an area another
// needs, one already on) is the runner's own refusal, from the instance's declaration.
func areaChangeRefusal(c *api.AreaChangeInput, approved *api.ApprovedRelease) string {
	if (len(c.Enable) > 0) == (c.Disable != "") {
		return "An area change enables areas or disables one, and not both."
	}
	if c.Disable != "" {
		if !functionalarea.Known(functionalarea.FunctionalArea(c.Disable)) {
			return strconv.Quote(string(c.Disable)) + " is not an area this executor knows."
		}
		return ""
	}
	seen := make(map[api.AreaName]bool, len(c.Enable))
	for _, area := range c.Enable {
		if !functionalarea.Known(functionalarea.FunctionalArea(area)) || seen[area] {
			return strconv.Quote(string(area)) + " is not an area this executor knows, or is named twice."
		}
		seen[area] = true
		if !slices.ContainsFunc(approved.Images, func(i api.ApprovedImage) bool { return i.Name == string(area) }) {
			return "Area " + string(area) + " is not an image of release " + approved.Release + " as approved on this enrollment."
		}
	}
	return ""
}

// releaseRefusal returns the enrollment's approval of the release a request deploys,
// or why it may not deploy it. A missing release is refused, never defaulted: an operation that
// names no release has not said what it would deploy.
func releaseRefusal(op *api.InstanceOperation, enrollment *api.ExecutorEnrollment) (*api.ApprovedRelease, string) {
	release := op.Spec.Release
	if release == "" {
		return nil, "Bootstrap, Upgrade and AreaChange must name the release they deploy (spec.release)."
	}
	if op.Spec.ImageVersion != "" && op.Spec.ImageVersion != release {
		return nil, "spec.imageVersion " + op.Spec.ImageVersion + " is not spec.release " + release + "."
	}
	for i := range enrollment.Spec.ApprovedReleases {
		approved := &enrollment.Spec.ApprovedReleases[i]
		if approved.Release == release {
			// The definition admits nothing else; checked here too, so an approval that names no
			// chart or image by digest is never one this executor deploys from.
			if !wellFormedApproval(*approved) {
				return nil, "The approval of release " + release + " does not name its chart and every image by digest; unenroll and enroll again, then approve it with dcctl executor releases allow."
			}
			return approved, ""
		}
	}
	return nil, "Release " + release + " is not approved on this enrollment; approve it with dcctl executor releases allow, run from a dcctl of that release."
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

// The definition's bounds on spec.bootstrap.extraAreas, checked here for the same reason.
var areaName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

const (
	maxAreaNameLength = 63
	maxExtraAreas     = 32
)

// bootstrapRefusal checks a Bootstrap's block against the closed vocabularies and against the
// approved release it deploys. It returns the block's digest whenever the block is well formed (so
// a digest mismatch still records what the executor computed), and the reason and message of a
// refusal, or "" when the block is accepted.
func bootstrapRefusal(op *api.InstanceOperation, approved *api.ApprovedRelease) (digest, reason, message string) {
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
	// Each name exactly as the definition admits it: the catalogue's resolution trims and skips
	// repeats, which the digest does not, so a name it would quietly correct is refused instead.
	if len(b.ExtraAreas) > maxExtraAreas {
		return "", "BootstrapInputInvalid", "spec.bootstrap.extraAreas names more than 32 areas."
	}
	extra := make([]string, len(b.ExtraAreas))
	seen := make(map[api.AreaName]bool, len(b.ExtraAreas))
	for i, a := range b.ExtraAreas {
		if len(a) > maxAreaNameLength || !areaName.MatchString(string(a)) {
			return "", "BootstrapInputInvalid", "spec.bootstrap.extraAreas: " + strconv.Quote(string(a)) + " is not an area name."
		}
		if seen[a] {
			return "", "BootstrapInputInvalid", "spec.bootstrap.extraAreas names " + string(a) + " twice."
		}
		seen[a] = true
		extra[i] = string(a)
	}
	// An area this executor does not know, or one whose hard dependencies the profile and the
	// other extras do not bring, is refused here.
	areas, err := functionalarea.ResolveProfileAreas(b.Profile, extra)
	if err != nil {
		return "", "BootstrapInputInvalid", "spec.bootstrap.extraAreas: " + err.Error()
	}
	// Every area the block deploys is one the approved release published an image for. The
	// executor resolves the block with its own catalogue, so an area added after the release it
	// deploys (by name, or by a profile that grew) is refused rather than deployed without an
	// approved image.
	published := make(map[string]bool, len(approved.Images))
	for _, image := range approved.Images {
		published[image.Name] = true
	}
	for _, area := range areas {
		if !published[area] {
			return "", "BootstrapInputInvalid", "Area " + area + " is not an image of release " + approved.Release + " as approved on this enrollment, so this block cannot deploy that release."
		}
	}
	digest = b.Digest()
	if op.Spec.BootstrapDigest != "" && op.Spec.BootstrapDigest != digest {
		return digest, "BootstrapDigestMismatch", "spec.bootstrapDigest " + op.Spec.BootstrapDigest + " is not the digest of spec.bootstrap, " + digest + "; the choices are not the ones the requester reviewed."
	}
	return digest, "", ""
}
