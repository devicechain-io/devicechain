// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/fatih/color"

	assets "github.com/devicechain-io/dc-deploy"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/cli"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage/driver"
	"k8s.io/client-go/kubernetes"
)

// helmChartName is the name the embedded chart declares, and the only way a release in
// this cluster can be recognised as one of ours.
//
// 🔴 THE RECOGNITION KEY, NOW THAT THE RELEASE NAME IS NOT ONE. While every DeviceChain
// release was called "dc" the name answered both questions at once — is this ours, and
// whose is it. An instance-derived name answers neither on its own: "dc-a" is a string
// anybody may install, and a cluster's other releases are not ours to reason about. So
// the chart's own metadata says which releases to look at, and the values inside them
// say which instance each belongs to.
const helmChartName = "devicechain"

// legacyHelmReleaseName is the single constant name every release before v0.17.0 was
// installed under.
//
// 🔴 IT EXISTS TO BE FOUND, NOT TO BE WRITTEN. Nothing installs under this name any
// more. It is read in two places — the cluster reader, so a legacy instance still
// answers "this cluster is taken", and destroy, so the recreate the upgrade refusal
// PRESCRIBES actually removes what is here. Without the second, `dcctl destroy` on a
// pre-v0.17.0 instance finds no release under the new name, reports success, and leaves
// the release record behind.
//
// 🔑 PRE-GA, AND DELETED AT GA. An instance may be recreated before v1.0.0 and may not
// after, so the oldest release any supported instance can have been built by rises to
// v1.0.0 and this stops being reachable. See hack/upgrade-baseline-policy.
const legacyHelmReleaseName = "dc"

// helmReleaseNamespace is where the release RECORD lives — not where the workloads go.
//
// 🔴 IT IS STILL A CONSTANT, AND THAT IS DELIBERATE RATHER THAN UNFINISHED. The NAME is
// the half that has to move for two instances to coexist; the record's home does not,
// because a release name is unique per namespace and the names are now distinct.
//
// 🔑 THIS USED TO SAY THE QUESTION HAD NOT BEEN ASKED. It has been, and the answer is no —
// and it is answerable from Helm's own behaviour rather than from a cluster. Moving the
// record into the instance's namespace would mean uninstalling a release whose record
// lives in the namespace that uninstall deletes: `releaseutil.UninstallOrder` puts the
// Namespace LAST, dcctl sets `Wait`, and `purgeReleases` then tries to delete its own
// record from a namespace that is already gone. Keeping the record outside that namespace
// lets Helm finish the uninstall and lets dcctl confirm that the record is gone.
//
// It would also make the readers worse rather than better: deviceChainReleaseNames would
// need List.AllNamespaces to answer "which instances does this cluster hold", and
// refuseLegacyNamedRelease would still have to look in `default` for the whole pre-GA
// window — two record homes instead of one. Do not revisit this expecting a tidier answer.
//
// The instance's OTHER releases — the broker and the event store, which OpenTofu
// installs — do keep their records in the instance's namespace, and so go with it when
// it is deleted. Nothing uninstalls those through Helm; they are removed with the
// namespace, which is what a destroy of the instance means.
const helmReleaseNamespace = "default"

// helmReleaseNameFor is the release name this instance's chart is installed under.
//
// 🔴 THE NAME CARRIES THE INSTANCE NOW, AND IT USED TO CLAIM TO WITHOUT DOING IT. This
// was the package constant "dc", commented "the per-instance chart release name", which
// it was not: one constant name in one constant namespace means a cluster has exactly
// one DeviceChain release however many instances are declared. Everything that had to
// tell one instance's release from another's did so by reading instance.id back out of
// the values — a correct workaround for a name that carried nothing.
//
// 🔑 THE ATTRIBUTION READ DOES NOT GO AWAY, AND EXPECTING IT TO WOULD BE THE DEFECT.
// A name is a label this binary chose; the values are what the release actually
// RENDERED with. A release named "dc-a" whose values say instance.id is "b" is a
// contradiction, and the only safe reading of it is to refuse — see
// uninstallRefusalReason, which is now a consistency check between the two rather than
// the sole source of truth it was.
func helmReleaseNameFor(instance string) string {
	return legacyHelmReleaseName + "-" + instance
}

// helmTimeout bounds how long an install/upgrade waits for the rendered
// workloads to become ready.
const helmTimeout = 10 * time.Minute

// helmMaxHistory bounds the release revisions Helm keeps for this instance.
//
// 🔴 THE SDK DEFAULT IS UNLIMITED, WHICH IS NOT THE `helm` COMMAND'S DEFAULT. The
// CLI passes --history-max 10; a program driving action.Upgrade gets 0, and 0 means
// keep everything (storage.go: the prune is guarded by `MaxHistory > 0`). So every
// bootstrap this command has ever run is still recorded, and each revision holds the
// values it was rendered with.
//
// That matters because those values have carried credentials. Rotating one does not
// retract it: the previous revision still holds the previous value, readable by
// exactly whoever could read the new one. Bounding the history does not make that
// property go away — only dcctl owning the Secrets does, so the chart renders a NAME
// instead of a plaintext — but it stops the record growing without limit in the
// meantime, and it prunes what is already there. Helm's removeLeastRecent trims down
// to the bound on the next write rather than only capping growth from now on, so one
// upgrade collapses a long history.
//
// Ten matches the `helm` command. The MQTT 5 Preview preflight checks all kept revisions
// and uses existing workloads as evidence when their release records have been pruned.
const helmMaxHistory = 10

// helmInstall installs (or upgrades) the embedded per-instance chart via the
// Helm Go SDK, blocking until the rendered workloads are ready. The chart ships
// inside the binary, so no chart repo, no `helm` CLI and no source are needed.
func helmInstall(ctx context.Context, st *State) error {
	ch, err := loadEmbeddedChart()
	if err != nil {
		return fmt.Errorf("loading embedded chart: %w", err)
	}
	if isV2Release(DefaultImageVersion) {
		ch.Metadata.AppVersion = DefaultImageVersion
		ch.Metadata.Version = strings.TrimPrefix(DefaultImageVersion, "v")
		if ch.Metadata.Annotations == nil {
			ch.Metadata.Annotations = map[string]string{}
		}
		ch.Metadata.Annotations[chartReleaseManifest] = DefaultReleaseManifest
	}

	// The release record lives in helmReleaseNamespace (matching the manual recipe);
	// the chart templates place workloads in the instance's own namespace themselves.
	// The NAME carries the instance, so two instances in one cluster are two releases
	// rather than one overwriting the other — see helmReleaseNameFor.
	releaseNamespace := helmReleaseNamespace
	releaseName := helmReleaseNameFor(st.Instance)

	actionConfig, err := releaseActionConfig(st.KubeContext)
	if err != nil {
		return err
	}

	// WHAT THE RELEASE ALREADY HOLDS, when this run is moving an instance rather than
	// building one. Read before the values are computed, because some of what it
	// carries is an INPUT to that computation — see carryForwardFromRelease.
	var previous map[string]interface{}
	if st.Evolving {
		// Before Helm's first read: see helmActionConfig.
		if _, err := RestConfig(st.KubeContext); err != nil {
			return err
		}
		if previous, err = previousReleaseValues(actionConfig, releaseName); err != nil {
			return err
		}
		if st.deployedReleaseValues, err = deployedReleaseValues(actionConfig, releaseName); err != nil {
			return err
		}
		if !st.ValuesOverlayIntent {
			if err := refuseCarriedUnavailableValues(previous, "the previously installed release's user-supplied values", "upgrade"); err != nil {
				return err
			}
		}
		carryForwardFromRelease(st, previous)
		if err := refuseLostMQTT5PreviewActivation(st, previous); err != nil {
			return err
		}
	}
	// The keys an instance on the old layout holds in its release, read BEFORE any write so a
	// malformed entry refuses with nothing changed.
	legacyPSKs, err := lwm2mLegacyKeysFor(st, previous)
	if err != nil {
		return err
	}

	vals, doc, err := releaseValues(ctx, ch, st, previous)
	if err != nil {
		return err
	}
	if st.pause != nil {
		counts, err := renderedPauseReplicas(ctx, ch, vals)
		if err != nil {
			return err
		}
		if !maps.Equal(counts, st.pauseTarget.Replicas) {
			return fmt.Errorf("the Helm render differs from the pinned v2 pause replica counts")
		}
	}

	// Check the instance config the chart is about to be handed BEFORE handing it to
	// the cluster. Everything below waits on workload readiness, so a config a
	// service refuses to load does not surface as a config error at all — it
	// surfaces as a ten-minute wait that ends in a generic timeout, with the actual
	// reason only in the logs of pods that are already gone. Rendering costs
	// milliseconds and turns that into a sentence.
	//
	// 🔑 IT IS NOW THE AUTHORED PATH, which is the one it was written for. The
	// document is passed in because the chart no longer renders one: with nothing
	// supplied here this returns "no instance configuration document was produced",
	// and the strict load that turns an unloadable config into a sentence would
	// simply not run. Handing it the exact bytes about to be written also makes this
	// a check on the COMPOSITION — a document the chart transformed one way and
	// dcctl wrote another is refused here rather than mounted.
	if err := validateRenderedInstanceConfig(ctx, ch, vals, doc); err != nil {
		return err
	}
	// Every configuration Secret this run writes — the instance document and each area-bound area's
	// reduced documents — derived and checked here, offline, so a document an area would refuse
	// stops the run before the first write. And an area-bound area is refused onto a broker that
	// authenticates nobody (see areaconfigsecret.go).
	if err := refuseAreaBoundWithoutBrokerAuth(st); err != nil {
		return err
	}
	configSecrets, err := prepareInstanceConfigSecrets(st, doc)
	if err != nil {
		return err
	}

	// 🔴 AN INSTANCE BUILT UNDER THE OLD RELEASE NAME CANNOT BE MOVED ONTO THIS ONE, AND
	// HELM'S OWN REFUSAL IS THE WRONG SENTENCE FOR IT. Without this, a run that reaches
	// here against such an instance takes the INSTALL branch below — its release is
	// absent under the new name — and Helm rejects it with `Namespace "x" exists and
	// cannot be imported: key "meta.helm.sh/release-name" must equal "dc-x": current
	// value is "dc"`. True, unactionable, and it arrives after the declaration and the
	// operator have already been moved.
	//
	// 🔑 AFTER THE OFFLINE CONFIG GATE, BEFORE THE FIRST WRITE, AND BOTH HALVES ARE
	// PINNED BY TESTS. validateRenderedInstanceConfig's entire value is that it answers
	// without a cluster, so nothing that reads one may precede it — putting this above it
	// broke TestHelmInstallChecksTheConfigBeforeTouchingTheCluster, which is what that
	// test is for. Everything below this line writes.
	//
	// 🔑 IT IS NOT DEAD CODE BEHIND stepRefuseRebuild, WHICH IS WHAT AN EARLIER READING OF
	// THIS ASSUMED. That step refuses a re-run against a live instance — but it EXEMPTS a
	// restore and --allow-legacy-db-removal, and both of those are re-runs against exactly
	// the instance this case is about. `dcctl upgrade` reaches here too, on an instance
	// declared by an unreleased build that still installed under the old name.
	// Before Helm's first read on this path, and after the offline gate above.
	if _, err := RestConfig(st.KubeContext); err != nil {
		return err // see helmActionConfig
	}
	if err := refuseLegacyNamedRelease(actionConfig, st.Instance); err != nil {
		return err
	}

	// The namespace, then the document, then the release. The pods mount the Secret
	// at container start, so it has to be there before the workloads Helm waits on;
	// and the namespace has to be there before the Secret. See
	// ensureNamespaceForRelease for why creating it here does not move its ownership.
	dyn, _, typed, err := kubeClients(st.KubeContext)
	if err != nil {
		return fmt.Errorf("connecting to the cluster to write the instance configuration: %w", err)
	}
	// A staged copy of the instance configuration that extraSecrets would overwrite is told apart
	// from an operator's Secret of its shape only by the live Secret. The chart reads it too, but
	// only in the release, after everything below has written; this reads it before the first write.
	if err := refuseStagedMountCopyWrites(ctx, typed, st.Instance, vals); err != nil {
		return err
	}
	if err := ensureNamespaceForRelease(ctx, typed, st.Instance, releaseName, releaseNamespace); err != nil {
		return err
	}
	// An area document Secret somebody else wrote is refused here, before the takeover below and
	// before any credential is written, so the refusal leaves everything as it was.
	if err := refuseForeignAreaConfigSecrets(ctx, typed, st, configSecrets, releaseName, releaseNamespace); err != nil {
		return err
	}
	// On an instance built before dcctl owned this document, the Secret is there and
	// the chart wrote it — so the writer below would refuse it as somebody else's.
	// See adoptChartWrittenInstanceConfig for why that is a takeover and not a guess. The
	// area-bound areas' reduced documents, which the chart also renders under inline config, are
	// taken over the same way.
	for _, s := range configSecrets.Secrets {
		if err := adoptChartWrittenSecret(ctx, typed, s.Name, st.Instance, st.InstanceUID,
			releaseName, releaseNamespace); err != nil {
			return err
		}
	}
	// Upgrade if the release already exists, otherwise install — so a re-run is
	// idempotent.
	submit := func(ctx context.Context, vals map[string]interface{}) error {
		hist := action.NewHistory(actionConfig)
		hist.Max = 1
		if _, err := hist.Run(releaseName); err == driver.ErrReleaseNotFound {
			inst := action.NewInstall(actionConfig)
			inst.ReleaseName = releaseName
			inst.Namespace = releaseNamespace
			inst.Wait = true
			inst.Timeout = helmTimeout
			_, err := inst.RunWithContext(ctx, ch, vals)
			return releaseHookFailure(ctx, st, err)
		} else if err != nil {
			return err
		}
		_, err := newHelmUpgrade(actionConfig, releaseNamespace).RunWithContext(ctx, releaseName, ch, vals)
		return releaseHookFailure(ctx, st, err)
	}
	// A retry can already have the declaration and infrastructure but no public route.
	publish := false
	if mqttWebSocketEnabled(st) {
		route, err := getGatewayAPIObject(ctx, dyn, httpRouteGVR, InstanceNamespace(st.Instance), mqttWebSocketRoute)
		if err != nil {
			return err
		}
		publish = route == nil
		if publish {
			vals["mqttWebSocket"] = map[string]any{"enabled": false}
		}
	}
	err = applyRelease(ctx, typed, st, previous, legacyPSKs, configSecrets, vals,
		func(ctx context.Context, vals map[string]interface{}) error {
			if !st.Evolving && fleetOTAStamp(vals) != "" {
				// A bootstrap retry may already have submitted the opening release.
				latest, err := previousReleaseValues(actionConfig, releaseName)
				if err != nil {
					return err
				}
				return submitFleetOTARelease(ctx, typed, st, latest, vals, submit)
			}
			return submitFleetOTARelease(ctx, typed, st, previous, vals, submit)
		})
	if err != nil || !publish {
		return err
	}
	return publishMQTTWebSocket(ctx, typed, st, st.probeMQTTWebSocket, func() error {
		if err := stillHoldsTheCluster(ctx, st, "publishing MQTT over WebSocket"); err != nil {
			return err
		}
		// Reuse the exact release, including any stamps settled during submit.
		current, err := actionConfig.Releases.Deployed(releaseName)
		if err != nil {
			return err
		}
		current.Config["mqttWebSocket"] = map[string]any{"enabled": true}
		up := newHelmUpgrade(actionConfig, releaseNamespace)
		up.DisableHooks = true
		_, err = up.RunWithContext(ctx, releaseName, current.Chart, current.Config)
		return err
	})
}

// carriedRelease is what an upgrade carries forward of previous, the release's own record (which
// it copies rather than edits), and the notice naming what it dropped. releaseValues builds the
// values from it, and precheckCarriedRelease runs it before the upgrade's first write, so a
// refusal here comes while nothing has moved.
func carriedRelease(st *State, previous map[string]interface{}) (map[string]interface{}, string, error) {
	source, err := carriedPinSource(st, previous, st.deployedReleaseValues)
	if err != nil {
		return nil, "", err
	}
	st.carriedImagePins = source
	// A run that decides the Sparkplug sources (a file, or a withdrawal) is not carried over.
	if st.SparkplugSourcesGiven {
		previous = withoutSparkplugSources(previous)
	}
	// The keys no longer live in the release: an old layout's entry is not carried, and its
	// references are pointed at the Secret dcctl writes (see lwm2m_secret.go).
	previous = withoutLegacyLwm2mSecret(st.Instance, previous)
	if st.Lwm2mIdentitiesGiven {
		previous = withoutLwm2mIdentities(previous)
	}
	// A variable the chart now reserves, held by a release that predates the reservation, is
	// dropped and named, unless something carried reads it: then the upgrade is refused.
	previous, notice, err := withoutReservedCarriedEnv(previous)
	if err != nil {
		return nil, "", err
	}
	if err := validateCarriedRootKeyEnv(st.Instance, previous); err != nil {
		return nil, "", err
	}
	return previous, notice, nil
}

// precheckCarriedRelease refuses, before the upgrade's first write (the declaration, the
// infrastructure, the broker certificate), what the release values would refuse later: a carried
// credential variable the chart now reserves, a carried reference to a copy-shaped instance
// entry, and a carried extraSecrets entry that would overwrite a staged copy of the instance
// configuration. helmInstall checks the same again, as the second line.
func precheckCarriedRelease(ctx context.Context, typed kubernetes.Interface, st *State) error {
	if !st.Evolving {
		return nil
	}
	// What this run supplies is judged here too, before the first write and under --dry-run:
	// the render would refuse it, but only after the lock and the declaration were written.
	if err := validateSuppliedSparkplugRefs(st.Instance, st.SparkplugSources); err != nil {
		return err
	}
	cfg, err := helmActionConfigFor(st.KubeContext)
	if err != nil {
		return err
	}
	previous, err := previousReleaseValues(cfg, helmReleaseNameFor(st.Instance))
	if err != nil || previous == nil {
		return err
	}
	if st.deployedReleaseValues, err = deployedReleaseValues(cfg, helmReleaseNameFor(st.Instance)); err != nil {
		return err
	}
	carried, _, err := carriedRelease(st, previous)
	if err != nil {
		return err
	}
	return refuseStagedMountCopyWrites(ctx, typed, st.Instance, carried)
}

// precheckPendingRelease refuses an upgrade whose Helm release is still pending: an earlier
// run left it part-way through a Helm apply, or is still applying it.
//
// 🔴 HELM REFUSES THE UPGRADE ITSELF, BUT ONLY AT THE SUBMIT, minutes in, after this run has
// rewritten the instance's credentials, configuration Secrets and infrastructure for a
// release that cannot be applied. A refusal here comes while nothing has moved. Recovering
// the release is left to the operator, who can tell an abandoned apply from a live one.
//
// 🔴 THE RECOVERY IS ALWAYS FORWARD, AT EVERY VERSION. A rollback across v1.17 restores the old
// notification-management rollout settings while the database may already have moved, and the
// release notes forbid `helm rollback` and `--atomic` for a stalled upgrade. Offering a rollback
// only "when it is safe" needs the versions on both sides, and a revision does not reliably say
// which release it runs (the embedded chart's appVersion is a placeholder, an area can run an
// image of its own, a failed attempt can sit between the two). Forward recovery is correct for
// any history, so there is no version to read and nothing to get wrong.
func precheckPendingRelease(st *State) error {
	// The context is settled ONCE, before the history is read, so the printed command names the
	// cluster that was read even if the kubeconfig's current context moves meanwhile.
	kubeContext := resolvedKubeContext(st)
	cfg, err := helmActionConfigFor(kubeContext)
	if err != nil {
		return err
	}
	name := helmReleaseNameFor(st.Instance)
	history, err := cfg.Releases.History(name)
	if errors.Is(err, driver.ErrReleaseNotFound) || (err == nil && len(history) == 0) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading the history of release %s: %w", name, err)
	}
	last := history[0]
	st.livePublisherCensus, st.livePublisherOwners = false, false
	for _, rel := range history {
		if rel.Info != nil && rel.Info.Status == release.StatusDeployed && censusEnabled(rel.Config) {
			st.livePublisherCensus = true
			st.livePublisherOwners = st.livePublisherOwners || censusOwnersEnabled(rel.Config)
		}
		if rel.Version > last.Version {
			last = rel
		}
	}
	st.livePublisherCensus = st.livePublisherCensus || censusEnabled(last.Config)
	st.livePublisherOwners = st.livePublisherOwners || censusOwnersEnabled(last.Config)
	return refusePendingRevision(kubeContext, name, last, rerunPendingCommand)
}

const rerunPendingCommand = "the dcctl command you ran (upgrade, enable-area or disable-area) " +
	"with the same arguments and flags. Nothing has been changed"

// Install targets the whole cluster. A first pending revision
// need not have a declaration or a deployed predecessor. Read Helm's own
// records through the install client. Check the latest revision for pending
// operations, and both latest and deployed for an active publisher census.
func precheckInstallReleases(ctx context.Context, typed kubernetes.Interface, st *State) error {
	records := driver.NewSecrets(typed.CoreV1().Secrets(helmReleaseNamespace))
	rels, err := records.List(func(*release.Release) bool { return true })
	if err != nil {
		return fmt.Errorf("reading Helm revisions before install: %w", err)
	}
	latest := make(map[string]*release.Release)
	deployed := make(map[string]*release.Release)
	for _, rel := range rels {
		if rel.Info != nil && rel.Info.Status == release.StatusDeployed {
			deployed[rel.Name] = rel
		}
		if prev := latest[rel.Name]; prev == nil || rel.Version > prev.Version {
			latest[rel.Name] = rel
		}
	}
	for _, name := range releaseNamesFromChart(slices.Collect(maps.Values(latest))) {
		if err := refusePendingRevision(st.KubeContext, name, latest[name],
			"the interrupted dcctl command with the same arguments and flags before retrying dcctl install"); err != nil {
			return err
		}
		// A failed upgrade can leave the deployed revision serving.
		for _, rel := range []*release.Release{latest[name], deployed[name]} {
			if rel == nil || (rel.Info != nil && rel.Info.Status == release.StatusUninstalled) || !censusEnabled(rel.Config) {
				continue
			}
			id, _, err := instanceIDFromValues(rel.Config, name)
			if err != nil {
				return err
			}
			if err := checkCensusCluster(typed, id); err != nil {
				return fmt.Errorf("release %s: %w", name, err)
			}
			// A failed revision without a catalogue cannot hide the
			// deployed revision's owner Role and RoleBinding.
			if censusOwnersEnabled(rel.Config) {
				if err := checkLeaseRole(ctx, typed, id, false); err != nil {
					return fmt.Errorf("release %s: %w", name, err)
				}
				break
			}
		}
	}
	return nil
}

func refusePendingRevision(kubeContext, name string, last *release.Release, retry string) error {
	if last.Info == nil || !last.Info.Status.IsPending() {
		return nil
	}
	// 🔴 THE NAMESPACE IS dcctl's OWN, NOT THE ONE THE RECORD CARRIES. The Secrets driver keeps every
	// revision in the namespace dcctl configures it with (helmReleaseNamespace); the record's own
	// field is payload, and an empty one would print `-n  delete`.
	return fmt.Errorf("release %s in namespace %s is %s at revision %d: a Helm apply of it "+
		"has not finished, and Helm refuses another upgrade over it until that apply finishes or is abandoned. Do NOT run `helm "+
		"rollback` and do not use `--atomic`: a rollback can bring back old rollout settings (from v1.17, "+
		"notification-management's) while the database may already have moved. Recover forward instead. Make sure "+
		"no other dcctl run is applying it; if it was abandoned, %s, which leaves the last deployed revision, if "+
		"there is one, in place. Then resolve what stopped the earlier run and rerun %s",
		operatorValue(name), helmReleaseNamespace, last.Info.Status, last.Version,
		pendingRecoveryStep(kubeContext, helmReleaseNamespace, helmReleaseSecretName(name, last.Version)), retry)
}

// resolvedKubeContext is the kube context dcctl reads the release through: the one it was given,
// else the kubeconfig's current context. Empty when neither can be named.
func resolvedKubeContext(st *State) string {
	if st.KubeContext != "" {
		return st.KubeContext
	}
	if _, current, err := kubeContextsFor(); err == nil {
		return current
	}
	return ""
}

// pendingRecoveryStep is the step that deletes the stuck revision's record. It is a command to
// paste only when every argument passes pasteSafeArg; otherwise it is an instruction in words,
// with no command in it at all.
//
// 🔴 A COMMAND IS PRINTED ONLY WITH --context, AND ONLY IF EVERY ARGUMENT IS PASTE-SAFE. A bare
// command lands on whichever cluster the operator's shell points at later, and an argument a
// shell rewrites can name a different object or cluster: Windows PowerShell 5.1 strips the `"`
// inside a quoted native argument (`--context='p"rod"'` reaches kubectl as `--context=prod`), and
// treats four Unicode characters as single quotes. Quoting cannot be made right for every shell,
// so nothing is quoted: an argument either needs no quoting anywhere, or no command is printed.
// The `=` form keeps a context that starts with a dash from being read as another flag.
//
// A release left pending is not proof the run that left it is gone, so the step is only for a
// release the operator has found abandoned.
func pendingRecoveryStep(kubeContext, namespace, secret string) string {
	if pasteSafeArg(kubeContext) && pasteSafeWord(namespace) && pasteSafeWord(secret) {
		return fmt.Sprintf("delete the stuck revision's record (`kubectl --context=%s -n %s delete secret %s`)",
			kubeContext, namespace, secret)
	}
	why := "the kube context it was read through cannot be printed as a shell argument that every shell reads literally"
	if kubeContext == "" {
		why = "the kube context it was read through could not be named"
	}
	return fmt.Sprintf("delete the stuck revision's record, the Secret %q in namespace %q of the cluster this "+
		"instance runs in (%s, so no command is printed: give kubectl that context explicitly with --context)",
		secret, namespace, why)
}

// pasteSafeArg reports whether s can be printed as ONE argument, unquoted, that a POSIX shell,
// Git for Windows' bash, Windows PowerShell 5.1 and PowerShell 7 all pass to a native program
// exactly as it is. It is an ALLOWLIST (ASCII letters and digits and - _ . : @, which spell kind,
// GKE, AKS and user@cluster contexts), never a list of what to reject: a character that is not on
// it, whatever a shell makes of it, fails it, so a shell rule nobody here knows cannot break out.
//
// 🔴 NO '/'. Git for Windows' bash rewrites what looks like a POSIX path on its way to a native
// program (`--context=/prod` reaches kubectl as `--context=C:/Program Files/Git/prod`), and which
// arguments it rewrites is a heuristic. A context with a slash in it (an EKS ARN, an OpenShift
// context) gets the step in words instead.
func pasteSafeArg(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', strings.ContainsRune("-_.:@", r):
		default:
			return false
		}
	}
	return true
}

// pasteSafeWord is pasteSafeArg for an argument that stands alone rather than after `--context=`:
// it must also START with a letter or digit, so no shell reads it as an option, a splat (`@x`
// in PowerShell) or a path to expand.
func pasteSafeWord(s string) bool {
	if !pasteSafeArg(s) {
		return false
	}
	c := s[0]
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// kubeContextsFor is KubeContexts, a seam so a test does not read the developer's kubeconfig.
var kubeContextsFor = KubeContexts

// helmReleaseSecretName is the Secret the Helm Secrets storage driver keeps one revision in.
func helmReleaseSecretName(name string, version int) string {
	return fmt.Sprintf("sh.helm.release.v1.%s.v%d", name, version)
}

// precheckTokenAudienceRelease reads historical user-supplied values before the upgrade writes.
func precheckTokenAudienceRelease(st *State) error {
	if st.ValuesOverlayIntent {
		return nil
	}
	cfg, err := helmActionConfigFor(st.KubeContext)
	if err != nil {
		return err
	}
	previous, err := previousReleaseValues(cfg, helmReleaseNameFor(st.Instance))
	if err != nil {
		return err
	}
	return refuseCarriedUnavailableValues(previous, "the previously installed release's user-supplied values", "upgrade")
}

// releaseValues is the value map helmInstall hands Helm, and the instance configuration
// document it writes beside the release: helmValues, composed into a document, then the
// install values that name the document instead of carrying it, then (on a run that is
// moving an instance) what the existing release carries forward. One function, so the
// API-server check in this package's tests (apiserver_render_test.go) installs exactly
// what a bootstrap installs rather than a restatement of it.
//
// 🔴 TWO VALUE MAPS, AND THE DIFFERENCE BETWEEN THEM IS THE SLICE. The authoring
// values carry the instance's credentials inside instance.config; the install
// values carry the NAME of a Secret dcctl wrote instead. Helm records the values
// of every revision it keeps, so anything that stays in this map stays readable
// for as long as that revision does — which is what makes rotating a credential
// something other than retracting it.
//
// st must already carry what carryForwardFromRelease reads out of previous: some of it
// is an input to helmValues.
func releaseValues(ctx context.Context, ch *chart.Chart, st *State, previous map[string]interface{}) (map[string]interface{}, []byte, error) {
	authoring := authoringValues(st)
	doc, err := composeInstanceConfig(ctx, ch, authoring)
	if err != nil {
		return nil, nil, err
	}
	vals, err := installValuesFor(authoring, st.Instance, doc)
	if err != nil {
		return nil, nil, err
	}
	// The area-bound areas' runtime-document digests, from the same derivation helmInstall writes
	// the Secrets from, so the annotation is the digest of the bytes the pods mount.
	set, err := prepareInstanceConfigSecrets(st, doc)
	if err != nil {
		return nil, nil, err
	}
	withAreaConfigChecksums(vals, set)
	vals[failedReplayActivationValue] = formatActivation(st.FailedReplayActivation)
	// Before helmInstall's config check rather than after it, so what is validated is
	// what is installed. A carried block that the chart refuses should fail there,
	// named, and not ten minutes later as a rollout that never became ready.
	if st.Evolving {
		previous, reservedNotice, err := carriedRelease(st, previous)
		if err != nil {
			return nil, nil, err
		}
		carryReleaseValues(vals, previous)
		carryReleaseImagePins(vals, st.carriedImagePins)
		// Offline, before any write: a reference to the instance entry of a copy-shaped name is
		// refused by its shape, as the chart refuses it.
		if err := validateCarriedRootKeyEnv(st.Instance, vals); err != nil {
			return nil, nil, err
		}
		if reservedNotice != "" {
			out(ctx).println(color.YellowString(reservedNotice))
		}
		pointLwm2mEnvAtTheIdentitiesSecret(st.Instance, vals)
		if msg := removedBodyCredentialStripNotice(previous); msg != "" {
			out(ctx).println(color.YellowString(msg))
		}
		if msg := removedIngressValuesNotice(previous); msg != "" {
			out(ctx).println(color.YellowString(msg))
		}
	}
	return vals, doc, nil
}

// removedBodyCredentialStripNotice is the one notice an upgrade prints when the release it
// replaces was bridging with capture.bodyCredential: strip, and "" otherwise. The key is
// not carried (event-sources refuses to start on it), so the instance is on the refusal after
// this upgrade; what the operator needs is to hear that before devices go quiet.
func removedBodyCredentialStripNotice(previous map[string]interface{}) string {
	node := interface{}(previous)
	for _, key := range []string{"functionalAreas", "event-sources", "config", "capture", "bodyCredential"} {
		m, ok := node.(map[string]interface{})
		if !ok {
			return ""
		}
		if node, ok = m[key]; !ok {
			return ""
		}
	}
	if v, _ := node.(string); v != "strip" {
		return ""
	}
	return "The release being replaced had capture.bodyCredential set to strip. That setting was removed: an MQTT event whose body " +
		"carries a device credential is now REFUSED, not accepted with the credential removed, so devices still sending one go quiet. " +
		"Watch devicechain_eventsources_total_msg_credential_in_mqtt_body, update those devices, and rotate their credentials."
}

// previousReleaseValues returns the values the release is currently installed with,
// or nil when there is no release yet.
//
// 🔴 THE USER-SUPPLIED VALUES, NOT THE COMPUTED ONES. action.GetValues with AllValues
// left off returns what was passed IN, which is the only half an upgrade may carry
// forward: the computed half is the chart's own defaults merged underneath, and
// carrying those would pin this instance to the defaults of the chart version it was
// installed with — freezing exactly the thing an upgrade exists to move.
//
// 🔑 AND THEY HOLD NO CREDENTIALS, which is what makes reading them safe. The
// instance's secrets were taken out of the release values when dcctl became the
// document's author — installValuesFor strips instance.config and leaves a NAME. This
// reads the map that change created.
func previousReleaseValues(cfg *action.Configuration, releaseName string) (map[string]interface{}, error) {
	vals, err := action.NewGetValues(cfg).Run(releaseName)
	if err == driver.ErrReleaseNotFound {
		// Not an error here. An instance whose release is gone but whose declaration
		// and configuration document survive is a real state — a release uninstalled
		// by hand — and the install branch below rebuilds it. There is simply nothing
		// to carry.
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading the values instance's release is currently installed "+
			"with, which this upgrade has to carry forward: %w", err)
	}
	return vals, nil
}

// deployedReleaseValues returns the user-supplied values of the release's last DEPLOYED revision,
// or nil when it has none. previousReleaseValues reads the LATEST revision, which is a failed one
// after an upgrade that did not finish; Helm upgrades from the deployed one, so what that
// revision pins is what is running.
func deployedReleaseValues(cfg *action.Configuration, releaseName string) (map[string]interface{}, error) {
	rel, err := cfg.Releases.Deployed(releaseName)
	if errors.Is(err, driver.ErrReleaseNotFound) || errors.Is(err, driver.ErrNoDeployedReleases) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading the deployed revision of the instance's release: %w", err)
	}
	return rel.Config, nil
}

// newHelmUpgrade builds the upgrade action every re-run of the chart goes through.
//
// Separated from helmInstall so the history bound has somewhere to be checked. The
// bound is one assignment, and a silently missing one assignment is precisely the
// failure it guards against: MaxHistory's zero value is not "a small default", it is
// "keep every revision forever".
func newHelmUpgrade(cfg *action.Configuration, namespace string) *action.Upgrade {
	upg := action.NewUpgrade(cfg)
	upg.Namespace = namespace
	upg.Wait = true
	upg.Timeout = helmTimeout
	upg.MaxHistory = helmMaxHistory
	return upg
}

// helmValues builds the value map the chart is installed with.
//
// Split out of helmInstall so it can be rendered and inspected without a cluster:
// the sizing this map carries is checked against the volume the infra step
// provisions (TestCompactReservationFitsItsSmallerVolume), and that check is only
// worth anything if it reads the map the install actually uses rather than a
// restatement of it.
func helmValues(st *State) map[string]interface{} {
	// Thread the broker-auth material into the instance config (ADR-025): the CA +
	// TLS flag, plus the shared service credential every service presents and the PUBLIC
	// halves of the callout's keys (the seeds go to a Secret of their own). Built as one nats map and
	// deep-merged over the chart's instance.config defaults (hostname/port/
	// persistence are preserved).
	natsVals := map[string]interface{}{}
	if st.Values["natsTlsEnabled"] == "true" {
		natsVals["tls"] = map[string]interface{}{
			"enabled": true,
			"ca":      st.Values["natsCA"],
		}
	}
	if seed := st.Values["natsCalloutIssuerSeed"]; seed != "" {
		// Only the PUBLIC halves of the callout's keys go in the document every service reads.
		// The seeds are written to a Secret of their own that only device-management mounts
		// (writeCalloutSecret): a seed here would let any pod sign a device grant or open a
		// device's CONNECT credentials.
		auth := map[string]interface{}{}
		// The shared login, while the instance still has one. Once it is retired the document names no
		// user or password at all: every area presents its own (areaLogins, below), and a document that
		// still carried the shared one would point a reader at a login the broker no longer has.
		if sharedLoginRetainedFor(st) {
			auth["user"] = natsauth.ServiceUser
			auth["password"] = st.Values["natsServicePassword"]
		}
		if pub := st.Values["natsCalloutIssuerPublic"]; pub != "" {
			auth["calloutIssuerPublic"] = pub
		}
		if pub := st.Values["natsCalloutXKeyPublic"]; pub != "" {
			auth["calloutXKeyPublic"] = pub
		}
		// The system-account login, written only when one was minted. Its ABSENCE is
		// the off switch for the broker-presence tap (see NatsAuthConfiguration), so
		// writing an empty user here would be writing a credential that cannot
		// authenticate rather than leaving the feature off.
		if sysPw := st.Values["natsSysPassword"]; sysPw != "" {
			auth["sysUser"] = natsauth.SysUser
			auth["sysPassword"] = sysPw
		}
		// The FLAG that the broker has the identity account, not its password (that is in a Secret only
		// user-management mounts). user-management refuses to start without the login once this is set.
		if st.Values[identityEnabledValue] == "true" {
			auth["identityAccount"] = true
		}
		// The FLAG that the broker has a login for every area, not the logins (each is in a Secret only its
		// own area mounts). An area refuses to start without its own once this is set.
		if st.Values[areaLoginsEnabledValue] == "true" {
			auth["areaLogins"] = true
		}
		natsVals["auth"] = auth
	}
	// The compact preset's JetStream/KV ceilings (compactSizing). Merged into the
	// SAME nats map as the broker-auth material above rather than assigned over it:
	// assigning would drop whichever block was written first, and the loser would be
	// either the ceilings (a silently full-size instance) or the credentials (a
	// service that cannot reach the broker at all).
	if st.Compact {
		for k, v := range compact.natsValues() {
			natsVals[k] = v
		}
	} else if p := sizeFor(st); p != nil {
		// A size preset states its own design rate (size.go), through the same key.
		natsVals["streamDesignRate"] = p.StreamDesignRate
	} else {
		// The standard profile states its design rate here rather than leaving it to the
		// chart: the chart's own default is "not sized by time", so that a raw `helm upgrade`
		// of an instance sized by hand never has its reservation raised by a default it did
		// not choose. dcctl checks the reservation against the volume, so it can say it.
		natsVals["streamDesignRate"] = config.DefaultStreamDesignRate
	}
	// The Helm half of the HA topology, merged for the same reason. Unconditional,
	// like its OpenTofu counterpart in infraVars: rendering streamReplicas even at 1
	// keeps both halves sourced from the one haTopology on every path, so they
	// cannot drift when HA is turned back OFF either. See haTopology.
	for k, v := range haFor(st.HA).natsValues() {
		natsVals[k] = v
	}
	// A sharding level's shardGroups block (shardlevel.go, precedence layer 2b). Nothing for off,
	// so an instance that names no level renders what it rendered before the axis existed.
	if block := shardLevelFor(st).shardGroupsBlock(); block != nil {
		natsVals["shardGroups"] = block
	}
	applyMqttFailClosed(natsVals, st)
	applyMqttDeviceUplinks(natsVals, st)
	infraVals := map[string]interface{}{}
	if len(natsVals) > 0 {
		infraVals["nats"] = natsVals
	}
	if httpVals := trustedProxiesValues(st); httpVals != nil {
		infraVals["http"] = httpVals
	}
	// Absent unless a developer asked for it on a local cluster (devegress.go).
	if egressVals := devAllowEgressValues(st); egressVals != nil {
		infraVals["egress"] = egressVals
	}
	// The shared service secret (ADR-044 amendment) backing the sync cross-service
	// call primitive, threaded into every service's instance config.
	if secret := st.Values["serviceAuthSecret"]; secret != "" {
		infraVals["serviceAuth"] = map[string]interface{}{"secret": secret}
	}
	// The instance secret-store root key (ADR-059): the base64 256-bit KEK that
	// wraps every per-secret DEK, threaded into every service's instance config so
	// each seals with the same instance KEK.
	if rootKey := st.Values["secretsRootKey"]; rootKey != "" {
		infraVals["secrets"] = map[string]interface{}{"rootKey": rootKey}
	}
	// The object store: what the services read (infrastructure.blob) here, and what the
	// chart does about it (the volume, the credentials projection) at the top level below.
	blobVals, blobStorageVals := objectStoreChartValues(st.ObjectStore, st.Instance, DefaultsToFilesystemObjectStore(st.Provider, st.Binding))
	if blobVals != nil {
		infraVals["blob"] = blobVals
	}
	instanceVals := map[string]interface{}{"id": st.Instance}
	configVals := map[string]interface{}{}
	if len(infraVals) > 0 {
		configVals["infrastructure"] = infraVals
	}
	// THE DATABASE PASSWORDS THE SERVICES CONNECT WITH.
	//
	// 🔴 UNTIL THIS LINE THEY CAME FROM THE CHART'S OWN DEFAULTS — the literal
	// `password: devicechain` in values.yaml, identical on every instance anyone has
	// ever built, and identical to the OpenTofu variable default that created the
	// role. Stating them here is what makes the value an instance's own.
	//
	// 🔑 IT IS THE SAME VALUE THAT WENT INTO THE CREDENTIALS SECRET, by construction:
	// both come from the one credentialSet this run settled. That is the entire
	// reason the credentials are resolved in one place before anything is applied —
	// the role and the connection string cannot be given different passwords if
	// there is only one to give.
	if creds := st.Credentials; creds != nil {
		configVals["persistence"] = map[string]interface{}{
			// 🔴 THE INSTANCE'S OWN LOGIN, not the store's owner. It owns this instance's
			// database and can connect to no other instance's.
			"rdb": map[string]interface{}{
				"configuration": map[string]interface{}{
					"username": st.Instance,
					"password": creds.RDBInstancePassword,
				},
			},
			"tsdb": map[string]interface{}{
				"configuration": map[string]interface{}{
					"username": dbRoleUsername,
					"password": creds.TSDBPassword,
				},
			},
		}
	}
	if len(configVals) > 0 {
		instanceVals["config"] = configVals
	}
	// The Secret of every area login this run provisions, named explicitly: the chart refuses to
	// render an enabled login area without one, because a release cannot see whether the login
	// exists (a plain Helm upgrade has nothing that creates it).
	if secrets := areaDatabaseSecretValues(st); len(secrets) > 0 {
		instanceVals["areaDatabaseSecrets"] = secrets
	}

	vals := map[string]interface{}{
		"instance": instanceVals,
		// Set the host explicitly (matching the chart default) so the deployed
		// ingress and the access report agree on one value. --no-tls turns off the
		// self-signed cert for a plain-HTTP (zero-warning) local URL.
		"ingress": ingressValues(st),
		"image":   map[string]interface{}{"registry": st.ImageRegistry, "tag": st.ImageVersion},
		// Metrics rendering (ServiceMonitors / PrometheusRule / dashboards) needs the
		// Prometheus Operator CRDs. `dcctl install` installs kube-prometheus-stack by
		// default, and its record says whether it did (st.NoMonitoring, via
		// FollowInstall) — so enable it, UNLESS the cluster was installed
		// --no-monitoring, where there is no operator and we must not render CRs
		// against absent CRDs.
		//
		// databaseBackups gates the WAL-archiving alerts (ADR-028, ADR-020 A2.5) and
		// comes from what the infrastructure REPORTED, not from a dcctl flag: with
		// archiving off the cnpg_pg_stat_archiver_* series do not exist, so rendering
		// those rules anyway yields four alerts that load, evaluate nothing, and never
		// fire. databaseNamespace is where the SHARED relational-store Cluster runs
		// (dc-system) — deliberately NOT instance.id, even though the instance's own
		// event-store Cluster does run there: the chart selects every database series
		// across both namespaces and only both, so the shared store is seen and another
		// instance's event store never raises this instance's alerts.
		//
		// cnpgNamespace is a THIRD namespace and not a typo for either of the
		// above: dc-system holds the shared relational store, the instance's namespace
		// holds its event store and its workloads (the release RECORD is in `default`,
		// see helmReleaseNamespace), and cnpg-system holds the OPERATOR that drives
		// every Cluster. It gates the operator's PodMonitor and the control-plane
		// alerting rules as one unit (ADR-020 A1.5). Absent means OFF here, with
		// no fallback to the chart's default — the same asymmetry the backup
		// alerts use, and for the same reason: rules that cannot fire look like a
		// monitored instance and are not, while no rules at all is visibly
		// nothing. An install whose outputs could not be read should get the
		// visible kind of gap.
		"metrics": map[string]interface{}{
			"enabled":         !st.NoMonitoring,
			"databaseBackups": st.Values[databaseBackupsKey] == "true",
			// Volume-snapshot base backups: the snapshot alerts, and the weekly
			// object-store base-backup threshold. Read back from the apply, as above.
			"databaseBackupSnapshots": st.Values[databaseBackupSnapshotsKey] == "true",
			"databaseNamespace":       databaseNamespaceFor(st),
			"cnpgNamespace":           st.Values[cnpgNamespaceKey],
		},
	}

	if len(blobStorageVals) > 0 {
		vals["blobStorage"] = blobStorageVals
	}
	// Absent unless the operator turned it on, so an instance that never did renders exactly as
	// it did before the feature existed.
	if mqttWebSocketEnabled(st) {
		vals["mqttWebSocket"] = map[string]any{"enabled": true}
	}
	if v := mqttExposureValues(st); v != nil {
		vals["mqttExposure"] = v
	}
	// The MQTT 5 Preview's topology pass in the broker-admin hook: absent unless the state carries an
	// activation generation, so an instance without one renders exactly as before the Preview.
	if st.Values[mqtt5PreviewGenerationValue] != "" {
		vals["brokerAdmin"] = map[string]interface{}{"mqtt5Preview": true}
	}
	// update-management without the instance store: the chart takes the area out of the pods
	// that mount the volume, and the service builds no store whatever the instance configures.
	// See updateStoreMountless. Absent otherwise, so a shareable store renders the default.
	if updateStoreMountless(st) {
		mergeFunctionalArea(vals, "update-management", map[string]interface{}{
			"config": map[string]interface{}{"updates": map[string]interface{}{"objectStore": "none"}},
		})
	}

	// Deployment selection: normally the named profile (or "" → the chart's default).
	// When --enable-area added extra areas, ResolveEnabledAreas already expanded
	// profile ∪ extras into one validated explicit set; emit THAT as
	// enabledFunctionalAreas and NOT profile, because the chart rejects both being set
	// at once (_helpers.tpl). The expansion preserves the profile's areas, so this is
	// purely additive.
	if len(st.EnabledAreas) > 0 {
		// The chart's values schema validates enabledFunctionalAreas as a JSON array;
		// a Go []string is not the jsonType its validator accepts, so hand it
		// []interface{} of strings (the shape a YAML/JSON values file would produce).
		areas := make([]interface{}, len(st.EnabledAreas))
		for i, a := range st.EnabledAreas {
			areas[i] = a
		}
		vals["enabledFunctionalAreas"] = areas
	} else {
		vals["profile"] = st.Profile
	}

	// Compact lowers the SCHEDULING requests so the pods fit a small node. It does
	// not touch limits — see compactSizing.CPURequest. These are the TOP-LEVEL
	// resources; the chart merges an area's own block (the event-path areas' raised
	// CPU limits) over them key by key, so the lowered requests reach every area
	// without this knowing which areas have one.
	//
	// The chart's measured per-area requests (functionalAreas.<area>.measuredRequests)
	// sit between the top-level map and an area's own block, so they would win over
	// the lowered requests. Switching that layer off is ONE top-level write, like the
	// requests themselves. Writing per-area requests here instead would need a second
	// list, in dcctl, of which areas the chart sizes — the knowledge this is written
	// not to have.
	if st.Compact {
		vals["resources"] = compact.resourceValues()
		vals["useMeasuredRequests"] = false
	}

	// How many event-management pods run, and the same count the infra step reserves
	// event-store connections for: see persistenceTopology. Unconditional, like
	// haFor's halves, so turning --ha off renders 1 rather than leaving the chart's
	// value to whatever the release held.
	persistenceFor(st).mergeInto(vals)

	// LwM2M PSK provisioning (--lwm2m-identities): bind each identity into lwm2m-ingest's config
	// (security.identities[]) + an extraEnv secretKeyRef that projects its key from a Secret BY NAME.
	// No key goes into these values: the Secret is written by dcctl outside the release
	// (syncLwm2mIdentitiesSecret). The area is
	// turned on separately via EnabledAreas (the flag implies --enable-area
	// lwm2m-ingest); this only supplies its config, merged so it coexists with any
	// other functionalAreas block rather than overwriting it.
	if len(st.Lwm2mIdentities) > 0 {
		mergeFunctionalArea(vals, "lwm2m-ingest", lwm2mProvisioning(st.Instance, st.Lwm2mIdentities))
	}

	// Sparkplug sources (--sparkplug-source): the sources into sparkplug-ingest's configuration,
	// merged rather than assigned for the same reason as the LwM2M block above.
	// No password goes into these values: the Secret is written by dcctl outside the release
	// (syncSparkplugBrokerSecret) and the release carries only its name.
	if len(st.SparkplugSources) > 0 {
		mergeFunctionalArea(vals, "sparkplug-ingest", sparkplugProvisioning(st.Instance, st.SparkplugSources))
	}

	for name, pin := range st.releaseImagePins {
		switch name {
		case brokerImageName:
			// OpenTofu owns the broker image.
		case brokerAdminImageName:
			mergeOverlay(vals, map[string]interface{}{"brokerAdmin": map[string]interface{}{
				"image": pinnedImageRef(st.ImageRegistry, st.ImageVersion, pin),
			}})
		case "frontend":
			vals["frontend"] = map[string]interface{}{"image": map[string]interface{}{
				"repository": st.ImageRegistry + "/" + pin.Repository,
				"tag":        st.ImageVersion + "@" + pin.Digest,
			}}
		default:
			mergeFunctionalArea(vals, name, map[string]interface{}{
				"image":      pinnedImageRef(st.ImageRegistry, st.ImageVersion, pin),
				"imageIndex": base64.StdEncoding.EncodeToString(pin.Index),
			})
		}
	}

	// The writer census's release catalogue: written only from this run's own stamped record,
	// and absent (so the census clears no pod by its digest) whenever the run has none.
	if st.releaseCatalogue != "" {
		mergeOverlay(vals, map[string]interface{}{claimReadinessReleaseValue[0]: map[string]interface{}{
			claimReadinessReleaseValue[1]: st.releaseCatalogue,
		}})
	}

	// The size preset sits BELOW everything above (size.go, precedence layer 2): it is merged
	// as the base and what dcctl computed is merged over it, so an HA replica count or the
	// envelope switch beats a preset and the --values overlay (authoringValues) beats both. Base
	// and compact have no preset values and return vals untouched, byte for byte.
	if preset := sizeFor(st).helmValues(); len(preset) > 0 {
		mergeOverlay(preset, vals)
		return preset
	}
	return vals
}

// helmUninstall removes the named instance's chart release, deleting every resource
// the chart created (workloads, services, ingress, and the instance namespace).
// A missing release is success on a cluster holding no other DeviceChain release; on one
// that holds another instance's, it is the typed refusal below, which the caller resolves
// into either a resumed destroy or a stale record — see resolveForeignRelease.
//
// 🔴 IT STILL CHECKS WHOSE THE RELEASE IS, AND THE INSTANCE-DERIVED NAME IS NOT A
// SUBSTITUTE FOR THAT. This function destroys data, and templates/namespace.yaml renders
// the instance namespace INSIDE the release, so an uninstall cascade-deletes the
// namespace and everything in it. The name is now evidence and no longer merely a
// label — but it is evidence THIS binary wrote, and a release named "dc-a" whose values
// say instance.id is "b" is a contradiction rather than a permission.
//
// Measured on a live cluster, 2026-09-12, back when one constant name served every
// instance: a destroy of instance "b" that left the cluster running, for an instance "b"
// that had never been installed, removed instance "a" in its entirety — namespace, all ten deployments,
// the release — and closed with `Instance "b" uninstalled; cluster kind-a left running.`
// The rename makes that particular lookup impossible; the check below is what makes the
// claim true rather than merely likely.
//
// 🔴 AND IT SWEEPS THE LEGACY RELEASE, WHICH IS THE HALF THE RENAME WOULD OTHERWISE
// BREAK. Every release before v0.17.0 installed under one constant name, and `dcctl
// upgrade` refuses those instances and PRESCRIBES destroy-then-bootstrap. A destroy that
// looked only under the new name would find nothing, take the idempotent-success branch,
// and report success having left the release record behind — turning the one remedy this
// release offers into a remedy that half-works. See uninstallLegacyRelease.
func helmUninstall(ctx context.Context, kubeContext, instance string, confirm func(context.Context) error) error {
	actionConfig, err := helmActionConfigFor(kubeContext)
	if err != nil {
		return err
	}
	removed, err := uninstallRelease(ctx, actionConfig, kubeContext, helmReleaseNameFor(instance), instance, confirm)
	if err != nil {
		return err
	}
	sweptLegacy, err := uninstallLegacyRelease(ctx, actionConfig, kubeContext, instance, confirm)
	if err != nil {
		return err
	}
	if removed || sweptLegacy {
		return nil
	}
	return foreignReleaseRefusal(actionConfig, instance)
}

// foreignReleaseRefusal answers "nothing of this instance was here" by asking what IS.
//
// 🔴 WITHOUT IT THE RENAME SILENTLY UNDOES #862 AND #1065. Those fixes turned a destroy
// that found somebody else's release into a refusal, which uninstallInstance routes
// through uninstallOutcome to resolveForeignRelease: that checks the named instance has
// no footprint here, removes its stale local record, and closes with a line saying the
// installed instance was LEFT ALONE. Naming releases after instances removes the
// COLLISION those fixes were about — a destroy can no longer find another instance's
// release under the name it asked for — but it also removes the SIGNAL, because a release
// that is simply not found is the idempotent-success branch. The result was `dcctl destroy
// local <typo>` printing `Instance "<typo>" uninstalled` over a cluster it had not touched,
// which is the exact sentence resolveForeignRelease exists to prevent.
//
// 🔑 AN EMPTY CLUSTER IS STILL SUCCESS, AND THAT IS WHAT KEEPS DESTROY IDEMPOTENT. Only a
// cluster holding a DIFFERENT instance earns the refusal; a cluster holding nothing is a
// re-run, or an instance whose release was removed by hand, and those must stay quiet.
func foreignReleaseRefusal(cfg *action.Configuration, instance string) error {
	held, err := deviceChainReleaseHoldings(cfg)
	if err != nil {
		return err
	}
	for _, h := range held {
		if h.Instance != instance {
			return &foreignReleaseError{Owner: h.Instance, Instance: instance, Release: h.Name, Absent: true}
		}
	}
	return nil
}

// helmActionConfigFor is the seam this command's tests reach through, for the same
// reason readClusterInstances and lookupDeployedInstance are indirected.
//
// 🔴 WITHOUT IT THE ONLY THING UNDER TEST IS THE HELPERS, NOT THE WIRING. Both refusals
// below and the legacy sweep are correct functions that this command has to actually
// CALL, and a call sitting behind a live Helm connection is one no unit test reaches — so
// a change that dropped the sweep would break nothing, and the guard would still pass its
// own test while `dcctl destroy` quietly stopped removing pre-v0.17.0 releases. Helm's
// storage has an in-memory driver, so swapping this makes the whole path exercisable
// against real action.List, action.NewGetValues and action.NewUninstall.
var helmActionConfigFor = helmActionConfig

// uninstallRelease removes one named release, after confirming it belongs to the
// instance this command was told to destroy, and reports whether it removed anything.
//
// 🔑 THE BOOL IS WHAT LETS THE CALLER TELL "DONE" FROM "NOTHING HERE". Both are a nil
// error — an absent release is idempotent success — and collapsing them is how a destroy
// ends up reporting that it uninstalled a cluster it never touched. See
// foreignReleaseRefusal.
func uninstallRelease(ctx context.Context, cfg *action.Configuration, kubeContext, releaseName, instance string, confirm func(context.Context) error) (bool, error) {
	owner, present, err := releaseInstanceNamed(cfg, releaseName)
	if err != nil {
		return false, err
	}
	if !present {
		// Nothing installed. Idempotent success, as before: a destroy re-run, or an
		// instance whose release was removed by hand, is not a failure.
		return false, nil
	}
	if err := uninstallRefusalReason(owner, instance, releaseName); err != nil {
		return false, err
	}

	un := action.NewUninstall(cfg)
	un.Wait = true
	un.Timeout = helmTimeout
	_, err = awaitUninstall(ctx, os.Stdout, kubeContext, func() (*release.UninstallReleaseResponse, error) {
		if err := confirm(ctx); err != nil {
			return nil, err
		}
		return un.Run(releaseName)
	})
	if err != nil && !errors.Is(err, driver.ErrReleaseNotFound) {
		return false, err
	}
	if _, present, checkErr := releaseInstanceNamed(cfg, releaseName); checkErr != nil {
		return false, fmt.Errorf("verifying removal of Helm release %q: %w", releaseName, checkErr)
	} else if present {
		return false, fmt.Errorf("Helm release %q still exists after uninstall", releaseName)
	}
	// If it disappeared before Helm could load it, still check for foreign releases.
	return err == nil, nil
}

// awaitUninstall runs a Helm uninstall to completion, and says so once if the operator
// interrupts it.
//
// 🔴 HELM'S UNINSTALL CANNOT BE CANCELLED, SO AN INTERRUPT IS ACKNOWLEDGED, NOT OBEYED.
// Uninstall.Run (Helm v3.21.4) takes no context: it runs the pre-delete hooks, deletes
// the release's resources, waits for them to go — WaitForDelete on a background context —
// and runs the post-delete hooks, giving each of those three phases up to helmTimeout of
// its own. Returning early on ctx.Done would not stop any of that; it would only abandon
// a goroutine still deleting things while the destroy reported itself interrupted and
// moved on to giving back its lock. And saying NOTHING is worse
// than either: an operator who pressed Ctrl-C and sees no reaction for minutes presses it
// again, and the second interrupt exits dcctl without running the deferred release of the
// cluster lock. So the interrupt is answered at once, with what is happening and what the
// second one costs, and the wait goes on until Helm is done.
//
// 🔴 IT RETURNS THE UNINSTALL'S OWN RESULT, NOT ctx.Err(). Whether the release is gone is
// a fact the caller acts on — uninstallRelease turns it into "removed something" — and
// dcctl waited precisely so that fact would be known. The cancelled context still stops
// the run at the next step that honours it.
//
// The notice starts on a fresh line: it lands while a doing() line is still open, and the
// done() or failure that closes that line comes after it.
func awaitUninstall(ctx context.Context, out io.Writer, kubeContext string, run func() (*release.UninstallReleaseResponse, error)) (*release.UninstallReleaseResponse, error) {
	// Interrupted before it began: nothing has been asked of Helm, so there is nothing to
	// wait for and nothing to acknowledge.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	type result struct {
		v   *release.UninstallReleaseResponse
		err error
	}
	finished := make(chan result, 1)
	go func() {
		v, err := run()
		finished <- result{v, err}
	}()
	interrupted := ctx.Done()
	for {
		select {
		case r := <-finished:
			return r.v, r.err
		case <-interrupted:
			// Nil from here on: a closed channel is always ready, and the notice is said once.
			interrupted = nil
			fmt.Fprintln(out)
			fmt.Fprintln(out, color.YellowString("%s", uninstallInterruptNotice(kubeContext)))
		}
	}
}

// uninstallInterruptNotice is what an operator is told when they interrupt a Helm
// uninstall. See awaitUninstall.
func uninstallInterruptNotice(kubeContext string) string {
	return fmt.Sprintf("  interrupt received: Helm cannot be stopped part-way through an uninstall, so dcctl "+
		"is waiting for it to finish — its pre-delete hooks, the deletes and its post-delete hooks, each "+
		"allowed up to %s — and will then stop and give back its lock on the cluster.\n"+
		"  Pressing Ctrl-C again stops waiting immediately, but exits WITHOUT giving back this destroy's "+
		"lock. Before re-running `dcctl destroy`, make sure the previous process has stopped. If it left "+
		"the lock behind, use `dcctl instances reclaim --kube-context %s`.",
		helmTimeout, kubeContext)
}

// uninstallLegacyRelease removes the pre-v0.17.0 constant-named release when it belongs
// to the instance being destroyed, and leaves it alone when it does not.
//
// 🔴 A FOREIGN OWNER IS SKIPPED HERE AND REFUSED ONE FUNCTION UP, AND THE ASYMMETRY IS
// ABOUT WHICH QUESTION EACH NAME ANSWERS. Under the instance-derived name, a release
// called "dc-a" that says it belongs to "b" is a CONTRADICTION — two attributions this
// binary controls disagreeing — and the only safe reading of a contradiction is to stop
// immediately. The legacy name carries no instance at all, so a legacy release owned by
// somebody else is not a contradiction; it is the ordinary fact that this cluster belongs
// to another instance, and that is a question about the whole cluster rather than about
// this one release.
//
// 🔴 SKIPPING IT IS NOT THE END OF THE MATTER, AND AN EARLIER VERSION OF THIS COMMENT
// CLAIMED IT WAS. It argued that refusing here "would fail the very destroy that exists
// to clear a stale local record", which has the caller exactly backwards: the refusal is
// the MECHANISM by which such a record is cleared. uninstallInstance routes a
// foreignReleaseError through uninstallOutcome to resolveForeignRelease, which proves the
// named instance has no footprint here, removes its record, and returns a success the
// caller recognises. Skipping and saying nothing cleared the record too — on one path,
// without the footprint check, and under a closing line that claimed an uninstall. So the
// cluster-wide question is asked once, after both names have been tried, in
// foreignReleaseRefusal.
//
// 🔑 AN UNATTRIBUTABLE LEGACY RELEASE STILL FAILS CLOSED. releaseInstanceNamed's third
// answer is an error, and it stays an error here: "there is a DeviceChain release and I
// cannot tell whose" must never resolve to the branch that deletes it.
func uninstallLegacyRelease(ctx context.Context, cfg *action.Configuration, kubeContext, instance string, confirm func(context.Context) error) (bool, error) {
	owner, present, err := releaseInstanceNamed(cfg, legacyHelmReleaseName)
	if err != nil {
		return false, err
	}
	if !present || owner != instance {
		return false, nil
	}
	out(ctx).println(color.YellowString(
		"  Instance %q was built by a release that installed under the name %q; removing that "+
			"release too.", instance, legacyHelmReleaseName))
	return uninstallRelease(ctx, cfg, kubeContext, legacyHelmReleaseName, instance, confirm)
}

// foreignReleaseError is the refusal below, as a value the CALLER can recognise.
//
// 🔴 A TYPE RATHER THAN A MESSAGE, BECAUSE ONE CALLER HAS TO ACT ON THIS PARTICULAR
// REFUSAL AND ON NO OTHER. uninstallInstance answers it by asking whether the instance
// it was told to destroy has anything in this cluster at all, and that question ends in
// removing local state — see resolveForeignRelease. A caller that recognised the refusal
// by matching words in its message would start clearing state the day the wording
// changed, or the day some unrelated failure happened to contain them. The shape is
// ErrForeignSecret's, for the same reason.
type foreignReleaseError struct {
	// Owner is the instance the installed release belongs to; Instance is the one the
	// operator named. They are never equal here — an equal pair is not a refusal.
	Owner, Instance string
	// Release is the release whose values disagree with the instance, so the message
	// names the object an operator can go and look at.
	Release string
	// Absent says the named instance has NO release here and Release is simply another
	// instance's — not a release whose name and values contradict each other.
	//
	// 🔴 ONLY AN ABSENT RELEASE MAY BE RESUMED OVER (see resolveForeignRelease); a
	// contradiction never is: something renamed or re-used a release.
	Absent bool
}

func (e *foreignReleaseError) Error() string {
	if e.Absent {
		// Not the contradiction message below: nothing here disagrees with itself, and
		// telling the operator to destroy the instance that IS installed would send them
		// to remove a neighbour.
		return fmt.Sprintf(
			"instance %q has no Helm release in this cluster; the DeviceChain release here, %q, belongs to "+
				"instance %q and was left alone.\n\n"+
				"  If %q is a stale local record — a bootstrap that failed part-way leaves one —\n"+
				"  `dcctl instances list` shows what dcctl believes it has.",
			e.Instance, e.Release, e.Owner, e.Instance)
	}
	return fmt.Sprintf(
		"the Helm release %q in this cluster says it belongs to instance %q, not %q, so "+
			"uninstalling it would destroy an instance this command did not name. dcctl installs "+
			"each instance under a release named after it, so a release whose NAME and whose "+
			"instance.id disagree has been renamed, re-used, or installed by hand — which is "+
			"exactly when guessing is worst.\n\n"+
			"  To remove the instance that is actually installed here:\n"+
			"      dcctl destroy <provider> %s\n\n"+
			"  Inspect the release itself with:\n"+
			"      helm get values %s -n %s\n\n"+
			"  If %q is a stale local record — a bootstrap that failed part-way leaves one —\n"+
			"  `dcctl instances list` shows what dcctl believes it has.",
		e.Release, e.Owner, e.Instance, e.Owner, e.Release, helmReleaseNamespace, e.Instance)
}

// uninstallRefusalReason returns the refusal, or nil when this uninstall may proceed.
//
// Separated from helmUninstall so the policy can be exercised without a cluster — the
// same reason rebuildRefusalReason is separate from its step. A guard whose refusal has
// only ever been produced by hand on a kind cluster is a guard the next edit removes.
//
// 🔴 IT RETURNS error, NOT *foreignReleaseError, AND THAT IS NOT A STYLE CHOICE. A
// function returning the concrete pointer hands its caller a TYPED NIL, which is not
// nil — so `if err := uninstallRefusalReason(...); err != nil` would refuse every
// uninstall, including the instance's own, and the negative control below is what would
// catch it.
func uninstallRefusalReason(owner, instance, releaseName string) error {
	if owner == instance {
		return nil
	}
	return &foreignReleaseError{Owner: owner, Instance: instance, Release: releaseName}
}

// helmActionConfig reaches the release records a cluster holds.
//
// One definition rather than one per caller, for the same reason helmReleaseNameFor and
// helmReleaseNamespace live together above: every reader of the release has to look in
// the same namespace as the writer, and a namespace written down once per call site is
// a namespace that eventually disagrees with itself. The logger is discarded because
// Helm's storage driver narrates every read at info level, which would interleave with
// dcctl's own step output.
func helmActionConfig(kubeContext string) (*action.Configuration, error) {
	if _, err := RestConfig(kubeContext); err != nil {
		// Helm reads the same kubeconfig with client-go and would return its reason
		// unchanged; dcctl's own check says what is wrong without quoting the file.
		return nil, err
	}
	return releaseActionConfig(kubeContext)
}

// releaseActionConfig is helmActionConfig without the kubeconfig check, for helmInstall, which
// judges the instance's own configuration before anything about the cluster.
func releaseActionConfig(kubeContext string) (*action.Configuration, error) {
	settings := cli.New()
	settings.KubeContext = kubeContext
	cfg := new(action.Configuration)
	if err := cfg.Init(settings.RESTClientGetter(), helmReleaseNamespace, "secret",
		func(string, ...interface{}) {}); err != nil {
		return nil, err
	}
	storeSlimReleases(cfg)
	return cfg, nil
}

// releaseInstanceNamed reports which instance the named release belongs to.
//
// Three answers rather than two, for the same reason reuseMintedCredential has three:
// "there is no release" and "there is a release I cannot attribute" call for OPPOSITE
// handling, and collapsing them into an empty string makes the second read as the
// first — which is the branch that deletes.
//
//   - (_, false, nil) — no release here. The caller returns success.
//   - (id, true, nil) — a release, and this is whose it is.
//   - (_, _, err)     — a release that could not be attributed. The caller must NOT
//     uninstall it. "We could not tell" never resolves to the destructive answer, the
//     same rule clusterArchivePath and reuseMintedCredential are written to.
func releaseInstanceNamed(cfg *action.Configuration, releaseName string) (string, bool, error) {
	get := action.NewGetValues(cfg)
	// 🔴 THE COMPUTED VALUES, NOT THE SUPPLIED ONES — the opposite of what
	// previousReleaseValues wants, deliberately. That function reads the supplied half
	// because an upgrade may only carry forward what was passed IN. The question here
	// is which namespace the release actually RENDERED into, and instance.id has a
	// chart default ("devicechain", deploy/helm/devicechain/values.yaml). A release
	// installed directly with Helm and using that default therefore
	// supplies no id at all while deploying into a real namespace, and reading the
	// supplied half would attribute it to nobody and take the destructive branch.
	get.AllValues = true
	vals, err := get.Run(releaseName)
	if err == driver.ErrReleaseNotFound {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("reading the values of release %q in this cluster, to check which "+
			"instance it belongs to before uninstalling it: %w", releaseName, err)
	}
	return instanceIDFromValues(vals, releaseName)
}

// instanceIDFromValues digs instance.id out of a rendered value map.
//
// Split from the Helm call so every way it can be wrong is exercisable without a
// cluster, and because the failure that matters is a SHAPE change. If the chart ever
// moves or renames this key, a version returning "" would make every release
// unattributable — and depending on which way the caller read that, either refuse every
// destroy or guard none. It errors, so the caller cannot read a missing key as an
// answer.
func instanceIDFromValues(vals map[string]interface{}, releaseName string) (string, bool, error) {
	unattributable := func() (string, bool, error) {
		return "", false, fmt.Errorf(
			"the Helm release %q in this cluster does not say which instance it belongs to "+
				"(no instance.id in its values), so it cannot be told from another instance's. "+
				"Refusing to uninstall it rather than guess — inspect it with "+
				"`helm get values %s -n %s`",
			releaseName, releaseName, helmReleaseNamespace)
	}
	inst, ok := vals["instance"].(map[string]interface{})
	if !ok {
		return unattributable()
	}
	id, ok := inst["id"].(string)
	if !ok || id == "" {
		return unattributable()
	}
	return id, true, nil
}

// loadEmbeddedChart materializes the embedded chart files into an in-memory
// Helm chart (no disk extraction needed — the Helm loader accepts buffered
// files keyed by their chart-relative path).
func loadEmbeddedChart() (*chart.Chart, error) {
	return loadChartFS(assets.HelmChart())
}

// loadChartFS materializes a chart held in an fs.FS, rooted at its Chart.yaml,
// into an in-memory Helm chart. The instance chart goes through it, and so do
// the tests that render the charts embedded under the OpenTofu tree.
func loadChartFS(src fs.FS) (*chart.Chart, error) {
	var files []*loader.BufferedFile
	err := fs.WalkDir(src, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		b, rerr := fs.ReadFile(src, path)
		if rerr != nil {
			return rerr
		}
		files = append(files, &loader.BufferedFile{Name: path, Data: b})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return loader.LoadFiles(files)
}

// refuseLegacyNamedRelease stops a run that would install beside a release this instance
// already owns under the pre-v0.17.0 name.
//
// Separated from helmInstall so the policy is exercisable without a cluster, and written
// to return nil in every case but the one it names: a cluster with no legacy release, or
// one whose legacy release belongs to somebody else, is not this function's business —
// the first is the ordinary case and the second is answered by the second-instance
// boundary long before this step.
func refuseLegacyNamedRelease(cfg *action.Configuration, instance string) error {
	if _, present, err := releaseInstanceNamed(cfg, helmReleaseNameFor(instance)); err != nil {
		return err
	} else if present {
		// Already on this release's convention. Nothing to refuse; the upgrade path below
		// moves it.
		return nil
	}
	owner, present, err := releaseInstanceNamed(cfg, legacyHelmReleaseName)
	if err != nil {
		return err
	}
	if !present || owner != instance {
		return nil
	}
	return &ErrLegacyNamedRelease{Instance: instance, Release: legacyHelmReleaseName}
}

// ErrLegacyNamedRelease is the refusal, as a type so the drill can assert it is THIS one
// rather than merely that the command failed.
type ErrLegacyNamedRelease struct {
	// Instance is the instance whose release predates the per-instance naming.
	Instance string
	// Release is the name it is installed under.
	Release string
}

func (e *ErrLegacyNamedRelease) Error() string {
	return fmt.Sprintf(
		"instance %q is installed as the Helm release %q, which is the single name every "+
			"release before v0.17.0 shared. This release installs each instance under a release "+
			"named after it, and the two cannot be reconciled in place: Helm will not adopt "+
			"objects that belong to another release, so continuing would stand a second set of "+
			"workloads beside the ones that are running.\n\n"+
			"  The supported path is to destroy the instance and build it again:\n\n"+
			"      dcctl destroy <provider> %s\n"+
			"      dcctl bootstrap <provider> %s\n\n"+
			"That takes %q's data with it. Before v1.0.0 an instance may be recreated; this is "+
			"one of the changes that requires it.",
		e.Instance, e.Release, e.Instance, e.Instance, e.Instance)
}

// ingressValues is the chart's ingress block: the host, TLS, and which front end serves them.
//
// The front end is always named, so an unsettled State renders the Gateway, which is what a
// new install gets.
func ingressValues(st *State) map[string]interface{} {
	controller := st.IngressController
	if controller == "" {
		controller = frontEndGateway
	}
	ing := map[string]interface{}{
		"enabled":    true,
		"controller": controller,
		"host":       st.Values["ingressHost"],
		"tls":        map[string]interface{}{"enabled": !st.NoTLS},
	}
	if st.LegacyRoutesChecked {
		ing["removeLegacyRoutes"] = true
	}
	if controller == frontEndGateway && st.GatewayTLSSecret != "" {
		ing["gateway"] = map[string]interface{}{"tlsSecretName": st.GatewayTLSSecret}
	}
	return ing
}

// releaseSubmitter is the Helm half of a release: install or upgrade the chart with these values,
// waiting as the action does. helmInstall passes the real one; a test passes one that records the
// values, so what is checked is what the release would have been handed.
type releaseSubmitter func(ctx context.Context, vals map[string]interface{}) error

// applyRelease is everything helmInstall does from the first credential write to the end of the
// release: the Secrets the pods mount and the values that stamp them, the release itself (submit),
// then what follows it. Split out so it can be driven with a fake cluster and a recorded release.
func applyRelease(ctx context.Context, typed kubernetes.Interface, st *State, previous map[string]interface{},
	legacyPSKs map[string]string, configSecrets instanceConfigSecretSet, vals map[string]interface{}, submit releaseSubmitter) error {
	if _, err := readRootKeySecret(ctx, typed, InstanceNamespace(st.Instance), st.Instance, st.Values["secretsRootKey"]); err != nil {
		return err
	}
	// The object store's S3 credentials, copied in beside the document. Before the release
	// for the same reason: the pods project the Secret at container start, and a Secret
	// that arrives after them is a rollout that waits on it.
	digest, err := syncObjectStoreCredentials(ctx, typed, st)
	if err != nil {
		return err
	}
	withObjectStoreCredentialsDigest(vals, digest)
	// The Sparkplug broker passwords, written by dcctl outside the release and named by the
	// sparkplug-ingest pods' secretKeyRef; only a digest of them, salted per instance, is a value.
	// These credential writes are the FIRST phase only: additive, so the old pods keep every key they name if
	// the release fails. What removes a key or the Secret runs after the release (finishOwnedSecrets).
	spDigest, spPost, err := syncSparkplugBrokerSecret(ctx, typed, st)
	if err != nil {
		return err
	}
	withSparkplugCredentialsChecksum(vals, spDigest)
	// The LwM2M pre-shared keys, the same way: dcctl's own Secret, written before the release, named
	// by the lwm2m-ingest pods' secretKeyRef, with only a version stamp as a value. An instance built
	// when the chart rendered them from the release values has them moved out here, first.
	lwPost, err := settleLwm2mIdentities(ctx, typed, st, previous, legacyPSKs, vals)
	if err != nil {
		return err
	}
	// The callout's seeds, before the release and beside the document: only device-management
	// mounts this Secret, and its pods project it at container start.
	calloutPost, err := writeCalloutSecret(ctx, typed, st)
	if err != nil {
		return err
	}
	// ...and the identity-account login, which only user-management mounts.
	if err := writeIdentitySecret(ctx, typed, st); err != nil {
		return err
	}
	// ...and every area's own broker login, each in a Secret only that area mounts.
	if err := writeNatsLoginSecrets(ctx, typed, st); err != nil {
		return err
	}
	if err := writeMQTT5PreviewSecrets(ctx, typed, st); err != nil {
		return err
	}
	// ...and the bound mint credentials, minted when absent and stamped so
	// both recipients roll onto a new credential (see areaMintCredentialStamps).
	mintStamps, err := prepareAreaMintCredentials(ctx, typed, st, vals)
	if err != nil {
		return err
	}
	// ...and the generation of every area's own database login, minted by provisioning before this:
	// only the non-secret stamp is a value, and it rolls the area's pods when the password changed.
	gens, err := areaDatabaseLoginGenerations(ctx, typed, st)
	if err != nil {
		return err
	}
	withAreaDatabaseLoginGenerations(vals, gens)
	if err := writeInstanceConfigSecrets(ctx, typed, st, configSecrets); err != nil {
		return err
	}

	// Helm may report success with old replicas still running. Wait for changed mint stamps
	// and retiring observer references within the same release time budget.
	// 🔴 THE CREDENTIAL AND CONFIGURATION WRITES ABOVE TAKE SECONDS, AND THE SUBMIT STARTS A
	// MINUTES-LONG ROLLOUT: a run whose lock was reclaimed meanwhile must not hand its release to
	// Helm over its successor's.
	if err := stillHoldsTheCluster(ctx, st, "submitting the release"); err != nil {
		return err
	}
	replay := st.pause != nil && st.pause.replay && len(changedAreaMintStamps(previous, mintStamps)) == 0
	if st.pause != nil && !replay {
		if err := st.pause.beforeSubmit(ctx); err != nil {
			return err
		}
	}
	started := time.Now()
	var releaseErr error
	if !replay {
		// Last before the submit, so the two areas are down only for the release itself.
		if err := drainForFailedReplay(ctx, typed, st, failedReplayDrainTimeout, time.Second); err != nil {
			return err
		}
		releaseErr = submit(ctx, vals)
	}
	if releaseErr == nil {
		mintBaseline := previous
		if st.pause != nil {
			// The previous revision can already carry these stamps after an
			// interruption. Read the rollout before finishing the Secret work.
			mintBaseline = nil
		}
		changed := changedAreaMintStamps(mintBaseline, mintStamps)
		// Helm records the stamp before the strict wait below finishes. A retry
		// must still confirm a hosted caller's rollout with an unchanged stamp.
		for _, h := range hostedCallers {
			if mintStamps[h.caller] != "" && !slices.Contains(changed, h.caller) {
				changed = append(changed, h.caller)
			}
		}
		releaseErr = awaitAreaMintRollouts(ctx, typed, st, changed, started.Add(helmTimeout))
	}
	if releaseErr == nil && calloutPost.run != nil {
		releaseErr = awaitCredentialRollouts(ctx, typed, st, []string{"device-management"},
			"the removal of the publisher observer credential", started.Add(helmTimeout))
	}
	// The SECOND phase of the credentials Secrets: only after the release has succeeded is a key or a
	// Secret the old pods referenced removed (see ownedsecret_phased.go).
	// A failed release after this run re-passworded an area's login still restarts that area's pods
	// onto the new password (restartAreasOnNewLogins).
	// 🔴 THE RESTART PATCHES DEPLOYMENTS: a lock lost during the release stops them, keeping both errors.
	if ferr := stillHoldsTheCluster(ctx, st, "restarting areas on their new database logins"); ferr != nil {
		return errors.Join(releaseErr, ferr)
	}
	if st.pause == nil {
		releaseErr = restartAreasOnNewLogins(ctx, typed, st, gens, releaseErr)
	}
	releaseErr = fenceBeforePrune(ctx, st, releaseErr)
	return finishOwnedSecrets(ctx, st, releaseErr, []postReleaseStep{spPost, lwPost, calloutPost},
		func(msg string) { out(ctx).println(color.YellowString("warning: " + msg)) })
}

// fenceBeforePrune asks the cluster lock again once the release has succeeded and before the
// second phase of the credentials Secrets removes keys the old pods referenced.
//
// 🔴 THE RELEASE IS MINUTES LONG. A run whose lock was reclaimed during it must not prune with
// the keep-set it computed before, which would remove keys its successor has since added. A
// failed release is passed through untouched: the post-release steps do not run then.
func fenceBeforePrune(ctx context.Context, st *State, releaseErr error) error {
	if releaseErr != nil {
		return releaseErr
	}
	return stillHoldsTheCluster(ctx, st, "removing credentials the earlier release referenced")
}
