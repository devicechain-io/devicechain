// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dc-microservice/readingquota"
	"github.com/devicechain-io/dc-microservice/rolloutfence"
	"github.com/devicechain-io/dcctl/replaymanifest"
	"k8s.io/client-go/kubernetes"
)

// The production replay preflight: `dcctl replay preflight`. It is the one caller of
// replayPreflight that is not a test, and it supplies what that judgment needs from sources an
// operator cannot bend:
//
//   - the release is the instance's own spec.imageVersion, never a flag;
//   - the approved digests and the required levels come from that release's replay manifest,
//     verified (publication AND approval) against the trust root compiled into dcctl
//     (replaymanifest.VerifyRelease), and are read only through ReplayManifest.Approved and
//     RequiredLevels;
//   - the process evidence and the instant it is judged at both come from ONE fence ledger
//     read (Inspection.AsOfMillis, the database clock inside the snapshot), never the CLI's
//     clock;
//   - the instance operation lease is held throughout, checked during the inventory and again
//     after every judgment, so a report never outlives the lease it was computed under.
//
// It reports and applies nothing. In particular it never activates replay: activation is
// refused by readingquota.RequireReplayActivation, and the preflight reports that lock as it
// stands rather than deciding anything about it.

// ErrReplayManifestRefused wraps every reason the preflight cannot use a release's manifest.
var ErrReplayManifestRefused = errors.New("replay manifest refused")

const (
	// ReplayFenceNotActivated: the rollout fence has never been raised on the instance, so
	// no process has recorded evidence the preflight could read.
	ReplayFenceNotActivated ReplayPreflightReason = "ROLLOUT_FENCE_NOT_ACTIVATED"
	// ReplayProbeUnavailable: this build cannot run an authenticated probe replay needs.
	ReplayProbeUnavailable ReplayPreflightReason = "PROBE_UNAVAILABLE"
	// ReplayProbeFailed: an authenticated probe ran and did not complete its round trip.
	ReplayProbeFailed ReplayPreflightReason = "PROBE_FAILED"
)

// Replay activation as this build stands. Only the later release that removes the lock can
// report it unlocked, and even then the preflight does not activate anything.
const (
	ReplayActivationLocked   = "locked"
	ReplayActivationUnlocked = "unlocked"
)

// ReplayPreflightResult is the production preflight's report.
type ReplayPreflightResult struct {
	ReplayPreflightReport
	// Release is the instance's spec.imageVersion, the release whose manifest was verified.
	Release        string `json:"release"`
	ManifestSHA256 string `json:"manifestSha256"`
	// EvidenceAsOf is the database instant the process evidence was judged at; nil when the
	// fence has recorded no evidence.
	EvidenceAsOf *time.Time `json:"evidenceAsOf"`
	// Ready is true when nothing blocks. It is never an activation: see Activation.
	Ready bool `json:"ready"`
	// ConfigMount, when set, is the versioned instance config mount activation would stage
	// before it applies anything. It is not a blocker.
	ConfigMount      *ReplayConfigMount `json:"configMount,omitempty"`
	Activation       string             `json:"activation"`
	ActivationDetail string             `json:"activationDetail,omitempty"`
}

// replayLedger is the part of the fence ledger the preflight reads; it has no write method.
type replayLedger interface {
	Activated(context.Context) (bool, error)
	Inspect(context.Context, []string, rolloutfence.Observe) (rolloutfence.Inspection, error)
}

// replayProbe is one authenticated round trip replay depends on. run is nil when this build
// has no implementation: that is a blocker, never a pass.
type replayProbe struct {
	name string
	run  func(context.Context) error
}

// replayProbes are the round trips replay activation requires, each authenticated as the
// component that will make it: the live reading quota authority, the broker, the device
// registry, the failed-event archive and the replay resolver. None is implemented in this
// build, so each reports PROBE_UNAVAILABLE and the preflight cannot report ready.
func replayProbes() []replayProbe {
	return []replayProbe{{name: "archive"}, {name: "broker"}, {name: "quota"}, {name: "registry"}, {name: "resolver"}}
}

type replayPreflightDeps struct {
	kube      kubernetes.Interface
	ledger    replayLedger
	inventory *fenceInventory
	// manifest loads and verifies the replay manifest of a release.
	manifest func(release string) (replaymanifest.Verified, error)
	probes   []replayProbe
}

// ReplayPreflight runs the production replay preflight against an instance, with the replay
// manifest assets read from manifestDir (replay-manifest.json and its two Sigstore bundles,
// as the release publishes them).
func ReplayPreflight(ctx context.Context, instance, kubeContext, manifestDir string) (ReplayPreflightResult, error) {
	if manifestDir == "" {
		return ReplayPreflightResult{}, fmt.Errorf("%w: a directory holding the release's replay manifest assets is required", ErrInvalidRolloutFenceArgument)
	}
	trusted, err := replaymanifest.CompiledTrustedRoot()
	if err != nil {
		return ReplayPreflightResult{}, err
	}
	load := func(release string) (replaymanifest.Verified, error) {
		assets, err := replaymanifest.ReadAssets(manifestDir)
		if err != nil {
			return replaymanifest.Verified{}, err
		}
		return replaymanifest.VerifyRelease(trusted, release, assets)
	}
	var result ReplayPreflightResult
	err = withRolloutFence(ctx, instance, kubeContext, true, false, func(inst *dcv1beta1.Instance, ledger *rolloutfence.Ledger, inventory *fenceInventory) error {
		var err error
		result, err = runReplayPreflight(ctx, inst, replayPreflightDeps{
			kube: inventory.kube, ledger: ledger, inventory: inventory, manifest: load, probes: replayProbes(),
		})
		return err
	})
	return result, err
}

func runReplayPreflight(ctx context.Context, inst *dcv1beta1.Instance, d replayPreflightDeps) (ReplayPreflightResult, error) {
	release := inst.Spec.ImageVersion
	if !rolloutfence.ReleaseTagValid(release) {
		return ReplayPreflightResult{}, fmt.Errorf("%w: instance %q runs image version %q, which is not a release: replay activation needs a released, approved manifest",
			ErrReplayManifestRefused, inst.Name, release)
	}
	verified, err := d.manifest(release)
	if errors.Is(err, replaymanifest.ErrAssetUnreadable) {
		// The operator's copy could not be read (permissions, I/O): that says nothing about the
		// release's manifest, so it is an operational failure, not a refusal.
		return ReplayPreflightResult{}, fmt.Errorf("reading the replay manifest assets: %w", err)
	}
	if err != nil {
		return ReplayPreflightResult{}, fmt.Errorf("%w: %w", ErrReplayManifestRefused, err)
	}
	if verified.Manifest.Release != release {
		return ReplayPreflightResult{}, fmt.Errorf("%w: the manifest is for release %q, but instance %q is at %q",
			ErrReplayManifestRefused, verified.Manifest.Release, inst.Name, release)
	}
	areas, err := fenceEnabledAreas(inst)
	if err != nil {
		return ReplayPreflightResult{}, err
	}
	required := replayRequiredAreas(areas)
	levels := verified.Manifest.RequiredLevels()
	for _, area := range required {
		if levels[area] <= 0 {
			return ReplayPreflightResult{}, fmt.Errorf("%w: the manifest states no required protocol level for %s", ErrReplayManifestRefused, area)
		}
	}

	activated, err := d.ledger.Activated(ctx)
	if err != nil {
		return ReplayPreflightResult{}, fmt.Errorf("reading whether the rollout fence is activated: %w", err)
	}
	var evidence []rolloutfence.Evidence
	var asOf int64
	if activated {
		inspection, err := d.ledger.Inspect(ctx, required, d.inventory.observe)
		if err != nil {
			return ReplayPreflightResult{}, err
		}
		if inspection.AsOfMillis <= 0 {
			return ReplayPreflightResult{}, errors.New("the rollout fence inspection carries no database clock to judge evidence at")
		}
		evidence, asOf = inspection.Evidence, inspection.AsOfMillis
	}
	report, err := replayPreflight(ctx, d.kube, replayPreflightInput{
		Instance: inst.Name, Areas: areas,
		Approved: verified.Manifest.Approved(), Levels: levels,
		Evidence: evidence, AsOfMillis: asOf, Lifetime: rolloutfence.DefaultHeartbeatLifetime,
		// No instance is sealed before the identity state machine exists: every one is LEGACY.
		WatermarkSealed: false,
		CheckHeld:       d.inventory.checkHeld,
	})
	if err != nil {
		return ReplayPreflightResult{}, err
	}
	if !activated {
		report.Blockers = append(report.Blockers, ReplayPreflightBlocker{Reason: ReplayFenceNotActivated,
			Detail: "the rollout fence has never been raised on this instance, so no process has recorded replay protocol evidence"})
	}
	mount, secretBlocker, err := replayConfigSecret(ctx, d.kube, inst.Name, required)
	if err != nil {
		return ReplayPreflightResult{}, err
	}
	if secretBlocker != nil {
		report.Blockers = append(report.Blockers, *secretBlocker)
	}
	for _, p := range d.probes {
		switch {
		case p.run == nil:
			report.Blockers = append(report.Blockers, ReplayPreflightBlocker{Probe: p.name, Reason: ReplayProbeUnavailable,
				Detail: fmt.Sprintf("this dcctl cannot run the authenticated %s probe, so replay readiness cannot be shown", p.name)})
		default:
			if err := p.run(ctx); err != nil {
				report.Blockers = append(report.Blockers, ReplayPreflightBlocker{Probe: p.name, Reason: ReplayProbeFailed,
					Detail: fmt.Sprintf("the authenticated %s probe failed: %v", p.name, err)})
			}
		}
	}
	sortReplayBlockers(report.Blockers)
	// The last check CONFIRMS the lease (an unanswered GET is a failure, not "carry on"): the
	// report below is the verdict, and it may not claim a lease this run could not confirm.
	if d.inventory.confirmHeld != nil {
		leaseCtx, cancel := context.WithTimeout(ctx, fenceLeaseCheckTimeout)
		defer cancel()
		if err := d.inventory.confirmHeld(leaseCtx); err != nil {
			return ReplayPreflightResult{}, err
		}
	} else if d.inventory.checkHeld != nil {
		return ReplayPreflightResult{}, errors.New("the instance operation lease cannot be confirmed: this preflight was wired without a confirming check")
	}
	result := ReplayPreflightResult{
		ReplayPreflightReport: report, Release: release, ManifestSHA256: verified.SHA256,
		Ready: len(report.Blockers) == 0, Activation: ReplayActivationUnlocked, ConfigMount: mount,
	}
	if activated {
		instant := time.UnixMilli(asOf).UTC()
		result.EvidenceAsOf = &instant
	}
	if err := readingquota.RequireReplayActivation(); err != nil {
		result.Activation, result.ActivationDetail = ReplayActivationLocked, err.Error()
	}
	return result, nil
}

// fenceEnabledAreas is the instance's enabled functional areas: its profile plus any extra
// areas, or the profile alone.
func fenceEnabledAreas(inst *dcv1beta1.Instance) ([]string, error) {
	areas, err := ResolveEnabledAreas(inst.Spec.Profile, inst.Spec.ExtraFunctionalAreas)
	if err != nil {
		return nil, err
	}
	if areas != nil {
		return areas, nil
	}
	base, err := functionalarea.ResolveEnabled(inst.Spec.Profile, nil)
	if err != nil {
		return nil, err
	}
	for _, area := range base {
		areas = append(areas, string(area))
	}
	return areas, nil
}

func sortReplayBlockers(blockers []ReplayPreflightBlocker) {
	slices.SortFunc(blockers, func(a, b ReplayPreflightBlocker) int {
		return cmp.Or(cmp.Compare(a.Area, b.Area), cmp.Compare(a.Probe, b.Probe), cmp.Compare(a.Pod, b.Pod), cmp.Compare(a.Reason, b.Reason))
	})
}
