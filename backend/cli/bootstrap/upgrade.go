// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	apply "github.com/devicechain-io/dc-k8s/apply"
	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dcctl/internal/installflow"
	"github.com/devicechain-io/dcctl/operator"
	"github.com/fatih/color"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"
)

// UpgradeOptions drives an instance upgrade. It reuses Options for the instance,
// kube-context and image-source fields; the rest of Options — profile, HA, TLS, the
// whole bring-up surface — is deliberately not consulted, because an upgrade takes
// an instance's SHAPE from its declaration rather than from flags. See Upgrade.
type UpgradeOptions struct {
	Options

	// AcceptMajorPause confirms downtime for the planned v1.18 to v2.0 upgrade.
	AcceptMajorPause bool

	// EscrowFile and EscrowPassphraseFile locate the instance's root-key escrow, so
	// an upgrade can check it still protects the key the instance is running on — and
	// write one where there is none.
	//
	// 🔴 THEY ARE HERE BECAUSE THE RE-RUN THAT USED TO DO THIS IS GONE. An instance
	// built with --no-escrow could gain an escrow by being bootstrapped again, and
	// every re-run checked an existing one. Bootstrap refuses to run against a live
	// instance now, so without these there is no supported way to give a running
	// instance a second copy of its root key. See reconcileUpgradeEscrow.
	EscrowFile           string
	EscrowPassphraseFile string

	// DcctlVersion is the build running this upgrade, recorded on the declaration
	// it updates. The bootstrap path sets the same field directly on State because
	// its command layer builds one; this verb's State is built inside
	// hydrateUpgradeState, so it arrives here instead.
	DcctlVersion string

	// SkipInfrastructure moves only the services: the instance's message broker and
	// event store are left on the configuration they were built with, and the run ends
	// saying so. See Upgrade.
	SkipInfrastructure bool

	// EnableAreas, when set, makes this upgrade `dcctl enable-area`: the named areas
	// are appended to the declaration's area delta, and the run renders, applies and
	// records the instance with them, at the version it is already on. See
	// applyAreaChange.
	EnableAreas []string

	// DisableArea, when set, makes this upgrade `dcctl disable-area`: the named area-bound
	// area leaves the declaration's delta, the run renders and applies the instance without
	// it at the version it is already on, and then removes what the area held outside the
	// release (its database login, its Secrets, retained failed hook Jobs). Its schema and
	// rows are kept. Set together with EnableAreas it is refused (applyUpgradeDeclaration). See
	// applyAreaRemoval.
	DisableArea string

	// AllowEnvelopeDowngrade skips the refusal to move below the first release that reads event
	// envelopes while the streams may hold one. See envelopedowngrade.go.
	AllowEnvelopeDowngrade bool
	// AllowSkippedMinor moves an instance more than one minor release ahead of the version its
	// workloads run. Unsupported: see skippedminor.go.
	AllowSkippedMinor bool

	// AlertRouting replaces where the cluster's Alertmanager sends alerts. The zero value
	// changes nothing. See AlertRoutingRequest.
	AlertRouting AlertRoutingRequest
}

// areaChangeRequested is whether this run is `enable-area` or `disable-area`: an upgrade that
// stays on the declared images and changes the area set.
func (o UpgradeOptions) areaChangeRequested() bool {
	return len(o.EnableAreas) > 0 || o.DisableArea != ""
}

// areaChangeGerund names the verb for a message that has to say which of the two it is.
func (o UpgradeOptions) areaChangeGerund() string {
	if o.DisableArea != "" {
		return "disabling"
	}
	return "enabling"
}

// Upgrade moves a live instance onto a release: its message broker and event store
// (the instance's OpenTofu root), the configuration document its services read, and
// the Helm release that runs them.
//
// 🔴 IT NO LONGER MOVES THE OPERATOR, AND THAT IS THE POINT RATHER THAN AN
// OMISSION. The CRDs and the controller are cluster-scoped — one copy shared by
// every instance — so this verb moving them moved them for every instance on the
// cluster, including ones nobody had asked about, in either direction and with
// nothing comparing versions. `dcctl install` owns them. hydrateUpgradeState
// refuses unless the cluster already carries the operator this release needs, so
// by the time anything below runs the schema is known to be the right one.
//
// 🔴 BOOTSTRAP CREATES, UPGRADE EVOLVES, AND THAT SPLIT IS THE POINT. They are not
// two spellings of one pipeline. A bootstrap composes an instance out of its
// arguments and mints every credential in it, because none of them exists yet. An
// upgrade composes a VERSION CHANGE over an instance that already exists, so it
// reads every credential back and mints none — a database owner's password was set
// when the Cluster was created and is reconciled by nothing afterwards, and
// generating a replacement is not an update but a break that reports success.
//
// 🔴 IT OWNS THE DOCUMENT BECAUSE NOTHING ELSE CAN ANY MORE. `templates/
// instance-config.yaml` renders the configuration document only `if not
// .Values.instance.existingSecret`, so from the moment dcctl became that Secret's
// author, `helm upgrade` — the documented way to move an instance — could move the
// pods and could no longer move the configuration they mount. A release that added
// a configuration field would have had no writer at all, silently: the pods keep
// reading the document they were bootstrapped with.
//
// 🔴 IT APPLIES THE INSTANCE'S INFRASTRUCTURE, BECAUSE NOTHING ELSE CAN REACH A
// RUNNING ONE. Bootstrap refuses an instance that is already running, so before this
// verb applied the instance root a release that changed the broker or the event store
// changed only instances built after it, and an upgraded instance kept its old
// settings with nothing saying so. It applies bootstrap's root with inputs read back
// from the running instance — its broker authority and logins, its archive path, its
// volume sizes, a restored store's recovery source — plans under the lock before updating the declaration, and
// refuses a plan that deletes or replaces anything, loses a recovery window or a
// declared reader, or is made from a state that does not describe the instance. See
// upgradeinfra.go. --skip-infrastructure leaves the root alone and says so.
//
// What it deliberately does NOT do:
//
//   - It does not resize a volume. The broker's and the event store's keep the sizes
//     they have; see volumeSize.
//   - It does not change an instance's shape. Profile, topology and areas come from
//     the declaration, not from flags here: this verb moves a version, and changing
//     what an instance IS is a different question with different answers (raising
//     replicas does not re-replicate streams that were created at one).
//
// 🔑 THE CRD TRAP THIS USED TO SOLVE HAS MOVED, NOT GONE. The API server prunes
// fields a structural schema does not declare, so an instance running against CRDs
// older than its services silently discards anything a later release added. This
// verb used to close that by re-applying the whole rendered stream; what closes it
// now is the refusal — an instance cannot be upgraded past the operator its cluster
// carries, so the two can no longer drift apart unnoticed.
//
// The result is named because a deferred call reads it: from the moment the
// declaration says Upgrading, every exit from this function has to say how the
// upgrade ended. See finishUpgradePhase.
func Upgrade(ctx context.Context, provider Provider, opts UpgradeOptions) (err error) {
	// 🔴 THE SAME BINDING DESTROY USES, AND ANNOUNCED THE SAME WAY. `upgrade` carried the
	// identical defect: it derived kind-<instance> and so pointed at a cluster that does
	// not exist for any instance bootstrapped with --kube-context. Reading the record
	// fixes where it points; announcing the SOURCE is what stops a guess being presented
	// as knowledge, which is the half a silent fix would have left behind.
	binding, source := ResolveBinding(opts.Options)
	if err := refuseUnreadable(source, opts.Instance); err != nil {
		return err
	}
	if err := RefuseConflictingContext(source, binding, opts.KubeContext, opts.Instance); err != nil {
		return err
	}
	announceBinding(binding, source, opts.Instance)
	kubeContext := binding.KubeContext

	dyn, typed, err := upgradeClients(kubeContext)
	if err != nil {
		return fmt.Errorf("building kube clients: %w", err)
	}
	pause, err := findUpgradePause(ctx, dyn, typed, opts)
	if err != nil {
		return err
	}
	var crd *apiextensionsv1.CustomResourceDefinition
	if !opts.areaChangeRequested() && !isV2Build(opts.DcctlVersion) {
		// A missing endpoint otherwise looks like a missing declaration during hydration.
		if crd, err = readInstanceStorageCRD(ctx, dyn, false); err != nil {
			err = refuseNoInstanceDefinition(err, InstallCommand(provider.Name(), binding))
			return err
		}
	}

	// READ THE INSTANCE BEFORE DECIDING ANYTHING, INCLUDING UNDER --dry-run.
	//
	// 🔴 THE IMAGE SOURCE IS WHY THIS MOVED UP, AND THE BUG IT FIXES IS A SPLIT
	// UPGRADE. The operator's image used to be resolved from the flags alone, with
	// dcctl's published defaults filling the gaps, while the SERVICES took theirs
	// from the declaration. So `dcctl upgrade --version v1.3.0` against an instance
	// built from a local registry moved the controller to a ghcr.io image and the
	// services to a local one — two halves of a release that is defined as one
	// version across the images, the chart, the operator and this CLI.
	//
	// Reading first makes the declaration the DEFAULT for both halves and the flags
	// an override of both, so they cannot diverge. A dry run reads too: there is
	// nothing to rehearse about an instance without looking at it, and everything
	// here is a read.
	st, err := upgradeHydrateState(ctx, typed, provider, binding, opts)
	if err != nil {
		return err
	}
	st.Evolving = true
	st.OperationUID = executingOperation(ctx)
	st.AlertRouting = opts.AlertRouting
	// 🔴 A RELEASE AN EARLIER RUN LEFT PART-WAY THROUGH A HELM APPLY IS REFUSED FIRST, before any
	// step that writes: Helm itself refuses only at the submit, after this run had removed areas,
	// planned infrastructure (with its local state) and rewritten credentials for a release that
	// cannot be applied. It is a Helm history read and nothing else, and it is asked again under
	// the lock below. Dry run included: the rehearsal must say what the real run would refuse.
	if err := precheckPendingRelease(st); err != nil {
		return err
	}
	if err := precheckPublisherCensusWith(ctx, typed, st); err != nil {
		return err
	}
	st.pause = pause
	if pause != nil {
		if err := planPauseTarget(ctx, st); err != nil {
			return err
		}
		target := pause.record.Target
		if target.Settings != st.pauseTarget.Settings || !maps.Equal(target.Replicas, st.pauseTarget.Replicas) {
			return fmt.Errorf("the target settings changed since the v2 pause was pinned. Restore the original values and rerun the same dcctl upgrade")
		}
	}
	if pause != nil && pause.record.Phase != "preparing" {
		if err := precheckCarriedRelease(ctx, typed, st); err != nil {
			return err
		}
		return resumeUpgradePauseAdmission(ctx, dyn, typed, st, opts, InstallCommand(provider.Name(), binding), pause)
	}
	if opts.checkV2Readiness() {
		warnV2Readiness(ctx, typed, crd, st)
	}
	v2Entry := isV2Build(opts.DcctlVersion)
	var v2OperatorNS string
	var pausePlan *corev1.ConfigMap
	if v2Entry {
		v2OperatorNS, err = operator.Namespace()
		if err != nil {
			return err
		}
		if pausePlan, err = precheckV2Upgrade(ctx, dyn, typed, v2OperatorNS, st); err != nil {
			return err
		}
	}

	if st.AreaChange != nil {
		if st.AreaChange.Disabling() {
			if finished, err := beginAreaRemoval(ctx, st, typed, provider, binding, kubeContext); finished || err != nil {
				return err
			}
		} else {
			fmt.Println(GreenUnderline(fmt.Sprintf(
				"\nEnable %s on instance %q, provider %q", strings.Join(st.AreaChange.Requested, ", "),
				opts.Instance, provider.Name())))
			announceUpgradeContext(kubeContext)
			sayAreaChange(out(ctx), st)
			// 🔴 BEFORE THE FIRST WRITE, INCLUDING THE LOCK AND THE PHASE. A run with
			// nothing to do must leave the declaration exactly as it found it: stamping
			// Upgrading and then Ready over an instance nothing touched would bump the
			// provenance annotations and make `last-applied-at` lie.
			if st.AreaChange.Settled {
				sayAreaChangeSettled(out(ctx), st.AreaChange, opts.Instance)
				return nil
			}
			// Before the first write, like the budget and the plan below: see
			// precheckAreaChange for why a refusal found at the Helm step is a permanent one.
			if err := precheckAreaChange(ctx, st); err != nil {
				return err
			}
		}
	} else {
		fmt.Println(GreenUnderline(fmt.Sprintf(
			"\nUpgrade instance %q on provider %q", opts.Instance, provider.Name())))
		announceUpgradeContext(kubeContext)
		// 🔴 A PLAIN UPGRADE RENDERS THE NEW CHART OVER THE DECLARED AREAS, and a chart that
		// now mounts the object store from an area the instance already runs is refused at
		// the Helm step, after recordUpgradedVersion has recorded a version that never
		// happened. Asked here, while nothing is written. See precheckAreaChange.
		if err := precheckUpgradeMount(ctx, st); err != nil {
			return err
		}
	}
	fmt.Printf("  %s %s\n", color.WhiteString("Services:"),
		color.GreenString(upgradeImages(st)))
	// The operator's tuning, rendered with the chart before anything is written.
	if err := precheckValuesOverlay(ctx, st); err != nil {
		return err
	}
	if err := precheckDeviceAffinityUpgrade(ctx, typed, st); err != nil {
		return err
	}
	sayValuesOverlay(out(ctx), st)
	if err := precheckShardGroupsUpgrade(ctx, st); err != nil {
		return err
	}
	sayMqttFailClosed(out(ctx), st)
	sayMqttDeviceUplinks(out(ctx), st)
	sayFailedReplay(out(ctx), st)
	sayUpdateStoreMountless(out(ctx), st)
	// 🔴 THE OPERATOR IS NOT LISTED AS SOMETHING THIS RUN WILL MOVE, because it is
	// not. hydrateUpgradeState has already refused unless the cluster's operator is
	// the one this build expects; what this verb moves is the instance.
	fmt.Printf("  %s %s\n", color.WhiteString("Operator:"),
		color.GreenString("the cluster's — checked, not moved (`dcctl install` moves it)"))

	if appliesInfrastructure(st) {
		if err := precheckBrokerPin(ctx, typed, st); err != nil {
			return err
		}
	}

	// 🔴 A MOVE BELOW THE FIRST RELEASE THAT READS EVENT ENVELOPES IS REFUSED WHILE THE HOT
	// STREAMS MAY HOLD ONE, before the declaration is written. See envelopedowngrade.go.
	if err := precheckEnvelopeDowngrade(ctx, st, opts.AllowEnvelopeDowngrade); err != nil {
		return err
	}

	// 🔴 ONE MINOR AT A TIME, judged on what the workloads run, before the declaration is written.
	// See skippedminor.go. A v2 move is judged here too: the bridge-specific order check in
	// the entry gate covers the crossing from v1.18, and this one a later v2 minor skipped.
	if err := precheckSkippedMinor(ctx, typed, st, opts.AllowSkippedMinor); err != nil {
		return err
	}

	// Averages over a time window need every reader of a reading at v2.2. See liveaverages.go.
	if err := precheckLiveAverages(ctx, typed, st); err != nil {
		return err
	}

	// Asked before the first write: a cluster whose Alertmanager reads no Secret of ours has
	// nothing for the alert flags to change, and finding that out after the services moved
	// would leave an upgrade that did half of what was asked.
	if err := PrecheckAlertRoutingUpgrade(ctx, typed, dyn, st); err != nil {
		return err
	}

	// What the release carries forward is judged before the first write too: a carried value the
	// release would refuse must refuse while nothing has moved, dry run included.
	if err := precheckCarriedRelease(ctx, typed, st); err != nil {
		return err
	}
	paused := st.majorPause
	if paused && st.FailedReplayChange && st.FailedReplayActivation != 0 {
		return fmt.Errorf("this upgrade moves the instance to a new major version. Run it without --failed-event-replay, " +
			"then run dcctl upgrade again with it. Nothing has been changed")
	}
	if paused {
		if pause == nil {
			if err := planPauseTarget(ctx, st); err != nil {
				return err
			}
			if err := acceptMajorPausePlan(ctx, pausePlan, opts, confirm); err != nil {
				return err
			}
		}
	} else {
		previewMajorPause(ctx, typed, st)
	}
	// 🔴 THE CLUSTER LOCK IS TAKEN BEFORE THE FIRST WRITE, AND IT IS ENFORCED. It used to be
	// taken after the declaration had been written and only announced when it could not be,
	// and both halves of that left a gap: the operator check above ran during hydration, so a
	// `dcctl install` that moved the cluster's definitions between that check and this write
	// was invisible to it, and an install takes this same lock -- so holding it is what keeps
	// the definitions still for the rest of the run. Taken here, the check is asked AGAIN under
	// the lock, against what the cluster holds now.
	//
	// The old reason for not enforcing was that a run repairing a stuck instance must not be
	// blocked by the lock the stuck run holds. That case has its own command: a run that was
	// KILLED leaves its Lease behind, and `dcctl instances reclaim` takes it (it waits a lease
	// duration to see the holder is not renewing, and asks for the holder to be typed back). A
	// run that is still ALIVE keeps renewing and cannot be reclaimed, and must be stopped
	// first. The refusal says both. A dry run writes nothing and takes nothing.
	var upgradeClaim *Claim
	var lockedPausePlan *corev1.ConfigMap
	if !opts.DryRun {
		c, err := takeUpgradeClaim(ctx, kubeContext, opts.Instance, func(ctx context.Context) error {
			if err := requireOperatorFor(ctx, kubeContext, "an upgrade", InstallCommand(provider.Name(), binding)); err != nil {
				return err
			}
			// A run that began its Helm apply after the first check and before this lock was taken
			// left a pending release this one must not write over: asked again under the lock.
			if err := precheckPendingRelease(st); err != nil {
				return err
			}
			if err := precheckPublisherCensusWith(ctx, typed, st); err != nil {
				return err
			}
			if err := RefuseForPendingOperation(ctx, dyn, opts.Instance, "an upgrade"); err != nil {
				return err
			}
			// 🔴 THE INSTALL RECORD WAS READ DURING HYDRATION, BEFORE THE LOCK. An install holds the same
			// lock and rewrites it (applying, then installed), so what this upgrade was planned against
			// is judged again now that nothing can move it.
			if err := recheckInstallRecord(ctx, typed, st, InstallCommand(provider.Name(), binding)); err != nil {
				return err
			}
			if v2Entry {
				var err error
				lockedPausePlan, err = precheckV2Upgrade(ctx, dyn, typed, v2OperatorNS, st)
				if err != nil {
					return err
				}
				if (lockedPausePlan != nil) != paused {
					return fmt.Errorf("the deployed release changed before taking the upgrade claim. Rerun dcctl upgrade")
				}
				return nil
			}
			if opts.areaChangeRequested() {
				return nil
			}
			ns, err := operator.Namespace()
			if err != nil {
				return fmt.Errorf("resolving the operator namespace for Instance storage preflight: %w", err)
			}
			return preflightInstanceStorage(ctx, dyn, typed, ns, false, false)
		})
		if err != nil {
			return err
		}
		upgradeClaim = c
		st.Claim = c
	}

	// Opening the root rewrites local configuration and can move state. Only plan
	// after the claim's rechecks. A rehearsal uses a private copy of the inputs.
	var infra *upgradeInfraPlan
	beforeDeclaration := true
	if appliesInfrastructure(st) {
		if err := runStreamed("Planning the instance's message broker and event store", "infrastructure plan", func() error {
			var perr error
			infra, perr = planUpgradeInfra(ctx, st)
			return perr
		}); err != nil {
			giveBackUpgradeClaim(ctx, upgradeClaim)
			return err
		}
		if !st.DryRun {
			defer func() {
				if err != nil && beforeDeclaration {
					err = &plannedLocallyError{err: err, rootdir: infra.rootdir}
				}
				err = infra.closeAfterUpgrade(ctx, err)
			}()
		}
		if paused && xkeyPending(st) {
			giveBackUpgradeClaim(ctx, upgradeClaim)
			return fmt.Errorf("the broker needs a second apply for callout encryption. Run dcctl upgrade with v1.18 dcctl and infrastructure enabled first")
		}
		infra.say()
	}

	// 🔴 THE JETSTREAM RESERVATION IS ASKED BEFORE THE DECLARATION IS WRITTEN. The document
	// this run writes reserves every stream ceiling up front against the broker's real
	// max_file_store, and an upgrade keeps the volume the instance was built with: a setting that
	// raises a ceiling can be refused by a broker that cannot hold it, and a declaration already
	// naming the setting would make every flagless retry fail the same way. See
	// jetstreamreservation.go.
	if err := precheckJetStreamReservation(ctx, st); err != nil {
		giveBackUpgradeClaim(ctx, upgradeClaim)
		return err
	}

	// 🔴 THE CONNECTION BUDGET IS ASKED BEFORE THE FIRST WRITE TO THE INSTANCE, UNDER THE LOCK. The
	// budget session converges the provisioner role first (CREATE or ALTER ROLE as the
	// database superuser: its password and connection limit), a write to a store the lock's holder
	// may be using, so it is not made until the lock is held. A refusal here still means nothing of
	// the instance has moved, and the lock is given back. See upgradeconnlimit.go. A dry run opens
	// no session and takes no lock; it only says what the real run checks.
	if err := precheckUpgradeLogin(ctx, st); err != nil {
		giveBackUpgradeClaim(ctx, upgradeClaim)
		return err
	}
	if st.AreaChange != nil && st.AreaChange.Disabling() && !st.AreaChange.Settled && !opts.DryRun {
		if err := precheckAreaRemovalLogin(ctx, st); err != nil {
			giveBackUpgradeClaim(ctx, upgradeClaim)
			return err
		}
	}

	beforeDeclaration = false
	// The v2 entry attempt is recorded only once every refusal above has passed: a record left
	// by a refusal would pin a retry to a target nothing has moved to.
	if paused && !opts.DryRun {
		if pause == nil {
			if err := recordMajorPausePlan(ctx, typed, upgradeClaim, pausePlan, lockedPausePlan, st.pauseTarget); err != nil {
				giveBackUpgradeClaim(ctx, upgradeClaim)
				return err
			}
			st.pause, err = findUpgradePause(ctx, dyn, typed, opts)
			if err != nil || st.pause == nil || st.pause.record.Phase != "preparing" {
				giveBackUpgradeClaim(ctx, upgradeClaim)
				return errors.Join(err, errors.New("cannot read back the accepted v2 pause"))
			}
		}
	}

	// 🔴 THE DECLARATION IS UPDATED BEFORE ANYTHING MOVES, AND BOTH HALVES OF THAT
	// ARE DELIBERATE. See recordUpgradedVersion. One write holds all of it, the values
	// overlay and the other recorded choices included: see setUpgradeAnnotations.
	//
	// A refusal before the declaration write returns the claim here. Once the
	// declaration says Upgrading, finishUpgradePhase owns the claim instead.
	if err := recordUpgradedVersion(ctx, dyn, opts.Instance, st); err != nil {
		var written *afterDeclarationWrite
		if errors.As(err, &written) && upgradeClaim != nil {
			// The declaration already says Upgrading: close it out as Failed (finishUpgradePhase
			// gives the lock back itself), rather than strand the phase.
			err = finishUpgradePhase(ctx, dyn, opts.Instance, st, upgradeClaim, err)
			upgradeClaim = nil
			return err
		}
		giveBackUpgradeClaim(ctx, upgradeClaim)
		return err
	}

	// 🔴 REGISTERED HERE AND NOT ONE LINE EARLIER, BECAUSE WHAT IS ABOVE IS NOT THIS
	// RUN'S TO OVERWRITE. recordUpgradedVersion refuses a declaration reading
	// Destroying, and a deferred stamp registered before it would answer that
	// refusal by writing Failed over the Destroying that caused it — erasing the
	// record of a teardown that has not finished, which is the one phase value
	// something else acts on.
	//
	// From this line on the declaration may say Upgrading, and a phase that is only
	// ever entered is a phase that is never left: every exit below — the refusals,
	// the rollout failures, the success at the bottom, and the first Ctrl+C, which
	// cancels this context and unwinds rather than exiting (cmd.Execute; the SECOND
	// signal does terminate the process, by design) — has to replace it with a
	// terminal one. A deferred call is what makes that true of exits nobody has
	// written yet.
	//
	// The run's own error goes in and the command's comes out: finishUpgradePhase does
	// the merge, so the one line here that is not reachable by a test is an assignment.
	defer func() {
		if upgradeClaim != nil {
			err = finishUpgradePhase(ctx, dyn, opts.Instance, st, upgradeClaim, err)
		}
	}()

	if opts.DryRun {
		sayUpgradeDryRun(st)
		return nil
	}

	// 🔴 UPGRADE HOLDS THE CLUSTER LOCK, taken before the declaration was written (above). It no
	// longer applies the cluster-scoped operator objects that first justified this — that is
	// `dcctl install`'s now — but it still rewrites the instance's configuration document and its
	// Helm release, and a concurrent bootstrap of the same instance writes both.
	//
	// It is given back by finishUpgradePhase rather than by a defer of its own, and
	// that is ordering rather than tidiness: Release DELETES the Lease, and a
	// deleted Lease reads as a LOST claim — so a release registered after the phase
	// write would run before it (defers unwind backwards) and fence out the very
	// stamp it is meant to permit.

	// THE SERVICES, AND THE DOCUMENT THEY READ.
	//
	// 🔴 THIS IS THE HALF `helm upgrade` CANNOT DO ANY MORE, AND IT IS WHY THIS
	// COMMAND GREW. Once the release points at a Secret dcctl owns, the chart stops
	// rendering the instance configuration document — `templates/instance-config.yaml`
	// is wrapped in `if not .Values.instance.existingSecret`. So the documented
	// upgrade could still move the pods and could no longer move the configuration
	// they mount, and a release that ADDED a configuration field would have no writer
	// at all. Nothing would error: the pods would keep reading the document they were
	// bootstrapped with.
	//
	// It runs AFTER the operator on purpose. The CRDs move with the operator, and a
	// service rolled onto a new version ahead of the schema it writes is the ordering
	// that fails; the reverse is a controller that briefly knows about a field
	// nothing is sending yet.
	// THE CERTIFICATE, BEFORE THE SERVICES ROLL.
	//
	// 🔴 PERIODIC MAINTENANCE BELONGS TO THE VERB THAT RUNS PERIODICALLY, AND THIS IS
	// THE ONLY ONE THERE IS. The broker's leaf is good for a year; the infrastructure
	// module that used to re-issue it inside its last thirty days was retired with the
	// credentials it also held, and nothing replaced that. An instance nobody upgrades
	// still expires, but an instance nobody upgrades is one nothing else was going to
	// help either — what this closes is the case where an operator does everything
	// they were told to and the broker stops accepting connections anyway, on the
	// anniversary of a bootstrap.
	//
	// Ahead of the release on purpose: a renewal that has to restart the broker (a CA or
	// topology change, or a hot swap that did not verify) would otherwise overlap the
	// services' roll, two disruptions instead of one finishing before the other starts.
	// A leaf-only renewal does not restart it: the broker swaps the certificate in place
	// and the renewal waits until every pod serves it (see renewBrokerCertificate). That
	// only helps when the broker image is unchanged; an image or config change rolls the
	// broker in the infrastructure apply below regardless.
	// The broker's pods as they are now, so the leadership step runs only if they were replaced.
	brokerBefore := brokerPodUIDs(ctx, typed, InstanceNamespace(st.Instance))
	if err := stillHoldsTheCluster(ctx, st, "preparing the broker certificate"); err != nil {
		return err
	}
	doing("checking the broker's certificate")
	restarted, err := renewBrokerCertificate(ctx, typed, st)
	if err != nil {
		return fail("renewing the broker's certificate", err)
	}
	done()
	// A restart is waited on, so it is finished before anything else rolls.
	if restarted {
		doing("waiting for the broker's servers to restart")
		if err := waitForBrokerRollout(ctx, typed, InstanceNamespace(st.Instance),
			brokerRolloutTimeout, rolloutPollInterval); err != nil {
			return fail("waiting for the broker's servers to restart", err)
		}
		done()
	}
	// 🔴 PUBLISHED AFTER THE WAIT, NEVER BEFORE. The annotation is "the Secret's certificate,
	// once the broker serves it". Ahead of a restart that fails or hangs it would claim a
	// fresh year while the pods still present the old, possibly expired, leaf, and the
	// condition would read Valid; after it, a failed wait returns above and the older, more
	// pessimistic date stays (TestTheExpiryIsPublishedOnlyAfterTheBrokerRestartIsWaitedOn).
	// Published whether or not anything was renewed, so an instance bootstrapped before the
	// date existed gets it on its first upgrade.
	if err := stillHoldsTheCluster(ctx, st, "publishing upgrade maintenance changes"); err != nil {
		return err
	}
	if st.AlertRouting.Given() {
		doing("changing where alerts are sent")
		if _, aerr := applyAlertRoutingUpgrade(ctx, typed, dyn, st); aerr != nil {
			return fail("changing where alerts are sent", aerr)
		}
		done()
		// 🔴 A FAILURE HERE IS AN ERROR, NOT A WARNING. The Secret is already changed, so an
		// instance this could not reach keeps its previous claim, and after a clear that claim
		// is "routed" over an Alertmanager that drops everything. Re-running with the same
		// flags is idempotent and tries again.
		published, perrs := publishAlertRoutingToCluster(ctx, st)
		fmt.Printf("  %s %s\n", color.WhiteString("Alert routing:"), SayAlertRouting(published))
		if len(perrs) > 0 {
			return fail("publishing the alert routing", errors.Join(perrs...))
		}
	}
	if brokerExpiryUnverified(st) {
		// The servers have not been restarted onto the renewed certificate and no StatefulSet
		// exists to restart them, so the date would claim a certificate nobody serves yet. The next
		// upgrade, with the StatefulSet back, publishes it.
		fmt.Println(color.WhiteString("  Not publishing the broker certificate's expiry: the broker's StatefulSet " +
			"is gone, so its servers cannot have been restarted onto the renewed certificate yet."))
	} else {
		doing("publishing the broker certificate's expiry")
		if err := publishBrokerCertificateExpiry(ctx, typed, dyn, st); err != nil {
			return fail("publishing the broker certificate's expiry", err)
		}
		done()
	}
	if err := publishAlertRouting(ctx, typed, dyn, st); err != nil {
		return fail("publishing the alert routing", err)
	}

	// THE BROKER AND THE EVENT STORE, BEFORE THE SERVICES.
	//
	// So the services roll onto a broker and a store already at the release, and the
	// disruptions come one after another rather than overlapping. The two releases
	// inside this apply have no ordering between them, so the broker's roll and the
	// event store's restart can overlap each other; both are waited on before the
	// services move.
	if infra != nil {
		if err := stillHoldsTheCluster(ctx, st, "applying the instance infrastructure"); err != nil {
			return err
		}
		if err := runStreamed("Applying the instance's message broker and event store", "infrastructure", func() error {
			return applyMQTTInfrastructure(ctx, dyn, st, func() error {
				return applyUpgradeInfra(ctx, st, infra, clusterInfraWaits(st, typed, dyn))
			})
		}); err != nil {
			return err
		}
	}

	// Grown before the release, shrunk once its services have rolled over, then the broker's
	// callout encryption, and only then the Gateway's certificate gate: see upgradeRollout.
	if err := stillHoldsTheCluster(ctx, st, "applying the instance release"); err != nil {
		return err
	}
	if paused {
		if brokerRolled(brokerBefore, brokerPodUIDs(ctx, typed, InstanceNamespace(st.Instance))) {
			runBrokerRebalance(ctx, st, typed)
		}
		return finishFleetOTAAfterPause(ctx, st, executeUpgradePause(ctx, dyn, typed, st))
	}
	if err := upgradeRollout(ctx, st, func() error {
		if err := runStreamed("Upgrading the instance's services", "helm upgrade", func() error {
			return helmInstall(ctx, st)
		}); err != nil {
			return err
		}
		// waitForAreasStep prints the progress line AND its terminator — the counts
		// ARE the terminator. Nothing goes around it: this call site used to open the
		// line itself and then print a bare `done.` on top of `done (12/12 ready).`,
		// and on the failure path a `failed.` on top of `timed out (3/12 ready).`.
		//
		// 🔴 AND WHAT IT IS HANDED IS A NAMESPACE, NOT AN INSTANCE. Unlike the bootstrap
		// path this one never runs stepRenderConfig, so it has no resolved namespace to
		// pass and reached for the instance id instead — the same string until an
		// instance's namespace gained a prefix, and after that a five-minute wait on a
		// namespace that does not exist, on every upgrade.
		if err := waitForAreasStep(ctx, typed, InstanceNamespace(st.Instance),
			"waiting for the services to roll over",
			areaReadyTimeout, areaReadyPollInterval); err != nil {
			return fmt.Errorf("waiting for the services: %w", err)
		}
		return nil
	}, func() error {
		// The services now run a responder that opens the broker's encrypted callout requests, so a
		// broker that was held back from encrypting is applied again, this time with the key. The
		// reconnects this causes are the broker's ordinary rolling restart: the responder reads both
		// forms throughout. See upgradexkey.go.
		if infra != nil && xkeyPending(st) {
			if err := stillHoldsTheCluster(ctx, st, "enabling callout encryption"); err != nil {
				return err
			}
			return enableCalloutEncryption(ctx, st, typed, dyn)
		}
		return nil
	}, func() error {
		// A Gateway with no certificate of its own is a green release, so it is waited on.
		return waitForGatewayCertificate(ctx, dyn, st)
	}); err != nil {
		return err
	}

	// 🔴 WHAT THE AREA HELD OUTSIDE THE RELEASE GOES LAST, AFTER ITS PODS ARE GONE. The Deployment
	// and the migration Job left with the rendering and the services have rolled over, so nothing
	// signs in as the area's login or reads its Secrets any more. A refusal here (the login owns
	// something, a Secret is not this instance's) ends the run Failed with the area already off
	// and everything it holds still in place; the re-run, once the cause is dealt with, finishes.
	var removalActions []string
	if st.AreaChange.Disabling() {
		if err := stillHoldsTheCluster(ctx, st, "removing disabled area resources"); err != nil {
			return err
		}
		doing(fmt.Sprintf("removing what %s left outside the release", st.AreaChange.Removed))
		acts, cerr := cleanupDisabledArea(ctx, typed, st)
		removalActions = acts
		if cerr != nil {
			return fail("removing what the area left outside the release", removalStopped(cerr, acts))
		}
		done()
	}

	// THE BROKER'S LEADERSHIP, EVEN AGAIN, only if the broker's pods were replaced. Last, once nothing is left to roll: a roll leaves the
	// server restarted last leading nothing, which costs latency on every upgrade that rolls the
	// broker. Warns and never fails: see brokerbalance.go.
	if !st.DryRun && brokerRolled(brokerBefore, brokerPodUIDs(ctx, typed, InstanceNamespace(st.Instance))) {
		if err := stillHoldsTheCluster(ctx, st, "rebalancing broker leadership"); err != nil {
			return err
		}
		runBrokerRebalance(ctx, st, typed)
	}

	// 🔴 WITH THE SWITCH OFF AND THE ROLLOUT DONE, no pod writes envelopes any more: this is the
	// moment each hot stream's newest sequence is the mark every envelope sits at or below. A
	// run that died before here leaves none, and the next run records one (a later mark is safe).
	if !st.DryRun && !overlayEnvelopesOn(st.ValuesOverlay) {
		if err := stillHoldsTheCluster(ctx, st, "recording envelope stream boundaries"); err != nil {
			return err
		}
		if err := settleEnvelopeMarks(ctx, dyn, st); err != nil {
			return err
		}
	}

	err = finishUpgradePhase(ctx, dyn, opts.Instance, st, upgradeClaim, nil)
	upgradeClaim = nil
	if err != nil {
		return err
	}

	if st.AreaChange.Disabling() {
		fmt.Println(color.HiGreenString("\nArea disabled."))
		sayAreaRemovalDone(out(ctx), st, removalActions)
	} else if st.AreaChange != nil {
		fmt.Println(color.HiGreenString("\nAreas enabled."))
		sayAreaChangeDone(out(ctx), st)
	} else {
		fmt.Println(color.HiGreenString("\nInstance upgraded."))
	}
	fmt.Printf("  %s %s\n", color.WhiteString("Services:"),
		color.GreenString(upgradeImages(st)))
	// 🔴 SAID BECAUSE THE OPERATOR IS THE ONE THING THIS COMMAND USED TO MOVE AND NO
	// LONGER DOES, and an operator who upgraded through the previous release has
	// every reason to assume it did. The check that let this run at all proved the
	// cluster's operator is the one this build expects — so naming it here is a
	// statement about what was verified, not about what was applied.
	fmt.Printf("  %s %s\n", color.WhiteString("Operator:"),
		color.GreenString("unchanged — the cluster's, already at this release"))
	sayUpgradeInfrastructure(st, opts)
	fmt.Printf("  %s %s\n", color.WhiteString("Front end:"), color.GreenString(sayFrontEnd(st)))
	sayUpgradeCredentialsKept(st, opts)
	sayIdentityIntroduced(out(ctx), st)
	sayAreaLoginsIntroduced(out(ctx), st)
	sayAboutSharedLogin(out(ctx), st)
	sayMqttFailClosedHint(out(ctx), st)
	return nil
}

// Check the deployed area before provisioning logins or recording the upgrade.
// The hook checks the database itself before running any migrations.
func precheckDeviceAffinityUpgrade(ctx context.Context, typed kubernetes.Interface, st *State) error {
	if !deviceAffinityOn(st) {
		return nil
	}
	areas, err := instanceAreas(st)
	if err != nil || !slices.Contains(areas, functionalarea.DeviceState) {
		return err
	}
	_, err = typed.AppsV1().Deployments(InstanceNamespace(st.Instance)).Get(ctx, deviceStateArea, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return errors.New("DeviceAffinityUpgradeRequiresExistingDeviceState: adding device-state during an upgrade " +
			"requires projection.deviceAffinity=off so the previous user-management pod can still purge tenants")
	}
	if err != nil {
		return fmt.Errorf("checking for the deployed device-state area: %w", err)
	}
	return nil
}

// appliesInfrastructure is whether this upgrade plans and applies the instance's
// message broker and event store: always, unless --skip-infrastructure said not to.
//
// 🔴 ONE READER OF THE FLAG. The plan, the closing summary and the rehearsal all ask
// this, so what the upgrade does and what it says it did cannot disagree — and the
// default, applying, is a value a test can hold rather than a branch only a cluster
// reaches (TestAnUpgradeAppliesTheInfrastructureUnlessToldNotTo).
func appliesInfrastructure(st *State) bool {
	return !st.SkipInfrastructure
}

// sayUpgradeInfrastructure closes a finished upgrade with what happened to the
// instance's broker and event store — and, when they were skipped, says so in yellow:
// an instance that keeps an older broker configuration must not read as fully moved.
func sayUpgradeInfrastructure(st *State, opts UpgradeOptions) {
	if !appliesInfrastructure(st) {
		fmt.Println(color.YellowString(
			"\nThis instance's message broker and event store were NOT applied (--skip-infrastructure)\n"+
				"and keep the configuration they were built with. Run `dcctl upgrade %s %s` without it\n"+
				"to apply them.", st.Provider, opts.Instance))
		// The services moved and the event store did not, so a reserve sized for one
		// event-management pod may now sit under two. Said rather than refused: it bites
		// only when analytics readers hold most of the store's connections during a
		// rollout, and the remedy is the run the sentence above already asks for.
		if p := persistenceFor(st); p.Replicas > 1 {
			fmt.Println(color.YellowString(
				"event-management now runs %d pods, and the event store's connection reserve was not\n"+
					"raised by this run: unless an earlier upgrade from this release applied the infrastructure,\n"+
					"it still counts one pod. Until one does, keep the analytics readers' connection_limit\n"+
					"values within what the raised reserve will allow (the SQL and BI access guide's\n"+
					"connection cap gives the figure).", p.Replicas))
		}
		return
	}
	fmt.Printf("  %s %s\n", color.WhiteString("Infrastructure:"),
		color.GreenString("the message broker and event store, applied from this release and healthy"))
}

// sayUpgradeDryRun is what a rehearsed upgrade says it would do.
//
// Its own function so what it says can be tested: Upgrade itself needs a cluster.
func sayUpgradeDryRun(st *State) {
	fmt.Println()
	if st.IngressControllerChange {
		if st.IngressControllerOverride == "" {
			wouldDo("clear the front-end choice recorded in the instance declaration (decide from the cluster again)")
		} else {
			wouldDo("record front end " + st.IngressControllerOverride + " in the instance declaration, so later upgrades keep it")
		}
	}
	if st.AreaChange != nil && len(st.AreaChange.Added) > 0 {
		wouldDo("deploy " + strings.Join(st.AreaChange.Added, ", ") + " at the version the instance is on")
	}
	if st.AreaChange.Disabling() {
		a := st.AreaChange.Removed
		wouldDo("undeploy " + a + " at the version the instance is on, keeping its schema and rows")
		wouldDo("delete the failed migration Jobs and pods " + a + " left behind, drop its database login " +
			areaRoleName(st.Instance, a) + " (refused, with nothing dropped, if it owns anything; switched to NOLOGIN first), and delete the Secrets " +
			strings.Join(disabledAreaSecretNames(st.Instance, a), ", "))
	}
	if !appliesInfrastructure(st) {
		wouldDo("leave this instance's message broker and event store as they are (--skip-infrastructure)")
	} else {
		wouldDo("apply this instance's message broker and event store from this release's " +
			"infrastructure configuration (the plan is listed above), and wait for both to be healthy")
	}
	wouldDo("recompose the instance configuration document from this release's chart, " +
		"keeping every credential the instance is running on")
	wouldDo("copy the existing instance root key to Secret " + rootKeySecretName(st.Instance) + " if it is absent")
	if len(st.ValuesOverlay) > 0 {
		wouldDo("apply the values overlay over the computed values")
	}
	wouldDo("upgrade the instance's Helm release")
	sayDryRunSharedLogin(stdConsole, st)
	// A rehearsal that hid this would rehearse a different run: see below.
	warnPreGeneratedSuperuser(stdConsole, st)
}

// sayUpgradeCredentialsKept closes a finished upgrade.
//
// 🔴 SAID OUT LOUD BECAUSE IT IS THE ONE THING THIS COMMAND NO LONGER LEAVES TO
// SOMEBODY ELSE, AND THE ONE THING NOBODY WOULD CHECK. It used to close by naming
// `helm upgrade` as the missing half; now it IS both halves, and the fact worth
// stating is the one an operator would otherwise have to take on trust — that a
// version change did not quietly become a credential change.
//
// Its own function so what it says can be tested: Upgrade itself needs a cluster.
func sayUpgradeCredentialsKept(st *State, opts UpgradeOptions) {
	reconcileUpgradeEscrow(st, st.Values["secretsRootKey"], opts)
	fmt.Println(color.WhiteString(
		"\nEvery credential this instance was running on was kept. An upgrade reads them and replaces\n" +
			"none, so nothing here rotated. The only thing it may create is a credential that did not exist\n" +
			"yet (a new login or key), and it keeps that one from then on."))
	// ...which, for an instance older than the generated superuser password, is also
	// the one thing that must not be read as good news. See warnPreGeneratedSuperuser.
	warnPreGeneratedSuperuser(stdConsole, st)
}

// resolveUpgradeImageSource settles the ONE image source both halves of this upgrade
// use: the declaration's, unless a flag overrode it.
//
// 🔴 IT IS ONE SOURCE BECAUSE A SPLIT ONE IS A SPLIT RELEASE. The operator's image was
// resolved from the flags alone, with dcctl's published defaults filling the gaps,
// while the services took theirs from the declaration — so an upgrade could move the
// controller to a published image and the services to a locally built one. A release
// is defined as one version across the images, the chart, the operator and this CLI.
//
// 🔴 THE UNPUBLISHED-VERSION REFUSAL IS THE LOAD-BEARING PART. A locally built dcctl
// carries DefaultImageVersion "dev", which names no image in any registry; deploying
// it manifests as an ImagePullBackOff on a controller nobody is watching, leaving the
// cluster on the old operator while this command reported success. Refusing here is
// the difference between a failed upgrade and a silent one.
//
// 🔴 IT DELEGATES RATHER THAN REPEATING. This and ResolveImageSource applied the same
// rules from two bodies once, and they had already drifted. Two resolvers that must
// agree are one resolver with two callers. What stays here is the MESSAGE, which is
// genuinely different — an upgrade names the release it is upgrading TO.
//
// fmt.Errorf, not fail(): fail() prints a red "failed." meant to close out an
// in-flight doing() line, and nothing has been started when this runs.
func resolveUpgradeImageSource(st *State) (ImageSource, error) {
	img, err := ResolveImageSource(st.ImageRegistry, st.ImageVersion, false)
	if err != nil {
		version := st.ImageVersion
		if version == "" {
			version = DefaultImageVersion
		}
		return ImageSource{}, fmt.Errorf(
			"resolving the images to upgrade to: this dcctl build has no pinned image version "+
				"(%q names no published image); pass --version <tag> to name the release you are "+
				"upgrading to, or --registry/--version together to point at images you built "+
				"yourself", version)
	}
	return img, nil
}

// upgradeImages is the image source an upgrade names, in words: the registry is
// user-supplied (--registry), so it is shown through installflow.RedactURL.
func upgradeImages(st *State) string {
	return fmt.Sprintf("%s/<area>:%s", installflow.RedactURL(st.ImageRegistry), st.ImageVersion)
}

// recordUpgradedVersion writes the version this upgrade is moving to back into the
// instance's declaration.
//
// 🔴 THE DECLARATION ONLY EVER RECORDED WHAT BOOTSTRAP WAS TOLD, AND THAT IS A
// SILENT ROLLBACK. WriteInstanceCR had exactly one caller — the bootstrap claim step
// — so `dcctl upgrade --version v1.3.0` moved every image and left the CR saying
// v1.2.0. Since applyUpgradeDeclaration takes the declaration as the DEFAULT and the
// flags as an override, the next flagless `dcctl upgrade` then read v1.2.0 and rolled
// every service AND the operator backwards, reporting success and correctly reporting
// that nothing had rotated. A version change that succeeds at moving an instance the
// wrong way is the worst shape this arc has found, and this is the second instance of
// it in the same verb.
//
// 🔴 IT IS WRITTEN BEFORE THE MOVE, NOT AFTER, AND THE ORDERING IS NOT A DETAIL.
// InstanceSpec is documented as the DESIRED state; the version an operator asked for
// becomes desired the moment they ask, so recording it afterwards would be filing an
// observation in a field that means intent. The failure modes decide it too, because
// both orderings have one and they are not equal:
//
//   - written FIRST, an upgrade that dies half-way leaves a declaration naming the
//     new version over a half-moved instance — and a flagless re-run reads it and
//     FINISHES the job. That is the resumable direction, and §5.1l measured a
//     half-failed upgrade being completed by exactly such a re-run.
//   - written LAST, the same failure leaves the old version declared over a half-moved
//     instance, and the flagless re-run rolls the moved half BACK. That is the defect
//     this function exists to remove, merely narrowed.
//
// It records the planned image source, area changes, values overlay, and settings
// requested by this run. The rest of the spec comes from the same live read used for the update.
// It takes the dynamic client rather than a kube context for the reason
// writeInstanceCR is split from WriteInstanceCR one file over: the refusals here —
// a declaration that vanished mid-run, a spec whose immutable half moved — are the
// part worth testing, and a branch that needs a live cluster to reach is a branch
// that goes untested. Upgrade already holds the client.
func recordUpgradedVersion(ctx context.Context, dyn dynamic.Interface, instance string, st *State) error {
	if st.DryRun {
		wouldDo(fmt.Sprintf("record %s:%s in the instance declaration",
			installflow.RedactURL(st.ImageRegistry), st.ImageVersion))
		if st.AreaChange != nil && len(st.AreaChange.Added) > 0 {
			wouldDo(fmt.Sprintf("record %s as enabled in the instance declaration",
				strings.Join(st.AreaChange.Added, ", ")))
		}
		if st.AreaChange.Disabling() {
			wouldDo(fmt.Sprintf("take %s out of the areas recorded in the instance declaration", st.AreaChange.Removed))
		}
		if st.MQTTWebSocketChange {
			wouldDo(fmt.Sprintf("record mqttWebSocket=%t in the instance declaration", mqttWebSocketEnabled(st)))
		}
		if st.MqttDeviceUplinksChange && st.MqttDeviceUplinks != nil {
			wouldDo(fmt.Sprintf("record mqttDeviceUplinks=%t in the instance declaration", *st.MqttDeviceUplinks))
		}
		if st.MqttFailClosedChange && st.MqttFailClosed != nil {
			wouldDo(fmt.Sprintf("record mqttFailClosed=%t in the instance declaration", *st.MqttFailClosed))
		}
		if st.FailedReplayChange {
			wouldDo(fmt.Sprintf("record failed-event replay as %s in the instance declaration, and stop "+
				"device-management and event-management together before the release",
				map[bool]string{true: "on", false: "off"}[st.FailedReplayActivation != 0]))
		}
		if st.TrustedProxiesChange {
			wouldDo(fmt.Sprintf("record trustedProxies=%s in the instance declaration", strings.Join(st.TrustedProxies, ",")))
		}
		if st.BrokerMaxConnectionsChange {
			wouldDo(fmt.Sprintf("record brokerMaxConnections=%d in the instance declaration", st.BrokerMaxConnections))
		}
		if st.MQTTExposureChange {
			wouldDo(fmt.Sprintf("record mqttExposure=%s host=%s in the instance declaration, and re-issue the broker certificate with the host", st.MQTTExposure, st.MQTTHost))
		}
		return nil
	}

	wrote, err := recordUpgradeDeclaration(ctx, dyn, instance, st, dcv1beta1.PhaseUpgrading)
	if err != nil || !wrote || (!st.MqttFailClosedChange && !st.MqttDeviceUplinksChange && !st.MQTTWebSocketChange) {
		return err
	}
	// 🔴 READ BACK WHAT THIS RUN ASKED TO KEEP. See verifyFailClosedRecorded.
	// 🔴 FROM HERE THE DECLARATION SAYS Upgrading, SO A FAILURE IS WRAPPED to tell Upgrade the phase
	// has to be closed out: giving the lock back and returning would strand it.
	back, err := readInstanceCR(ctx, dyn, instance)
	if err != nil {
		return &afterDeclarationWrite{err}
	}
	if back == nil {
		return &afterDeclarationWrite{fmt.Errorf("the declaration for instance %q disappeared right after this upgrade recorded its settings", instance)}
	}
	if st.MQTTWebSocketChange {
		if err := verifyMQTTWebSocketRecorded(st, back.Spec.MQTTWebSocket); err != nil {
			return &afterDeclarationWrite{err}
		}
	}
	if st.MqttFailClosedChange {
		if err := verifyFailClosedRecorded(st.MqttFailClosed, back.Spec.MQTTFailClosed); err != nil {
			return &afterDeclarationWrite{err}
		}
	}
	if st.MqttDeviceUplinksChange {
		if err := verifyDeviceUplinksRecorded(st.MqttDeviceUplinks, back.Spec.MQTTDeviceUplinks); err != nil {
			return &afterDeclarationWrite{err}
		}
	}
	return nil
}

// afterDeclarationWrite marks a failure of recordUpgradedVersion that came after the declaration
// was written, when it already says Upgrading.
type afterDeclarationWrite struct{ err error }

func (e *afterDeclarationWrite) Error() string { return e.err.Error() }
func (e *afterDeclarationWrite) Unwrap() error { return e.err }

func recordUpgradeDeclaration(ctx context.Context, dyn dynamic.Interface, instance string, st *State, phase string) (bool, error) {
	confirm := lockFence(st, "recording upgrade settings")
	var raw map[string]any
	var wrote bool
	err := retryInstanceCAS(ctx, instanceCAS{
		backoff:   retry.DefaultBackoff,
		retryable: apierrors.IsConflict,
		confirm:   confirm,
		read: func() (*dcv1beta1.Instance, error) {
			// Preserve the entry check even when there is no declaration write to fence.
			if err := confirm(ctx); err != nil {
				return nil, err
			}
			inst, obj, err := readInstanceCRObject(ctx, dyn, instance)
			if err != nil {
				return nil, err
			}
			if inst == nil {
				// The declaration was deleted since hydrateUpgradeState read it.
				return nil, fmt.Errorf(
					"the declaration for instance %q disappeared while this upgrade was starting, "+
						"so the version it is moving to cannot be recorded. Nothing has been applied; "+
						"re-run to start from a clean read", instance)
			}
			raw = obj
			return inst, nil
		},
		validate: func(_, inst *dcv1beta1.Instance) error {
			return validateUpgradePlan(instance, inst, st)
		},
		prepare: func(inst *dcv1beta1.Instance) (instanceWrite, error) {
			write, err := prepareUpgradeDeclaration(dyn, instance, inst, raw, st, phase)
			if err != nil || write == nil {
				return nil, err
			}
			return func(ctx context.Context) error {
				err := write(ctx)
				wrote = err == nil
				return err
			}, nil
		},
		missingVersion: func() error {
			return fmt.Errorf("the declaration for instance %q carries no resourceVersion; refusing to update it", instance)
		},
	})
	return wrote, err
}

func validateUpgradePlan(instance string, inst *dcv1beta1.Instance, st *State) error {
	if st.InstanceUID != "" && string(inst.UID) != st.InstanceUID {
		return fmt.Errorf("the declaration for instance %q was replaced while this upgrade was starting; re-run to start from a clean read", instance)
	}

	if err := checkRecoveryDeclaration(inst, false); err != nil {
		return err
	}
	// The skipped-minor check, other prechecks, and Helm values all use the original
	// plan. Check its inputs even when there would be no declaration update.
	planned := st.upgradeInputs
	if planned == nil {
		return fmt.Errorf("the upgrade for instance %q has no declaration plan. Re-run to plan the upgrade", instance)
	}
	if inst.Spec.ImageRegistry != planned.imageRegistry || inst.Spec.ImageVersion != planned.imageVersion ||
		inst.Spec.Profile != planned.profile || !slices.Equal(inst.Spec.ExtraFunctionalAreas, planned.extraAreas) {
		return fmt.Errorf("the image source or enabled areas in the declaration for instance %q changed while this upgrade was starting. "+
			"Re-run to plan from the new declaration", instance)
	}
	// 🔴 EVERY OTHER SETTING THE PLAN READ, TOO. The write below keeps the spec it just read and
	// changes only what this run asked for, but Helm values and the broker plan were built from
	// the spec read at the start: an MQTT fail-closed or device-uplink choice, trusted proxies
	// or the connection ceiling edited in between would be recorded as kept while the release
	// applied the earlier value.
	if !apiequality.Semantic.DeepEqual(planned.settings, planSettingsOf(inst.Spec)) {
		return fmt.Errorf("the declaration for instance %q changed while this upgrade was starting (a setting other than "+
			"the image source or areas, such as an MQTT or proxy choice). Nothing has been applied; "+
			"re-run to plan from the new declaration", instance)
	}
	// 🔴 AND THE SHARD GROUPS AND ANNOTATIONS THE RELEASE IS RENDERED FROM. A run that finished
	// in between with a new values overlay (and the shard groups it carries) leaves the image
	// and profile alone, so the checks above pass, and this run would deploy the overlay it read
	// while the declaration kept the newer one.
	if !apiequality.Semantic.DeepEqual(planned.shardGroups, inst.Spec.ShardGroups) ||
		!maps.Equal(planned.annotations, planAnnotationsOf(inst.Annotations)) {
		return fmt.Errorf("the declaration for instance %q changed while this upgrade was starting (its shard groups, "+
			"values overlay, egress allowance, front-end choice, failed-event replay or envelope record). Nothing has been applied; "+
			"re-run to plan from the new declaration", instance)
	}
	return nil
}

// prepareUpgradeDeclaration builds the version and settings update from the read
// that passed the plan check on this attempt.
func prepareUpgradeDeclaration(dyn dynamic.Interface, instance string, inst *dcv1beta1.Instance, raw map[string]any,
	st *State, phase string) (instanceWrite, error) {
	annotations := maps.Clone(inst.Annotations)
	if annotations == nil {
		annotations = map[string]string{}
	}
	if err := setUpgradeAnnotations(annotations, st); err != nil {
		return nil, err
	}
	areasMove := st.AreaChange != nil && !slices.Equal(inst.Spec.ExtraFunctionalAreas, st.EnableAreas)
	if inst.Spec.ImageRegistry == st.ImageRegistry && inst.Spec.ImageVersion == st.ImageVersion && !areasMove &&
		maps.Equal(inst.Annotations, annotations) &&
		!(st.MQTTWebSocketChange && !sameBoolPtr(inst.Spec.MQTTWebSocket, st.MQTTWebSocket)) &&
		!(st.MqttDeviceUplinksChange && !sameBoolPtr(inst.Spec.MQTTDeviceUplinks, st.MqttDeviceUplinks)) &&
		!(st.MqttFailClosedChange && !sameBoolPtr(inst.Spec.MQTTFailClosed, st.MqttFailClosed)) &&
		!(st.TrustedProxiesChange && !trustedProxiesRecorded(inst.Spec, st)) &&
		!(st.MQTTExposureChange && !mqttExposureRecorded(inst.Spec, st)) &&
		!(st.BrokerMaxConnectionsChange && inst.Spec.BrokerMaxConnections != int32(st.BrokerMaxConnections)) {
		// Already says what this run is about to do. Writing anyway would bump the
		// provenance annotations on every no-op re-apply, which makes
		// `last-applied-at` useless for the question it exists to answer.
		return nil, nil
	}

	spec := inst.Spec
	spec.ImageRegistry, spec.ImageVersion = st.ImageRegistry, st.ImageVersion
	// 🔴 THE AREA DELTA IS WRITTEN WITH THE VERSION, AND FOR THE SAME REASON. It is
	// what the next run reads its area set from (applyUpgradeDeclaration), so an area
	// `dcctl enable-area` deployed and did not record would be pruned by the next
	// ordinary upgrade — Helm deletes what leaves the manifest. Written before the
	// move, as the version is: a run that dies half-way leaves the area declared, and
	// the re-run finishes it rather than forgetting it.
	//
	// Only enable-area and disable-area record a new delta. Helm renders the area set
	// already resolved from this same planned delta.
	if areasMove {
		spec.ExtraFunctionalAreas = slices.Clone(st.EnableAreas)
	}
	// 🔴 THE FAIL-CLOSED CHOICE IS WRITTEN WITH THE VERSION, BEFORE THE MOVE, for the reason the
	// area delta is: a run that dies half-way leaves the choice declared and the flagless re-run
	// finishes it instead of rolling it back. ONLY when this run was given one -- a State that
	// merely read the declaration back never writes it away.
	if st.MQTTWebSocketChange {
		spec.MQTTWebSocket = copyBoolPtr(st.MQTTWebSocket)
	}
	if st.MqttDeviceUplinksChange {
		spec.MQTTDeviceUplinks = copyBoolPtr(st.MqttDeviceUplinks)
	}
	if st.MqttFailClosedChange {
		spec.MQTTFailClosed = copyBoolPtr(st.MqttFailClosed)
	}
	// The trusted proxies, written with the version for the same reason: the next run, and any
	// run that cannot read the nodes, finds what this one rendered.
	if st.TrustedProxiesChange {
		recordTrustedProxies(&spec, st)
	}
	// The MQTT exposure, written with the version for the same reason: a run that dies half-way
	// leaves it declared and the flagless re-run finishes it rather than forgetting it.
	if st.MQTTExposureChange {
		recordMQTTExposure(&spec, st)
	}
	if st.BrokerMaxConnectionsChange {
		spec.BrokerMaxConnections = int32(st.BrokerMaxConnections)
	}
	if err := ValidateInstanceSpec(spec); err != nil {
		return nil, err
	}
	if unknown := unknownDeclarationFields(raw); len(unknown) > 0 {
		return nil, errDeclarationFromNewerDcctl(instance, unknown)
	}
	inst.Annotations = annotations
	return prepareValidatedInstanceDecl(dyn, instance, inst, spec, st.DcctlVersion, phase, markCarried)
}

// setUpgradeAnnotations puts the choices an upgrade keeps in annotations into a: the values
// overlay, the envelope record, the development egress allowance, failed-event replay and the
// front-end choice.
//
// 🔴 THEY GO IN THE SAME WRITE AS THE VERSION. As writes of their own after it, a run that died in
// between left a declaration naming the new version and the OLD overlay, and the flagless re-run
// deployed exactly that: the setting the operator had asked for was gone, on a run that reported
// success.
func setUpgradeAnnotations(a map[string]string, st *State) error {
	if st.OperationUID != "" {
		a[dcv1beta1.AnnotationLastOperation] = st.OperationUID
	}
	// Turning envelopes on must be on record before the move that does it. See envelopedowngrade.go.
	if overlayEnvelopesOn(st.ValuesOverlay) {
		setEnvelopesEnabled(a, !st.EnvelopesResolvedOn)
	}
	if valuesOverlayChanges(st) {
		if err := setValuesOverlay(a, st.ValuesOverlay); err != nil {
			return err
		}
	}
	if st.DevAllowEgressChange {
		setOrDelete(a, AnnotationDevAllowEgress, strings.Join(st.DevAllowEgress, ","))
	}
	if st.FailedReplayChange {
		setOrDelete(a, AnnotationFailedReplayActivation, formatActivation(st.FailedReplayActivation))
	}
	if st.IngressControllerChange {
		setOrDelete(a, AnnotationIngressController, st.IngressControllerOverride)
	}
	return nil
}

// setOrDelete records value under key, or removes the key when there is nothing to record. It
// reports whether that changed anything.
func setOrDelete(a map[string]string, key, value string) bool {
	old, had := a[key]
	if value == "" {
		delete(a, key)
		return had
	}
	a[key] = value
	return !had || old != value
}

// finishUpgradePhase records how this upgrade ENDED on the declaration, and gives
// the cluster lock back afterwards.
//
// 🔴 IT IS THE HALF THAT WAS MISSING, AND WITHOUT IT THE PHASE IS WRITE-ONLY.
// `upgrade` wrote a phase on its way in and none on its way out, so the value an
// instance was left holding was whatever the last write happened to be — which is
// how every upgraded instance came to read Bootstrapping for good. A phase that is
// only ever entered describes a run that never ended, over an instance that is
// running fine.
//
// The rules the stamp follows — a fenced run writes nothing, a run that never held the
// lock does stamp, a teardown is never stamped over, and a run that ended well over an
// instance whose first bootstrap had not finished fails if its Ready cannot be recorded
// — are recordRunEnded's, shared with bootstrap so neither verb can keep one and drop
// another.
//
// 🔴 IT RETURNS WHAT THE COMMAND EXITS WITH, not just what the stamp did: the run's own
// error when it has one, and otherwise that last case — a Ready that could not be
// recorded over an unfinished instance. The merge lives here rather than in Upgrade's
// deferred call because Upgrade builds its clients from a kubeconfig and no test drives
// it; a merge that dropped this error there would let a successful upgrade exit 0 with
// the record still standing over the instance it made live, and nothing would notice.
func finishUpgradePhase(ctx context.Context, dyn dynamic.Interface, instance string, st *State, claim *Claim, runErr error) error {
	// Detached from the caller's cancellation, like recordRunEnded's own: Ctrl+C is
	// when giving the lock back matters most, and it is also when the run's context is
	// already dead.
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()

	var err error
	if claim != nil {
		defer claim.ReleaseSaying(cleanup, func(f string, a ...any) { out(ctx).println(color.YellowString(f, a...)) })
		if err := claim.ConfirmHeld(cleanup); err != nil {
			return errors.Join(runErr, fmt.Errorf("stopping before recording the upgrade outcome: %w", err))
		}
	}
	// A rehearsal recorded no Upgrading (recordUpgradedVersion returns early under
	// --dry-run), so it has nothing to close out and must write nothing.
	if !st.DryRun {
		// A crash may have left an earlier rotation pending. Even a retry
		// that fails before Helm must reconcile it before releasing the Lease.
		if st.pause != nil && st.pause.readyStamped {
			return runErr // Ready was stamped before done.
		}
		if st.pause == nil && runErr != nil && claim != nil && !errors.Is(runErr, ErrClaimLost) {
			runErr = restartAreasOnNewLogins(cleanup, claim.client, st, nil, runErr)
		}
		err = recordRunEnded(cleanup, dyn, "upgrade", instance, st, claim, runErr)
		// The renewal loop can also detect a takeover while the stamp is in flight.
		// After a failed rollout too: the loss is joined to the rollout's error, not dropped by it.
		if claim != nil {
			if lost := claim.cachedLoss(); lost != nil && !errors.Is(err, ErrClaimLost) {
				err = errors.Join(err, lost)
			}
		}
	}
	if runErr != nil {
		if err != nil {
			return errors.Join(runErr, err)
		}
		return runErr
	}
	return err
}

// deploymentRef names one Deployment in the rendered stream.
type deploymentRef struct{ namespace, name string }

func (d deploymentRef) String() string { return d.namespace + "/" + d.name }

// operatorDeployments picks the Deployments out of the rendered operator stream.
//
// Read from the manifests rather than hard-coded, for the reason the overlay is
// rendered at all: the namespace ("dc-k8s-system") and the name prefix ("dc-k8s-")
// are kustomize settings, and a copy of them here would be a second place to
// remember. A rename would then leave this command applying the new manifests and
// waiting on a Deployment that no longer exists — which reads as a hung upgrade,
// not as a stale constant.
func operatorDeployments(manifests []byte) ([]deploymentRef, error) {
	objs, err := apply.Decode(manifests)
	if err != nil {
		return nil, err
	}
	var refs []deploymentRef
	for _, o := range objs {
		if o.GetKind() != "Deployment" {
			continue
		}
		ns := o.GetNamespace()
		if ns == "" {
			// A Deployment is namespaced, so an empty namespace here means the
			// overlay stopped setting one and the object would land in whatever
			// namespace the client's context happens to name. Refuse rather than
			// guess: guessing writes a controller into someone else's namespace.
			return nil, fmt.Errorf("the rendered Deployment %q declares no namespace", o.GetName())
		}
		refs = append(refs, deploymentRef{namespace: ns, name: o.GetName()})
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].String() < refs[j].String() })
	return refs, nil
}

// waitForRollout blocks until every target Deployment has fully rolled onto its
// new pod template.
//
// 🔴 "AVAILABLE REPLICAS >= DESIRED" IS NOT A ROLLOUT CHECK AND MUST NOT BE USED
// HERE. It is true of the OLD pods, continuously, from before the apply until
// well into the rollout — so a wait written that way returns immediately and
// every time, and the command reports an upgrade that has not happened yet. The
// four conditions below are the ones `kubectl rollout status` uses, and each
// rules out a different way of passing early:
//
//   - ObservedGeneration >= Generation: the controller has SEEN the new template.
//     Without it the three status counts below are still describing the old one.
//   - UpdatedReplicas == desired: every replica has been recreated on it.
//   - Replicas == UpdatedReplicas: no old pod is still running.
//   - AvailableReplicas >= UpdatedReplicas: the new ones actually came up.
const rolloutPollInterval = 3 * time.Second

// deploymentRolledOut is that four-condition check, as one function, because two
// callers need it and a restatement is how the wrong one spreads. The naive form
// it replaces is not merely weaker — it is true of the pods the rollout is
// replacing, so a second copy written from memory reintroduces a check that
// passes before the work starts.
func deploymentRolledOut(d *appsv1.Deployment) bool {
	desired := int32(1)
	if d.Spec.Replicas != nil {
		desired = *d.Spec.Replicas
	}
	s := d.Status
	return s.ObservedGeneration >= d.Generation &&
		s.UpdatedReplicas == desired &&
		s.Replicas == s.UpdatedReplicas &&
		s.AvailableReplicas >= s.UpdatedReplicas
}

func waitForRollout(ctx context.Context, typed kubernetes.Interface, targets []deploymentRef, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	pulls := newPullWatch(imagePullGrace)
	for {
		pending := ""
		confirmed := 0 // rolled out, in the order they are checked, before the first that is not
		for _, t := range targets {
			d, err := typed.AppsV1().Deployments(t.namespace).Get(ctx, t.name, metav1.GetOptions{})
			if err != nil {
				pending = fmt.Sprintf("%s (%v)", t, err)
				break
			}
			if deploymentRolledOut(d) {
				confirmed++
				continue
			}
			if err := pulls.check(ctx, typed, d, time.Now()); err != nil {
				return err
			}
			desired := int32(1)
			if d.Spec.Replicas != nil {
				desired = *d.Spec.Replicas
			}
			s := d.Status
			pending = fmt.Sprintf("%s (%d/%d updated, %d available)",
				t, s.UpdatedReplicas, desired, s.AvailableReplicas)
			break
		}
		// An engine run reports what this look confirmed; a pass that stops at the
		// first pending Deployment has confirmed nothing about the ones after it.
		runFrom(ctx).gate(metricDeployments, installflow.UnitDeployments, sourceKubernetes,
			int64(confirmed), int64(len(targets)))
		if pending == "" {
			return nil
		}
		// The deadline is checked before sleeping, and the sleep is clamped to
		// what is left of it. A fixed poll interval slept first would overshoot
		// the caller's timeout by up to a whole interval — harmless at five
		// minutes, but it makes a short timeout unusable and it means the value
		// this function reports as the limit is not the limit it enforced.
		remaining := time.Until(deadline)
		if remaining <= 0 {
			if cause := pulls.lastFailure(); cause != "" {
				pending += "; " + cause
			}
			return fmt.Errorf("the rollout did not finish within %s: %s", timeout, pending)
		}
		wait := rolloutPollInterval
		if remaining < wait {
			wait = remaining
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

// imagePullGrace is how long a pod of the Deployment's CURRENT revision may keep
// failing to pull its image, with no sign the image is missing, before the wait gives
// up on it. A var so tests can shorten it.
var imagePullGrace = 90 * time.Second

// permanentPullMarkers are the fragments a kubelet/runtime pull error carries when
// the image will not appear by retrying: the tag or repository does not exist, or the
// registry refuses this cluster. Anything else (a timeout, a reset connection, a
// registry rate limit) is retried by the kubelet and may yet succeed.
var permanentPullMarkers = []string{
	"not found", "manifest unknown", "name unknown", "repository does not exist",
	"unauthorized", "denied", "forbidden", "invalid reference format",
}

// pullWatch follows image-pull failures across the polls of one rollout wait, so
// the wait can stop early on an image that will never arrive — a mistyped tag or
// registry, the usual cause — and name it, instead of spending the whole timeout
// and ending in a message that names no cause.
//
// 🔴 IT MUST NOT ABORT A ROLLOUT THAT WOULD HAVE SUCCEEDED, which is why it is not a
// one-shot look at the waiting reason:
//   - ErrImagePull / ImagePullBackOff are ALSO what a transient failure looks like —
//     a registry blip, a rate limit, a large image timing out on a slow link before
//     the kubelet's next attempt succeeds. Those are only given up on after they have
//     persisted for the grace period; only InvalidImageName, or a pull error that says
//     the image is missing or refused, stops the wait at once.
//   - Only pods of the Deployment's CURRENT ReplicaSet count. A re-run that corrects
//     a bad --version starts a new revision while the previous attempt's pods are
//     still in ImagePullBackOff; reading those would fail the corrected run for the
//     mistake it is fixing.
type pullWatch struct {
	grace     time.Duration
	firstSeen map[string]time.Time // pod UID/container -> first poll seen failing
	last      string               // the most recent failure seen, for the timeout message
}

func newPullWatch(grace time.Duration) *pullWatch {
	return &pullWatch{grace: grace, firstSeen: map[string]time.Time{}}
}

// lastFailure is the most recent pull failure seen, or "" when there was none.
func (w *pullWatch) lastFailure() string { return w.last }

// check answers non-nil when a pod of the Deployment's current revision cannot pull
// its image and will not: permanently, or for longer than the grace period. Anything
// it cannot read or attribute answers nil — the wait's own polling and timeout cover
// a cluster that cannot be read.
func (w *pullWatch) check(ctx context.Context, typed kubernetes.Interface, d *appsv1.Deployment, now time.Time) error {
	pods, ok := currentRevisionPods(ctx, typed, d)
	if !ok {
		return nil
	}
	failing := map[string]bool{}
	for _, p := range pods {
		statuses := append(append([]corev1.ContainerStatus{}, p.Status.InitContainerStatuses...), p.Status.ContainerStatuses...)
		for _, cs := range statuses {
			wt := cs.State.Waiting
			if wt == nil {
				continue
			}
			switch wt.Reason {
			case "ImagePullBackOff", "ErrImagePull", "InvalidImageName":
			default:
				continue
			}
			key := string(p.UID) + "/" + p.Name + "/" + cs.Name
			failing[key] = true
			if _, seen := w.firstSeen[key]; !seen {
				w.firstSeen[key] = now
			}
			w.last = fmt.Sprintf("%s/%s pod %s cannot pull %q (%s: %s)",
				d.Namespace, d.Name, p.Name, cs.Image, wt.Reason, wt.Message)
			permanent := wt.Reason == "InvalidImageName" || isPermanentPullError(wt.Message)
			if permanent || now.Sub(w.firstSeen[key]) >= w.grace {
				return fmt.Errorf("%s/%s cannot start: the image %q cannot be pulled (%s: %s) - "+
					"check that the tag exists in the registry and that --registry and --version are right",
					d.Namespace, d.Name, cs.Image, wt.Reason, wt.Message)
			}
		}
	}
	// A container that is no longer failing — pulling again, or started — has
	// recovered; its clock starts over if it fails again.
	for key := range w.firstSeen {
		if !failing[key] {
			delete(w.firstSeen, key)
		}
	}
	return nil
}

func isPermanentPullError(msg string) bool {
	m := strings.ToLower(msg)
	for _, marker := range permanentPullMarkers {
		if strings.Contains(m, marker) {
			return true
		}
	}
	return false
}

// revisionAnnotation is the Deployment controller's revision stamp, carried by the
// Deployment and by each of its ReplicaSets.
const revisionAnnotation = "deployment.kubernetes.io/revision"

// currentRevisionPods lists the pods of the ReplicaSet the Deployment is rolling
// onto. ok is false when that ReplicaSet cannot be identified yet — the controller
// has not observed the new template, or not created its ReplicaSet — in which case
// there is nothing current to judge.
func currentRevisionPods(ctx context.Context, typed kubernetes.Interface, d *appsv1.Deployment) ([]corev1.Pod, bool) {
	if d.Spec.Selector == nil || d.Status.ObservedGeneration < d.Generation {
		return nil, false
	}
	rev := d.Annotations[revisionAnnotation]
	if rev == "" {
		return nil, false
	}
	selector := metav1.FormatLabelSelector(d.Spec.Selector)
	rsets, err := typed.AppsV1().ReplicaSets(d.Namespace).List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		return nil, false
	}
	hash := ""
	for _, rs := range rolloutReplicaSetsByDeployment(rsets.Items)[d.UID] {
		if rs.Annotations[revisionAnnotation] != rev {
			continue
		}
		hash = rs.Labels[appsv1.DefaultDeploymentUniqueLabelKey]
		break
	}
	if hash == "" {
		return nil, false
	}
	pods, err := typed.CoreV1().Pods(d.Namespace).List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		return nil, false
	}
	var out []corev1.Pod
	for _, p := range pods.Items {
		if p.Labels[appsv1.DefaultDeploymentUniqueLabelKey] == hash {
			out = append(out, p)
		}
	}
	return out, true
}

func announceUpgradeContext(kubeContext string) {
	fmt.Printf("  %s %s\n", color.WhiteString("Context:"), color.GreenString("%s", operatorValue(kubeContext)))
}

// takeUpgradeClaim takes the cluster lock for an upgrade and then asks recheck, under the lock,
// whether the cluster is still one this dcctl may write to. It REFUSES when either fails, with
// nothing written: the lock is given back if the recheck refuses.
func takeUpgradeClaim(ctx context.Context, kubeContext, instance string, recheck func(context.Context) error) (*Claim, error) {
	ns, typed, err := claimClientsFor(kubeContext)
	if err != nil {
		return nil, fmt.Errorf("could not take the cluster lock before upgrading: %w. Nothing has been changed", err)
	}
	claim, err := acquireClaimFor(ctx, typed, ns, instance, kubeContext)
	if err != nil {
		return nil, fmt.Errorf("%w\n  Nothing has been changed. A run that was killed leaves the lock behind: take it "+
			"with `dcctl instances reclaim` (it waits a lease duration and asks you to type the holder back). A run "+
			"that is still alive keeps renewing and cannot be reclaimed: stop that process first", err)
	}
	if err := recheck(ctx); err != nil {
		giveBackUpgradeClaim(ctx, claim)
		return nil, err
	}
	if err := claim.ConfirmHeld(ctx); err != nil {
		giveBackUpgradeClaim(ctx, claim)
		return nil, fmt.Errorf("stopping before writing the upgrade declaration: %w", err)
	}
	return claim, nil
}

// giveBackUpgradeClaim releases a claim that finishUpgradePhase does not yet own, on a context the
// caller's cancellation does not reach. A nil claim (a dry run) is nothing to give back.
func giveBackUpgradeClaim(ctx context.Context, claim *Claim) {
	if claim == nil {
		return
	}
	release, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	claim.ReleaseSaying(release, func(f string, a ...any) { out(ctx).println(color.YellowString(f, a...)) })
}

// The seams takeUpgradeClaim takes the lock through, so its refusals are reachable without a cluster.
var (
	claimClientsFor     = ClaimClients
	acquireClaimFor     = AcquireClaim
	upgradeClients      = installClients
	upgradeHydrateState = hydrateUpgradeState
)

// brokerExpiryUnverified reports whether the broker's certificate expiry cannot be published yet
// because the servers' StatefulSet is gone (deleted to grow its volume): the renewal skipped the
// restart, and the published date means "the Secret's certificate, once the broker serves it".
func brokerExpiryUnverified(st *State) bool { return len(st.OrphanedClaims) > 0 }

// recheckInstallRecord re-reads the install record under the cluster lock and refuses an upgrade
// whose plan was made against a different one: an install that completed, restarted or rewrote
// it between hydration and the lock leaves the plan describing a cluster that is no longer there.
func recheckInstallRecord(ctx context.Context, typed kubernetes.Interface, st *State, installCommand string) error {
	rec, err := readInstallRecord(ctx, typed, st.ClusterUID)
	if err != nil {
		return refuseUninstalled(err, installCommand)
	}
	before, _ := json.Marshal(st.Install)
	now, _ := json.Marshal(rec)
	if st.Install == nil || !bytes.Equal(before, now) {
		return fmt.Errorf("the install record of this cluster changed while this upgrade was starting (an install ran " +
			"or finished). Nothing has been changed; re-run `dcctl upgrade` to plan from the new record")
	}
	return nil
}

// refuseNoInstanceDefinition says what prepares a cluster whose Instance definition is not there.
//
// 🔴 A CLUSTER WITHOUT THE DEFINITION HAS NO OPERATOR, and the storage error alone says nothing of
// what puts one there: this gives the same remedy the declaration read gives an uninstalled cluster.
func refuseNoInstanceDefinition(err error, installCommand string) error {
	if apierrors.IsNotFound(err) {
		return fmt.Errorf("this cluster is not ready for instances, because the operator's Instance definition is not "+
			"on it (%w).\n  Prepare it once with:\n\n    %s", err, installCommand)
	}
	return err
}

// plannedLocallyError preserves the refusal and reports the actual cleanup
// outcome. The modules and legacy state live one level above the tofu root.
type plannedLocallyError struct {
	err       error
	rootdir   string
	cleanup   string
	rehearsal bool
}

func (e *plannedLocallyError) Error() string {
	cleanup := e.cleanup
	if cleanup == "" {
		cleanup = "created no saved plan"
	}
	dir := filepath.Dir(e.rootdir)
	note := fmt.Sprintf("Planning may have rewritten OpenTofu configuration, modules and variable files, "+
		"moved state and deleted superseded *.tf files under %q. Cleanup left those changes in place. This run %s",
		dir, cleanup)
	if e.rehearsal {
		note = "The temporary rehearsal directory was removed. The instance's files were left in place."
	}
	msg := strings.ReplaceAll(e.err.Error(), dir, operatorValue(dir))
	if !strings.Contains(strings.ToLower(msg), "nothing has been changed") {
		return msg + "\n  This plan was not applied. " + note
	}
	return strings.NewReplacer("Nothing has been changed", "This plan was not applied",
		"nothing has been changed", "this plan was not applied").Replace(msg) + "\n  " + note
}

func (e *plannedLocallyError) Unwrap() error { return e.err }
