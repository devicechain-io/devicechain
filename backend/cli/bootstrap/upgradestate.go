// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"slices"
	"strings"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/fatih/color"
	"k8s.io/client-go/kubernetes"

	"github.com/devicechain-io/dcctl/internal/installflow"
)

// hydrateUpgradeState rebuilds the State an upgrade acts on, entirely from what the
// cluster already holds.
//
// 🔴 FOUR SOURCES, AND WHICH ONE ANSWERS WHICH QUESTION IS NOT INTERCHANGEABLE:
//
//   - THE DECLARATION says what this instance IS — profile, topology, exposure, the
//     areas it runs. It is the only source that records intent rather than
//     consequence, which is why an upgrade reads shape from it and not from the
//     objects that shape produced.
//   - THE CONFIG DOCUMENT holds the credentials the SERVICES are running on: the
//     broker's authority and logins, the cross-service secret, the secret-store root
//     key. Recomposing it is the job; reading it is how the recomposition keeps
//     meaning the same instance.
//   - THE dcctl-OWNED SECRETS hold what the INFRASTRUCTURE was built from — the
//     database owner passwords above all, which the document also carries but which
//     the Secret is authoritative for. See reuseMintedCredential.
//   - THE PREVIOUS RELEASE holds the handful of values that came out of the last
//     infrastructure apply, which this verb falls back on when it does not apply the
//     infrastructure itself (--skip-infrastructure). See carryForwardFromRelease.
//
// What the infrastructure apply needs beyond these — the broker's hashes, the live
// archive path, the volume sizes — is read by settleUpgradeInfraInputs, after this and
// only when the apply is going to run.
//
// 🔴 AND THE ORDER MATTERS. The OPERATOR is checked before anything else, because
// with no Instance CRD there can be no declaration and the declaration's refusal
// would blame a name that is correct — see the "0." block below. After that the
// declaration is read before the credentials, because a missing declaration is the
// cheapest, clearest refusal available: reading credentials first would report a
// missing Secret on an instance that does not exist.
func hydrateUpgradeState(
	ctx context.Context,
	typed kubernetes.Interface,
	provider Provider,
	binding ClusterBinding,
	opts UpgradeOptions,
) (*State, error) {
	st := &State{
		Instance:     opts.Instance,
		KubeContext:  binding.KubeContext,
		Binding:      binding,
		Provider:     provider.Name(),
		DryRun:       opts.DryRun,
		DcctlVersion: opts.DcctlVersion,
		Values:       map[string]string{},

		SkipInfrastructure: opts.SkipInfrastructure,
	}

	// 0. THE OPERATOR, AND IT COMES FIRST FOR A REASON THAT IS NOT PRIORITY.
	//
	// 🔴 A MISSING CRD MAKES EVERY LATER REFUSAL LIE. The declaration read below
	// asks the cluster for an Instance; with no Instance CRD installed, that comes
	// back NotFound and is reported as "instance %q is not declared — check the
	// name". The name is fine. The cluster has no operator. Sending an operator to
	// re-check a correct name, during an upgrade, is advice they cannot act on.
	//
	// 🔴 AND IT IS BEFORE ANYTHING Upgrade DEFERS. Once Upgrade has called
	// recordUpgradedVersion the declaration may say Upgrading, and from that point
	// every exit has to stamp a terminal phase; a refusal made after it would write
	// Failed over an instance nothing had touched. Everything in this function runs
	// ahead of both, which is why the refusal lives here rather than in Upgrade.
	//
	// 🔑 THIS IS WHERE THE ONE-COMMAND UPGRADE ENDS. `dcctl upgrade` used to apply
	// the operator itself, so it could move a cluster and an instance together. It
	// moved the cluster for every OTHER instance at the same time, which is what it
	// no longer does.
	// Through the seam for the reason the declaration read below uses one: what this
	// selects is WHICH refusal an operator gets, and every other part of that
	// decision is exercisable without a cluster. Reading around the seam would leave
	// the wiring between the check and the refusal the one piece no test could reach.
	if err := requireOperatorFor(ctx, binding.KubeContext, "an upgrade",
		InstallCommand(provider.Name(), binding)); err != nil {
		return nil, err
	}
	// 🔴 THE OPERATOR'S IDENTITY DIGESTS ITS DEFINITIONS ONLY, so a cluster still on the previous
	// release's controller passes the check above whenever a release left the definitions alone.
	// The install record says which dcctl last finished the cluster-level install. See
	// upgradeorder.go.
	if err := refusePendingOperationFor(ctx, binding.KubeContext, opts.Instance, "an upgrade"); err != nil {
		return nil, err
	}
	if err := requireInstallOrderFor(ctx, typed, opts.DcctlVersion,
		InstallCommand(provider.Name(), binding)); err != nil {
		return nil, err
	}

	// 1. THE DECLARATION.
	//
	// 🔑 THROUGH THE SEAM step_claim.go ALREADY DECLARES, not through ReadInstanceCR
	// directly. What this read selects is WHICH refusal an operator gets, and every
	// other part of that decision is exercisable without a cluster — so reading around
	// the seam would leave the wiring between the read and the refusal the one piece no
	// test could reach. A second seam over the same function was the alternative, and
	// two indirections for one call are how the two ends up stubbed in a test while the
	// other keeps calling the cluster.
	inst, err := readInstanceDeclaration(ctx, binding.KubeContext, opts.Instance)
	if err != nil {
		return nil, err
	}
	if inst == nil {
		// 🔴 NOT "SO BOOTSTRAP IT". An upgrade is asked for by an operator who
		// believes they have an instance, and the useful answer says which of the
		// things went wrong rather than offering to build something.
		//
		// 🔴 AND "NO DECLARATION" IS NOT ONE SITUATION. It is a name nobody installed,
		// or it is an instance that is running right here and was built before dcctl
		// recorded declarations — the second reachable by every operator on the
		// previous release, and given the first one's advice ("check the name") it is
		// advice they cannot act on, about a name that is correct. See
		// undeclaredInstanceRefusal.
		return nil, refuseUndeclaredInstance(ctx, provider.Name(), binding.KubeContext, opts.Instance)
	}
	// 🔴 AN INSTANCE PART-WAY THROUGH BEING DESTROYED IS NOT ONE TO MOVE, AND THE
	// VERSION-CHANGING CASE WAS ALREADY COVERED WHILE THE ORDINARY ONE WAS NOT.
	// recordUpgradedVersion reaches writeInstanceCR, which refuses a declaration reading
	// Destroying — but only when the version actually MOVES. A flagless re-run, which is
	// what an operator types after an upgrade that failed, matches the declared version
	// and returns from that function before ever reaching the refusal; the terminal stamp
	// registered immediately after it still fires, so such a run erased the Destroying
	// and declared the instance Ready. finishUpgradePhase now declines that write too;
	// this is the half that stops the upgrade from starting at all.
	//
	// 🔴 HERE, AND BEING HERE IS LOAD-BEARING. From the terminal stamp's registration
	// onwards every exit from Upgrade writes a phase, so a refusal made after it would
	// overwrite the very value it refused over.
	// TestTheTeardownRefusalIsMadeBeforeTheUpgradeCanStampAnyPhase holds the order.
	if err := refuseUnfinishedTeardown(opts.Instance, inst); err != nil {
		return nil, err
	}
	if err := applyUpgradeDeclaration(st, inst, opts); err != nil {
		return nil, err
	}
	// The trusted proxies: this run's flag, else the declaration's explicit list, else the
	// cluster's pod range as the nodes report it now. Settled while nothing has been written.
	if err := applyTrustedProxies(ctx, st, typed, inst.Spec.TrustedProxies, inst.Spec.TrustedProxiesExplicit,
		opts.TrustedProxies); err != nil {
		return nil, err
	}
	// The operator's tuning overlay: the one this run was given, or else the one the
	// declaration records. Settled here, before anything is written, so a recorded overlay
	// this release no longer accepts stops the run while nothing has moved.
	if err := applyUpgradeValuesOverlay(st, inst, opts); err != nil {
		return nil, err
	}
	// The front end this run renders: the choice the declaration records (an operator's
	// --ingress-controller, kept by every later upgrade), else what the cluster runs; off the
	// Ingress objects by --drop-legacy-ingress. After the overlay, which the answer retires keys from.
	if err := applyIngressControllerChoice(st, inst, opts); err != nil {
		return nil, err
	}
	if err := settleFrontEndForRun(ctx, st, opts.checkV2Readiness()); err != nil {
		return nil, err
	}
	// 🔴 JUDGED ON EVERY UPGRADE THAT LEAVES MQTT EXPOSED, not only the one that turns it on: a
	// later change to the front end (--ingress-controller nginx would strand a gateway-mode route)
	// or a Traefik that lost its 8883 entrypoint must stop the run here, before the broker
	// certificate is renewed or anything is written.
	if !st.DryRun && st.MQTTExposure != "" && st.MQTTExposure != MQTTExposureNone {
		if err := settleMQTTExposurePrereqs(ctx, st); err != nil {
			return nil, err
		}
		if err := precheckMQTTHostCertificate(ctx, typed, st); err != nil {
			return nil, err
		}
	}
	// An upgrade over an instance whose first bootstrap never finished (the document
	// written, then Helm or readiness failed) is let through: it runs the same Helm
	// upgrade and readiness gate against the same document, and its Ready removes the
	// record. Which makes that Ready correctness rather than courtesy — see
	// recordRunEnded, which reads this.
	st.UnfinishedBootstrap = bootstrapUnfinished(inst)

	// 2. THE CONFIG DOCUMENT.
	deployed, err := lookupDeployedInstance(ctx, binding.KubeContext, opts.Instance)
	if err != nil {
		return nil, fmt.Errorf("reading the configuration instance %q is running on: %w", opts.Instance, err)
	}
	if deployed == nil {
		// 🔴 A DECLARATION WITH NO DOCUMENT IS A BOOTSTRAP THAT DIED BEFORE ITS
		// EIGHTH STEP. The declaration lands at step 5 and the document at step 8
		// (NewDefaultPipeline), so this state is reachable and it is not an upgrade's
		// to repair: the
		// credentials the half-built instance is holding were never written down
		// anywhere this verb reads.
		return nil, fmt.Errorf(
			"instance %q is declared but has no configuration document, so it was never "+
				"finished — there is no running instance here to upgrade. Complete the bootstrap, "+
				"or destroy the instance and build it again", opts.Instance)
	}
	// The deployed document still says observe (v1.3 opt-out). dcctl writes that document, so an explicit
	// --reset-values or replacing --values recomposes it without the key; a flagless run would rewrite it
	// unchanged from the recorded overlay and is refused here, before anything is changed.
	if deployed.Infrastructure.TokenAudience.Enforcement == "observe" && !st.ValuesOverlayIntent {
		return nil, fmt.Errorf("the deployed instance configuration document for instance %q sets "+
			"infrastructure.tokenAudience.enforcement to observe, which v1.4 refuses. Re-run `dcctl upgrade` with "+
			"`--values <file without the key>` or `--reset-values`. Nothing has been changed", opts.Instance)
	}
	if err := precheckUnscopedClientCredentials(ctx, typed, st, deployed.Infrastructure.TokenAudience); err != nil {
		return nil, err
	}
	st.FromImageVersion = inst.Spec.ImageVersion
	st.EnvelopesEnabledAt = inst.Annotations[AnnotationEnvelopesEnabledAt]
	st.EnvelopesOffMarks = inst.Annotations[AnnotationEnvelopesOffMarks]
	st.EnvelopesResolvedOn = envelopesOn(deployed.Infrastructure.Messaging.Envelopes)
	st.EnvelopeSwitches = envelopeSwitchNames(deployed.Infrastructure.Messaging.Envelopes)
	// The MQTT 5 Preview's activation lives in its own login Secrets, not in the document (v1.13 pods
	// parse that strictly), so it is read back from them before its logins are settled below.
	missingPreviewSecrets, err := readMQTT5PreviewLogins(ctx, typed, st)
	if err != nil {
		return nil, fmt.Errorf("instance %q: %w. Nothing has been changed", opts.Instance, err)
	}
	// Use broker, Helm and workload evidence to settle the Preview's credentials before anything
	// is minted, rendered or applied.
	brokerPreview, err := readDeployedMQTT5Preview(ctx, typed, opts.Instance)
	if err != nil {
		return nil, fmt.Errorf("instance %q: %w. Nothing has been changed", opts.Instance, err)
	}
	if err := checkMQTT5PreviewRecovery(ctx, typed, st, missingPreviewSecrets, brokerPreview); err != nil {
		return nil, fmt.Errorf("instance %q: %w. Nothing has been changed", opts.Instance, err)
	}
	if st.Values[mqtt5PreviewGenerationValue] != "" {
		for _, name := range missingPreviewSecrets {
			fmt.Println(color.YellowString("MQTT 5 Preview is preparing a login for missing Secret %s.", name))
		}
	}
	if err := applyDeployedInfrastructure(st, deployed); err != nil {
		return nil, fmt.Errorf("reading instance %q's broker credentials: %w", opts.Instance, err)
	}
	// An exposure over a broker that is not known to terminate TLS is refused here, while nothing
	// has been written. The outputs of this run's infrastructure apply are the authority and are
	// checked again when they are read; this is the early read of the same fact from the live
	// document, so a plain refusal comes before anything is written.
	delete(st.Values, brokerTLSObservedKey)
	if err := refuseSkipInfrastructureWhileExposed(st); err != nil {
		return nil, fmt.Errorf("instance %q: %w. Nothing has been changed", opts.Instance, err)
	}
	if deployed.Infrastructure.Nats.Tls.Enabled {
		st.Values[brokerTLSObservedKey] = "true"
	}
	if err := requireBrokerTLSForMQTTExposure(st); err != nil {
		return nil, fmt.Errorf("instance %q: %w. Nothing has been changed", opts.Instance, err)
	}
	if err := refuseNoSystemLogin(opts.Instance, st); err != nil {
		return nil, err
	}
	// Whether this run keeps, introduces around or retires the shared broker login. Decided from the
	// instance it starts from, here, before anything is written, so the plan, the dry run and the
	// apply all read the one answer.
	noteStartPhase(st, inst)
	decideSharedLogin(ctx, st)
	if err := checkSharedLoginHasSuccessors(st); err != nil {
		return nil, fmt.Errorf("instance %q: %w. Nothing has been changed", opts.Instance, err)
	}

	// 3. THE SECRETS.
	//
	// The shared credentials belong to the CLUSTER, so reading them back needs its
	// identity. Read live rather than from the local instance record: this command is
	// talking to the cluster anyway, and a record written on another machine — or
	// never written, before dcctl kept one — is not a better witness than the cluster.
	if st.ClusterUID, err = ClusterUID(ctx, typed); err != nil {
		return nil, fmt.Errorf("identifying the cluster instance %q runs on, to read the "+
			"credentials it shares: %w", opts.Instance, err)
	}
	// 🔴 AN UPGRADE MOVES AN INSTANCE ON A CLUSTER `dcctl install` PREPARED, and refuses
	// one that was not: an instance built before the install existed is a
	// recreate, not an upgrade, and the refusal says what prepares the cluster.
	rec, err := readInstallRecord(ctx, typed, st.ClusterUID)
	if err != nil {
		return nil, refuseUninstalled(err, InstallCommand(provider.Name(), binding))
	}
	// 🔴 AND WHICH SHARED CREDENTIALS EXIST IS THE INSTALL'S ANSWER, NOT THE DECLARATION'S.
	// The declaration does not record where the cluster archives, so read from it an
	// off-site archive looks like the in-cluster store, and the upgrade would refuse
	// over an object-store credential that never existed. The instance's own shape still
	// comes from its declaration: only the predicates read this.
	st.Install = rec
	if st.Credentials, err = readInstanceCredentials(ctx, typed, st); err != nil {
		return nil, err
	}

	return st, nil
}

// firstUnscopedEnforceRelease is the first release whose services accept
// tokenAudience.unscopedClientCredentials: enforce. An earlier pod refuses to start with it.
const firstUnscopedEnforceRelease = "v1.18.0"

// predatesUnscopedEnforce is whether version names a release below firstUnscopedEnforceRelease. A
// tag that cannot be ordered as a release (a local build) is not judged, as in the other checks.
func predatesUnscopedEnforce(registry, version string) bool {
	tag, _, _ := strings.Cut(version, "@")
	release, ok := parseRelease(tag)
	first, _ := releaseCore(firstUnscopedEnforceRelease)
	return ok && orderableOn(registry, tag) && compareCore(release.core, first) < 0
}

// precheckUnscopedClientCredentials refuses to turn enforce on unless every pod already runs the
// images this run keeps, and those images accept the value.
//
// It compares the settled overlay with the deployed document. Staying on the same images is not
// enough by itself: an upgrade without --version keeps the declared release, which can be one that
// refuses the value. And the declaration can already name the new images after an interrupted
// upgrade, so every pod is checked too.
func precheckUnscopedClientCredentials(ctx context.Context, typed kubernetes.Interface, st *State, deployed config.TokenAudienceConfiguration) error {
	target, _ := nestedString(effectiveOverlay(st), "instance", "config", "infrastructure", "tokenAudience", "unscopedClientCredentials")
	if target != string(config.TokenAudienceEnforce) || deployed.EffectiveUnscopedClientCredentials() == config.TokenAudienceEnforce {
		return nil
	}
	const remedy = "Pods older than " + firstUnscopedEnforceRelease + " cannot start with " +
		"tokenAudience.unscopedClientCredentials set to enforce. First run `dcctl upgrade` with `--version` " +
		"(" + firstUnscopedEnforceRelease + " or later), any `--registry` change, and the setting at observe, and wait for " +
		"all pods to roll out. Then run `dcctl upgrade` again with the setting at enforce, at the same version and " +
		"registry. Set it in the `--values` file each time, and keep your other settings in that file: it replaces " +
		"the recorded one. Nothing has been changed"
	if predatesUnscopedEnforce(st.ImageRegistry, st.ImageVersion) {
		return fmt.Errorf("cannot enable OAuth enforcement: this upgrade leaves instance %q on %s. %s", st.Instance, st.ImageVersion, remedy)
	}
	if st.ImageVersion != st.upgradeInputs.imageVersion || normalizeRegistry(st.ImageRegistry) != normalizeRegistry(st.upgradeInputs.imageRegistry) {
		return fmt.Errorf("cannot enable OAuth enforcement while changing service images. %s", remedy)
	}
	pods, err := runningAreaPods(ctx, typed, st.Instance)
	if err != nil {
		return fmt.Errorf("cannot verify the image rollout: %w. %s", err, remedy)
	}
	for i := range pods {
		pod := &pods[i]
		area := pod.Labels[areaLabel]
		image := areaImage(pod.Spec.Containers, area)
		want := area + ":" + st.ImageVersion
		if pin, ok := st.releaseImagePins[area]; ok {
			want = pin.Repository + ":" + st.ImageVersion + "@" + pin.Digest
		} else if !strings.Contains(st.ImageVersion, "@") {
			// A same-release repair can carry the installed digest pin.
			image, _, _ = strings.Cut(image, "@")
		}
		if !matchesIndexRef(image, st.ImageRegistry, want) {
			return fmt.Errorf("pod %q is not on the target image. %s", pod.Name, remedy)
		}
	}
	return nil
}

type upgradeDeclarationInputs struct {
	imageRegistry string
	imageVersion  string
	profile       string
	extraAreas    []string
	// settings are the other values the plan read out of the declaration and carries into the
	// Helm values and the broker plan (the MQTT fail-closed and device-uplink choices, trusted
	// proxies, the connection ceiling, exposure, size and the like). The four fields above name the
	// inputs whose change gets a precise message; these are compared as one, so a declaration edited
	// under the plan is refused rather than recorded as kept while the release applies the earlier
	// value. Recovery, which the write carries forward from its own fresh read, is not here: a
	// concurrent edit to it is meant to survive.
	settings planSettings
	// shardGroups and annotations are the rest of what the plan read out of the declaration:
	// the shard groups and the annotations (the values overlay, the development egress allowance,
	// the front-end choice and the envelope record) that Helm and OpenTofu render from. The
	// declaration write carries a concurrent edit to them forward, but the release would still
	// apply what the plan read, so an edit under the plan is refused like the settings above.
	shardGroups *dcv1beta1.ShardGroupsSpec
	annotations map[string]string
}

// planAnnotationKeys are the declaration annotations an upgrade plan is built from.
var planAnnotationKeys = []string{
	AnnotationValuesOverlay, AnnotationDevAllowEgress, AnnotationIngressController,
	AnnotationEnvelopesEnabledAt, AnnotationEnvelopesOffMarks,
}

// planAnnotationsOf is the subset of a declaration's annotations an upgrade plan read.
func planAnnotationsOf(annotations map[string]string) map[string]string {
	out := map[string]string{}
	for _, k := range planAnnotationKeys {
		if v, ok := annotations[k]; ok {
			out[k] = v
		}
	}
	return out
}

// planSettings is the subset of a declaration an upgrade plan is built from and a concurrent edit
// must not slip under.
type planSettings struct {
	HA, Compact, Monitoring, CNPG, GrafanaSSO, TLS, TrustedProxiesExplicit bool
	Size, Sharding, Host, MQTTExposure, MQTTHost                           string
	MQTTDeviceUplinks, MQTTFailClosed                                      *bool
	BrokerMaxConnections                                                   int32
	TrustedProxies                                                         []string
	ObjectStore                                                            *dcv1beta1.ObjectStoreSpec
}

func planSettingsOf(s dcv1beta1.InstanceSpec) planSettings {
	c := s.DeepCopy()
	return planSettings{
		HA: c.HA, Compact: c.Compact, Monitoring: c.Monitoring, CNPG: c.CNPG, GrafanaSSO: c.GrafanaSSO, TLS: c.TLS,
		TrustedProxiesExplicit: c.TrustedProxiesExplicit,
		Size:                   c.Size, Sharding: c.Sharding, Host: c.Host, MQTTExposure: c.MQTTExposure, MQTTHost: c.MQTTHost,
		MQTTDeviceUplinks: c.MQTTDeviceUplinks, MQTTFailClosed: c.MQTTFailClosed,
		BrokerMaxConnections: c.BrokerMaxConnections, TrustedProxies: c.TrustedProxies, ObjectStore: c.ObjectStore,
	}
}

func upgradeInputsFrom(spec dcv1beta1.InstanceSpec) *upgradeDeclarationInputs {
	return &upgradeDeclarationInputs{
		imageRegistry: spec.ImageRegistry,
		imageVersion:  spec.ImageVersion,
		profile:       spec.Profile,
		extraAreas:    slices.Clone(spec.ExtraFunctionalAreas),
		settings:      planSettingsOf(spec),
		shardGroups:   spec.ShardGroups.DeepCopy(),
	}
}

// applyUpgradeDeclaration settles everything an upgrade takes from the declaration,
// separated from the cluster reads around it so the assembly can be exercised without
// one — which is what lets a test render the chart from these values and let the
// chart's own schema judge them. The defect that prompted the split was a value this
// path simply never set.
func applyUpgradeDeclaration(st *State, inst *dcv1beta1.Instance, opts UpgradeOptions) error {
	// A size this build does not know must stop the upgrade here: read back as no size, a no-op
	// upgrade would render the instance as base.
	if err := validateRecordedSize(inst.Spec); err != nil {
		return err
	}
	// Likewise a sharding level this build does not know, or a recorded block that is not the
	// level's own: read back as custom or off, the upgrade would render the instance's groups
	// from something other than its level.
	if err := validateRecordedSharding(inst.Spec); err != nil {
		return err
	}
	applyDeclaration(st, inst.Spec)
	// 🔴 THE BINDING'S FACTS COME FROM THE DECLARATION, which bootstrap wrote from the very
	// binding it rendered with (InstanceSpecFrom) and which ValidateInstanceSpecChange
	// holds fixed. The local record is a machine's memory and a flag is an operator's
	// say-so; neither may change what the instance renders. Managed decides the
	// object-store default, so an upgrade resolved through a hand-named context (no record
	// on this machine, or none that matches) would otherwise drop the colocate default and
	// render a different profile than bootstrap did.
	st.Binding.Managed = inst.Spec.Managed
	if inst.Spec.Cluster != "" {
		st.Binding.Cluster = inst.Spec.Cluster
	}
	st.InstanceUID = string(inst.GetUID())
	if st.InstanceUID == "" {
		// The same refusal the bootstrap path makes, for the same reason: every
		// Secret this run touches is matched on the declaration's UID, and an empty
		// one matches a Secret written with no UID at all.
		return fmt.Errorf(
			"the declaration for instance %q carries no UID, so the Secrets this upgrade has "+
				"to read cannot be matched to it", opts.Instance)
	}

	// The image source. The declaration records what the instance is running; the
	// flags say what it is moving to, and an absent flag means "stay".
	//
	// 🔴 SETTLED HERE, ONCE, FOR BOTH HALVES OF THE UPGRADE. The operator's image used
	// to be resolved separately from the flags alone, so an instance built from a local
	// registry could have its controller moved to a published image and its services
	// left on the local one — two halves of what is defined as ONE version across the
	// images, the chart, the operator and this CLI.
	declaredRegistry, declaredVersion := inst.Spec.ImageRegistry, inst.Spec.ImageVersion
	st.ImageRegistry, st.ImageVersion = declaredRegistry, declaredVersion
	// 🔴 AN AREA CHANGE STAYS ON THE DECLARED IMAGES, AND THAT IS NOT LEFT TO THE CALLER.
	// The release refusal in applyAreaChange compares this dcctl with the version the run
	// is about to deploy; an image source supplied beside the areas would make that the
	// supplied one, and the run a version move under a verb that promises none.
	// One area change per run. A run that both added and removed areas would settle each
	// against a declaration the other had already changed, and neither verb can ask for it.
	if opts.DisableArea != "" && len(opts.EnableAreas) > 0 {
		return fmt.Errorf("instance %q was asked to enable %s and to disable %s in one run; an area change is one "+
			"or the other. Run `dcctl enable-area` and `dcctl disable-area` separately",
			opts.Instance, strings.Join(opts.EnableAreas, ", "), opts.DisableArea)
	}
	if opts.areaChangeRequested() && (opts.ImageRegistry != "" || opts.ImageVersion != "") {
		return fmt.Errorf("%s an area on instance %q keeps the images it runs (%s:%s); "+
			"moving them is `dcctl upgrade`", opts.areaChangeGerund(), opts.Instance, installflow.RedactURL(inst.Spec.ImageRegistry), inst.Spec.ImageVersion)
	}
	if opts.ImageRegistry != "" {
		st.ImageRegistry = opts.ImageRegistry
	}
	if opts.ImageVersion != "" {
		st.ImageVersion = opts.ImageVersion
	}
	img, err := resolveUpgradeImageSource(st)
	if err != nil {
		if opts.DisableArea != "" {
			return fmt.Errorf("instance %q runs images tagged %q, which no registry publishes "+
				"(an instance built with --build). Disabling an area re-applies the instance at the "+
				"version it runs and builds no image, so it cannot be done here: move the instance onto "+
				"a published or pushed tag first (`dcctl upgrade %s %s --registry <registry> --version <tag>`)",
				opts.Instance, st.ImageVersion, inst.Spec.Provider, opts.Instance)
		}
		if opts.areaChangeRequested() {
			// 🔴 NOT THE UPGRADE'S ADVICE. That one says to pass --registry/--version,
			// which enable-area does not have, and an area on images built from source
			// would need its own image built — which this verb does not do.
			return fmt.Errorf("instance %q runs images tagged %q, which no registry publishes "+
				"(an instance built with --build). Enabling an area deploys it at the version the "+
				"instance runs and builds no image, so it cannot add one here: move the instance onto "+
				"a published or pushed tag first (`dcctl upgrade %s %s --registry <registry> --version <tag>`)",
				opts.Instance, st.ImageVersion, inst.Spec.Provider, opts.Instance)
		}
		return err
	}
	st.ImageRegistry, st.ImageVersion = img.Registry, img.Version
	// A dcctl is not pointed at a release that is not its own: that plans its chart around images it
	// was not built for. See refuseForeignRelease.
	if !opts.areaChangeRequested() && opts.ImageVersion != "" {
		if err := refuseForeignRelease(st.ImageVersion, DefaultImageVersion, st.ImageRegistry); err != nil {
			return err
		}
	}
	// 🔴 A FLAGLESS UPGRADE RE-APPLIES THE DECLARED VERSION, and a declaration written by a newer
	// dcctl names a release this one was not built for while the cluster's install record (this
	// dcctl's, or older) cannot satisfy it. Same refusal and remedy as an explicit --version;
	// a declared version OLDER than this dcctl is the ordinary case (the instance has yet to move).
	if !opts.areaChangeRequested() && opts.ImageVersion == "" {
		if err := judgeForeignRelease(
			fmt.Sprintf("the version instance %q is declared at (%s)", opts.Instance, st.ImageVersion),
			st.ImageVersion, DefaultImageVersion, st.ImageRegistry, true); err != nil {
			return err
		}
	}

	if !opts.areaChangeRequested() {
		if err := refuseADowngrade(opts.Instance, declaredRegistry, declaredVersion, st.ImageRegistry, st.ImageVersion); err != nil {
			return err
		}
	}

	// `dcctl enable-area`: the requested areas join the declaration's delta here, so
	// the resolution below — and everything downstream of it, the chart values, the
	// login's connection limit, the event store's reserve, the declaration write — sees
	// the instance as it will be. After the image source is resolved, because the
	// refusal it can make is about the version the instance is on.
	if len(opts.EnableAreas) > 0 {
		requested, err := normalizeAreaRequest(opts.EnableAreas)
		if err != nil {
			return err
		}
		if err := applyAreaChange(st, inst, requested, inst.Spec.Provider); err != nil {
			return err
		}
	}
	// `dcctl disable-area`: the one area leaves the declaration's delta here, for the reason
	// the requested areas join it above.
	if opts.DisableArea != "" {
		if err := applyAreaRemoval(st, inst, opts.DisableArea, inst.Spec.Provider); err != nil {
			return err
		}
	}

	// 🔴 RE-DERIVED, NOT COPIED. The declaration records the area DELTA — what
	// --enable-area asked for on top of the profile — and applyDeclaration writes
	// only that. A State carrying the extras with EnabledAreas empty makes helmValues
	// emit `profile` and drop every extra area, so an upgrade would quietly undeploy
	// exactly the areas an operator added on purpose.
	areas, err := ResolveEnabledAreas(st.Profile, st.EnableAreas)
	if err != nil {
		return fmt.Errorf("the declaration for instance %q names an area set this dcctl "+
			"cannot deploy: %w", opts.Instance, err)
	}
	st.EnabledAreas = areas
	if err := st.ResolveInstanceImagePins(); err != nil {
		return err
	}

	// 🔴 SOURCES FOR AN AREA THAT IS NOT DEPLOYED WOULD BE ACCEPTED AND NEVER USED. A bootstrap
	// implies the area; an upgrade does not change an instance's shape, so it says which verb does.
	if err := CheckSparkplugFlags(opts.SparkplugSources, opts.WithdrawSparkplugSources); err != nil {
		return err
	}
	if err := CheckLwm2mFlags(opts.Lwm2mIdentities, opts.WithdrawLwm2mIdentities); err != nil {
		return err
	}
	st.Lwm2mIdentitiesGiven = len(opts.Lwm2mIdentities) > 0 || opts.WithdrawLwm2mIdentities
	if len(opts.Lwm2mIdentities) > 0 {
		if !slices.Contains(st.EnabledAreas, string(functionalarea.Lwm2mIngest)) {
			return fmt.Errorf("--lwm2m-identities needs the lwm2m-ingest area, which instance %q does not run; "+
				"turn it on first with 'dcctl enable-area %s %s lwm2m-ingest'", opts.Instance, st.Provider, opts.Instance)
		}
		st.Lwm2mIdentities = opts.Lwm2mIdentities
	}
	st.SparkplugSourcesGiven = len(opts.SparkplugSources) > 0 || opts.WithdrawSparkplugSources
	if len(opts.SparkplugSources) > 0 {
		if !slices.Contains(st.EnabledAreas, string(functionalarea.SparkplugIngest)) {
			return fmt.Errorf("--sparkplug-source needs the sparkplug-ingest area, which instance %q does not run; "+
				"turn it on first with 'dcctl enable-area %s %s sparkplug-ingest'", opts.Instance, st.Provider, opts.Instance)
		}
		st.SparkplugSources = opts.SparkplugSources
	}

	// 🔴 THE FAIL-CLOSED CHOICE: THE DECLARATION'S, UNLESS THIS RUN WAS GIVEN ONE. applyDeclaration
	// has already read the recorded choice into the State, so a flagless upgrade renders the
	// instance exactly as it was built -- on stays on, an explicit off stays off, and never-chose
	// stays on the platform default. A flag overrides it, and is marked for recording below
	// (recordUpgradedVersion) so the NEXT flagless upgrade keeps it. Judged against the area set
	// the instance will have, here, while nothing has been written.
	st.MqttDeviceUplinksGiven = opts.MqttDeviceUplinks != nil
	if opts.MqttDeviceUplinks != nil {
		st.MqttDeviceUplinksChange = !sameBoolPtr(st.MqttDeviceUplinks, opts.MqttDeviceUplinks)
		st.MqttDeviceUplinks = copyBoolPtr(opts.MqttDeviceUplinks)
	}
	if opts.MqttFailClosed != nil {
		if err := ValidateMqttFailClosed(opts.MqttFailClosed, st.Profile, st.EnableAreas); err != nil {
			return err
		}
		st.MqttFailClosedChange = !sameBoolPtr(st.MqttFailClosed, opts.MqttFailClosed)
		st.MqttFailClosed = copyBoolPtr(opts.MqttFailClosed)
	}

	// 🔴 THE MQTT EXPOSURE: THE DECLARATION'S, UNLESS THIS RUN WAS GIVEN ONE. Settled here, while
	// nothing has been written, and BEFORE the broker certificate is renewed (which reads it:
	// the host must be among the leaf's names). A flagless upgrade leaves it as it is.
	if opts.MQTTExposure != "" || opts.MQTTHost != "" {
		rec := recordedMQTTSpec(st)
		got, err := settleMQTTExposure(rec.MQTTExposure, rec.MQTTHost, opts.MQTTExposure, opts.MQTTHost)
		if err != nil {
			return err
		}
		st.MQTTExposure, st.MQTTHost, st.MQTTExposureChange = got.Mode, got.Host, got.Changed
	}
	sayMQTTExposure(stdConsole, st)
	// The development egress allowance: the declaration's, unless this run was given one.
	if err := settleDevAllowEgress(st, recordedDevAllowEgress(inst.Annotations), opts.DevAllowEgress); err != nil {
		return err
	}
	sayDevAllowEgress(stdConsole, st)
	if err := adoptBrokerMaxConnections(st, st.BrokerMaxConnections, opts.BrokerMaxConnections); err != nil {
		return err
	}
	if err := checkEventStoreTuning(opts.EventStoreMaxWALMiB, opts.EventStoreCheckpointTimeout); err != nil {
		return err
	}
	st.EventStoreMaxWALMiB, st.EventStoreCheckpointTimeout = opts.EventStoreMaxWALMiB, opts.EventStoreCheckpointTimeout

	// The values the chart is rendered from that are DERIVED from the declaration
	// rather than read out of it. See ingressHostFor: the chart's schema requires a
	// non-empty host, so an upgrade that left this unset did not render a slightly
	// different instance — it failed to render at all, several minutes in, with a
	// schema error naming a value the operator never typed.
	st.Values["ingressHost"] = ingressHostFor(st)
	st.upgradeInputs = upgradeInputsFrom(inst.Spec)
	st.upgradeInputs.annotations = planAnnotationsOf(inst.Annotations)
	return nil
}

// applyDeployedInfrastructure threads the credentials the running services hold back
// into the values the document is recomposed from.
//
// 🔴 EVERY ONE OF THESE IS A VALUE SOMETHING ELSE IS ALREADY AUTHENTICATING WITH, and
// the failure mode of dropping one is uniform and quiet: helmValues simply omits the
// block, the recomposed document loses a credential it used to carry, and the pods
// roll onto a configuration that cannot reach the broker, cannot call another service,
// or cannot decrypt a single stored secret. Nothing errors — the document is valid,
// it is just missing something.
//
// The system-account password is the sharp one: its ABSENCE is the off switch for the
// broker-presence tap, so a value that fails to come across here does not fail, it
// silently turns a feature off.
func applyDeployedInfrastructure(st *State, deployed *config.InstanceConfiguration) error {
	nats := deployed.Infrastructure.Nats
	if nats.Tls.Enabled {
		st.Values["natsTlsEnabled"] = "true"
		st.Values["natsCA"] = nats.Tls.Ca
	}
	st.Values["natsCalloutIssuerSeed"] = nats.Auth.CalloutIssuerSeed
	st.Values["natsCalloutXKeySeed"] = nats.Auth.CalloutXKeySeed
	st.Values["natsCalloutIssuerPublic"] = nats.Auth.CalloutIssuerPublic
	st.Values["natsIdentityPassword"] = nats.Auth.IdentityPassword
	for p, pw := range nats.Auth.AreaPasswords {
		st.Values[natsLoginPasswordPrefix+p] = pw
	}
	if nats.Auth.AreaLogins {
		st.Values[areaLoginsDeployedValue] = "true"
	}
	if nats.Auth.IdentityAccount {
		st.Values[identityDeployedValue] = "true"
	}
	st.Values["natsServicePassword"] = nats.Auth.Password
	st.Values["natsSysPassword"] = nats.Auth.SysPassword
	st.Values["serviceAuthSecret"] = deployed.Infrastructure.ServiceAuth.Secret
	st.Values["secretsRootKey"] = deployed.Infrastructure.Secrets.RootKey
	if err := introduceCalloutXKey(st); err != nil {
		return err
	}
	if err := introduceIdentity(st); err != nil {
		return err
	}
	// Before anything is minted: a login this run introduces is not one the services run on, and the
	// retirement of the shared login is keyed off exactly that (decideSharedLogin).
	noteLoginsPresentAtStart(st)
	if err := introduceLogins(st); err != nil {
		return err
	}
	// The MQTT 5 Preview's logins, only when this run's state carries its activation generation.
	return introduceMQTT5PreviewLogins(st)
}

// refuseNoSystemLogin refuses an upgrade of an instance whose broker runs the device auth
// callout but whose configuration carries no system-account login.
//
// 🔴 THE LOGIN STOPPED BEING OPTIONAL. It used to be read only by the broker-presence tap, so
// its absence turned a feature off and an upgrade kept it that way (settleUpgradeInfraInputs
// mints nothing). event-sources now also ends a revoked device's broker session through it,
// and refuses to start without it wherever the callout runs: upgrading such an instance would
// roll an event-sources that crash-loops, and stop ingest. Bootstrap has minted the login for
// every instance since the presence tap, so this names a pre-tap instance, which is a
// recreate.
func refuseNoSystemLogin(instance string, st *State) error {
	if st.Values["natsCalloutIssuerSeed"] == "" || st.Values["natsSysPassword"] != "" {
		return nil
	}
	return fmt.Errorf("instance %q authenticates devices through the broker's auth callout, but its "+
		"configuration carries no NATS system-account login, which this release's event-sources needs to "+
		"end a revoked device's broker session (it would refuse to start). Nothing has been changed. "+
		"Destroy the instance and bootstrap it again", instance)
}

// ingressHostFor settles the host an instance is exposed on.
//
// 🔴 ONE RESOLVER, TWO CALLERS, AND THE SECOND ONE IS WHY IT EXISTS. Bootstrap
// defaulted this inline, and when `dcctl upgrade` began composing the same values it
// simply did not set the key — so the chart got an empty host, and its schema
// rejected the render outright. That failure is not the bad part: the bad part is
// that it was reachable at all, because the question "which values does the
// composition need?" was answered from memory on one path and from the flag on the
// other. A value with one home cannot be forgotten by the path that did not write it.
func ingressHostFor(st *State) string {
	if st.IngressHost == "" {
		return DefaultIngressHost
	}
	return st.IngressHost
}

// refuseSkipInfrastructureWhileExposed: the deployed document is history, not an observation of the
// broker (it can say TLS while the broker has since been changed), and only an applied
// infrastructure reports the broker. An exposure therefore cannot be confirmed, or kept, on a run
// that applies none.
func refuseSkipInfrastructureWhileExposed(st *State) error {
	if !st.SkipInfrastructure || st.MQTTExposure == "" || st.MQTTExposure == MQTTExposureNone {
		return nil
	}
	return fmt.Errorf("--skip-infrastructure cannot confirm the broker terminates TLS, and MQTT is exposed "+
		"(--mqtt-exposure %s). Run the upgrade without --skip-infrastructure, or close the exposure first "+
		"with --mqtt-exposure none", st.MQTTExposure)
}
