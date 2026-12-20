// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	assets "github.com/devicechain-io/dc-deploy"
	"github.com/hashicorp/terraform-exec/tfexec"
	tfjson "github.com/hashicorp/terraform-json"
	"k8s.io/client-go/kubernetes"
)

// prereqStateSubdir is where the cluster prerequisite root's working directory and
// state live, under the cluster's own identity directory. A sibling of cluster.json
// rather than a replacement for it: the record says WHICH cluster this is, the state
// says what was built on it.
const prereqStateSubdir = "infra"

// ClusterArchive is the archive contract the cluster root hands to every instance
// root applied against the same cluster, as the install record stores it.
//
// 🔑 IT IS READ BACK, NOT RE-DERIVED. dcctl knows what it asked the cluster root
// for, and that is precisely the thing not worth passing on: the endpoint is a
// Service DNS name the root composes, and the credential KEY NAMES depend on which
// destination the store turned out to be. Recomputing either here would be a second
// copy of the cluster root's logic, free to disagree with the store that exists.
type ClusterArchive struct {
	EndpointURL       string `json:"endpointUrl,omitempty"`
	CredentialsSecret string `json:"credentialsSecret,omitempty"`
	AccessKeyIDKey    string `json:"accessKeyIdKey,omitempty"`
	SecretAccessKey   string `json:"secretAccessKeyKey,omitempty"`
	BucketTsdb        string `json:"bucketTsdb,omitempty"`
}

// applyClusterPrereqs applies the cluster prerequisite root — the CloudNativePG
// operator and its backup plugin, cert-manager, ingress-nginx, the Gateway API CRDs and Traefik, monitoring, the
// shared infrastructure namespace, the shared relational store and the backup object
// store — and returns what it built, for the install record.
//
// 🔴 IT IS KEYED ON THE CLUSTER'S IDENTITY, NOT ON AN INSTANCE. That is what makes
// it convergent: every install of one cluster drives the same state, so a re-install
// re-applies it as a no-op instead of building a second copy of the prerequisites.
// Keying it on an instance would put one operator's ingress controller inside that
// instance's state and destroy it with that instance.
//
// 🔴 AND THE IDENTITY IS THE kube-system NAMESPACE UID, NOT THE CONTEXT NAME. A
// `kind delete cluster` followed by `kind create cluster` produces a NEW cluster
// wearing the SAME context name; state keyed on the name would be inherited by a
// cluster that has none of these resources, and the apply would plan updates to
// things that do not exist.
func openClusterPrereqs(ctx context.Context, st *State, uid string) (*tofuExec, error) {

	tofuBin, err := findTofu()
	if err != nil {
		return nil, err
	}

	workdir, err := clusterStateDir(uid, prereqStateSubdir)
	if err != nil {
		return nil, err
	}
	// The extracted tree holds THIS root plus the shared modules, and a root reaches
	// those as "../modules/<x>" — so tofu runs one level down, in the root's own
	// directory, exactly as the instance apply does.
	rootdir := filepath.Join(workdir, assets.ClusterRootDir)
	if err := extractRoot(assets.OpenTofu(), assets.ClusterRootDir, workdir); err != nil {
		return nil, fmt.Errorf("extracting cluster prerequisite config: %w", err)
	}

	tf, err := newTofuExec(rootdir, tofuBin, st.KubeContext)
	if err != nil {
		return nil, err
	}
	tf.useConsole(out(ctx))
	tf.SetWaitDelay(tofuGracefulStopBudget)

	if err := tf.Init(ctx); err != nil {
		return nil, fmt.Errorf("tofu init (cluster prerequisites): %w", err)
	}

	return tf, nil
}

// prepareClusterPrereqs opens the root and checks ownership before Install writes credentials
// or applies the operator. The same runner checks again at the cluster prerequisite apply.
var prepareClusterPrereqs = func(ctx context.Context, st *State, vars []string) (*tofuExec, error) {
	tf, err := openClusterPrereqs(ctx, st, st.ClusterUID)
	if err != nil {
		return nil, err
	}
	tf.nginxFence = &ingressNginxFence{}
	if err := tf.nginxFence.check(ctx, tf, st, vars); err != nil {
		return nil, err
	}
	return tf, nil
}

func applyClusterPrereqs(ctx context.Context, st *State, tf *tofuExec, vars []string, namespace string) (_ InstallOutputs, err error) {
	rootdir := tf.WorkingDir()
	// Registered the moment the directory exists, because a FAILED apply writes state
	// too. The apply's own error is always the better one to hand back, so a chmod
	// failure only surfaces when nothing else went wrong.
	defer func() {
		if herr := hardenStateFiles(rootdir); herr != nil && err == nil {
			err = herr
		}
	}()
	if tf.nginxFence == nil {
		tf.nginxFence = &ingressNginxFence{}
	}
	tf.beforeApply = func(ctx context.Context) error {
		if err := tf.nginxFence.check(ctx, tf, st, vars); err != nil {
			return err
		}
		return stillHoldsTheCluster(ctx, st, "applying the cluster prerequisites")
	}
	if err := tf.nginxFence.check(ctx, tf, st, vars); err != nil {
		return InstallOutputs{}, err
	}

	// The shared infrastructure namespace is IMPORTED into this root's state rather
	// than switched off in its configuration.
	//
	// 🔴 AND IT IS THIS ROOT THAT ADOPTS IT, WHICH IS THE WHOLE POINT OF THE SPLIT.
	// dcctl creates the namespace before this apply, so something has to reconcile
	// the object with the declaration that manages it; before the split that was the
	// instance root, which meant one instance's teardown could plan the destruction
	// of a namespace holding every other instance's data. The namespace is a cluster
	// prerequisite, so it belongs to the cluster's state and outlives every instance.
	if err := adoptInfraNamespace(ctx, tf, namespace, vars); err != nil {
		return InstallOutputs{}, err
	}

	if err := refuseAnApplyThatDropsTraefik(ctx, tf, rootdir, vars); err != nil {
		return InstallOutputs{}, err
	}

	opts := make([]applyOption, 0, len(vars))
	for _, v := range vars {
		opts = append(opts, applyVar(v))
	}
	// 🔴 THIS IS THE ROOT THE CNPG ADMISSION RACE LIVES IN. It installs the operator
	// and creates the shared relational store in one graph, which is the race's exact
	// precondition — see applyWithCNPGAdmissionRetry.
	//
	// The apply also runs under the Barman Cloud plugin certificate healer: the plugin's
	// chart can leave one of its two Certificates un-issued, which stalls the very
	// release this apply is waiting on — see withBarmanCertHealer.
	healed := barmanHealingApplier{tf: tf, kubeContext: st.KubeContext, namespace: cnpgNamespaceOf(rootdir)}
	// 🔴 THE FIRST APPLY IS FENCED TOO, after the initialization and planning above it.
	if err := stillHoldsTheCluster(ctx, st, "applying the cluster prerequisites"); err != nil {
		return InstallOutputs{}, err
	}
	if err := applyWithCNPGAdmissionRetry(ctx, healed, opts, "tofu apply (cluster prerequisites)", func(ctx context.Context) error {
		if err := waitForCNPGAdmission(ctx, st.KubeContext, cnpgAdmissionTimeout); err != nil {
			return err
		}
		// 🔴 THE RETRY IS A SECOND APPLY AFTER A WAIT; ask the lock again before it.
		return stillHoldsTheCluster(ctx, st, "retrying the cluster prerequisites")
	}); err != nil {
		return InstallOutputs{}, err
	}

	outputs, err := tf.Output(ctx)
	if err != nil {
		return InstallOutputs{}, fmt.Errorf("reading cluster prerequisite outputs: %w", err)
	}
	if err := refuseAClusterLeftWithNoController(vars, outputs); err != nil {
		return InstallOutputs{}, err
	}
	if err := confirmObjectStoreRolledOut(ctx, outputs, func() (kubernetes.Interface, error) {
		_, _, typed, err := kubeClients(st.KubeContext)
		return typed, err
	}, objectStoreRolloutTimeout); err != nil {
		return InstallOutputs{}, err
	}
	return clusterOutputs(outputs)
}

// objectStoreRolloutTimeout bounds the wait for the backup object store after an apply
// that succeeded. The apply has already waited for any rollout it started, so on a
// healthy cluster this returns on the first read; the bound is for a store that is
// mid-rollout for a reason the apply did not cause, such as a rescheduled pod.
const objectStoreRolloutTimeout = 5 * time.Minute

// confirmObjectStoreRolledOut refuses to report the cluster prerequisites applied
// while the in-cluster backup object store has not rolled out.
//
// 🔴 A GREEN APPLY DOES NOT PROVE IT, AND THE CASE THAT BREAKS IT IS AN UPDATE. The
// provider waits for the Deployment's rollout inside the apply, but when an UPDATE's
// wait times out -- a new image that cannot be pulled, say -- it records the new spec
// in state anyway. The failed apply is reported, but the next one plans no change and
// succeeds, and the install would then be recorded as finished over a store nothing
// can archive to. A timed-out CREATE is safe without this (the resource is tainted and
// the next apply replaces it and waits again); this closes the update half.
//
// It is the same four-condition check `dcctl upgrade` applies to the operator, not a
// restatement of it: see deploymentRolledOut.
//
// The clients are built only when there is a store to check, so a cluster without
// one never needs them; the constructor is a parameter so the decision and the wait
// can be driven together without a cluster.
func confirmObjectStoreRolledOut(ctx context.Context, outputs map[string]tfexec.OutputMeta,
	clients func() (kubernetes.Interface, error), timeout time.Duration) error {
	ref, err := objectStoreFromOutputs(outputs)
	if err != nil || ref == nil {
		return err
	}
	store := *ref
	typed, err := clients()
	if err != nil {
		return fmt.Errorf("building kube clients to check the backup object store: %w", err)
	}
	if err := waitForRollout(ctx, typed, []deploymentRef{store}, timeout); err != nil {
		return fmt.Errorf("the backup object store has not rolled out, so the databases have "+
			"nowhere to archive to (the apply can succeed over it after an earlier one timed out "+
			"updating it). Fix the cause -- kubectl -n %s describe deployment %s -- and run the "+
			"same install again: %w", store.namespace, store.name, err)
	}
	return nil
}

// objectStoreFromOutputs reads which Deployment is the in-cluster backup object
// store, or nil when this cluster runs none (backups off, or an external destination).
//
// 🔴 A MISSING OUTPUT IS AN ERROR, NOT "NO STORE". Reading its absence as "no store"
// would silently skip the one check that stops an install being recorded over an
// unready store, on every cluster whose root stopped declaring it. That is also why
// "no store" is never null: a root output whose value is null is not stored in state,
// so `output -json` omits it, and a null here would be indistinguishable from a
// missing declaration. The root says it explicitly, with in_cluster false.
func objectStoreFromOutputs(outputs map[string]tfexec.OutputMeta) (*deploymentRef, error) {
	meta, ok := outputs["backup_object_store_deployment"]
	if !ok {
		return nil, fmt.Errorf("the cluster prerequisite root has no backup_object_store_deployment " +
			"output, so whether the backup object store rolled out cannot be checked")
	}
	var ref *struct {
		InCluster *bool  `json:"in_cluster"`
		Namespace string `json:"namespace"`
		Name      string `json:"name"`
	}
	if err := json.Unmarshal(meta.Value, &ref); err != nil {
		return nil, fmt.Errorf("decoding backup_object_store_deployment: %w", err)
	}
	if ref == nil || ref.InCluster == nil {
		return nil, fmt.Errorf("backup_object_store_deployment does not say whether there is an " +
			"in-cluster backup object store, so whether it rolled out cannot be checked")
	}
	if !*ref.InCluster {
		if ref.Namespace != "" || ref.Name != "" {
			return nil, fmt.Errorf("backup_object_store_deployment says there is no in-cluster store "+
				"but names a Deployment (%q/%q)", ref.Namespace, ref.Name)
		}
		return nil, nil
	}
	if ref.Namespace == "" || ref.Name == "" {
		return nil, fmt.Errorf("backup_object_store_deployment names no Deployment (%q/%q)", ref.Namespace, ref.Name)
	}
	return &deploymentRef{namespace: ref.Namespace, name: ref.Name}, nil
}

// clusterOutputs decodes what the cluster root built into the install record's outputs.
//
// 🔴 THESE WERE READ FROM THE INSTANCE ROOT AFTER THE SPLIT, WHICH DECLARES NONE OF
// THEM. Every optional read below is `if meta, ok := outputs[...]; ok`, so an output the
// root does not export is indistinguishable from one that is null — and the split
// turned four live reads into four permanent no-ops without a single failure. The CNPG
// operator's PodMonitor and control-plane alerts stopped rendering on every fresh
// install, the Grafana access line vanished from the report, and an off-site backup
// was reported as in-cluster. Found in review, not by a test; which root each key is
// read from is now held against each root's outputs.tf by
// TestEveryOutputDcctlReadsIsDeclaredByTheRootItIsReadFrom.
//
// Each of the four is null when what it describes was not installed, and null decodes
// as empty — which is what a bootstrap reads as "not there".
func clusterOutputs(outputs map[string]tfexec.OutputMeta) (InstallOutputs, error) {
	archive, err := archiveFromOutputs(outputs)
	if err != nil {
		return InstallOutputs{}, err
	}
	rdb, err := rdbFromOutputs(outputs)
	if err != nil {
		return InstallOutputs{}, err
	}
	out := InstallOutputs{Rdb: rdb, Archive: archive}
	// Whether those backups survive losing the cluster, which is a different
	// question from whether they exist and the one an operator is most likely to
	// get wrong. Null when backups are off; false for the default in-cluster
	// destination.
	if meta, ok := outputs["database_backup_survives_cluster_loss"]; ok {
		_ = json.Unmarshal(meta.Value, &out.BackupSurvivesClusterLoss)
	}
	// The namespace the CloudNativePG OPERATOR runs in — the database CONTROL
	// PLANE, which is a different tier from the databases and a different
	// namespace: dc-system holds the shared relational-store Cluster, each dci-<id>
	// namespace holds that instance's event-store Cluster, and cnpg-system holds the
	// one operator that drives them all. It gates the operator's PodMonitor and the
	// control-plane alerting rules together (ADR-020 A1.5).
	if meta, ok := outputs["cnpg_namespace"]; ok {
		out.CNPGNamespace = optionalStringOutput(meta)
	}
	// Grafana access (when monitoring was installed), for the report's port-forward hint.
	if meta, ok := outputs["grafana_service"]; ok {
		out.GrafanaService = optionalStringOutput(meta)
	}
	if meta, ok := outputs["grafana_namespace"]; ok {
		out.GrafanaNamespace = optionalStringOutput(meta)
	}
	// The VolumeSnapshotClass the relational store's base backups are taken with, as
	// its chart was handed it. Null (empty) for object-store base backups; validate
	// holds it to the setting, so an apply that did not deliver what was asked for is
	// never recorded as installed.
	if meta, ok := outputs["database_backup_snapshot_class"]; ok {
		out.BackupSnapshotClass = optionalStringOutput(meta)
	}
	// Where the relational store's chart was told to run its instances; validate holds
	// it to the setting every instance's event store is placed by.
	if out.DatabasePlacement, err = placementFromOutputs(outputs); err != nil {
		return InstallOutputs{}, err
	}
	return out, nil
}

// optionalStringOutput is a string output that may be null. Anything that does not
// decode as a string is empty too: validate refuses a record whose settings promise
// what an empty output cannot deliver.
func optionalStringOutput(meta tfexec.OutputMeta) string {
	var v string
	if json.Unmarshal(meta.Value, &v) != nil {
		return ""
	}
	return v
}

// archiveFromOutputs decodes the archive contract out of the cluster root's outputs.
//
// 🔑 SEPARATED FROM THE APPLY SO IT CAN BE EXERCISED. applyClusterPrereqs needs a tofu
// binary and a live cluster, so every branch inside it is unreachable from a test —
// and a mutation round proved it: reading a MISSING output as an empty one survived,
// because nothing could supply the input that reaches that branch. The decode is
// ordinary map handling and does not need a cluster to be wrong.
func archiveFromOutputs(outputs map[string]tfexec.OutputMeta) (ClusterArchive, error) {
	var archive ClusterArchive
	for _, field := range []struct {
		name string
		into *string
	}{
		{"backup_endpoint_url", &archive.EndpointURL},
		{"backup_credentials_secret", &archive.CredentialsSecret},
		{"backup_access_key_id_key", &archive.AccessKeyIDKey},
		{"backup_secret_access_key_key", &archive.SecretAccessKey},
		{"backup_bucket_tsdb", &archive.BucketTsdb},
	} {
		meta, ok := outputs[field.name]
		if !ok {
			// 🔴 A MISSING OUTPUT IS AN ERROR, NOT AN EMPTY STRING. Empty is a
			// meaningful value here — it is what the cluster root returns when backups
			// are off — so reading an ABSENT output as empty would turn "the cluster
			// root no longer exports this" into "this cluster has no backups", and the
			// instance would be built with archiving silently disabled.
			return archive, fmt.Errorf("the cluster prerequisite root did not export %q; "+
				"dcctl cannot tell whether this cluster has an archive or whether the "+
				"output was removed", field.name)
		}
		if err := json.Unmarshal(meta.Value, field.into); err != nil {
			return archive, fmt.Errorf("decoding %s output: %w", field.name, err)
		}
	}
	return archive, nil
}

// archiveVars renders the archive contract as instance-root variable assignments.
//
// 🔑 Emitted only when there is an archive to name. Every one of these has a default
// in the instance root, and passing an empty endpoint would override that default
// with a value that means "archive to the AWS S3 default endpoint" rather than "no
// archive" — the exact confusion the cluster root's own destination guard exists to
// refuse one level up.
func (a ClusterArchive) archiveVars() []string {
	if a.EndpointURL == "" {
		return nil
	}
	return []string{
		"backup_endpoint_url=" + a.EndpointURL,
		"backup_credentials_secret=" + a.CredentialsSecret,
		"backup_access_key_id_key=" + a.AccessKeyIDKey,
		"backup_secret_access_key_key=" + a.SecretAccessKey,
		"backup_bucket_tsdb=" + a.BucketTsdb,
	}
}

// refuseAClusterLeftWithNoController stops an install that applied green and left the cluster
// with no ingress controller at all.
//
// 🔴 A SKIPPED TRAEFIK IS NOT AN APPLY ERROR, AND AFTER A PLAN THAT TURNED ingress-nginx OFF IT IS
// THE WHOLE FRONT DOOR. The cluster root skips Traefik, with a notice, when the cluster's Gateway
// API CRDs are not ones it can use (a platform's set below the version Traefik needs). On a cluster
// that keeps ingress-nginx that is a warning. On one the plan did not give ingress-nginx to, it is
// a cluster whose instances would render a Gateway nothing serves: every instance green, nothing
// answering. The install says so now, with the cluster root's own reason, and records nothing.
func refuseAClusterLeftWithNoController(vars []string, outputs map[string]tfexec.OutputMeta) error {
	if !slices.Contains(vars, "enable_ingress_nginx=false") {
		return nil
	}
	if meta, ok := outputs["gateway_class"]; ok && optionalStringOutput(meta) != "" {
		return nil
	}
	reason := "the cluster root reported no reason"
	if meta, ok := outputs["gateway_api_notice"]; ok {
		if n := optionalStringOutput(meta); n != "" {
			reason = n
		}
	}
	return fmt.Errorf("this install leaves the cluster with no ingress controller: ingress-nginx is not installed "+
		"on a cluster that has none, and Traefik was skipped (%s). Instances built on it would render a Gateway "+
		"that nothing serves. Fix the Gateway API CRDs on the cluster and run `dcctl install` again; nothing has been recorded", reason)
}

// clusterPlanner is what refuseAnApplyThatDropsTraefik needs of a tofu runner.
type clusterPlanner interface {
	stateLister
	Plan(ctx context.Context, opts ...tfexec.PlanOption) (bool, error)
	ShowPlanFile(ctx context.Context, planPath string, opts ...tfexec.ShowOption) (*tfjson.Plan, error)
}

// traefikAddress is Traefik's Helm release in the cluster root's state.
const traefikAddress = "module.traefik[0].helm_release.traefik"

// traefikDeletions lists what a plan would delete of the Gateway API controller or its CRDs.
func traefikDeletions(plan *tfjson.Plan) []string {
	var out []string
	if plan == nil {
		return nil
	}
	for _, rc := range plan.ResourceChanges {
		if rc.Change == nil || !(strings.HasPrefix(rc.Address, "module.traefik") ||
			strings.HasPrefix(rc.Address, "module.gateway_api_crds")) {
			continue
		}
		if rc.Change.Actions.Delete() || rc.Change.Actions.Replace() {
			out = append(out, rc.Address)
		}
	}
	return out
}

// refuseAnApplyThatDropsTraefik stops, BEFORE the apply, a re-apply that would remove the Gateway
// API controller from a cluster that has it.
//
// 🔴 refuseAClusterLeftWithNoController CATCHES THIS AFTER THE FACT, which on a cluster that was
// serving through Traefik is too late: the release is gone by the time it speaks. The case is a
// re-run whose plan turns ingress-nginx off (as every run on a Traefik-only cluster does) while the
// Gateway API CRD set has stopped being one the root accepts, so the root skips Traefik and plans
// its removal. Only a cluster whose state holds Traefik can lose it, so only that cluster pays for
// the extra plan.
func refuseAnApplyThatDropsTraefik(ctx context.Context, tf clusterPlanner, rootdir string, vars []string) error {
	if !slices.Contains(vars, "enable_ingress_nginx=false") {
		return nil
	}
	state, err := tf.Show(ctx)
	if err != nil {
		return fmt.Errorf("reading the cluster prerequisites' state to check Traefik is kept: %w", err)
	}
	if state == nil || state.Values == nil || findStateResource(state.Values.RootModule, traefikAddress) == nil {
		return nil
	}
	planPath := filepath.Join(rootdir, "traefik-check.tfplan")
	defer os.Remove(planPath)
	opts := []tfexec.PlanOption{tfexec.Out(planPath)}
	for _, v := range vars {
		opts = append(opts, tfexec.Var(v))
	}
	if _, err := tf.Plan(ctx, opts...); err != nil {
		return fmt.Errorf("planning the cluster prerequisites to check Traefik is kept: %w", err)
	}
	if err := os.Chmod(planPath, stateFileMode); err != nil && !os.IsNotExist(err) {
		return err
	}
	plan, err := tf.ShowPlanFile(ctx, planPath)
	if err != nil {
		return fmt.Errorf("reading the cluster prerequisites' plan: %w", err)
	}
	if gone := traefikDeletions(plan); len(gone) > 0 {
		return fmt.Errorf("this apply would remove the cluster's ingress controller (%s) and the cluster has no other: "+
			"ingress-nginx is not installed here, and the Gateway API CRD set on the cluster is no longer one Traefik "+
			"can run against, so the root plans to drop it. Nothing has been changed. Restore a usable CRD set "+
			"(see the gateway_api_notice output) and run `dcctl install` again", strings.Join(gone, ", "))
	}
	return nil
}
