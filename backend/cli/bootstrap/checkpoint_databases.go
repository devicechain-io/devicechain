// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dcctl/backup"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

const sourceCheckpointHold = "dc-stream-checkpoint-hold"

type checkpointDatabases struct {
	kubeContext, instance string
	dyn                   dynamic.Interface
	typed                 kubernetes.Interface
	record                *CompletedInstall
}

func openCheckpointDatabases(ctx context.Context, kubeContext, instance string) (checkpointDatabases, error) {
	d := checkpointDatabases{kubeContext: kubeContext, instance: instance}
	dyn, _, typed, err := kubeClients(kubeContext)
	if err != nil {
		return d, err
	}
	d.dyn, d.typed = dyn, typed
	uid, err := ClusterUID(ctx, typed)
	if err != nil {
		return d, err
	}
	record, err := readInstallRecord(ctx, typed, uid)
	if err != nil {
		return d, err
	}
	d.record = record.lastCompleted()
	if d.record == nil {
		return d, fmt.Errorf("completed cluster install record required for checkpoint evidence")
	}
	return d, nil
}

func (d checkpointDatabases) both(ctx context.Context,
	read func(context.Context, *unstructured.Unstructured) (backup.DatabasePoint, error),
) (backup.RecoveryPoints, error) {
	var points backup.RecoveryPoints
	for _, store := range []struct {
		name, namespace string
		point           *backup.DatabasePoint
	}{
		{d.record.Outputs.Rdb.ClusterName, d.record.Outputs.Rdb.Namespace, &points.Relational},
		{TsdbClusterName, InstanceNamespace(d.instance), &points.EventStore},
	} {
		cluster, err := d.dyn.Resource(clusterGVR).Namespace(store.namespace).Get(ctx, store.name, metav1.GetOptions{})
		if err == nil {
			*store.point, err = read(ctx, cluster)
		}
		if err != nil {
			return backup.RecoveryPoints{}, fmt.Errorf("%s: %w", store.name, err)
		}
	}
	return points, nil
}

func (d checkpointDatabases) primarySQL(ctx context.Context, cluster *unstructured.Unstructured, database string, statements ...string) (string, error) {
	run, err := d.primaryPSQL(cluster, database)
	if err != nil {
		return "", err
	}
	return run(ctx, statements...)
}

type checkpointPSQL func(context.Context, ...string) (string, error)

func (d checkpointDatabases) primaryPSQL(cluster *unstructured.Unstructured, database string) (checkpointPSQL, error) {
	primary, _, _ := unstructured.NestedString(cluster.Object, "status", "currentPrimary")
	target, _, _ := unstructured.NestedString(cluster.Object, "status", "targetPrimary")
	if primary == "" || primary != target {
		return nil, fmt.Errorf("database primary is unsettled")
	}
	rest, err := RestConfig(d.kubeContext)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, statements ...string) (string, error) {
		args := []string{"psql", "-XAtq", "-v", "ON_ERROR_STOP=1", "-U", "postgres", "-d", database}
		for _, sql := range statements {
			args = append(args, "-c", sql)
		}
		stdout, stderr, err := execInPod(ctx, rest, d.typed, cluster.GetNamespace(), primary, "postgres", args, nil)
		if err != nil {
			return "", fmt.Errorf("checkpoint SQL: %w: %s", err, strings.TrimSpace(stderr))
		}
		return strings.TrimSpace(stdout), nil
	}, nil
}

func (d checkpointDatabases) archive(ctx context.Context, namespace, store, server string) (backup.DatabasePoint, checkpointArchive, error) {
	var point backup.DatabasePoint
	var archive checkpointArchive
	if strings.Trim(server, ".") == "" || strings.ContainsAny(server, "/\\") {
		return point, archive, fmt.Errorf("invalid Barman server name")
	}
	location, err := readObjectStore(ctx, d.dyn, namespace, store)
	if err != nil {
		return point, archive, err
	}
	endpoint, err := url.Parse(location.Endpoint)
	if err != nil || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" ||
		(endpoint.Scheme != "http" && endpoint.Scheme != "https") || endpoint.Hostname() == "" {
		return point, archive, fmt.Errorf("checkpoint requires a credential-free HTTP(S) backup endpoint")
	}
	settings := d.record.Settings
	contract := d.record.Outputs.Archive
	if !settings.BackupsExternal || location.Endpoint != contract.EndpointURL {
		return point, archive, fmt.Errorf("backup destination is outside the installed off-cluster archive contract")
	}
	obj, err := d.dyn.Resource(objectStoreGVR).Namespace(namespace).Get(ctx, store, metav1.GetOptions{})
	if err != nil {
		return point, archive, err
	}
	credentials := make([]string, 0, 2)
	for _, key := range []string{"accessKeyId", "secretAccessKey"} {
		name, _, _ := unstructured.NestedString(obj.Object, "spec", "configuration", "s3Credentials", key, "name")
		field, _, _ := unstructured.NestedString(obj.Object, "spec", "configuration", "s3Credentials", key, "key")
		if name == "" || field == "" {
			return point, archive, fmt.Errorf("missing Barman credential reference")
		}
		secret, err := d.typed.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return point, archive, err
		}
		value := string(secret.Data[field])
		if value == "" {
			return point, archive, fmt.Errorf("missing Barman credential %q", key)
		}
		credentials = append(credentials, value)
	}
	point = backup.DatabasePoint{Archive: server, Destination: "s3://" + location.Bucket + "/", Endpoint: location.Endpoint}
	archive = checkpointArchive{store: newS3ArchiveStore(location.Endpoint, credentials[0], credentials[1]),
		bucket: location.Bucket, server: server}
	return point, archive, nil
}

// Each psql invocation starts with exactly one mutation. Keep its coordinate
// reads in the same session and re-confirm before sending the next mutation.
func writeCheckpointSQL(ctx context.Context, w *Writers, run checkpointPSQL, id string) (string, error) {
	var output []string
	for _, op := range []struct {
		step string
		sql  []string
	}{
		{"creating the restore point", []string{
			"SELECT pg_create_restore_point('dc_stream_" + id + "')",
			"SELECT to_char(clock_timestamp() AT TIME ZONE 'UTC', 'YYYY-MM-DD\"T\"HH24:MI:SS.US\"Z\"')",
		}},
		// A WAL-logged commit strictly past the cut for targetTime recovery.
		{"committing the checkpoint marker", []string{
			"BEGIN; CREATE TEMP TABLE dc_stream_checkpoint_marker () ON COMMIT DROP; COMMIT;",
			"SELECT pg_walfile_name(pg_current_wal_insert_lsn()), pg_size_bytes(current_setting('wal_segment_size'))",
		}},
		{"switching WAL", []string{"SELECT pg_switch_wal()"}},
	} {
		var raw string
		err := w.Attempt(ctx, op.step, 0, func(ctx context.Context) error {
			var err error
			raw, err = run(ctx, op.sql...)
			return err
		})
		if err != nil {
			return "", err
		}
		output = append(output, raw)
	}
	return strings.Join(output, "\n"), nil
}

func (d checkpointDatabases) recordPoint(ctx context.Context, w *Writers, cluster *unstructured.Unstructured, id string) (backup.DatabasePoint, error) {
	live, err := clusterArchivePath(ctx, d.dyn, cluster.GetNamespace(), cluster.GetName())
	if err != nil {
		return backup.DatabasePoint{}, err
	}
	server := live.Path
	if server == "" {
		server = cluster.GetName()
	}
	point, archive, err := d.archive(ctx, cluster.GetNamespace(), live.ObjectStore, server)
	if err != nil {
		return point, err
	}
	run, err := d.primaryPSQL(cluster, "postgres")
	if err != nil {
		return point, err
	}
	raw, err := writeCheckpointSQL(ctx, w, run, id)
	if err != nil {
		return point, err
	}
	lines := strings.Split(raw, "\n")
	if len(lines) != 4 {
		return point, fmt.Errorf("invalid database checkpoint coordinates")
	}
	point.LSN = lines[0]
	point.At, err = time.Parse(time.RFC3339Nano, lines[1])
	if err != nil {
		return point, err
	}
	last, size, _ := strings.Cut(lines[2], "|")
	segmentBytes, err := strconv.ParseUint(size, 10, 64)
	if err != nil {
		return point, fmt.Errorf("invalid database WAL segment size")
	}
	walCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if err := archive.verifyWAL(walCtx, point.At, last, segmentBytes); err != nil {
		return point, err
	}
	point.WALThrough = last
	return point, nil
}

func (d checkpointDatabases) recoveredPoint(ctx context.Context, cluster *unstructured.Unstructured) (backup.DatabasePoint, checkpointArchive, error) {
	point, archive, err := d.recoverySource(ctx, cluster)
	if err != nil {
		return point, archive, err
	}
	health, _, _ := unstructured.NestedString(cluster.Object, "status", "phase")
	if health != healthyClusterPhase {
		return point, archive, fmt.Errorf("database recovery has not reached a healthy primary")
	}
	promoted, err := d.primarySQL(ctx, cluster, "postgres", "SELECT NOT pg_is_in_recovery()")
	if err != nil {
		return point, archive, err
	}
	if promoted != "t" {
		return point, archive, fmt.Errorf("database recovery has not reached promotion")
	}
	return point, archive, nil
}

func (d checkpointDatabases) recoverySource(ctx context.Context, cluster *unstructured.Unstructured) (backup.DatabasePoint, checkpointArchive, error) {
	var point backup.DatabasePoint
	var archive checkpointArchive
	source, _, _ := unstructured.NestedString(cluster.Object, "spec", "bootstrap", "recovery", "source")
	recovery, _, _ := unstructured.NestedStringMap(cluster.Object, "spec", "bootstrap", "recovery", "recoveryTarget")
	// The current CLI renders one targetTime only.
	if source == "" || len(recovery) != 1 || recovery["targetTime"] == "" {
		return point, archive, fmt.Errorf("recovered database has no explicit time cutoff")
	}
	at, err := time.Parse(time.RFC3339Nano, recovery["targetTime"])
	if err != nil {
		return point, archive, err
	}
	sources, _, _ := unstructured.NestedSlice(cluster.Object, "spec", "externalClusters")
	for _, entry := range sources {
		values, ok := entry.(map[string]any)
		if !ok || values["name"] != source {
			continue
		}
		plugin, _, _ := unstructured.NestedString(values, "plugin", "name")
		server, _, _ := unstructured.NestedString(values, "plugin", "parameters", "serverName")
		store, _, _ := unstructured.NestedString(values, "plugin", "parameters", "barmanObjectName")
		if plugin != barmanPluginName || server != source || store == "" {
			break
		}
		point, archive, err = d.archive(ctx, cluster.GetNamespace(), store, server)
		point.At = at
		return point, archive, err
	}
	return point, archive, fmt.Errorf("cannot resolve the recovered database's Barman source")
}

func ReadStreamRecoveryPoints(ctx context.Context, kubeContext, instance string) (backup.RecoveryPoints, error) {
	db, err := openCheckpointDatabases(ctx, kubeContext, instance)
	if err != nil {
		return backup.RecoveryPoints{}, err
	}
	return db.both(ctx, func(ctx context.Context, cl *unstructured.Unstructured) (backup.DatabasePoint, error) {
		point, _, err := db.recoveredPoint(ctx, cl)
		return point, err
	})
}

// BeginStreamCheckpoint verifies the operator's persistent maintenance hold.
// The hold record is tied to the live declaration and says admission, pulls,
// purge, placement and blob writers have been stopped before the cut.
// Recheck it under the same mutation claim after the export.
func BeginStreamCheckpoint(ctx context.Context, kubeContext, instance, uid string) (backup.CheckpointCut, func(context.Context) error, func(), error) {
	var cut backup.CheckpointCut
	db, err := openCheckpointDatabases(ctx, kubeContext, instance)
	if err != nil {
		return cut, nil, nil, err
	}
	claim, _, err := ClaimCluster(ctx, kubeContext, instance)
	if err != nil {
		return cut, nil, nil, err
	}
	done := func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		claim.Release(cleanup)
	}
	w, err := newWriters(ctx, claim)
	if err != nil {
		return cut, nil, done, err
	}
	ns := InstanceNamespace(instance)
	maps := db.typed.CoreV1().ConfigMaps(ns)
	hold, err := maps.Get(ctx, sourceCheckpointHold, metav1.GetOptions{})
	if err != nil {
		return cut, nil, done, fmt.Errorf("source maintenance hold is missing: %w", err)
	}
	verify := func(ctx context.Context) error {
		if err := claim.ConfirmHeld(ctx); err != nil {
			return err
		}
		live, err := maps.Get(ctx, sourceCheckpointHold, metav1.GetOptions{})
		if err != nil {
			return err
		}
		if uid == "" || live.UID != hold.UID || live.ResourceVersion != hold.ResourceVersion ||
			live.Data["instance"] != uid || live.Data["state"] != "quiesced" {
			return fmt.Errorf("source maintenance hold is unverified or changed")
		}
		workloads, err := db.typed.AppsV1().Deployments(ns).List(ctx, metav1.ListOptions{})
		if err != nil {
			return err
		}
		for _, workload := range workloads.Items {
			if deploymentCanWrite(workload) {
				return fmt.Errorf("source deployment %q is still active", workload.Name)
			}
		}
		return nil
	}
	if err := verify(ctx); err != nil {
		return cut, nil, done, err
	}
	var entropy [16]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		return cut, nil, done, err
	}
	cut.ID = fmt.Sprintf("%x", entropy[:])
	cut.At = time.Now().UTC()
	cut.Databases, err = db.both(ctx, func(ctx context.Context, cl *unstructured.Unstructured) (backup.DatabasePoint, error) {
		return db.recordPoint(ctx, w, cl, cut.ID)
	})
	return cut, verify, done, err
}

func deploymentCanWrite(workload appsv1.Deployment) bool {
	return workload.Spec.Replicas == nil || *workload.Spec.Replicas != 0 || workload.Status.Replicas != 0
}
