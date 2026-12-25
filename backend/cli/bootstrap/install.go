// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	assets "github.com/devicechain-io/dc-deploy"
	"github.com/devicechain-io/dcctl/dcdir"
	"github.com/devicechain-io/dcctl/internal/installflow"
	"github.com/devicechain-io/dcctl/operator"
	"github.com/fatih/color"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/csaupgrade"
)

// DefaultClusterName is the local cluster `dcctl install local` creates, and the one
// `dcctl bootstrap local` builds on, when neither is told another.
const DefaultClusterName = "devicechain"

// defaultMaxConnections is the relational store's connection budget on a first install
// that does not ask for one. See postgres_max_connections in the cluster root.
const defaultMaxConnections = 700

// InstallOptions drives `dcctl install`.
type InstallOptions struct {
	Options
	// NoMonitoring skips installing the kube-prometheus-stack observability stack
	// (default-on). Set it when the cluster already has the Prometheus Operator, or
	// to opt out of in-cluster metrics collection; instances on the cluster then render
	// no ServiceMonitors or alerts.
	NoMonitoring bool
	// NoCNPG skips installing the CloudNativePG operator and the Barman Cloud backup
	// plugin (default-on, ADR-020 A2). Set it when the cluster ALREADY runs CNPG —
	// which is not a corner case: the upstream `kubectl apply` manifest is the most
	// common way to install it, and Helm cannot adopt objects it did not create, so
	// without this flag such a cluster fails the cluster apply with an ownership error
	// and no way past it.
	NoCNPG bool
	// Compact applies the small-footprint preset to the cluster and every instance
	// built on it: lowered JetStream/KV ceilings, the smaller volumes those permit, and
	// lowered scheduling requests. It is a preset over levers that already exist and
	// does NOT change which services run; a bootstrap on a compact cluster keeps the
	// default profile or a smaller one. See compactSizing.
	Compact bool
	// HA provisions the ADR-020 topology: a replicated relational store (synchronous,
	// A2.3) for the cluster, and for every instance built on it a 3-node NATS RAFT
	// cluster spread one server per node, with every JetStream stream and KV bucket
	// replicated across it, and a replicated event store at `preferred` durability
	// (A2.4). It is ONE value driving both tools — see haTopology for why that
	// matters. It does not change how many DeviceChain services run: the stateful
	// areas are pinned to one writer by the ADR-070 lease fence.
	HA bool
	// BackupDestination is an off-site archive the operator already owns. Nil means
	// the in-cluster object store.
	BackupDestination *BackupDestination
	// BackupSnapshotClass takes each database's scheduled base backup as a CSI volume
	// snapshot with this VolumeSnapshotClass instead of a full copy in the backup
	// store; a weekly copy still goes to the store. Empty keeps object-store base
	// backups. Every instance on the cluster follows it.
	BackupSnapshotClass string
	// DatabasePlacement confines the relational store, and the event store of every
	// instance bootstrapped on the cluster, to the nodes it names. Settled from argv by
	// ParseDatabasePlacement; the zero value places nothing.
	DatabasePlacement DatabasePlacement
	// MaxConnections is the relational store's connection budget. Zero keeps what the
	// cluster was installed with, or the default on a first install.
	MaxConnections int
	// RelationalStoreMaxWALMiB is nil to retain the recorded choice, 0 for the
	// root stock default, or at least 64 MiB. Never inferred from a size preset.
	RelationalStoreMaxWALMiB *int
	// Restore recovers the CLUSTER's shared relational store from an archive instead
	// of initialising an empty one (ADR-028). The zero plan is an ordinary install.
	//
	// Settled in the command layer by ResolveRestorePlan, before this cluster exists,
	// because every way the flags can be wrong is knowable from argv alone. Only the
	// Rdb half is ever set here: the event store belongs to an INSTANCE, and `dcctl
	// bootstrap` carries that half.
	Restore      RestorePlan
	DcctlVersion string
	// RemoveLegacyIngress removes ingress-nginx from a cluster that has it, once no Ingress
	// object names its class (planClusterFrontEnd refuses otherwise). Without it an install
	// leaves ingress-nginx serving and installs Traefik beside it.
	RemoveLegacyIngress bool
	// AWSNLB asks for an AWS Network Load Balancer on the ingress controllers' LoadBalancer Services
	// (EKS): see awsNLBPlan.
	AWSNLB string
	// MQTTGateway is `dcctl install --mqtt-gateway`: nil when not given (keep what the controller's
	// Service has), otherwise whether Traefik listens on 8883 for MQTT over TLS. See mqttGatewayPlan.
	MQTTGateway *bool
	// AlertRouting is where the Alertmanager sends alerts: --alert-webhook, --alert-email,
	// --alert-config and --clear-alert-routing. Settled and validated in the command layer.
	AlertRouting AlertRoutingRequest
}

// Install prepares a cluster for instances: it creates or names the cluster, applies
// the cluster prerequisites, makes the base database identity, and records the install.
//
// 🔴 THE RECORD IS WRITTEN LAST OF THE WRITES, AND ONLY ON SUCCESS OF THEM. The command can
// still fail after it, waiting for the relational store's replicas
// (finishInstall). `dcctl bootstrap` refuses a
// cluster without an `installed` record and builds every instance from what it says,
// so a record that claimed an install which did not finish would put instances on
// prerequisites that are not there. markInstallApplying brackets the apply for exactly
// that reason.
func Install(ctx context.Context, provider Provider, opts InstallOptions) error {
	c := out(ctx)
	if err := ValidateRelationalStoreWAL(opts.RelationalStoreMaxWALMiB); err != nil {
		return err
	}
	pins, err := releaseIndexImages(opts.ImageRegistry, opts.ImageVersion, opts.BuildImages)
	if err != nil {
		return err
	}
	if pins != nil {
		if _, err := requireReleaseIndex(pins, operator.ImageName); err != nil {
			return err
		}
	}
	catalogue, err := claimReadinessCatalogue(opts.ImageRegistry, pins)
	if err != nil {
		return err
	}
	run := runFrom(ctx)
	opts.CreateCluster = true
	run.enter(installflow.StepInstallCluster)
	binding, err := provider.EnsureCluster(ctx, opts.Options)
	if err != nil {
		return err
	}

	st := installState(binding, provider.Name(), opts)
	st.releaseImagePins, st.releaseCatalogue = pins, catalogue
	settings := installSettingsFor(st)

	// 🔴 CHECKED BEFORE THE FIRST LINE IS PRINTED, INCLUDING UNDER --dry-run. The
	// command layer settles this from argv, so a dcctl run cannot reach here
	// unresolved — but Install is also the engine, and a caller that built its
	// options by hand would otherwise have the heading below announce
	// "Operator: /operator:", a syntactically valid reference that pulls nothing,
	// and a rehearsal would print a plan the real run refuses. A rehearsal must
	// refuse what the run refuses.
	if err := requireResolvedImages(st, "installing the operator"); err != nil {
		return err
	}

	c.println(GreenUnderline(fmt.Sprintf("\nInstall DeviceChain prerequisites on cluster %s", binding.Describe())))
	c.printf("  %s %s\n", color.WhiteString("Settings:"), color.GreenString(describeInstallSettings(settings)))
	reportOperatorPlan(c, st)

	// 🔴 THE LOCK IS TAKEN BEFORE THE READS THAT DECIDE, not just before the writes.
	// Everything below — the previous install record, whether a re-install would
	// hurt, what the relational store's archive path already is — is read from the
	// cluster and then acted on, and a concurrent bootstrap is exactly what makes
	// such a read stale between the asking and the acting.
	//
	// 🔴 UNTIL THIS RELEASE `dcctl install` TOOK NO LOCK AT ALL. That was survivable
	// only while install wrote nothing cluster-scoped that bootstrap also wrote: it
	// now installs the operator, so a lockless install racing a locked bootstrap
	// would be the same hole this Lease exists to close, relocated into the verb
	// that was supposed to own the resource.
	//
	// ClaimCluster is shared with the bootstrap pipeline rather than reimplemented
	// here: it creates the operator's namespace (idempotently, reading the name from
	// the rendered overlay rather than a constant) and then acquires. Two
	// implementations of "where does the cluster lock live" is how a lock ends up
	// protecting nothing.
	//
	// A dry run takes nothing. It still resolves the namespace and reports the claim
	// it WOULD have met, because "another operator is already running" is part of
	// the answer to what this command would do.
	// The cluster stage may have written new credentials (kind's client key).
	if err := run.refreshKubeconfigSecrets(ctx); err != nil {
		return err
	}
	// The claim itself can create a namespace and writes a Lease. Check the cutover
	// before taking it, then check again under the claim with the other v2 prerequisites.
	if !st.DryRun && isV2Build(st.DcctlVersion) {
		if err := precheckCutoverBeforeInstallClaim(ctx, st.KubeContext); err != nil {
			return err
		}
	}
	run.enter(installflow.StepInstallClaim)
	if err := claimForInstall(ctx, st); err != nil {
		return err
	}
	// Released on every exit, including a refusal below. A CLI that has exited holds
	// nothing, and leaving the Lease behind would send the operator's own retry down
	// the reclaim path for no reason. Release detaches from ctx itself, so a Ctrl+C
	// still hands the lock back.
	defer func() {
		if st.Claim != nil {
			st.Claim.ReleaseSaying(ctx, func(f string, a ...any) { out(ctx).println(color.YellowString(f, a...)) })
			run.claimReleased()
		}
	}()

	run.enter(installflow.StepInstallInspect)
	if err := checkHaNodeCapacity(ctx, st); err != nil {
		return err
	}
	// Before the dry-run branch and before every write: a placement the nodes cannot
	// hold is refused with nothing taken but the claim. Counted against the default
	// instance count for --ha; the cnpg-cluster module counts against the real one.
	if err := checkDatabasePlacement(ctx, st); err != nil {
		return err
	}
	if st.DryRun {
		// Build, then operator, then the long OpenTofu apply — the order the real
		// run performs them in. A rehearsal whose steps are in a different order
		// from the run is a rehearsal of something else.
		//
		// (The relational-restore sentence below is the exception, and it is
		// deliberate: the real run prints it earlier, before the apply, because an
		// operator mid-incident has to be told which way it will go while they can
		// still stop. It is a warning, not a step.)
		//
		// The re-install refusals come first, as they do in the real run (identify,
		// refuse, then build): a plan printed above a refusal is a plan the run
		// will not carry out.
		rehearsed, err := rehearseInstallRefusals(ctx, st, settings, localClusterStateExists)
		if err != nil {
			return err
		}
		run.enter(installflow.StepInstallCredentials)
		run.enter(installflow.StepInstallPrepare)
		if err := buildOperatorImageForInstall(ctx, st); err != nil {
			return err
		}
		run.enter(installflow.StepInstallWriteIntent)
		if class := backupSnapshotClass(st); class != "" && !rehearsed {
			c.wouldDo("refuse, before any write, a VolumeSnapshotClass " + class + " that does not exist, " +
				"does not use deletionPolicy Delete, or belongs to another driver than the database volumes' " +
				"-- NOT rehearsed, because the cluster could not be identified")
		}
		if p := databasePlacement(st); !p.IsZero() {
			c.wouldDo("place the relational store, and every instance's event store, on " + p.describe())
		}
		run.enter(installflow.StepInstallOperator)
		c.wouldDo("install the operator — CRDs, RBAC and the controller Deployment at " +
			operatorImageRef(st) + " — in namespace " + st.OperatorNamespace)
		if !st.NoMonitoring && !monitoringSlim(st) {
			c.wouldDo("look in " + controlPlaneNamespace + " for each control-plane component the monitoring chart " +
				"scrapes, and switch off the scrape of any with no pod behind the chart's selector " +
				"(decided when the run reads the cluster)")
		}
		run.enter(installflow.StepInstallPrerequisites)
		c.wouldDo("tofu init+apply deploy/opentofu/cluster — once per cluster, shared by every instance " +
			"(CloudNativePG operator + backup plugin, ingress, cert-manager, monitoring, the relational " +
			"store, the backup object store)")
		run.enter(installflow.StepInstallDatabaseLogin)
		c.wouldDo("create the base database identity instances' logins are made with")
		run.enter(installflow.StepInstallRecord)
		c.wouldDo(fmt.Sprintf("record the install in ConfigMap %s/%s", infraNamespace, installRecordName))
		run.enter(installflow.StepInstallRDBReady)
		c.wouldDo(fmt.Sprintf("wait until every instance of the relational store %s/%s has joined",
			infraNamespace, RdbClusterName))
		// 🔴 A RESTORE IS THE ONE THING A REHEARSAL MOST NEEDS TO BE TOLD ABOUT, and
		// the reason it is rendered from the PLAN plus a READ rather than from the
		// apply's outputs is that a dry run has no outputs: this project has already
		// shipped a --dry-run that printed "Backups: NONE" for a cluster that
		// archives, because it read back a value an apply it never ran would have set.
		// Both inputs here exist before anything is applied.
		//
		// Printed the way the real run prints it, not through wouldDo: these are
		// sentences, and one of them says a restore will NOT happen, which "would" in
		// front of it would turn into its own opposite.
		printRelationalRestore(c, st.Restore, dryRunRdbArchiveState(ctx, st), backupSnapshotClass(st))
		return nil
	}

	uid, err := identifyCluster(ctx, binding.KubeContext)
	if err != nil {
		return identityReadError(binding.Describe(), err)
	}
	st.ClusterUID, st.Binding.ClusterUID = uid, uid
	// The clients the first writes below go through come out of the refusals, so
	// those writes cannot be reached without them. See connectAndRefuse.
	dyn, typed, err := connectAndRefuse(ctx, st, settings, localClusterStateExists)
	if err != nil {
		return err
	}
	run.recordIs(installflow.RecordUnchanged)
	run.enter(installflow.StepInstallCredentials)

	c.doing("settling the cluster's credentials")
	live, err := clusterArchivePath(ctx, dyn, infraNamespace, RdbClusterName)
	if err != nil {
		return c.fail("reading the relational store's archive state", err)
	}
	settleRdbArchivePath(st, live, time.Now().UTC())
	if st.Credentials, err = resolveCredentials(ctx, typed, st, liveArchiveState{Rdb: live}); err != nil {
		return c.fail("settling the cluster's credentials", err)
	}
	c.done()

	// 🔴 SAID BEFORE THE APPLY, not after. "It restored" and "it declined to restore"
	// are indistinguishable from the outside — the apply is green either way and no
	// data moves — so an operator mid-incident has to be told which one is about to
	// happen while they can still stop.
	printRelationalRestore(c, st.Restore, live, backupSnapshotClass(st))

	run.enter(installflow.StepInstallPrepare)
	clusterVars, err := installClusterVars(ctx, st, typed)
	if err != nil {
		return err
	}
	if err := checkRelationalStoreOwner(ctx, st.KubeContext); err != nil {
		return err
	}
	tf, err := prepareClusterPrereqs(ctx, st, clusterVars)
	if err != nil {
		return err
	}
	// After the refusals, so a refused install (an older dcctl over a newer cluster) does not
	// restamp this machine's record of the cluster with the dcctl it refused.
	if err := WriteClusterRecord(ClusterRecord{
		UID: uid, Cluster: binding.Cluster, KubeContext: binding.KubeContext, Managed: binding.Managed,
		FirstSeenAt: time.Now().UTC(), DcctlVersion: opts.DcctlVersion,
	}); err != nil {
		c.println(color.YellowString("warning: could not record what is known about cluster %s (%v).",
			binding.Describe(), err))
	}
	// 🔴 BUILT BEFORE THE INSTALL RECORD IS OPENED, not inside it. On --build this
	// is a ko build measured in minutes, and the preflight treats `ko` as OPTIONAL
	// — so a developer without it fails here. Inside the applying→installed bracket
	// that failure would leave the cluster recorded `applying`, which every later
	// bootstrap refuses, over a step whose only cluster write is an idempotent
	// ConfigMap. It is a no-op on every published path.
	if st.BuildImages {
		if err := stillHoldsTheCluster(ctx, st, "preparing the local image registry"); err != nil {
			return err
		}
	}
	if err := buildOperatorImageForInstall(ctx, st); err != nil {
		return err
	}
	// Image preparation can take minutes. The Lease does not stop dispatch.
	if err := RefuseForPendingOperation(ctx, dyn, "", "an install"); err != nil {
		return err
	}
	// A move to v2 repeats its whole entry gate once the preparation (an image build, minutes
	// on --build) is done, and BEFORE the namespace, credentials and alert routing are written: a gate
	// refusing after those would leave the cluster changed by a run that was refused. The
	// storage recheck below still holds the apply to the CRD judged here.
	if isV2Build(st.DcctlVersion) {
		if _, err := precheckV2Install(ctx, dyn, typed, st, st.instanceStorageNewInstall); err != nil {
			return err
		}
	}
	if err := stillHoldsTheCluster(ctx, st, "preparing the infrastructure namespace"); err != nil {
		return err
	}
	if err := ensureInfraNamespace(ctx, typed, infraNamespace); err != nil {
		return err
	}
	run.enter(installflow.StepInstallWriteIntent)
	if err := stillHoldsTheCluster(ctx, st, "writing this cluster's credentials"); err != nil {
		return err
	}
	if err := writeClusterSecrets(ctx, typed, st); err != nil {
		return err
	}
	// 🔴 BEFORE THE APPLY: the monitoring stack is told to read this Secret by name, and an
	// Alertmanager whose configuration Secret is missing does not start.
	if monitoringEnabled(st) {
		if err := stillHoldsTheCluster(ctx, st, "settling the Alertmanager's routing"); err != nil {
			return err
		}
		if _, err := settleAlertRouting(ctx, typed, st); err != nil {
			return fmt.Errorf("settling the Alertmanager's routing: %w", err)
		}
	}
	// 🔴 THE STORAGE-FLIP RECEIPT IS ASKED AGAIN against the CRD as it is NOW, just before
	// the install is recorded as applying and the CRD apply that would flip it.
	// connectAndRefuse judged the CRD minutes ago (credential settling and an image build sit
	// between), and a v1beta1-storage CRD created in that gap, on a cluster that had none and
	// so passed the first read, would otherwise be flipped with no receipt. A missing CRD is a
	// first install only when the first check classed it as one. The operator apply is then
	// pinned to the CRD this recheck judged (pinInstanceCRDApply): conditional on its UID and
	// resourceVersion, or create-only when there was none, because the cluster Lease fences
	// other dcctl runs, not other writers. A CRD that appeared since the first check is refused
	// here: nothing since judged it.
	recheck, err := recheckInstanceStorage(ctx, dyn, typed, st)
	if err != nil {
		return err
	}
	// 🔴 THE ALERT-ROUTING WRITE ABOVE IS A WRITE TOO: ask again before the record that tells the
	// next run an apply is under way, which a run that lost the lock must not stamp.
	if err := stillHoldsTheCluster(ctx, st, "recording that the install is applying"); err != nil {
		return err
	}
	rec, err := markInstallApplying(ctx, typed, st, live, time.Now)
	if err != nil {
		return err
	}
	run.recordIs(installflow.RecordApplying)
	// 🔴 AFTER markInstallApplying, BECAUSE THAT CALL IS THE LAST REFUSAL AND A
	// REFUSAL MUST COME BEFORE A WRITE THAT CANNOT BE TAKEN BACK. It rejects a
	// cluster whose install record carries a newer SCHEMA than this build writes,
	// and the overlay carries CRDs: applying first would let such a binary prune
	// fields out of a structural schema on its way to being told it may not touch
	// this cluster at all.
	//
	// The record schema alone cannot refuse an older dcctl at the same schema.
	// connectAndRefuse now refuses that older-release case before any write by comparing
	// release versions from the install record, including an unfinished install.
	// The operator identity check cannot do this: it tests equality, not order, and
	// install must be able to move the operator to a different, newer release. Releases
	// can also change the controller without changing the definitions it digests.
	// A dcctl built from source, an unparseable record version, or a hand-edited record
	// can still leave the release ordering unknown or misrepresented.
	run.enter(installflow.StepInstallOperator)
	if err := stillHoldsTheCluster(ctx, st, "applying the operator and CRDs"); err != nil {
		return err
	}
	if err := installOperator(ctx, st); err != nil {
		return err
	}
	// A cluster with no completed install has never had Instances stored through an earlier
	// release, so a CRD there that reports only v1 stores v1 from birth: either this apply
	// created it, or an earlier attempt of this install did and stopped before recording it.
	// It is recorded as needing no rewrite. A CRD the recheck saw must still be that CRD.
	if st.instanceStorageNewInstall {
		expectUID := ""
		if recheck != nil {
			expectUID = string(recheck.UID)
		}
		if err := stillHoldsTheCluster(ctx, st, "recording the new Instance CRD's v1 storage"); err != nil {
			return err
		}
		if err := recordFreshV1Storage(ctx, dyn, typed, st.OperatorNamespace, expectUID); err != nil {
			return fmt.Errorf("recording the new Instance CRD's v1 storage: %w", err)
		}
	}
	run.enter(installflow.StepInstallPrerequisites)
	if err := stillHoldsTheCluster(ctx, st, "applying the cluster prerequisites"); err != nil {
		return err
	}
	var outputs InstallOutputs
	if err := c.runStreamed("applying cluster prerequisites (OpenTofu)", "cluster prerequisites", func() error {
		outputs, err = applyClusterPrereqs(ctx, st, tf, clusterVars, infraNamespace)
		return err
	}); err != nil {
		return err
	}
	if monitoringEnabled(st) {
		if err := stillHoldsTheCluster(ctx, st, "publishing alert routing"); err != nil {
			return err
		}
		// Read again from the cluster, not taken from the settle step above: a second dcctl
		// run can have changed the routing during this apply. Best effort: the cluster is
		// built, and an instance not patched now is patched by its next upgrade.
		published, perrs := publishAlertRoutingToCluster(ctx, st)
		c.printf("  %s %s\n", color.WhiteString("Alert routing:"), SayAlertRouting(published))
		for _, perr := range perrs {
			if errors.Is(perr, ErrClaimLost) {
				return perr
			}
			c.printf("  %s %v\n", color.YellowString("warning:"), perr)
		}
	}

	// 🔴 THE BASE IDENTITY BEFORE THE RECORD. Every instance's login is created as it, so
	// a cluster recorded as installed without it would refuse the first bootstrap.
	//
	// 🔴 AND THE BUDGET THE STORE RUNS WITH, NOT THE ONE IT WAS ASKED FOR. A changed
	// max_connections is applied by restarting the store's instances, after the apply has
	// returned; recording the new budget before then would admit instances against
	// connections the store does not have yet. Measured: the apply finished with the
	// store still on the old value.
	run.enter(installflow.StepInstallDatabaseLogin)
	if err := stillHoldsTheCluster(ctx, st, "preparing the base database identity"); err != nil {
		return err
	}
	c.doing("creating the base database identity")
	if err := withProvisionerSession(ctx, st, outputs.Rdb, func(q instanceDBQuerier) error {
		if err := storeRunsWithBudget(ctx, q, outputs.Rdb.MaxConnections); err != nil {
			return err
		}
		d := checkpointDatabases{kubeContext: st.KubeContext, dyn: dyn, typed: typed}
		claim := st.Claim
		rec.resetRestoredHistory(ctx, claim, q, func(ctx context.Context, db, sql string) error {
			rdb := outputs.Rdb
			cl, err := dyn.Resource(clusterGVR).Namespace(rdb.Namespace).Get(ctx, rdb.ClusterName, metav1.GetOptions{})
			if err != nil {
				return err
			}
			run, err := d.primaryPSQL(cl, db)
			if err != nil {
				return err
			}
			if !canResetHistory(ctx, claim) {
				return ErrClaimLost
			}
			_, err = run(ctx, sql)
			return err
		})
		return nil
	}); err != nil {
		return c.fail("creating the base database identity", err)
	}
	c.done()

	rec.Settings, rec.Outputs = installSettingsFor(st), outputs
	return finishInstall(ctx, st, provider.Name(), typed, dyn, rec, cnpgClusterReadyTimeout, rolloutPollInterval)
}

// finishInstall is Install's tail: record the install, wait for the relational store, and
// only then say it is installed.
//
// 🔴 ONE FUNCTION, SO THE ERROR CANNOT BE DROPPED AT ITS CALL SITE. The report is the
// success message, and a call site that printed the wait's error instead of returning it
// would report "prerequisites installed" over a store with one of three instances ready
// — the defect the wait exists to close. Held by value in TestFinishInstall*.
func finishInstall(ctx context.Context, st *State, provider string, typed kubernetes.Interface,
	dyn dynamic.Interface, rec InstallRecord, timeout, poll time.Duration) error {
	if err := recordInstallAndWaitForStore(ctx, st, typed, dyn, rec, timeout, poll); err != nil {
		return err
	}
	runFrom(ctx).enter(installflow.StepInstallSummary)
	reportInstall(out(ctx), st, provider)
	return nil
}

// recordInstallAndWaitForStore records the completed install, hands the cluster lock back,
// and then waits until every instance of the relational store has joined.
//
// 🔴 THE LAST ONE MATTERS MOST. This record is what every later bootstrap reads
// to decide the shape of the instances it builds; writing it over a reclaimer's
// would hand them a cluster described by a run they stopped.
//
// 🔴 THE WAIT COMES AFTER THE RECORD, NOT BEFORE. The record says what was applied and
// where the store is, and both are true once the apply has returned. Held at `applying`
// (installrecord.go) every bootstrap and upgrade on the cluster would be refused over a
// store that is serving on its primary, and over a condition an install cannot fix when
// it is a lost node. The wait decides the exit status and the summary, not the record.
//
// 🔴 AND THE LOCK GOES BACK BEFORE THE WAIT, for the same reason: the wait reads and
// writes nothing, and a Lease held for up to fifteen minutes of watching would refuse
// every bootstrap and upgrade the record has just let through. st.Claim is cleared so
// Install's deferred release does not repeat it.
func recordInstallAndWaitForStore(ctx context.Context, st *State, typed kubernetes.Interface,
	dyn dynamic.Interface, rec InstallRecord, timeout, poll time.Duration) error {
	c, run := out(ctx), runFrom(ctx)
	run.enter(installflow.StepInstallRecord)
	if err := stillHoldsTheCluster(ctx, st, "recording the install"); err != nil {
		return err
	}
	if err := writeInstalled(ctx, typed, rec, time.Now); err != nil {
		return err
	}
	run.recordIs(installflow.RecordInstalled)
	if st.Claim != nil {
		st.Claim.ReleaseSaying(ctx, func(f string, a ...any) { out(ctx).println(color.YellowString(f, a...)) })
		st.Claim = nil
		run.claimReleased()
	}
	run.enter(installflow.StepInstallRDBReady)
	const msg = "waiting for every instance of the relational store to join"
	c.doing(msg)
	store := rec.Outputs.Rdb
	if err := waitForCNPGClusterReady(ctx, dyn, typed, store.Namespace, store.ClusterName, timeout, poll); err != nil {
		run.readinessIs(installflow.ReadinessNotReady)
		hint := ""
		if st.Restore.RestoresRelationalStore() {
			hint = " A restore's replicas clone the recovered store after its primary is up, which can take longer than this on a large archive."
		}
		return c.fail(msg, fmt.Errorf("%w. The install is recorded and the cluster lock is released, so instances can "+
			"be bootstrapped now.%s To follow the store, watch `kubectl -n %s get clusters.postgresql.cnpg.io %s`. "+
			"To have dcctl keep waiting, run the same `dcctl install` command again; it re-applies the "+
			"prerequisites and refuses bootstraps while it runs", err, hint, store.Namespace, store.ClusterName))
	}
	run.readinessIs(installflow.ReadinessReady)
	c.done()
	return nil
}

// installState is the State an install runs from: the options, turned into the shape
// every step downstream reads.
//
// 🔴 SEPARATED FROM Install SO IT CAN BE EXERCISED AT ALL. Install needs a provider
// and a live cluster, so no test in this package reaches the struct literal below —
// and a literal is exactly where a settled option is dropped. The restore is the one
// that costs most: a dropped Restore leaves infraVars emitting no restore variables,
// which is an ordinary install of an EMPTY relational store, reported green, during
// the recovery it was run for. This was measured, not assumed — deleting the line was
// invisible to the whole suite before this function existed.
func installState(binding ClusterBinding, provider string, opts InstallOptions) *State {
	return &State{
		KubeContext:          binding.KubeContext,
		Binding:              binding,
		Provider:             provider,
		DcctlVersion:         opts.DcctlVersion,
		DryRun:               opts.DryRun,
		AssumeYes:            opts.AssumeYes,
		NoTLS:                opts.NoTLS,
		NoMonitoring:         opts.NoMonitoring,
		NoCNPG:               opts.NoCNPG,
		AllowLegacyDbRemoval: opts.AllowLegacyDbRemoval,
		// The image source the operator is installed at. Settled in the command
		// layer by ResolveImageSource before this cluster exists, for the same reason
		// the restore plan is — a dcctl build with no pinned image version is
		// knowable from argv, and finding out after EnsureCluster has spun up a kind
		// cluster is the expensive time to find out.
		ImageRegistry:     opts.ImageRegistry,
		ImageVersion:      opts.ImageVersion,
		BuildImages:       opts.BuildImages,
		Compact:           opts.Compact,
		HA:                opts.HA,
		BackupDestination: opts.BackupDestination,
		// Read through backupSnapshotClass, which drops it when backups are off.
		BackupSnapshotClass:      opts.BackupSnapshotClass,
		DatabasePlacement:        opts.DatabasePlacement,
		MaxConnections:           opts.MaxConnections,
		RelationalStoreMaxWALMiB: opts.RelationalStoreMaxWALMiB,
		Restore:                  opts.Restore,
		RemoveLegacyIngress:      opts.RemoveLegacyIngress,
		AWSNLB:                   opts.AWSNLB,
		MQTTGateway:              opts.MQTTGateway,
		AlertRouting:             opts.AlertRouting,
		Values:                   map[string]string{},
	}
}

// settleRdbArchivePath records the serverName the CLUSTER's relational store owns for
// the rest of its life, which infraVars emits as backup_server_name_rdb.
//
// The path is permanent once the store is archiving, so a live store's own answer wins
// — see resolveArchivePaths for what deriving it from a one-shot flag costs. A restore
// into a store that is NOT there mints a fresh stamped path instead.
//
// 🔴 THAT SECOND BRANCH IS WHAT MAKES terraform_data.restore_guard UNREACHABLE FROM
// dcctl rather than merely survivable. The guard refuses backup_server_name_rdb equal
// to — or unset alongside — restore_rdb_from, because a recovered store pointed back
// at the archive it read comes up and then hangs in `Setting up primary` on `Expected
// empty archive`. Without the minting here, every dcctl recovery would hit that
// precondition: loudly, but as a refusal from a layer the operator is not driving,
// naming a variable dcctl does not expose, mid-incident.
//
// Empty is the OpenTofu default — the Cluster's own name — and is what every ordinary
// install leaves, so the var is omitted rather than passed empty.
//
// Split out from Install so it can be exercised: the branch that is wrong is the one
// that never runs on a developer's cluster, because a developer's cluster already has
// a relational store.
func settleRdbArchivePath(st *State, live clusterArchiveState, now time.Time) {
	if path, _ := resolveRdbArchivePath(live, st.Restore, now); path != "" {
		st.Values["backupServerNameRdb"] = path
	}
}

// printRelationalRestore tells the operator what this run will do to the relational
// store. One printer for the rehearsal and the real run, so the two cannot describe the
// same plan in different words — which is the whole claim a rehearsal makes.
func printRelationalRestore(c console, plan RestorePlan, live clusterArchiveState, snapshotClass string) {
	lines := describeRelationalRestore(plan, live, time.Now().UTC())
	if len(lines) > 0 && snapshotClass != "" {
		lines = append(lines, snapshotRestoreNote("relational store"))
	}
	for _, line := range lines {
		c.println(color.YellowString("  %s", line))
	}
}

// previousInstall reads whatever install record the cluster already has, parsed but not
// validated: a re-install is asking what was there, including a half-finished one.
func previousInstall(ctx context.Context, typed kubernetes.Interface) (*InstallRecord, error) {
	cm, err := getInstallRecordMap(ctx, typed)
	if err != nil || cm == nil {
		return nil, err
	}
	var rec InstallRecord
	if json.Unmarshal([]byte(cm.Data[installRecordKey]), &rec) != nil {
		// A record that does not parse describes nothing; markInstallApplying replaces it.
		return nil, nil
	}
	return &rec, nil
}

// installClients is the seam Install reaches the cluster through, so the refusals it
// runs before the first write can be exercised, not only the checks they call.
var installClients = func(kubeContext string) (dynamic.Interface, kubernetes.Interface, error) {
	dyn, _, typed, err := kubeClients(kubeContext)
	if err != nil {
		return nil, nil, err
	}
	return dyn, typed, nil
}

// identityReadError is the one message for an identity read that fails, on the real run
// and on its rehearsal alike.
func identityReadError(described string, err error) error {
	return fmt.Errorf("reading the identity of cluster %s: %w\n"+
		"  dcctl files this cluster's prerequisite state under that identity, so it cannot "+
		"install them without it", described, err)
}

// identifyCluster is the seam Install and its rehearsal read the cluster's identity
// through. One variable for both, so the dry run identifies the cluster exactly as the
// run does; indirected so a test can reach the refusals behind it without a cluster.
var identifyCluster = IdentifyCluster

// rehearseInstallRefusals makes, for a dry run, the re-install refusals Install makes
// on what the cluster already holds: the same identity read and the same
// connectAndRefuse, so a rehearsal fails with the real run's own message. Those are
// an install from a machine that holds no state for the cluster, changed settings
// under running instances, and an unusable VolumeSnapshotClass.
//
// NOT rehearsed, and still refused by the real run: the relational-store owner check
// (checkRelationalStoreOwner) and the refusal of a record written by a newer dcctl
// (markInstallApplying).
//
// Failing to REACH the cluster is softened, as every dry-run read is: a dry run is
// often aimed at a cluster that does not exist yet. It is SAID, and the caller keeps
// the "NOT rehearsed" plan lines. What the cluster ANSWERS is fatal, as on the real
// run: an API status error (Forbidden, Unauthorized...), a cancelled context (Ctrl+C), and
// every refusal connectAndRefuse makes.
//
// 🔴 A FUNCTION OF ITS OWN, NOT A SECOND connectAndRefuse CALL INSIDE Install.
// TestInstallAppliesThePrerequisitesInOrder pins Install's call order by the FIRST
// occurrence of each name; a dry-run call above the real one would become that first
// occurrence and blind the guard to the real call moving.
//
// Nothing is written: no ClusterRecord, no claim. The refusal is returned unwrapped,
// byte-identical to the real run's.
func rehearseInstallRefusals(ctx context.Context, st *State, settings InstallSettings,
	stateExists func(uid string) (bool, error)) (rehearsed bool, err error) {
	c := out(ctx)
	uid, err := identifyCluster(ctx, st.KubeContext)
	if err != nil {
		var status apierrors.APIStatus
		if errors.Is(ctx.Err(), context.Canceled) || errors.As(err, &status) {
			return false, identityReadError(st.Binding.Describe(), err)
		}
		notRehearsed := "an install from another machine, changed settings under running instances, executor operations and infrastructure state custody"
		if backupSnapshotClass(st) != "" {
			notRehearsed += ", an unusable VolumeSnapshotClass"
		}
		c.println(color.YellowString(
			"  could not identify cluster %s (%v); the refusals a re-install makes — %s — were NOT "+
				"rehearsed; the real run identifies the cluster first and stops if it cannot",
			st.Binding.Describe(), err, notRehearsed))
		return false, nil
	}
	st.ClusterUID, st.Binding.ClusterUID = uid, uid
	if _, _, err := connectAndRefuse(ctx, st, settings, stateExists); err != nil {
		return true, err
	}
	return true, nil
}

// connectAndRefuse connects to the cluster and runs every refusal Install makes on
// what the cluster already holds, handing back the clients only when none refuses.
//
// 🔑 THE CLIENTS ARE THE RETURN VALUE ON PURPOSE. Install's first writes -- the
// infrastructure namespace, the cluster's credentials, the record marked applying --
// go through them, so this call cannot be dropped from Install without those losing
// the clients they need: it would not compile. A refusal called beside the writes
// instead would be one line nothing notices missing. Everything in here reads;
// nothing writes.
func connectAndRefuse(ctx context.Context, st *State, settings InstallSettings,
	stateExists func(uid string) (bool, error)) (dynamic.Interface, kubernetes.Interface, error) {
	c := out(ctx)
	dyn, typed, err := installClients(st.KubeContext)
	if err != nil {
		return nil, nil, fmt.Errorf("connecting to cluster %s: %w", st.Binding.Describe(), err)
	}
	if err := precheckInstallReleases(ctx, typed, st); err != nil {
		return nil, nil, err
	}
	prev, err := previousInstall(ctx, typed)
	if err != nil {
		return nil, nil, err
	}
	if err := refuseAnOlderInstall(prev, st.DcctlVersion); err != nil {
		return nil, nil, err
	}
	if err := restoreRelationalStoreWAL(st, prev); err != nil {
		return nil, nil, err
	}
	settings.RelationalStoreMaxWALMiB = st.RelationalStoreMaxWALMiB
	if st.MaxConnections == 0 {
		st.MaxConnections = defaultMaxConnections
		if last := prev.lastCompleted(); last != nil && last.Outputs.Rdb.MaxConnections > 0 {
			st.MaxConnections = last.Outputs.Rdb.MaxConnections
		}
	}
	if err := refuseAReinstallThatWouldHurt(ctx, st, prev, settings, stateExists); err != nil {
		return nil, nil, err
	}
	// Install replaces shared prerequisites. Recheck every instance under
	// the claim, and make the same check on a connected dry run.
	if err := RefuseForPendingOperation(ctx, dyn, "", "an install"); err != nil {
		return nil, nil, err
	}
	// 🔴 BEFORE THE FIRST WRITE. A class that is missing, keeps the provider's
	// snapshot when its VolumeSnapshot is deleted, or belongs to another driver is
	// accepted by every API it passes through, and then fails every snapshot or keeps
	// every one for ever. Found here, it costs a re-run; found after the apply, it
	// costs a cluster recorded as installed with backups that do not work.
	if class := backupSnapshotClass(st); class != "" {
		c.doing("checking VolumeSnapshotClass " + class)
		if err := checkVolumeSnapshotClass(ctx, dyn, typed, class, infraNamespace, RdbClusterName); err != nil {
			return nil, nil, c.fail("checking VolumeSnapshotClass "+class, err)
		}
		c.done()
	}
	st.instanceStorageNewInstall = prev.lastCompleted() == nil
	if isV2Build(st.DcctlVersion) {
		crd, err := precheckV2Install(ctx, dyn, typed, st, st.instanceStorageNewInstall)
		if err != nil {
			return nil, nil, err
		}
		if crd != nil {
			st.instanceStorageCRDUID = string(crd.UID)
		}
		return dyn, typed, nil
	}
	crd, err := preflightInstanceStorageCRD(ctx, dyn, typed, st.OperatorNamespace, st.instanceStorageNewInstall, !st.DryRun)
	if err != nil {
		return nil, nil, err
	}
	if crd != nil {
		st.instanceStorageCRDUID = string(crd.UID)
	}
	return dyn, typed, nil
}

// localClusterStateExists reports whether this machine holds the cluster root's state
// for the cluster.
func localClusterStateExists(uid string) (bool, error) {
	dir, err := dcdir.Cluster(uid)
	if err != nil {
		return false, err
	}
	_, err = os.Stat(filepath.Join(dir, prereqStateSubdir, assets.ClusterRootDir, "terraform.tfstate"))
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, os.ErrNotExist):
		return false, nil
	default:
		return false, err
	}
}

// refuseAReinstallThatWouldHurt stops a re-install that would damage what the cluster
// already runs.
//
// Two ways, and both are green runs without this:
//
//   - 🔴 AN INSTALL FROM A MACHINE THAT DID NOT DO IT. The cluster root's state lives
//     on the machine that applied it. Another machine starts from empty state, plans
//     every prerequisite as new, and dies on "cannot re-use a name that is still in
//     use" part-way through — after marking the record as applying, which is what
//     every bootstrap then refuses.
//   - 🔴 NEW SETTINGS UNDER RUNNING INSTANCES. Every instance was built to the settings
//     it found — its HA, its sizing, whether it archives — and none of them is
//     re-applied when the cluster's change. Turning backups off or HA down underneath
//     them leaves instances that believe in a cluster that no longer exists. Raising
//     the connection budget or changing the reload-only WAL target cannot hurt them,
//     so those changes are allowed.
func refuseAReinstallThatWouldHurt(ctx context.Context, st *State, prev *InstallRecord, settings InstallSettings,
	stateExists func(uid string) (bool, error)) error {
	c := out(ctx)
	last := prev.lastCompleted()
	if last == nil {
		return nil
	}
	exists, err := stateExists(st.ClusterUID)
	if err != nil {
		return fmt.Errorf("checking this machine for the cluster's prerequisite state: %w", err)
	}
	if !exists {
		return fmt.Errorf("cluster %s is already installed (by dcctl %s, %s), but this machine holds no "+
			"state for it under ~/.devicechain/clusters/%s. It was installed from another machine, and "+
			"re-applying from empty state would try to create every prerequisite again. Run "+
			"`dcctl install` from the machine that installed it",
			st.Binding.Describe(), last.DcctlVersion, last.UpdatedAt.Format(time.RFC3339), st.ClusterUID)
	}

	// WAL is reload-only and may change while instances run. Compare settings
	// without it, retaining the original choices for the run's change summary.
	previousSettings, nextSettings := last.Settings, settings
	previousSettings.RelationalStoreMaxWALMiB = nil
	nextSettings.RelationalStoreMaxWALMiB = nil
	if !reflect.DeepEqual(last.Settings.RelationalStoreMaxWALMiB, settings.RelationalStoreMaxWALMiB) {
		describeWAL := func(value *int) string {
			if value == nil {
				return "unrecorded (root default)"
			}
			return fmt.Sprintf("%d MiB (0: stock default)", *value)
		}
		c.printf("  Relational store max_wal_size: %s → %s (reload-only)\n",
			describeWAL(last.Settings.RelationalStoreMaxWALMiB), describeWAL(settings.RelationalStoreMaxWALMiB))
	}
	var changed []string
	if !reflect.DeepEqual(previousSettings, nextSettings) {
		changed = append(changed, fmt.Sprintf("settings %s → %s",
			describeInstallSettings(last.Settings), describeInstallSettings(settings)))
	}
	if st.MaxConnections < last.Outputs.Rdb.MaxConnections {
		changed = append(changed, fmt.Sprintf("connection budget %d → %d",
			last.Outputs.Rdb.MaxConnections, st.MaxConnections))
	}
	// An off-site destination is more than a boolean: every instance's event store
	// archives to the endpoint and bucket it was built with, and none is re-pointed.
	if d, a := st.BackupDestination, last.Outputs.Archive; last.Settings.BackupsExternal && d.Configured() &&
		(d.EndpointURL != a.EndpointURL || d.BucketTsdb != a.BucketTsdb) {
		changed = append(changed, describeArchiveMove(a, d))
	}
	if len(changed) == 0 {
		return nil
	}
	held, err := readClusterInstances(ctx, st.KubeContext)
	if err != nil {
		return fmt.Errorf("this install changes the cluster (%s), and dcctl cannot tell whether any "+
			"instance runs on it to be hurt by that: %w", strings.Join(changed, "; "), err)
	}
	if len(held.IDs) == 0 {
		return nil
	}
	return fmt.Errorf("refusing to change cluster %s (%s) while instance(s) %s run on it: each was "+
		"built to the settings it found, and none is rebuilt when they change. Re-run `dcctl install` "+
		"with the settings it was installed with, or destroy those instances first",
		st.Binding.Describe(), strings.Join(changed, "; "), strings.Join(held.IDs, ", "))
}

// describeInstallSettings renders settings as the flags that produce them.
func describeInstallSettings(s InstallSettings) string {
	parts := []string{}
	if s.HA {
		parts = append(parts, "ha")
	}
	if s.Compact {
		parts = append(parts, "compact")
	}
	for _, f := range []struct {
		on   bool
		name string
	}{
		{s.Monitoring, "monitoring"},
		{s.CNPG, "cloudnative-pg"},
		{s.CertManager, "cert-manager"},
		{s.DatabaseBackups, "backups"},
	} {
		if f.on {
			parts = append(parts, f.name)
		} else {
			parts = append(parts, "no "+f.name)
		}
	}
	if s.BackupsExternal {
		parts = append(parts, "off-site archive")
	}
	if s.BackupSnapshotClass != "" {
		parts = append(parts, fmt.Sprintf("volume-snapshot base backups (%s)", s.BackupSnapshotClass))
	}
	if !s.DatabasePlacement.IsZero() {
		parts = append(parts, "databases on "+s.DatabasePlacement.describe())
	}
	if s.RelationalStoreMaxWALMiB != nil {
		parts = append(parts, fmt.Sprintf("relational max_wal_size %d MiB (0: stock default)", *s.RelationalStoreMaxWALMiB))
	}
	return strings.Join(parts, ", ")
}

// FollowInstall shapes a bootstrap from the cluster's install record: the half of an
// instance the cluster decides, and what the cluster apply built.
//
// 🔴 EVERY FIELD IS OVERWRITTEN, NONE MERGED. A bootstrap has no flags for these any
// more, so anything already in them is a zero value, and a zero value here is a
// decision — "no HA", "no monitoring" — about a cluster that may have both.
func FollowInstall(st *State, rec *InstallRecord) {
	st.Install = rec
	st.HA = rec.Settings.HA
	st.Compact = rec.Settings.Compact
	st.NoMonitoring = !rec.Settings.Monitoring
	st.NoCNPG = !rec.Settings.CNPG
	st.Values[databaseNamespaceKey] = rec.Outputs.Rdb.Namespace
	st.Values[cnpgNamespaceKey] = rec.Outputs.CNPGNamespace
	st.Values["grafanaService"] = rec.Outputs.GrafanaService
	st.Values["grafanaNamespace"] = rec.Outputs.GrafanaNamespace
	st.Values[databaseBackupOffsiteKey] = fmt.Sprint(rec.Outputs.BackupSurvivesClusterLoss)
}

// ReadInstall identifies the cluster a context points at and reads the install record a
// bootstrap follows, refusing — with the command that fixes it — a cluster that has not
// been installed.
//
// An empty uid with an error means the cluster could not be identified; a uid with an
// error means it was, and its install record is unusable.
func ReadInstall(ctx context.Context, kubeContext, installCommand string) (uid string, rec *InstallRecord, err error) {
	_, _, typed, err := kubeClients(kubeContext)
	if err != nil {
		return "", nil, fmt.Errorf("building a client to identify the cluster: %w", err)
	}
	if uid, err = ClusterUID(ctx, typed); err != nil {
		return "", nil, err
	}
	if rec, err = readInstallRecord(ctx, typed, uid); err != nil {
		return uid, nil, refuseUninstalled(err, installCommand)
	}
	return uid, rec, nil
}

// refuseUninstalled turns an unusable install record into the refusal an operator can
// act on.
func refuseUninstalled(err error, installCommand string) error {
	if errors.Is(err, ErrNotInstalled) {
		return fmt.Errorf("this cluster is not ready for instances — %w.\n"+
			"  Prepare it once with:\n\n    %s\n\n"+
			"  then build any number of instances on it with `dcctl bootstrap`", err, installCommand)
	}
	return err
}

// InstallCommand is the `dcctl install` invocation that prepares the cluster a command
// was aimed at, for refusals to print.
func InstallCommand(provider string, b ClusterBinding) string {
	return "dcctl install " + provider + clusterTargetFlag(b)
}

// reportInstall prints what the install left in place.
func reportInstall(c console, st *State, provider string) {
	c.println(color.HiGreenString("\nDeviceChain prerequisites installed"))
	c.printf("  %s %s\n", color.WhiteString("Cluster:"), color.GreenString("%s", st.Binding.Describe()))
	c.printf("  %s %s\n", color.WhiteString("Kube context:"), color.GreenString("%s", operatorValue(st.KubeContext)))
	c.printf("  %s %s\n", color.WhiteString("Connection budget:"),
		color.GreenString("%d (each instance reserves its own share when it is bootstrapped)", st.MaxConnections))
	printBackups(c, "instances on this cluster", databaseBackupsEnabled(st), backupsAreExternal(st))
	if class := backupSnapshotClass(st); class != "" {
		c.printf("  %s %s\n", color.WhiteString("Base backups:"), color.GreenString(
			"daily volume snapshots (VolumeSnapshotClass %s), pruned by the operator to each store's window; "+
				"a weekly one in the backup store, which is what a restore reads", class))
	}
	if p := databasePlacement(st); !p.IsZero() {
		c.printf("  %s %s\n", color.WhiteString("Databases on:"), color.GreenString(
			"%s (the relational store, and every instance's event store)", p.describe()))
	}
	if p := st.Values["backupServerNameRdb"]; p != "" && databaseBackupsEnabled(st) {
		printArchivePath(c, "Relational archive:", p)
	}
	// 🔴 INTENT, AND LABELLED AS INTENT. The apply returning says the recovery
	// bootstrap was rendered, not that a single row came back — nothing in an apply
	// can say that. An operator who reads this as a verdict stops checking, which is
	// how a restore that recovered nothing gets believed.
	if st.Restore.RestoresRelationalStore() {
		c.printf("  %s %s\n", color.WhiteString("Relational recovery:"),
			color.GreenString("requested from %q — the store was waited for until healthy, which does "+
				"not say the rows came back: check the data before believing it", installflow.RedactURL(st.Restore.RdbFrom)))
	}
	if existing := instancesOnCluster(st); len(existing) > 0 {
		names := make([]string, len(existing))
		for i, r := range existing {
			names[i] = r.Instance
		}
		c.println(color.HiGreenString("\nThis cluster already hosts %s. Next: move it onto this operator:\n", describeInstances(names)))
		flags := upgradeTargetFlags(st)
		for _, r := range existing {
			p := r.Provider
			if p == "" {
				p = provider
			}
			c.printf("    dcctl upgrade %s %s%s --dry-run\n    dcctl upgrade %s %s%s\n\n", p, r.Instance, flags, p, r.Instance, flags)
		}
		if st.BuildImages {
			c.println(color.YellowString("  The operator was built from source, and `dcctl upgrade` builds no images: " +
				"push the services' images and replace <tag> with the tag they were pushed at."))
		}
		return
	}
	c.println(color.HiGreenString("\nNext: build an instance on it:\n\n    dcctl bootstrap %s <instance>%s\n",
		provider, clusterTargetFlag(st.Binding)))
}

// instancesOnCluster is the records of the instances this machine bootstrapped onto
// the cluster this install just prepared — the ones `dcctl upgrade` can move from
// here, since it applies their infrastructure from this machine's state. A listing
// that cannot be read answers none, which only means the generic next step is printed.
func instancesOnCluster(st *State) []InstanceRecord {
	if st.KubeContext == "" {
		return nil
	}
	known, err := ListInstances()
	if err != nil {
		return nil
	}
	var out []InstanceRecord
	for _, k := range known {
		if !k.HasRecord || k.Destroying || k.Record.KubeContext != st.KubeContext {
			continue
		}
		if uid := k.Record.ClusterUID; uid != "" && st.ClusterUID != "" && uid != st.ClusterUID {
			continue // same context name, a different (rebuilt) cluster
		}
		out = append(out, k.Record)
	}
	return out
}

func describeInstances(names []string) string {
	if len(names) == 1 {
		return "the instance " + names[0]
	}
	return fmt.Sprintf("%d instances (%s)", len(names), strings.Join(names, ", "))
}

// upgradeTargetFlags is what `dcctl upgrade` needs to be told to land where this
// install did.
//
// 🔴 THE REGISTRY AND VERSION ARE ALWAYS NAMED. An upgrade takes each one it is not
// given from the instance's declaration, so a flagless command would keep the
// instance on the release it already runs — moving nothing while reporting success —
// and naming only a non-default registry would leave an instance built from a local
// registry pulling the new version from there. One release is one image source
// across the operator and the services, so the command names this install's.
// The context is named when it was adopted rather than created.
func upgradeTargetFlags(st *State) string {
	var f string
	if !st.Binding.Managed && st.Binding.KubeContext != "" {
		f += " --kube-context " + operatorValue(st.Binding.KubeContext)
	}
	if st.ImageRegistry != "" {
		f += " --registry " + installflow.RedactURL(st.ImageRegistry)
	}
	switch {
	case st.BuildImages:
		f += " --version <tag>"
	case st.ImageVersion != "":
		f += " --version " + st.ImageVersion
	}
	return f
}

// clusterTargetFlag is what a command needs to be told to land on this cluster: a
// context named by hand, or a kind cluster dcctl names that is not the default.
func clusterTargetFlag(b ClusterBinding) string {
	switch {
	case !b.Managed:
		return " --kube-context " + operatorValue(b.KubeContext)
	case b.Cluster != "" && b.Cluster != DefaultClusterName:
		return " --cluster " + b.Cluster
	}
	return ""
}

// storeRunsWithBudget answers not-ready until the store is running with the budget the
// cluster root asked for, so the session that asks is retried through the restart.
func storeRunsWithBudget(ctx context.Context, q instanceDBQuerier, want int) error {
	var running int
	var pending bool
	if err := q.QueryRow(ctx, `select setting::int, pending_restart from pg_settings
		where name = 'max_connections'`).Scan(&running, &pending); err != nil {
		return notReady("reading the relational store's max_connections: %v", err)
	}
	if running != want || pending {
		return notReady("the relational store runs with max_connections %d (restart pending: %t), "+
			"and is being restarted onto %d", running, pending, want)
	}
	return nil
}

// recheckInstanceStorage repeats the storage preflight just before the install applies,
// held to what connectAndRefuse first read: the same fresh-install classification, and the
// same CRD. One deleted or replaced during the preparation is not silently treated as a
// first install or as the CRD the receipt was checked against.
func recheckInstanceStorage(ctx context.Context, dyn dynamic.Interface, typed kubernetes.Interface, st *State) (*apiextensionsv1.CustomResourceDefinition, error) {
	recheck, err := preflightInstanceStorageCRD(ctx, dyn, typed, st.OperatorNamespace, st.instanceStorageNewInstall, true)
	if err != nil {
		return nil, err
	}
	if st.instanceStorageCRDUID == "" && recheck != nil {
		// The first check found none, and every judgement since (the receipt, and on a v2 build
		// the storage proof) was made about that absence. A CRD that appeared in between was
		// judged by none of them.
		return nil, fmt.Errorf("Instance storage preflight: CRD %s was created by something else while this install prepared (the first check found none). Find what created it, then rerun dcctl install, which checks it again", instanceCRDName)
	}
	if st.instanceStorageCRDUID != "" && (recheck == nil || string(recheck.UID) != st.instanceStorageCRDUID) {
		return nil, fmt.Errorf("Instance storage preflight: CRD %s was deleted or replaced while this install prepared (it read UID %s first). Find what changed it, then rerun dcctl install", instanceCRDName, st.instanceStorageCRDUID)
	}
	st.instanceStorageCRDPin = &instanceCRDPin{}
	if recheck != nil {
		st.instanceStorageCRDPin.uid, st.instanceStorageCRDPin.resourceVersion = string(recheck.UID), recheck.ResourceVersion
	}
	return recheck, nil
}

// adoptCreatedFields hands the fields a create recorded under an Update entry to the apply's
// own manager, so the apply that follows (and every later one) owns them outright. Retried
// on a conflict (the API server writes the new CRD's status at once), only while the object
// is still the one this run created.
func adoptCreatedFields(ctx context.Context, crds dynamic.ResourceInterface, created *unstructured.Unstructured) error {
	cur := created
	for range 5 {
		patch, err := csaupgrade.UpgradeManagedFieldsPatch(cur, sets.New(operator.ApplyFieldManager), operator.ApplyFieldManager)
		if err != nil || patch == nil {
			return err
		}
		_, err = crds.Patch(ctx, cur.GetName(), types.JSONPatchType, patch, metav1.PatchOptions{})
		if !apierrors.IsConflict(err) {
			if err != nil {
				return fmt.Errorf("handing the created Instance CRD's fields to the apply: %w", err)
			}
			return nil
		}
		if cur, err = crds.Get(ctx, created.GetName(), metav1.GetOptions{}); err != nil {
			return fmt.Errorf("reading the created Instance CRD: %w", err)
		}
		if cur.GetUID() != created.GetUID() {
			return fmt.Errorf("Instance CRD %s was replaced right after this install created it. Find what replaced it, then rerun dcctl install", instanceCRDName)
		}
	}
	return fmt.Errorf("Instance CRD %s kept changing while this install handed its fields to the apply; rerun dcctl install", instanceCRDName)
}

// instanceCRDPin is the Instance CRD the storage recheck judged: its UID and
// resourceVersion, or no UID when there was none.
type instanceCRDPin struct {
	uid, resourceVersion string
}

// pinInstanceCRDApply holds the operator apply's write of the Instance CRD to the CRD the
// storage recheck judged.
//
// 🔴 THE RECHECK IS EVIDENCE ABOUT ONE OBJECT, AND THE APPLY IS BY NAME. Without the pin, a
// CRD replaced after the recheck (another writer, not another dcctl: the cluster Lease does
// not fence those) would be flipped to v1 storage on a receipt verified for its
// predecessor, and one created in the gap on a cluster that had none would be flipped with
// no receipt at all. So the write is conditional on the judged UID and resourceVersion when
// there was a CRD: the API server refuses a replaced or edited one. When there was none, it
// is a CREATE, which the API server refuses if any CRD of that name exists by then, and the
// created object is then pinned by UID. Either refusal stops the install before anything
// else is applied; a rerun judges the CRD as it is then.
//
// 🔴 A PLAIN CREATE RECORDS ITS FIELDS UNDER AN Update ENTRY, and a later server-side apply
// cannot remove a field another entry still owns: a release that dropped a field or a
// version from the CRD would leave it behind. So the created fields are handed to the
// apply's own manager (adoptCreatedFields) before the apply, as a client-side-apply
// migration does.
func pinInstanceCRDApply(ctx context.Context, dyn dynamic.Interface, pin *instanceCRDPin, obj *unstructured.Unstructured) error {
	if pin == nil {
		return fmt.Errorf("the Instance CRD apply has no storage recheck to be held to")
	}
	if pin.uid == "" {
		crds := dyn.Resource(apiextensionsv1.SchemeGroupVersion.WithResource("customresourcedefinitions"))
		created, err := crds.Create(ctx, obj.DeepCopy(), metav1.CreateOptions{FieldManager: operator.ApplyFieldManager})
		if apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("Instance CRD %s was created by something else after this install checked there was none. Find what created it, then rerun dcctl install, which checks it again", instanceCRDName)
		}
		if err != nil {
			return fmt.Errorf("creating the Instance CRD: %w", err)
		}
		if err := adoptCreatedFields(ctx, crds, created); err != nil {
			return err
		}
		obj.SetUID(created.GetUID())
		return nil
	}
	if pin.resourceVersion == "" {
		return fmt.Errorf("Instance CRD %s has no resourceVersion for a conditional apply", instanceCRDName)
	}
	obj.SetUID(types.UID(pin.uid))
	obj.SetResourceVersion(pin.resourceVersion)
	return nil
}
