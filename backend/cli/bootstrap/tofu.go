// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	assets "github.com/devicechain-io/dc-deploy"
	"github.com/devicechain-io/dcctl/dcdir"
	"github.com/hashicorp/terraform-exec/tfexec"
)

const (
	// stateDirMode and stateFileMode keep ~/.devicechain/instances/<instance> readable only
	// by its owner. Same values, and the same reasoning, as escrowDirMode /
	// escrowFileMode next door: the directory holds cleartext secrets, so the
	// question is not whether anyone WOULD read it but whether they COULD.
	stateDirMode  = 0o700
	stateFileMode = 0o600
)

// tofuGracefulStopBudget is how long a cancelled tofu is given to finish its
// current operation and write state before it is killed. It must exceed the
// longest single resource timeout in either root (900s today: the NATS and
// CloudNativePG Cluster releases, and the monitoring stack in the cluster root)
// or the kill lands in the middle of exactly the slow operation it was sized for.
const tofuGracefulStopBudget = 20 * time.Minute

// applyInfra brings this instance's own infrastructure up on a cluster `dcctl install`
// has already prepared.
//
// 🔴 IT APPLIES NO CLUSTER PREREQUISITE, AND THAT IS THE SPLIT, NOT AN OMISSION. The
// shared prerequisites — the database operator, ingress, cert-manager, monitoring, the
// relational store and the object store — are the install's, applied once per cluster
// and recorded; every bootstrap FOLLOWS that record (st.Install) rather than re-applying
// them with its own flags, which is how two instances could once each re-apply the
// cluster with different settings and the second silently win.
func applyInfra(ctx context.Context, st *State) (err error) {
	if st.ClusterUID == "" {
		return fmt.Errorf("the cluster's identity is not known, so dcctl cannot check this " +
			"cluster's install record. Refusing rather than falling back to the kube-context name: " +
			"a cluster deleted and recreated wears the same context name")
	}
	if st.Install == nil {
		return fmt.Errorf("refusing to apply infrastructure for instance %q: the cluster's install "+
			"record was never read, so nothing says where its relational store is or whether it "+
			"archives. The bootstrap command reads it before the pipeline runs", st.Instance)
	}

	if st.RecoveryHold {
		if err := prepareRecoveryLogin(ctx, st); err != nil {
			return err
		}
	}

	// 🔴 THE INSTANCE ROOT IS OPENED, AND ITS FENCES RUN, BEFORE ANYTHING IS WRITTEN.
	// The fences refuse an instance whose state this build would damage, and a refusal
	// has to come before the first thing it refuses.
	inst, err := openInstanceRoot(ctx, st)
	if err != nil {
		return err
	}
	// Precedence layer 5 (size.go): composed from the instance root's own directory, so a
	// variable the operator states there is theirs and not the preset's.
	instanceVars, err := instanceRootVarsIn(st, inst.rootdir)
	if err != nil {
		return err
	}
	defer func() {
		if herr := hardenStateFiles(inst.rootdir); herr != nil && err == nil {
			err = herr
		}
	}()

	dyn, _, typed, err := kubeClients(st.KubeContext)
	if err != nil {
		return fmt.Errorf("connecting to the cluster to prepare the instance namespace: %w", err)
	}
	// Only bootstrap selects a storage default; upgrades leave it unset. The module
	// remembers the creation-time class, including an empty one, across later applies.
	instanceVars, err = appendJetStreamStorageClass(ctx, typed, st, inst.rootdir, instanceVars)
	if err != nil {
		return err
	}
	// 🔴 THE INSTANCE'S NAMESPACE AND ITS CREDENTIALS BEFORE THE APPLY. CloudNativePG
	// builds the event store's role from a Secret when it CREATES the Cluster, so a
	// Secret written afterwards leaves the role on one password and every service on
	// another — and a Secret cannot be written into a namespace that is not there.
	// Created carrying the metadata the instance's Helm release adopts it with, exactly
	// as the Helm step would have.
	if err := ensureNamespaceForRelease(ctx, typed, st.Instance, helmReleaseNameFor(st.Instance), helmReleaseNamespace); err != nil {
		return err
	}
	if err := writeMintedSecrets(ctx, typed, st); err != nil {
		return err
	}
	if st.RecoveryHold {
		if err := writeRecoveryLogin(ctx, typed, st); err != nil {
			return err
		}
	}
	// Record the initial certificate for the operator before creating the broker.
	if err := publishBrokerExpiryFromSecret(ctx, typed, dyn, st, false); err != nil {
		return err
	}
	// Where the cluster's alerts go, so the operator can report AlertsRouted.
	if err := publishAlertRouting(ctx, typed, dyn, st); err != nil {
		return err
	}

	// 🔴 THIS INSTANCE'S OWN LOGIN AND DATABASE, BEFORE ITS OWN INFRASTRUCTURE: the
	// refusals it can raise — a database by this name that some other identity owns, or
	// no connection budget left on the shared store — have to come before the broker and
	// event store are built on top of it. (The budget is also checked before anything is
	// written, in stepCheckClusterSingletons; this is the admission that holds the lock.)
	if err := provisionInstanceDatabase(ctx, st, st.Install.Outputs.Rdb); err != nil {
		return err
	}
	// Before the release, so a new or restored instance starts on the logins an upgraded one ends on.
	if err := settleSchemaOwners(ctx, st, st.Install.Outputs.Rdb, func(ctx context.Context) error {
		return ownLoginPodsOnly(ctx, typed, st.KubeContext, st.Instance)
	}); err != nil {
		return err
	}

	return applyMQTTInfrastructure(ctx, dyn, st, func() error {
		return applyInstanceInfra(ctx, st, inst.tf, instanceVars)
	})
}

// instanceRootVars is every `-var` an apply of the instance root runs with. A bootstrap
// and an upgrade both call it, so the two cannot come to apply one root with different
// inputs.
//
// Every value dcctl decides is computed ONCE and then routed by which root declares
// it (see splitVars for why that is computed rather than two hand-kept lists). The
// archive contract follows, READ BACK from the install record rather than recomputed
// here, appended after the instance's own variables so that what the cluster actually
// built wins over anything derived from this run's flags. Last come the recovery
// source an upgrade carries for a restored event store (CarriedRestoreVars, nil on a
// bootstrap, which states its own restore through st.Restore).
func instanceRootVars(st *State) ([]string, error) { return instanceRootVarsIn(st, "") }

// instanceRootVarsIn is instanceRootVars for an instance root at rootdir. Both applies call it with
// the directory they run in.
func instanceRootVarsIn(st *State, rootdir string) ([]string, error) {
	if st.Install == nil {
		return nil, fmt.Errorf("refusing to compose the infrastructure inputs for instance %q: the "+
			"cluster's install record was never read, so nothing says where its archive is", st.Instance)
	}
	_, vars, err := splitVars(infraVarsIn(st, rootdir))
	if err != nil {
		return nil, err
	}
	if rootdir != "" {
		sayOverriddenTopologyVars(stdConsole, st, rootdir)
	}
	vars = append(vars, st.Install.Outputs.Archive.archiveVars()...)
	return append(vars, st.CarriedRestoreVars...), nil
}

// instanceRoot is the instance root, extracted, initialised and fenced — ready to apply.
type openedInstanceRoot struct {
	tf        *tofuExec
	rootdir   string
	rehearsal string
}

// openInstanceRoot extracts the instance root, initialises it, and runs every refusal
// that reads its state. It changes nothing in the cluster, which is what lets
// applyInfra run it before anything else.
//
// The root (.tf + modules) is re-extracted from the binary into a stable per-instance
// working directory on every run; terraform.tfstate in that directory is what persists
// across runs, and is what makes the apply idempotent.
//
// The caller owns hardening the state files under rootdir, and must register that
// the moment this returns successfully. On failure this hardens them itself.
// A rehearsal caller also owns removing the temporary tree, even on failure.
func openInstanceRoot(ctx context.Context, st *State) (opened openedInstanceRoot, err error) {
	tofuBin, err := findTofu()
	if err != nil {
		return openedInstanceRoot{}, err
	}

	var workdir, rehearsal string
	if st.DryRun {
		// No claim protects a rehearsal. Extract, migrate and initialise only
		// inside its private directory, never over another run's state.
		rehearsal, err = os.MkdirTemp("", "dcctl-infra-")
		if err != nil {
			return openedInstanceRoot{}, err
		}
		workdir = rehearsal
	} else {
		workdir, err = instanceStateDir(st.Instance, "infra")
		if err != nil {
			return openedInstanceRoot{}, err
		}
	}
	// The tree extracted below holds this root plus the shared modules, and a root
	// reaches those as "../modules/<x>". So tofu runs one level down, in the root's
	// own directory, and the state it keeps lives there with it.
	rootdir := filepath.Join(workdir, assets.InstanceRootDir)
	// Deferred, and registered the moment the directory exists, because a FAILED
	// apply writes state too — a partial apply is exactly the run that leaves
	// resource attributes on disk, and the path that returns early is the one a
	// call placed after the apply would skip. Keep the original error as well.
	defer func() {
		if err == nil {
			return // the caller hardens from here on, after the apply writes state
		}
		// Tell the upgrade caller which directory may have changed even
		// when extraction or init failed before we could return a runner.
		opened.rootdir, opened.rehearsal = rootdir, rehearsal
		err = errors.Join(err, hardenStateFiles(rootdir))
	}()
	if st.DryRun {
		if err := copyRehearsalInputs(st.Instance, workdir); err != nil {
			return openedInstanceRoot{}, err
		}
	}
	if err := extractRoot(assets.OpenTofu(), assets.InstanceRootDir, workdir); err != nil {
		return openedInstanceRoot{}, fmt.Errorf("extracting infrastructure config: %w", err)
	}
	// 🔴 BEFORE ANY tofu CALL, AND THE ORDER IS NOT COSMETIC. Init does not read
	// state, but the retired-infrastructure fence immediately after it does — and a
	// fence reading an empty state concludes there is nothing to fence.
	if err := relocateRootState(workdir, rootdir); err != nil {
		return openedInstanceRoot{}, err
	}
	if err := removeSupersededRootConfig(workdir); err != nil {
		return openedInstanceRoot{}, err
	}
	// The generated broker permissions, as a variable file the root loads by itself.
	if err := writeShardGroupsVarFile(rootdir, st); err != nil {
		return openedInstanceRoot{}, err
	}
	if err := writeBrokerPermissionsVarFile(rootdir, st); err != nil {
		return openedInstanceRoot{}, err
	}

	// Streams tofu's own progress so a long apply is not a silent wait — and only its
	// progress: see tofuExec for why a read must never reach the terminal.
	tf, err := newTofuExec(rootdir, tofuBin, st.KubeContext)
	if err != nil {
		return openedInstanceRoot{}, err
	}

	// 🔴 GIVE A CANCELLED APPLY LONG ENOUGH TO STOP THE WAY IT WANTS TO.
	// terraform-exec cancels by sending SIGINT — tofu's graceful stop, which
	// finishes the operation in flight and writes state — and then escalates to
	// SIGKILL once WaitDelay expires. The default is 60 seconds, and the operation
	// in flight here is routinely a helm_release whose own timeout is 600 or 900
	// seconds, so the default turns every interrupt during a slow release back
	// into the SIGKILL that loses the state file.
	//
	// The cost of the larger value is that an interrupt during a genuinely stuck
	// apply does not return the terminal promptly. That is the right trade only
	// BECAUSE a second interrupt exits immediately — and that is a property
	// cmd.Execute has to arrange deliberately, not one signal.NotifyContext
	// provides. An earlier version of this comment cited it as a given; it was
	// wrong, and this number is exactly what made that mistake expensive rather
	// than cosmetic. If that escape hatch is ever removed, this budget must shrink
	// with it.
	//
	// 🔴 WaitDelay DOES NOT BOUND A PIPE SOMETHING ELSE STILL HOLDS. terraform-exec
	// (v0.25.3, cmd_linux.go) takes StdoutPipe/StderrPipe, which are plain files, so
	// os/exec starts no copy goroutines — and the one path in os/exec that force-closes
	// the parent ends of the pipes after WaitDelay is guarded by `c.goroutineErr != nil`,
	// so it runs only when there ARE such goroutines. terraform-exec also reads both
	// pipes to EOF BEFORE it calls cmd.Wait (its legacy pipe closing, which would close
	// them early, is never enabled by dcctl — and must not be: it closes the read end the
	// instant the context is cancelled, so tofu takes SIGPIPE in the middle of the
	// graceful stop this budget exists to buy it). So a process that outlives tofu holding
	// the inherited pipe — a provider plugin, say — leaves terraform-exec blocked forever.
	// The SIGKILL still fires, because the context watcher Start sets up sends it, not
	// Wait; but it kills tofu's own PID and the pipe stays open.
	//
	// What bounds that is not WaitDelay but dcctl's own willingness to wait:
	// runUntilAbandoned (tofuexec.go) arms tofuAbandonBudget ONCE THE CONTEXT IS
	// CANCELLED and returns errTofuAbandoned if terraform-exec still has not come back,
	// leaving the blocked goroutine parked as dcctl exits. An operator at a terminal
	// still has the faster escape — the second interrupt — and the budget is what a
	// non-interactive run, which has nobody to press it, gets instead.
	tf.SetWaitDelay(tofuGracefulStopBudget)

	if err := tf.Init(ctx); err != nil {
		return openedInstanceRoot{}, fmt.Errorf("tofu init: %w", err)
	}

	// 🔴 THE FENCE COMES FIRST, BEFORE ANY OTHER READ OR WRITE. An instance built
	// before the credentials moved into Secrets dcctl owns still has the resources
	// that used to hold them in its state, and this configuration no longer declares
	// them — so the apply below would DELETE them. Everything after this point
	// assumes it did not fire. Needs state, so it runs after Init.
	if err := checkNoRetiredInfrastructure(ctx, tf, st.Instance); err != nil {
		return openedInstanceRoot{}, err
	}

	// 🔴 AND THE SECOND FENCE, FOR THE SECOND TIME THIS ROOT STOPPED DECLARING
	// THINGS ITS STATE STILL HOLDS. An instance built before the cluster
	// prerequisites moved to their own root has them in THIS state, and this
	// configuration no longer declares them — so the apply below would destroy the
	// CNPG operator, ingress, cert-manager, monitoring, the object store and the
	// shared relational database. Same position and same reason as the fence above:
	// after Init because it reads state, before everything else because everything
	// else assumes it did not fire.
	if err := checkNoPreSplitInfrastructure(ctx, tf, st.Instance); err != nil {
		return openedInstanceRoot{}, err
	}

	// 🔴 AND THE THIRD: an instance whose broker and event store were built in the
	// shared namespace, before each instance had its own. Moving them is a replacement.
	if err := checkInstanceInItsOwnNamespace(ctx, tf, st.Instance); err != nil {
		return openedInstanceRoot{}, err
	}

	// Refuse to shrink a broker cluster that is already carrying replicated data.
	// Reads the CURRENT state, so it must run after Init and before Apply — this is
	// the only point where both the applied topology and the requested one are known.
	if err := checkHaNotTornDown(ctx, st, tf); err != nil {
		return openedInstanceRoot{}, err
	}
	if cfg, err := shardGroupsFromValues(authoringValues(st)); err != nil {
		return openedInstanceRoot{}, err
	} else if cfg != nil && st.Evolving {
		servers, known := appliedServerCount(ctx, tf)
		if err := refuseStandaloneShardGroups(servers, known); err != nil {
			return openedInstanceRoot{}, err
		}
	}
	return openedInstanceRoot{tf: tf, rootdir: rootdir, rehearsal: rehearsal}, nil
}

// copyRehearsalInputs keeps both possible state locations so the same
// duplicate-state fence runs. Providers and other runs' plans stay behind.
func copyRehearsalInputs(instance, dest string) error {
	base, err := instanceRoot(instance)
	if err != nil {
		return err
	}
	for _, sub := range []string{"", assets.InstanceRootDir} {
		from := filepath.Join(base, "infra", sub)
		entries, err := os.ReadDir(from)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		to := filepath.Join(dest, sub)
		if err := os.MkdirAll(to, stateDirMode); err != nil {
			return err
		}
		for _, entry := range entries {
			name := entry.Name()
			ext := filepath.Ext(strings.TrimSuffix(strings.ToLower(name), ".json"))
			config := sub != "" && (ext == ".tf" || ext == ".tofu" || ext == ".tfvars" || name == ".terraform.lock.hcl")
			if !config && !slices.Contains(stateFileNames, name) {
				continue
			}
			b, err := os.ReadFile(filepath.Join(from, name))
			if err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(to, name), b, stateFileMode); err != nil {
				return err
			}
		}
	}
	return nil
}

// applyInstanceInfra applies the instance root openInstanceRoot prepared, and records
// what it built.
func applyInstanceInfra(ctx context.Context, st *State, tf *tofuExec, vars []string) error {
	tf.beforeApply = lockFence(st, "applying the instance infrastructure")
	opts := make([]applyOption, 0, len(vars))
	for _, v := range vars {
		opts = append(opts, applyVar(v))
	}
	if err := applyWithCNPGAdmissionRetry(ctx, tf, opts, "tofu apply", func(ctx context.Context) error {
		return waitForCNPGAdmission(ctx, st.KubeContext, cnpgAdmissionTimeout)
	}); err != nil {
		return err
	}
	return readInstanceInfraOutputs(ctx, st, tf)
}

// infraOutputReader is the one tofu read readInstanceInfraOutputs needs.
type infraOutputReader interface {
	Output(ctx context.Context, opts ...tfexec.OutputOption) (map[string]tfexec.OutputMeta, error)
}

// readInstanceInfraOutputs records what an apply of the instance root REPORTS it
// built, for the Helm step to render against. Both verbs that apply the root call it
// after their apply, so an upgrade renders its alerting rules from what its own apply
// reported rather than from what the previous release recorded.
func readInstanceInfraOutputs(ctx context.Context, st *State, tf infraOutputReader) error {
	// Read the NATS TLS material back out (ADR-025): the broker terminates TLS and
	// emits its CA, which the Helm step threads into the instance config so
	// services dial over TLS. The broker flag and the client flag come from the
	// same outputs so they cannot drift apart.
	outputs, err := tf.Output(ctx)
	if err != nil {
		return fmt.Errorf("reading tofu outputs: %w", err)
	}
	// Decode errors are propagated, not swallowed: a broker that terminates TLS
	// paired with a client that (silently) fell back to plaintext is the one
	// failure the two-flags-one-source design exists to prevent, and NATS'
	// retry-forever masks it as a healthy-but-mute service. Fail the bootstrap
	// loudly instead.
	// Cleared first: what the chart is told about the broker's TLS for an exposure is what THIS
	// apply reported, never a value left by an earlier read.
	delete(st.Values, brokerTLSObservedKey)
	if meta, ok := outputs["nats_tls_enabled"]; ok {
		var enabled bool
		if err := json.Unmarshal(meta.Value, &enabled); err != nil {
			return fmt.Errorf("decoding nats_tls_enabled output: %w", err)
		}
		if enabled {
			st.Values["natsTlsEnabled"] = "true"
			st.Values[brokerTLSObservedKey] = "true"
		}
	}
	if err := requireBrokerTLSForMQTTExposure(st); err != nil {
		return err
	}
	if meta, ok := outputs["nats_ca"]; ok {
		var ca string
		if err := json.Unmarshal(meta.Value, &ca); err != nil {
			return fmt.Errorf("decoding nats_ca output: %w", err)
		}
		st.Values["natsCA"] = ca
	}
	// The NATS server count the infrastructure ACTUALLY provisioned (ADR-020 A0).
	// Read back rather than assumed so the Helm step can refuse a replica factor the
	// broker cannot host — see checkBrokerHostsReplication for why reading reality
	// rather than our own request is the entire value of this. A decode failure is
	// non-fatal: this feeds a guard, and an unreadable output should not fail a
	// bring-up that is otherwise fine (the guard treats absence as "cannot tell").
	if meta, ok := outputs["nats_cluster_replicas"]; ok {
		var servers int
		if err := json.Unmarshal(meta.Value, &servers); err == nil && servers > 0 {
			st.Values[natsClusterReplicasKey] = strconv.Itoa(servers)
		}
	}
	// Whether the infrastructure ACTUALLY archives WAL and takes base backups
	// (ADR-028, ADR-020 A2.5) — read back rather than derived from our own flags,
	// for the same reason as nats_cluster_replicas above.
	//
	// It gates the backup alerting rules the Helm step renders. Getting it wrong in
	// the permissive direction is not dangerous, only useless: with archive_mode off
	// the cnpg_pg_stat_archiver_* series do not exist, so the rules would load,
	// evaluate nothing and never fire — which is precisely the silent shape those
	// alerts exist to remove, so it is worth reading the truth.
	//
	// 🔑 Absence is treated as OFF, and that asymmetry is deliberate. The two ways
	// to be wrong are not equal: rules that cannot fire look like a monitored
	// instance and are not, whereas no rules at all is visibly nothing. `dcctl ha
	// verify` reports the backup state either way, so the quieter failure is the
	// one to prefer here.
	st.Values[databaseBackupsKey] = "false"
	if meta, ok := outputs["database_backups_enabled"]; ok {
		var enabled bool
		if err := json.Unmarshal(meta.Value, &enabled); err == nil && enabled {
			st.Values[databaseBackupsKey] = "true"
		}
	}
	// Whether the event store's base backups are volume snapshots -- read back from
	// the class its chart was handed, for the same reason. It renders the snapshot
	// alerts and moves the object-store base-backup alert to the weekly schedule, and
	// absence reads as OFF like the value above: wrong that way, the base-backup alert
	// fires six days a week, which is loud; the other way, a snapshot schedule or
	// pruning that stopped would say nothing.
	st.Values[databaseBackupSnapshotsKey] = backupSnapshotsFromOutputs(outputs)
	return nil
}

// backupSnapshotsFromOutputs is "true" only when the instance apply reports a class its
// event store's chart was handed: a missing output, a null one (backups on, snapshots
// off) and an unreadable one are all "false".
//
// 🔑 SEPARATED FROM THE APPLY SO IT CAN BE EXERCISED, like archiveFromOutputs. The
// null case is the one that matters: every instance with backups reports this output,
// and reading its presence as "on" would render the snapshot alerts on all of them --
// DatabaseSnapshotBackupsUnobserved firing for ever, and PostgresNoRecentBaseBackup
// moved to the weekly threshold on a cluster that takes a base backup daily, hiding a
// week of failed ones.
func backupSnapshotsFromOutputs(outputs map[string]tfexec.OutputMeta) string {
	if meta, ok := outputs["database_backup_snapshot_class"]; ok && optionalStringOutput(meta) != "" {
		return "true"
	}
	return "false"
}

// Where applyInfra stashes what the infrastructure actually provisioned for
// backups (ADR-028, ADR-020 A2.5), for the Helm step to render the alerting rules
// against. Read back from the OpenTofu outputs rather than derived from dcctl's
// own flags — the flags are what was asked for, and these are what exists.
const (
	databaseBackupsKey = "databaseBackups"
	// databaseBackupSnapshotsKey is "true" when the event store's base backups are
	// volume snapshots, read back from its apply.
	databaseBackupSnapshotsKey = "databaseBackupSnapshots"
	databaseNamespaceKey       = "databaseNamespace"
	databaseBackupOffsiteKey   = "databaseBackupOffsite"
	cnpgNamespaceKey           = "cnpgNamespace"
	// mqttNodePortKey is the node port this local instance's MQTT gateway is exposed on, decided
	// from the cluster by the render step (a new instance) or the upgrade (an existing one). "0"
	// means none: every port the cluster publishes is another instance's. Absent, a local apply
	// asks for localMQTTNodePort, as it always has.
	mqttNodePortKey = "mqttNodePort"
)

// mqttNodePortOf is the node port a local apply asks for (see mqttNodePortKey), 0 for none.
func mqttNodePortOf(st *State) int32 {
	v, ok := st.Values[mqttNodePortKey]
	if !ok {
		return localMQTTNodePort
	}
	n, err := strconv.ParseInt(v, 10, 32)
	if err != nil || n < 0 {
		return 0
	}
	return int32(n)
}

// databaseNamespaceFor is where the SHARED relational store exports its metrics from.
//
// It falls back to infraNamespace rather than to the empty string, and the
// difference matters more than a default usually does: an empty namespace label
// in a PromQL selector does not mean "any namespace", it matches only series whose
// namespace label is literally empty — of which there are none. So the fallback is
// the difference between alerts that work on an install whose outputs could not be
// read and alerts that silently select nothing.
func databaseNamespaceFor(st *State) string {
	if ns := st.Values[databaseNamespaceKey]; ns != "" {
		return ns
	}
	return infraNamespace
}

// infraVars builds the `-var` settings the infrastructure apply runs with, as
// "name=value" strings.
//
// Split out of applyInfra so it can be asserted on without a cluster or a tofu
// binary. The compact preset's volume sizing is checked against the ceilings the
// Helm step states (TestCompactReservationFitsItsSmallerVolume), and that check
// only means something if it reads the vars the apply actually passes.
func infraVars(st *State) []string { return infraVarsIn(st, "") }

// infraVarsIn is infraVars with the operator's own variable files read from rootdir (the instance
// root's directory; "" reads only TF_VAR_*). A size preset does not emit a variable the operator
// states, because OpenTofu takes a -var over all of their sources.
func infraVarsIn(st *State, rootdir string) []string {
	vars := []string{
		"kubeconfig_context=" + st.KubeContext,
		// The event store's one database is named after the instance, and initdb
		// creates it: every service connects to the database named after the instance
		// and none of them creates it.
		"timescale_database=" + st.Instance,
		// The broker and the event store run in the instance's own namespace.
		"instance_namespace=" + InstanceNamespace(st.Instance),
	}
	// The broker's certificate authority, PUBLIC HALF ONLY.
	//
	// 🔴 THE DIRECTION OF THIS ARROW IS THE POINT. The authority used to be created
	// BY the apply — `tls_private_key.ca` — which put its private key in the
	// infrastructure state in cleartext, and made the CA an OUTPUT the Helm step had
	// to wait for. dcctl mints it now, so what crosses this boundary is a
	// certificate anyone may hold, and the key that signs with it never leaves this
	// process. The module still renders the CA-only ConfigMap its chart references;
	// it just receives the material instead of generating it.
	//
	// 🔴 READ FROM natsCA, NOT FROM THE MINT, because there are two writers of the
	// authority and only one of them mints. A bootstrap mints it and records the public
	// half here in the same breath (stepRenderConfig); an upgrade mints nothing and reads
	// it back from the configuration document the services run on. Keyed on the mint,
	// an upgrade's apply passed no CA at all, and the module's default for that is an
	// EMPTY one — a broker no client can verify. An upgrade refuses an instance whose
	// document carries no CA before it gets here (settleUpgradeInfraInputs).
	if ca := st.Values["natsCA"]; ca != "" {
		vars = append(vars, "nats_ca_cert_pem="+ca)
	}
	// The off-site archive, when one was supplied. Everything here is an ADDRESS
	// rather than a credential — the two keys travel in a Secret dcctl writes, and
	// the variables that used to carry them are gone.
	//
	// 🔴 EMITTED ONLY WHEN A DESTINATION WAS SUPPLIED, because the default is
	// in-cluster and stating it here on every run would make `backup_destination`
	// something dcctl decides rather than something the operator does.
	if d := st.BackupDestination; d.Configured() {
		vars = append(vars,
			"backup_destination=external",
			"backup_endpoint_url="+d.EndpointURL,
			"backup_bucket_rdb="+d.BucketRdb,
			"backup_bucket_tsdb="+d.BucketTsdb,
		)
	}
	// The OpenTofu half of the HA topology. Emitted UNCONDITIONALLY, including for
	// the single-node case, so the two halves are rendered from one value on every
	// path rather than only when the flag is set — a conditional here would leave
	// the disagreement reachable again by the narrow route of turning HA off on an
	// instance that had it on. See haTopology.
	// The broker image: DeviceChain's own nats-server build, at the release this run
	// deploys. See brokerImageVars.
	vars = append(vars, brokerImageVars(st)...)
	if st.MQTTWebSocket != nil {
		vars = append(vars, fmt.Sprintf("nats_mqtt_websocket=%t", mqttWebSocketEnabled(st)))
		if mqttWebSocketEnabled(st) {
			vars = append(vars, "nats_mqtt_websocket_origin=https://"+ingressHostFor(st), "traefik_namespace="+traefikNamespace)
		}
	}
	// The opt-in adds independent R1 groups inside one odd-sized server cluster.
	topology := brokerTopology(st)
	if topology.ServerReplicas != haFor(st.HA).ServerReplicas {
		vars = append(vars, fmt.Sprintf("ha=%t", st.HA), fmt.Sprintf("nats_cluster_replicas=%d", topology.ServerReplicas))
	} else {
		vars = append(vars, topology.infraVars()...)
	}
	// The OpenTofu half of the event-management pod count, for the same reason: the
	// event store reserves its connections per pod. See persistenceTopology.
	vars = append(vars, persistenceFor(st).infraVars()...)
	// On a kind/minikube node, the ingress controller must bind the node's 80/443 via
	// hostPort; a LoadBalancer stays <pending> and times out the apply. The
	// monitoring stack likewise runs in its slim profile (emptyDir TSDB, smaller
	// requests) so it fits a local single-node cluster.
	if monitoringSlim(st) {
		vars = append(vars,
			"monitoring_slim=true",
			// Traefik's Service must be one a kind cluster can satisfy: a LoadBalancer stays
			// <pending> and hangs the release's --wait. Which controller holds the node's host
			// 80/443 is the front-end plan's (planClusterFrontEnd): only one can, and the cluster
			// root refuses both asking.
			"traefik_service_type=NodePort",
		)
		// Expose MQTT as a NodePort on the port the embedded kind config maps
		// host 1883 to (deploy/local/kind-cluster.yaml: host 1883 -> node 31883),
		// so a device/tool on the host reaches the broker at ssl://127.0.0.1:1883
		// out of the box — the same host-port treatment :80/:443 already get.
		// Cloud leaves this 0 (ClusterIP only); a NodePort there would publish
		// MQTT on every node IP. The gate is looksLocal — the same context-NAME
		// heuristic that already sets ingress_use_host_port above, so a
		// false-positive here also visibly breaks ingress (a louder signal); and
		// the broker still terminates TLS + runs the auth callout, so an exposed
		// listener is not an open relay. A provider-based gate would be a stronger
		// signal than the name if this heuristic is ever tightened.
		//
		// 🔴 ONE INSTANCE PER NODE PORT: a node port is cluster-wide, and an apply asking for
		// one another Service holds fails. The render step gives a new instance the first free
		// one the cluster publishes, an upgrade keeps the one the instance has, and an instance
		// for which none is free gets none, which the render step says.
		if port := mqttNodePortOf(st); port != 0 && !st.RecoveryHold {
			vars = append(vars, fmt.Sprintf("nats_mqtt_node_port=%d", port))
		}
	}
	// Which ingress controllers the cluster root runs, planned by install from what the cluster
	// runs now. Empty on every other path: the instance root declares none of them.
	vars = append(vars, st.ClusterFrontEndVars...)
	// The backup store's disk type, decided by install from the cluster's StorageClasses so the
	// cluster root's plan does not depend on a value it could only read after apply.
	if st.BackupStandardDisk {
		vars = append(vars, backupStandardDiskVar+"=true")
	}
	// The observability stack is default-on (like Postgres/Timescale); --no-monitoring
	// skips it for a cluster that already has the Prometheus Operator.
	if st.NoMonitoring {
		vars = append(vars, "enable_monitoring=false")
	}
	// The control-plane scrapes the monitoring stack switches off. Emitted on EVERY run, empty
	// included, as a JSON list (valid HCL), so the cluster root never falls back to a default this
	// function did not state. 🔴 NEVER `null`: json.Marshal of a nil slice is "null", which the
	// non-nullable variable refuses.
	unscraped := st.UnscrapedControlPlane
	if unscraped == nil {
		unscraped = []string{}
	}
	sel, _ := json.Marshal(unscraped)
	vars = append(vars, "monitoring_unscraped_control_plane="+string(sel))
	// The CloudNativePG operator is likewise default-on (ADR-020 A2, decision D4:
	// one storage shape, HA or not). --no-cnpg is the escape hatch for a cluster that
	// already runs it — Helm refuses to adopt objects another installer created, so
	// on such a cluster the apply fails with an ownership error that no other flag
	// gets past. Skipping the operator necessarily skips the backup plugin: the
	// plugin is an extension of an operator that would not be there.
	// The cutover-guard hatch, emitted for BOTH stores from one flag.
	//
	// One flag rather than two because the two guards fire together: any instance
	// predating A2.3 carries both legacy StatefulSets, and an operator who has
	// dealt with one has dealt with the other in the same maintenance window.
	// Splitting them would mean discovering the second refusal after the first
	// apply, halfway through the cutover.
	if st.AllowLegacyDbRemoval {
		vars = append(vars,
			"allow_legacy_rdb_removal=true",
			"allow_legacy_tsdb_removal=true",
		)
	}
	if st.NoCNPG {
		vars = append(vars, "enable_cnpg=false")
	}
	// 🔴 FROM THE PREDICATES, NOT FROM THIS RUN'S FLAGS. Both roots declare
	// enable_database_backups, and a bootstrap follows the install: an instance serving
	// plain HTTP on a cluster that kept cert-manager must not switch its event store's
	// archiving off because `--no-tls` once meant that. databaseBackupsEnabled and
	// certManagerEnabled read the install record when there is one, and the flags when
	// this run IS the install.
	if !certManagerEnabled(st) {
		vars = append(vars, "enable_cert_manager=false")
	}
	if !databaseBackupsEnabled(st) {
		vars = append(vars, "enable_database_backups=false")
	}
	// Volume-snapshot base backups, from the one predicate: both roots declare the
	// variable, so splitVars hands it to each, and a bootstrap follows the install
	// record for it as for backups themselves. Emitted only when set, so the default
	// stays the roots' own. backup_object_store_schedule is left at its default in
	// both roots, so the two stores' weekly copies cannot drift apart.
	if class := backupSnapshotClass(st); class != "" {
		vars = append(vars, "backup_snapshot_class="+class)
	}
	// Database placement, from the one reading: both roots declare the two variables,
	// so splitVars hands them to each, and a bootstrap follows the install record.
	// Emitted on every run, empty included -- see DatabasePlacement.infraVars.
	vars = append(vars, databasePlacement(st).infraVars()...)
	if st.MaxConnections > 0 {
		vars = append(vars, fmt.Sprintf("postgres_max_connections=%d", st.MaxConnections))
	}
	if st.RelationalStoreMaxWALMiB != nil {
		vars = append(vars, fmt.Sprintf("postgres_max_wal_size_mib=%d", *st.RelationalStoreMaxWALMiB))
	}
	// The compact preset's volumes (compactSizing). The JetStream PV is DERIVED from
	// the stream ceilings helmInstall states, not chosen alongside them: every
	// per-stream ceiling is reserved UP FRONT at stream creation, so a volume smaller
	// than their sum crashloops the last services to start with "insufficient storage
	// resources available". Both halves come from the same `compact` value and
	// TestCompactReservationFitsItsSmallerVolume checks the sum against it — never
	// shrink one of these without the other.
	if st.Compact {
		// All THREE volumes, not two. The module stands up two Postgres StatefulSets
		// — the relational store and TimescaleDB — and telemetry lands in the second
		// one. Setting only postgres_storage shrinks the database that does not grow
		// and leaves the one that does at its full-size default, which makes the
		// preset's disk claim describe a fraction of the disk it uses.
		vars = append(vars,
			"nats_jetstream_storage="+volumeSize(st.LiveVolumes.JetStream, compact.JetStreamStorage),
			"postgres_storage="+compact.PostgresStorage,
			"timescale_storage="+volumeSize(st.LiveVolumes.EventStore, compact.TimescaleStorage),
			// The backup destination's volume. It joined this list when A2.5 made
			// enable_database_backups provision a destination rather than merely
			// installing the plugin — before that, compact's footprint genuinely
			// had no object store in it. Left out, a compact install would take the
			// full-size default for a preset whose whole point is small nodes, which
			// is the same bug TimescaleStorage was added to fix: shrink some volumes
			// and the preset's disk claim describes a fraction of the disk it uses.
			// Read only when the store is created: a re-run over an existing store
			// leaves its volume alone (modules/object-store ignores later sizes).
			"backup_object_store_storage="+compact.ObjectStoreStorage,
			// Drop the prometheus-nats-exporter sidecar. It is a whole extra
			// container per NATS pod, and what it publishes is BROKER-side cluster
			// health — route state, RAFT peer health — which is information about a
			// topology compact does not have: compact runs one NATS server, so there
			// are no routes and no RAFT. The platform's own replication gauges are
			// exported by the services either way, so nothing that speaks about
			// stream replication is lost here.
			"nats_prom_exporter=false",
			// The broker's REQUESTS, lowered with every other request in the preset and
			// from the same two values, so compact has one request size rather than one
			// for the services and another for the broker. Its memory LIMIT stays at the
			// module default, by the rule in compactSizing.CPURequest: a lower limit only
			// turns memory pressure into a killed broker.
			"nats_cpu_request="+compact.CPURequest,
			"nats_memory_request="+compact.MemoryRequest,
		)
		// cert-manager and database backups are dropped by --compact --no-tls; see
		// certManagerEnabled and databaseBackupsEnabled, which the emission above reads.
	} else if p := sizeFor(st); p != nil {
		// A size preset's broker, volumes and WAL allowance (size.go). A volume the instance
		// already has is kept by volumeSize, as on the path below. instanceRootVars' callers
		// drop any of these the operator states themselves.
		for _, v := range p.tofuVarsFor(st, func(name string) bool { return statedByOperator(rootdir, name) }) {
			vars = append(vars, v.Name+"="+v.Value)
		}
	} else {
		// The full-size volumes are the roots' own defaults, so nothing is emitted for
		// them — unless this instance already HAS volumes of another size. See
		// volumeSize: an upgrade keeps the sizes an instance was built with.
		for _, v := range []struct{ name, live string }{
			{"nats_jetstream_storage", st.LiveVolumes.JetStream},
			{"timescale_storage", st.LiveVolumes.EventStore},
		} {
			def := embeddedInstanceDefault(v.name)
			if size := volumeSize(v.live, def); size != def {
				vars = append(vars, v.name+"="+size)
			}
		}
	}
	// The archive path each store OWNS (ADR-020 A2.5 / ADR-028), settled in
	// stepRenderConfig. Empty is the OpenTofu default — the Cluster's own name — and
	// is what every ordinary install emits, so the var is omitted rather than passed
	// empty.
	//
	// 🔴 This is read from the LIVE Cluster, not derived from this run's flags. See
	// resolveArchivePaths: passing a value derived from a one-shot restore flag would
	// mean a later flagless re-run silently retargets a live cluster's archiver.
	if v := st.Values["backupServerNameRdb"]; v != "" {
		vars = append(vars, "backup_server_name_rdb="+v)
	}
	if v := st.Values["backupServerNameTsdb"]; v != "" {
		vars = append(vars, "backup_server_name_tsdb="+v)
	}
	// The restore itself. Rebuild-time only: CloudNativePG reads `spec.bootstrap`
	// when it CREATES a Cluster, so these do nothing to a store that already exists
	// — stepRenderConfig and Install say so out loud when they find one.
	//
	// All four are emitted from here whichever command is running, and splitVars
	// routes each to the root that DECLARES it: the relational pair belongs to the
	// cluster root, the event pair to the instance root. Naming them correctly is
	// therefore the whole of the wiring — and a name neither root declares stops the
	// run rather than quietly applying that root's default. See rootvars.go.
	for _, v := range []struct{ name, value string }{
		{"restore_rdb_from", st.Restore.RdbFrom},
		{"restore_rdb_target_time", st.Restore.RdbTargetTime},
		{"restore_tsdb_from", st.Restore.TsdbFrom},
		{"restore_tsdb_target_time", st.Restore.TsdbTargetTime},
	} {
		if v.value != "" {
			vars = append(vars, v.name+"="+v.value)
		}
	}
	// Broker authentication (ADR-025): enable auth callout on NATS and pass the
	// minted public issuer + the bcrypt hash of the service password. The plaintext
	// password + seed go into the instance config in helmInstall; nats-server
	// bcrypt-compares the plaintext, so the broker and clients agree. (tfexec passes
	// vars as argv, no shell — the hash's `$` is literal.)
	// The area-bound areas this run deploys, so the instance root refuses them on a broker without
	// authentication (its precondition beside nats_enable_auth). Outside the block below on
	// purpose: it is the run WITHOUT broker authentication that the precondition exists for.
	if v := tofuAreaBoundVar(st); v != "" {
		vars = append(vars, v)
	}
	if pub := st.Values["natsCalloutIssuerPublic"]; pub != "" {
		vars = append(vars,
			"nats_enable_auth=true",
			"nats_callout_issuer_public="+pub,
		)
		// The shared login's hash, while the instance still has one. Omitted once it is retired (and for
		// an instance that never had it): the module then renders no such user.
		if sharedLoginRetainedFor(st) {
			vars = append(vars, "nats_service_password_bcrypt="+st.Values["natsServicePasswordBcrypt"])
		}
		// The curve key the broker encrypts each callout request to. Absent while an upgrade is
		// still rolling the responder onto a build that can open them (withholdXKeyFromBroker);
		// the broker then keeps sending plaintext, and a later apply turns encryption on.
		if x := st.Values[brokerXKeyValue]; x != "" {
			vars = append(vars, "nats_callout_xkey_public="+x)
		}
		// The system-account login's hash. Passed separately from the service one
		// because the broker places them in different accounts, and omitted entirely
		// when no system password was minted — the module then renders SYS with no
		// users, which is what every instance before this change ran.
		if h := st.Values["natsSysPasswordBcrypt"]; h != "" {
			vars = append(vars, "nats_sys_password_bcrypt="+h)
		}
		// The identity account's login, which holds user-management's sign-in buckets apart from
		// every other service. Omitted when none was minted: the module then renders no account.
		if h := st.Values["natsIdentityPasswordBcrypt"]; h != "" && st.Values[identityEnabledValue] == "true" {
			vars = append(vars, "nats_identity_password_bcrypt="+h)
		}
		// The permissions every static login is held to are NOT a -var: the document is far past a
		// command line's limit on Windows, so it travels in a variable file (see
		// writeBrokerPermissionsVarFile), written by openInstanceRoot.
		// The per-area logins and the administrator's, beside the shared one. Omitted until every one
		// was minted: the module then renders none, which is what every earlier release ran.
		if st.Values[areaLoginsEnabledValue] == "true" {
			hashes := loginsBcryptByUser(st)
			if st.RecoveryHold {
				hashes[StreamRecoveryUser] = st.recoveryHash
			}
			vars = append(vars, loginsVar(hashes))
		}
		// 🔴 THE PLATFORM LOGINS ARE HELD TO THE NATS PROTOCOL, with MQTT left to the one that needs
		// it. The MQTT port can be published to the internet (--mqtt-exposure), and a platform
		// credential must not authenticate through it. The list is the exemption, not the grant:
		// event-sources runs the MQTT source and the presence canary, and the transitional shared
		// login stands in for it on an instance that has not yet been through the upgrade that
		// retires it.
		vars = append(vars, mqttCapableUsersVar(st))
		// The broker's connection cap, when the operator set one. Absent otherwise, so the broker
		// config is what it always was.
		if st.BrokerMaxConnections > 0 {
			vars = append(vars, fmt.Sprintf("nats_max_connections=%d", st.BrokerMaxConnections))
		}
	}
	// The event store's WAL allowance and checkpoint cadence, only when this run was given them.
	// Unset, the root derives the allowance from the volume and the file written by an earlier run
	// (eventstorewal.go) is what tofu reads on its own.
	vars = append(vars, eventStoreTuningVars(st)...)
	return vars
}

// findTofu locates the OpenTofu (preferred) or Terraform CLI on PATH. Acquiring
// the binary automatically when absent is a follow-up; the preflight checks
// guide the user to install it for now.
func findTofu() (string, error) {
	for _, bin := range []string{"tofu", "terraform"} {
		if p, err := exec.LookPath(bin); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("neither 'tofu' nor 'terraform' found on PATH; install OpenTofu (https://opentofu.org) and re-run")
}

// instanceRoot returns the per-instance state root (~/.devicechain/instances/<instance>)
// without creating it — used by destroy to remove all persisted state for an
// instance (tofu tfstate and friends).
func instanceRoot(instance string) (string, error) {
	// 🔴 NOT VALIDATED HERE, AND THAT IS A CORRECTION. Putting ValidateInstanceName in
	// this funnel looked right and quietly DISARMED a guard: resolveEscrowPath treats an
	// error from this function as "no home directory — not this check's problem" and
	// returns the path as acceptable, so a rejected name skipped the containment check
	// that stops an escrow artifact being written where destroy will delete it. Two
	// callers encode that same assumption about what an error here means.
	//
	// So the name is validated where a NEW one enters (cmd/bootstrap.go) and again in
	// WriteInstanceRecord, and never on the cleanup paths — because whatever is already
	// on disk has to remain destroyable, including anything created before this existed.
	return dcdir.Instance(instance)
}

// instanceStateDir returns a stable, per-instance directory under the user's
// home for persistent bootstrap state (e.g. ~/.devicechain/instances/<instance>/<sub>),
// creating it if necessary.
//
// 🔴 THE MODE IS THE PROTECTION, and it protects files this code does not write.
// OpenTofu's local backend puts terraform.tfstate in here, and tfstate is not a
// summary of the infrastructure — it is the infrastructure's values, in cleartext.
// When this was written those included the database superuser password and the
// NATS server's TLS PRIVATE KEY; both have since moved into dcctl-minted Secrets the
// apply references by name (natstls.go, mintwrite.go), so the instance root's state
// now holds bcrypt hashes, the CA's public certificate and the archive contract —
// and broker-credentials.json beside it holds plaintexts (broker_record.go). It was
// shipping at 0644 inside 0755 directories, so on any machine with a second account
// those were readable by everyone on the box.
//
// Tightening the constant alone would have fixed only fresh installs: MkdirAll
// applies its mode to directories it CREATES and silently leaves an existing one
// as it found it, so every instance bootstrapped before this change would have
// stayed world-readable while the code claimed otherwise. Hence the explicit walk
// back down over each level.
func instanceStateDir(instance, sub string) (string, error) {
	root, err := dcdir.Root()
	if err != nil {
		return "", err
	}
	instances, err := dcdir.Sibling(dcdir.Instances)
	if err != nil {
		return "", err
	}
	instanceDir, err := dcdir.Instance(instance)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(instanceDir, sub)
	if err := os.MkdirAll(dir, stateDirMode); err != nil {
		return "", err
	}
	// Every level, not just the leaf: ~/.devicechain itself is the one an older
	// dcctl created at 0755, and a private leaf under a traversable parent is
	// still private — but the parent also holds the escrow directory and every
	// other instance, so it is worth owning.
	for _, p := range []string{
		root,
		instances,
		instanceDir,
		dir,
	} {
		if err := os.Chmod(p, stateDirMode); err != nil {
			return "", fmt.Errorf("restricting permissions on %s: %w", p, err)
		}
	}
	return dir, nil
}

// hardenStateFiles tightens anything OpenTofu wrote into the working directory
// that this process did not create itself.
//
// The directory mode above is the real protection; this is the second layer, and
// it exists because the file is written by a tool whose permission choices are
// not ours to assume. It runs AFTER the apply, deliberately: a chmod before the
// apply would be undone by the write it was meant to protect.
//
// Missing files are not an error. A dry run never produces a state file, and
// there is no backup until the second apply.
func hardenStateFiles(rootdir string) error {
	for _, name := range stateFileNames {
		p := filepath.Join(rootdir, name)
		if err := os.Chmod(p, stateFileMode); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("restricting permissions on %s: %w", p, err)
		}
	}
	return nil
}

// stateFileNames are the files OpenTofu's local backend keeps beside a root. The
// backup appears only from the second apply onward.
var stateFileNames = []string{"terraform.tfstate", "terraform.tfstate.backup"}

// relocateRootState moves an instance's existing state down into the root
// directory tofu now runs in.
//
// # WHY THIS EXISTS, AND WHY IT IS A MOVE RATHER THAN A REFUSAL
//
// The configuration used to be a single root of .tf files at the top of the
// extracted tree, so tofu ran in the working directory and the local backend kept
// terraform.tfstate there. Roots are now peers under a shared modules tree, so
// tofu runs one level down — and state beside the old location would simply not be
// found. An empty state is not an error to OpenTofu: it is a fresh install, and
// the apply would set about CREATING an instance's entire infrastructure on top of
// the infrastructure already running.
//
// 🔑 THE DISTINCTION THAT DECIDES MOVE-VS-REFUSE IS WHETHER THE STATE'S CONTENT IS
// STILL TRUE. Here nothing about what the state DESCRIBES has changed — the same
// resources, the same addresses, the same root, one directory further down. That is
// a path change, and a path change is repairable without an operator. When the roots
// are actually SPLIT, the content stops being true — addresses leave this root's
// configuration for another's — and no rename repairs that; per the tier-1 spec
// that case is refused outright, the way the retired-infrastructure fence refuses.
// Relocating here does not soften that; it removes a failure that has nothing to do
// with it.
//
// 🔴 REFUSE WHEN BOTH EXIST rather than choosing. Two state files for one root is
// not a situation this code can reason about — it means an interrupted move, or two
// binaries disagreeing about where state lives — and picking either one risks an
// apply against a state that does not describe the running instance. The operator
// can see both files and decide; this function cannot.
//
// Nothing is moved for a fresh instance, and the second run finds nothing left to
// move, so this is a one-time repair that then costs a stat.
//
// The provider cache and lock file are deliberately NOT moved: `tofu init` rebuilds
// both in the new root, and a stale .terraform beside the old path is inert.
func relocateRootState(workdir, rootdir string) error {
	for _, name := range stateFileNames {
		from := filepath.Join(workdir, name)
		to := filepath.Join(rootdir, name)

		if _, err := os.Stat(from); err != nil {
			if os.IsNotExist(err) {
				continue // fresh instance, or already moved
			}
			return fmt.Errorf("reading %s: %w", from, err)
		}
		if _, err := os.Stat(to); err == nil {
			return fmt.Errorf(
				"instance %q has two %s files and this build cannot tell which describes the "+
					"running infrastructure: one at %s, where earlier builds kept it, and one at %s, "+
					"where this build keeps it. Applying against the wrong one would rebuild "+
					"infrastructure that already exists. Compare them and delete the stale one — the "+
					"live one is whichever a `tofu show` describes as the instance you are running",
				filepath.Base(workdir), name, from, to)
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("reading %s: %w", to, err)
		}

		if err := os.MkdirAll(rootdir, stateDirMode); err != nil {
			return fmt.Errorf("creating %s: %w", rootdir, err)
		}
		if err := os.Rename(from, to); err != nil {
			return fmt.Errorf("moving %s to %s: %w", from, to, err)
		}
	}
	return nil
}

// removeSupersededRootConfig deletes the .tf files an earlier dcctl left at the
// top of an instance's working directory.
//
// 🔴 EXTRACTION ONLY EVER WRITES. extractFS recreates the embedded tree over
// whatever is already in the directory and deletes nothing, which is right for a
// refresh and wrong across a LAYOUT change: the roots moved into their own
// directories, so the .tf files an older binary wrote at the top are no longer
// overwritten by anything. They just stay.
//
// 🔴 AND WHAT THEY LEAVE BEHIND IS A LOADED GUN, not clutter. relocateRootState
// has just moved the state down into the root directory, so that top-level
// directory now holds a COMPLETE, STALE configuration describing an entire
// DeviceChain infrastructure — with NO state beside it. A `tofu plan` run there
// reads an empty state and an intact configuration, and answers that it will
// CREATE all of it: a second broker, two more database Clusters, another object
// store, against the cluster the instance is already running on. Nothing about
// that output looks like a mistake.
//
// It is not a hypothetical invocation either. That directory is where hand-runs
// were documented, and an operator debugging an instance goes to the directory
// they know. MEASURED against a real instance's ~/.devicechain/instances/<instance>/infra
// during the layout change: after extract + relocate, five stale .tf files
// remained at the top with the state gone from under them.
//
// Removing only *.tf, and only at the top level, is deliberate: the new tree puts
// nothing there, so anything matching is by definition superseded. A stale
// .terraform cache and lock file may remain and are inert — with no configuration
// to load, tofu in that directory fails cleanly instead of planning something.
func removeSupersededRootConfig(workdir string) error {
	entries, err := os.ReadDir(workdir)
	if err != nil {
		return fmt.Errorf("reading %s: %w", workdir, err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".tf") {
			continue
		}
		if err := os.Remove(filepath.Join(workdir, e.Name())); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("removing superseded %s: %w", e.Name(), err)
		}
	}
	return nil
}

// extractRoot extracts ONE root and the shared modules it reaches as ../modules/<x>.
//
// 🔴 NEVER THE WHOLE TREE, BECAUSE A ROOT'S CONFIGURATION WITH NO STATE IS A LOADED
// GUN. Each root is applied from its own state directory, so extracting every root
// there leaves the OTHER root sitting beside it: a complete, initialisable
// configuration with an empty state, in a directory an operator debugging an install
// is told to run tofu in. A `tofu plan` in the wrong one plans to CREATE a second
// operator, ingress and relational database — or a second broker and event store —
// against the live cluster, and nothing in that output looks like a mistake.
// removeSupersededRootConfig documents the same shape for the pre-split layout.
func extractRoot(src fs.FS, root, dir string) error {
	for _, keep := range []string{root, "modules"} {
		// fs.Sub does not check the directory exists, and a root extracted as an
		// empty directory would fail at init with an error about providers rather
		// than about a missing root.
		if _, err := fs.Stat(src, keep); err != nil {
			return fmt.Errorf("the embedded OpenTofu tree has no %q: %w", keep, err)
		}
		part, err := fs.Sub(src, keep)
		if err != nil {
			return err
		}
		if err := extractFS(part, filepath.Join(dir, keep)); err != nil {
			return err
		}
	}
	return nil
}

// extractFS writes every file in an embedded fs.FS into dir, recreating the
// directory structure. Existing files are overwritten; files already in dir but
// not in the FS (e.g. terraform.tfstate) are left untouched.
func extractFS(src fs.FS, dir string) error {
	return fs.WalkDir(src, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join(dir, path)
		if d.IsDir() {
			if err := os.MkdirAll(target, stateDirMode); err != nil {
				return err
			}
			// The same reason as the file chmod below, and it was missed on the
			// first pass: MkdirAll leaves an EXISTING directory exactly as it
			// found it. modules/ and its children are created once and then
			// re-extracted over on every run, so on an instance bootstrapped by
			// an older dcctl every one of them stays 0755 forever. A `find -perm
			// /0077` over a real instance directory is what surfaced it — the
			// files were all 0600 and the directories holding them were not.
			return os.Chmod(target, stateDirMode)
		}
		b, err := fs.ReadFile(src, path)
		if err != nil {
			return err
		}
		// The .tf files themselves are not secret — they ship in the binary and
		// in the public repo. They get the restrictive mode anyway so there is
		// ONE rule for everything under this directory, rather than a rule with
		// an exception that the next file added here has to know about.
		//
		// WriteFile's mode applies only when it CREATES the file, so a re-run
		// over an older install's 0644 copies would leave them as they were.
		if err := os.WriteFile(target, b, stateFileMode); err != nil {
			return err
		}
		return os.Chmod(target, stateFileMode)
	})
}
