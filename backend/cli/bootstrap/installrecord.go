// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// The install record: what the cluster prerequisites were applied with, and what they
// built, kept IN the cluster.
//
// 🔴 IN THE CLUSTER, NOT UNDER ~/.devicechain. The prerequisite state is machine-local
// (no OpenTofu root has a backend), so a record there would make "this cluster is
// installed" true only on the machine that installed it — and a bootstrap from anywhere
// else would be refused for a cluster that is ready. The cluster is the one witness
// every machine can ask.
//
// 🔴 WRITTEN AS "applying" BEFORE THE APPLY AND "installed" ONLY AFTER IT SUCCEEDS. The
// alternatives each go green over a broken install. Nothing in the cluster before this
// meant "installed": the namespace is created before the apply, the claim is transient,
// and the presence of one Helm release says nothing about the others. A record written
// once, at the end, would still describe the PREVIOUS successful install while a later
// one sits half-applied; marking it first is what lets a failed re-install read as
// unfinished rather than as done.
//
// It holds no credential. The shared credentials are cluster-owned Secrets; this names
// where they are, never what they hold.
const (
	installRecordName = "dc-install"
	installRecordKey  = "install.json"
	// 3: outputs.rdb.maxConnections, the budget every instance is admitted against.
	// 4: settings.backupSnapshotClass and outputs.backupSnapshotClass. A dcctl that
	// cannot read them would build an instance whose event store took full copies on a
	// cluster whose relational store takes snapshots -- and, re-installing, would drop
	// the setting without seeing it change.
	// 5: settings.databasePlacement and outputs.databasePlacement. A dcctl that cannot
	// read them would bootstrap an event store off the nodes the relational store was
	// placed on, and, re-installing, would drop the placement without seeing it change.
	installRecordSchema = 5

	installPhaseApplying  = "applying"
	installPhaseInstalled = "installed"
)

// InstallRecord is the document stored under installRecordKey.
type InstallRecord struct {
	Schema       int             `json:"schema"`
	Phase        string          `json:"phase"`
	ClusterUID   string          `json:"clusterUid"`
	DcctlVersion string          `json:"dcctlVersion,omitempty"`
	UpdatedAt    time.Time       `json:"updatedAt"`
	Settings     InstallSettings `json:"settings"`
	Outputs      InstallOutputs  `json:"outputs"`
	// LastInstalled is the most recent COMPLETED install, kept while a re-install is
	// applying. Nil on an installed record, which is its own last completed install.
	LastInstalled *CompletedInstall `json:"lastInstalled,omitempty"`
	// History repair is optional. It may still be pending on an installed cluster.
	PendingRDBRestore *historyReset `json:"pendingRdbRestore,omitempty"`
}

// CompletedInstall is what a finished install applied and built.
type CompletedInstall struct {
	DcctlVersion string          `json:"dcctlVersion,omitempty"`
	UpdatedAt    time.Time       `json:"updatedAt"`
	Settings     InstallSettings `json:"settings"`
	Outputs      InstallOutputs  `json:"outputs"`
}

// lastCompleted is the most recent install that finished on this cluster, or nil.
//
// 🔴 A RE-INSTALL THAT FAILED MUST NOT FORGET WHAT THE CLUSTER RUNS. The instances on it
// were built to the last completed install, and a re-run deciding its defaults and its
// refusals from an `applying` record's empty settings would lower the budget, or change
// the cluster's shape, under them — on a green run.
func (r *InstallRecord) lastCompleted() *CompletedInstall {
	switch {
	case r == nil:
		return nil
	case r.Phase == installPhaseInstalled:
		return &CompletedInstall{DcctlVersion: r.DcctlVersion, UpdatedAt: r.UpdatedAt, Settings: r.Settings, Outputs: r.Outputs}
	default:
		return r.LastInstalled
	}
}

// InstallSettings is what the cluster prerequisites were APPLIED WITH — the half of an
// instance's shape the cluster decides, which a bootstrap must follow rather than
// restate. The optional relational WAL choice is also saved while applying so a
// failed apply can be retried without losing the choice.
type InstallSettings struct {
	HA              bool `json:"ha"`
	Compact         bool `json:"compact"`
	Monitoring      bool `json:"monitoring"`
	CNPG            bool `json:"cnpg"`
	CertManager     bool `json:"certManager"`
	DatabaseBackups bool `json:"databaseBackups"`
	BackupsExternal bool `json:"backupsExternal"`
	// BackupSnapshotClass is the VolumeSnapshotClass every database on the cluster
	// takes its scheduled base backup with; empty when those go to the object store.
	// Schema 4.
	BackupSnapshotClass string `json:"backupSnapshotClass,omitempty"`
	// DatabasePlacement is the nodes every database on the cluster is confined to; zero
	// when the scheduler chooses. Schema 5.
	DatabasePlacement DatabasePlacement `json:"databasePlacement"`
	// RelationalStoreMaxWALMiB is additive within schema 5. Nil preserves legacy
	// behavior; an explicit zero records a reset to the root stock default.
	RelationalStoreMaxWALMiB *int `json:"relationalStoreMaxWalMiB,omitempty"`
}

// InstallOutputs is what the cluster prerequisites BUILT, read back from the cluster
// root rather than derived from the settings above.
type InstallOutputs struct {
	// Rdb is the shared relational store: where it runs and which Secret holds the
	// identity that gives each instance a login and database of its own. Schema 2.
	Rdb                       ClusterRdb     `json:"rdb"`
	Archive                   ClusterArchive `json:"archive"`
	BackupSurvivesClusterLoss bool           `json:"backupSurvivesClusterLoss"`
	CNPGNamespace             string         `json:"cnpgNamespace,omitempty"`
	GrafanaService            string         `json:"grafanaService,omitempty"`
	GrafanaNamespace          string         `json:"grafanaNamespace,omitempty"`
	// BackupSnapshotClass is the class the relational store's chart was handed, read
	// back from the cluster apply; validate holds it equal to the setting. Schema 4.
	BackupSnapshotClass string `json:"backupSnapshotClass,omitempty"`
	// DatabasePlacement is the placement the relational store's chart was handed, read
	// back from the cluster apply; validate holds it equal to the setting. Schema 5.
	DatabasePlacement DatabasePlacement `json:"databasePlacement"`
}

// installSettingsFor is what this run applies the cluster root with. Every field comes
// from the predicate the OpenTofu variables are emitted from, never a second reading
// of the flags.
func installSettingsFor(st *State) InstallSettings {
	return InstallSettings{
		HA:                       st.HA,
		Compact:                  st.Compact,
		Monitoring:               monitoringEnabled(st),
		CNPG:                     !st.NoCNPG,
		CertManager:              certManagerEnabled(st),
		DatabaseBackups:          databaseBackupsEnabled(st),
		BackupsExternal:          databaseBackupsEnabled(st) && backupsAreExternal(st),
		BackupSnapshotClass:      backupSnapshotClass(st),
		DatabasePlacement:        databasePlacement(st),
		RelationalStoreMaxWALMiB: st.RelationalStoreMaxWALMiB,
	}
}

// markInstallApplying records that the cluster prerequisites are being applied, before
// anything is.
func markInstallApplying(ctx context.Context, typed kubernetes.Interface, st *State, live clusterArchiveState,
	now func() time.Time) (InstallRecord, error) {
	prev, err := getInstallRecordMap(ctx, typed)
	if err != nil {
		return InstallRecord{}, err
	}
	var previous *InstallRecord
	if prev != nil {
		// 🔴 A NEWER dcctl'S RECORD IS NOT OURS TO REWRITE. Marking it would downgrade its
		// schema to this one's and discard whatever it recorded that this build cannot
		// name. A record that does not parse at all is overwritten: it describes nothing.
		var old InstallRecord
		if json.Unmarshal([]byte(prev.Data[installRecordKey]), &old) == nil {
			if old.Schema > installRecordSchema {
				return InstallRecord{}, fmt.Errorf("this cluster was installed by a newer dcctl (install record schema "+
					"%d; this build writes %d). Use that dcctl", old.Schema, installRecordSchema)
			}
			// Only this schema's: an older record's settings do not mean what these do.
			if old.Schema == installRecordSchema {
				previous = &old
			}
		}
	}
	// Keep the WAL choice before apply, so a flagless retry retains even a
	// reset. Other settings and outputs describe a COMPLETED apply: showing the
	// last one's beside this run's version would misrepresent what is being applied.
	// Keep the last completed install separately for the next re-run to decide from.
	rec := InstallRecord{
		Schema: installRecordSchema, Phase: installPhaseApplying,
		ClusterUID: st.ClusterUID, DcctlVersion: st.DcctlVersion, UpdatedAt: now().UTC(),
		LastInstalled: previous.lastCompleted(), PendingRDBRestore: restoredHistoryFor(st, live, previous),
		Settings: InstallSettings{RelationalStoreMaxWALMiB: st.RelationalStoreMaxWALMiB},
	}
	return rec, putInstallRecord(ctx, typed, rec)
}

// writeInstalled records a completed install. Call it ONLY after the cluster apply
// succeeded and its outputs were read.
func writeInstalled(ctx context.Context, typed kubernetes.Interface, rec InstallRecord, now func() time.Time) error {
	rec.LastInstalled = nil
	rec.Schema, rec.Phase, rec.UpdatedAt = installRecordSchema, installPhaseInstalled, now().UTC()
	if err := rec.validate(rec.ClusterUID); err != nil {
		// Refusing to write a record the reader would refuse keeps the two from
		// disagreeing about what "installed" means.
		return fmt.Errorf("refusing to record an install the next bootstrap could not use: %w", err)
	}
	return putInstallRecord(ctx, typed, rec)
}

// ErrNotInstalled is returned when a cluster has no usable install record.
var ErrNotInstalled = errors.New("the cluster prerequisites are not installed")

// ErrInstallRecordSchema is a record written by a dcctl that reads a different schema.
var ErrInstallRecordSchema = errors.New("the install record is from a different dcctl")

// readInstallRecord returns this cluster's install record, or an error saying exactly
// why there is not a usable one.
//
// 🔴 EVERY FAILURE IS A REFUSAL, AND NONE IS AN EMPTY RECORD. A zero-valued record reads
// as "no HA, no monitoring, no backups", and an instance built to that describes a
// cluster nobody installed — archiving off, alerts unrendered — on a run that reports
// success.
func readInstallRecord(ctx context.Context, typed kubernetes.Interface, liveClusterUID string) (*InstallRecord, error) {
	cm, err := getInstallRecordMap(ctx, typed)
	if err != nil {
		return nil, err
	}
	if cm == nil {
		return nil, fmt.Errorf("%w: there is no install record (ConfigMap %s/%s)",
			ErrNotInstalled, infraNamespace, installRecordName)
	}
	if cm.GetAnnotations()[annotationManagedBy] != managedByDcctl {
		return nil, fmt.Errorf("ConfigMap %s/%s was not written by dcctl, so it cannot be "+
			"trusted to describe what is installed on this cluster", infraNamespace, installRecordName)
	}
	raw, ok := cm.Data[installRecordKey]
	if !ok {
		return nil, fmt.Errorf("%w: the install record has no %q entry", ErrNotInstalled, installRecordKey)
	}
	var rec InstallRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return nil, fmt.Errorf("the install record cannot be read: %w", err)
	}
	if err := rec.validate(liveClusterUID); err != nil {
		return nil, err
	}
	return &rec, nil
}

// validate is the one definition of a usable record, shared by the writer and the
// reader.
func (r InstallRecord) validate(liveClusterUID string) error {
	switch {
	case r.Schema > installRecordSchema:
		// Newer than this dcctl knows. Guessing at the fields would read a record whose
		// meaning changed as if it had not.
		return fmt.Errorf("%w: the install record is schema %d and this dcctl reads schema %d; "+
			"use the dcctl that installed this cluster", ErrInstallRecordSchema, r.Schema, installRecordSchema)
	case r.Schema != installRecordSchema:
		return fmt.Errorf("%w: the install record is schema %d, written by an older dcctl, and this dcctl "+
			"reads schema %d. Re-run `dcctl install` with this dcctl to bring the record up to date",
			ErrInstallRecordSchema, r.Schema, installRecordSchema)
	case r.Phase == installPhaseApplying:
		return fmt.Errorf("%w: an install of this cluster started and did not finish, so the "+
			"prerequisites may be half-applied. Re-run the install", ErrNotInstalled)
	case r.Phase != installPhaseInstalled:
		return fmt.Errorf("%w: the install record's phase is %q", ErrNotInstalled, r.Phase)
	case liveClusterUID == "":
		return fmt.Errorf("cannot check the install record: this cluster's identity is not known")
	case r.ClusterUID != liveClusterUID:
		// A record carried in from elsewhere — a restored etcd snapshot, a copied
		// namespace — describes prerequisites this cluster may not have.
		return fmt.Errorf("the install record belongs to cluster %s, not this one (%s); it was "+
			"carried here from elsewhere and does not describe what is installed",
			r.ClusterUID, liveClusterUID)
	}

	// What the settings promise, the outputs must deliver. Each missing value is one an
	// instance would silently build without.
	// The relational store is not optional, so neither is knowing where it is: without
	// it no instance can be given a login, and none can be destroyed cleanly.
	if d := r.Outputs.Rdb; d.Namespace == "" || d.ClusterName == "" || d.ProvisionerSecret == "" || d.MaxConnections <= 0 {
		return fmt.Errorf("the install record does not say where the relational store is, which "+
			"Secret holds its provisioner, or what connection budget it has (%+v); no instance could "+
			"be given a database login", d)
	}
	a := r.Outputs.Archive
	if r.Settings.DatabaseBackups && (a.EndpointURL == "" || a.CredentialsSecret == "" ||
		a.AccessKeyIDKey == "" || a.SecretAccessKey == "" || a.BucketTsdb == "") {
		return fmt.Errorf("the install record says backups are on but its archive contract is "+
			"incomplete (%+v); an instance built from it would archive nowhere", a)
	}
	// Snapshots are base backups, so they exist only with backups; and the class the
	// apply handed the relational store is the one the record promises every instance.
	if r.Settings.BackupSnapshotClass != "" && !r.Settings.DatabaseBackups {
		return fmt.Errorf("the install record asks for volume-snapshot base backups (class %q) with "+
			"backups off; there is nothing to take them of", r.Settings.BackupSnapshotClass)
	}
	if r.Settings.BackupSnapshotClass != r.Outputs.BackupSnapshotClass {
		return fmt.Errorf("the install record asks for volume-snapshot base backups with class %q but "+
			"the cluster apply reports %q; an instance built from it would back up differently from "+
			"the relational store", r.Settings.BackupSnapshotClass, r.Outputs.BackupSnapshotClass)
	}
	// The placement is canonical or it is not one dcctl wrote, and the apply delivered
	// what was asked: every instance's event store is placed by these settings.
	if p := r.Settings.DatabasePlacement; !p.IsZero() {
		canon, err := ParseDatabasePlacement(splitPlacementList(p.NodeSelector), splitPlacementList(p.Tolerations))
		if err != nil || canon != p {
			return fmt.Errorf("the install record's database placement cannot be read (%+v); an instance "+
				"built from it would place its event store by a guess", p)
		}
	}
	if r.Settings.DatabasePlacement != r.Outputs.DatabasePlacement {
		return fmt.Errorf("the install record asks for the databases on %s but the cluster apply reports %s; "+
			"an instance built from it would place its event store differently from the relational store",
			r.Settings.DatabasePlacement.describe(), r.Outputs.DatabasePlacement.describe())
	}
	if r.Settings.CNPG && r.Outputs.CNPGNamespace == "" {
		return fmt.Errorf("the install record says the database operator is installed but does " +
			"not say where; an instance built from it would render no operator monitoring")
	}
	if r.Settings.Monitoring && (r.Outputs.GrafanaService == "" || r.Outputs.GrafanaNamespace == "") {
		return fmt.Errorf("the install record says monitoring is installed but does not name " +
			"its dashboard service")
	}
	return nil
}

func getInstallRecordMap(ctx context.Context, typed kubernetes.Interface) (*corev1.ConfigMap, error) {
	cm, err := typed.CoreV1().ConfigMaps(infraNamespace).Get(ctx, installRecordName, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		return nil, nil
	case err != nil:
		// "Could not tell" is never "not installed": that answer sends an operator to
		// re-install a cluster that may be serving instances.
		return nil, fmt.Errorf("reading the install record %s/%s: %w", infraNamespace, installRecordName, err)
	}
	return cm, nil
}

func putInstallRecord(ctx context.Context, typed kubernetes.Interface, rec InstallRecord) error {
	body, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	api := typed.CoreV1().ConfigMaps(infraNamespace)
	existing, err := getInstallRecordMap(ctx, typed)
	if err != nil {
		return err
	}
	if existing == nil {
		_, err := api.Create(ctx, &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name: installRecordName, Namespace: infraNamespace,
				Annotations: map[string]string{annotationManagedBy: managedByDcctl},
			},
			Data: map[string]string{installRecordKey: string(body)},
		}, metav1.CreateOptions{})
		if err != nil {
			return fmt.Errorf("writing the install record: %w", err)
		}
		return nil
	}
	if existing.GetAnnotations()[annotationManagedBy] != managedByDcctl {
		return fmt.Errorf("refusing to overwrite ConfigMap %s/%s: dcctl did not write it",
			infraNamespace, installRecordName)
	}
	updated := existing.DeepCopy()
	updated.Data = map[string]string{installRecordKey: string(body)}
	if _, err := api.Update(ctx, updated, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("writing the install record: %w", err)
	}
	return nil
}
