// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dcctl/internal/installflow"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/release"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes"
	kubefake "k8s.io/client-go/kubernetes/fake"
)

func TestRestoreFenceInterlock(t *testing.T) {
	const active = `[{"token":"site","state":"tenant/active"}]`
	const complete = `[{"token":"site","epoch":"7","state":"complete"}]`
	const standing = `[{"token":"site","epoch":"7","state":"standing"}]`
	const open = `[{"token":"site","epoch":"7","state":"tenant/purging"},{"token":"site","epoch":"7","state":"open"}]`
	clients, sql, connections, helmConfig := restoreFenceClients, readRestoreFenceSQL, readRestoreBrokerConnections, helmActionConfigFor
	t.Cleanup(func() {
		restoreFenceClients, readRestoreFenceSQL, readRestoreBrokerConnections, helmActionConfigFor = clients, sql, connections, helmConfig
	})
	for _, tc := range []struct {
		name, registry, events, want          string
		flagless, fresh, unavailable, shared  bool
		busy, profile, job                    string
		noEventSchema, noUsersSchema, partial bool
		noDecl, plain, stop                   bool
		release, writer, helmBroken           bool
		holdFails                             bool
	}{
		{name: "Parquet hold failed", registry: active, events: "[]", holdFails: true, want: "hold failed"},
		{name: "Parquet retry without flags", flagless: true, registry: active, events: "[]"},
		{name: "Parquet registry only", partial: true, registry: active, events: "[]"},
		{name: "live", registry: active, events: "[]"},
		{name: "deleted", registry: complete, events: standing},
		{name: "unfinished", registry: open, events: standing},
		{name: "event store ahead", registry: active, events: standing, want: "standing event-store deletion fence"},
		{name: "registry ahead", registry: complete, events: "[]", want: "has no matching event-store fence"},
		{name: "live plus completed", registry: active[:len(active)-1] + "," + complete[1:], events: standing, want: "standing event-store deletion fence"},
		{name: "unavailable primary", unavailable: true, want: "waiting for a promoted primary"},
		{name: "flagless retry", flagless: true, registry: active, events: standing, want: "standing event-store deletion fence"},
		{name: "unreadable evidence", registry: "[]", events: "null", want: "unreadable tenant deletion evidence"},
		{name: "active writer", busy: "active", want: "primary state", stop: true},
		{name: "active broker client", busy: "broker", want: "has client connections", stop: true},
		{name: "two standing fences for one token", registry: `[{"token":"site","epoch":"6","state":"complete"},{"token":"site","epoch":"7","state":"complete"}]`,
			events: `[{"token":"site","epoch":"6","state":"standing"},{"token":"site","epoch":"7","state":"standing"}]`, want: "standing event-store deletion fence"},
		{name: "broker count missing", busy: "blank", want: "has client connections", stop: true},
		{name: "fresh", fresh: true},
		{name: "new instance on a registry an earlier restore left", shared: true},
		{name: "profile without event-management", profile: "ingest-only", noEventSchema: true},
		{name: "event-management profile whose restored store has no schema", noEventSchema: true, registry: active, want: "primary state"},
		{name: "first bootstrap died before user-management migrated", partial: true, noUsersSchema: true},
		{name: "replica join job of the event-store cluster", job: "cluster", registry: active, events: "[]"},
		{name: "job of anything else", job: "other", registry: active, events: "[]", want: "may still write", stop: true},
		{name: "lifted fence the journal never saw", registry: active, events: `[{"token":"site","epoch":"7","state":"lifted"}]`, want: "no deletion journal row"},
		{name: "lifted fence with its journal row", registry: complete, events: `[{"token":"site","epoch":"7","state":"lifted"}]`},
		{name: "lifted fence and an empty registry", registry: "[]", events: `[{"token":"site","epoch":"7","state":"lifted"}]`},
		{name: "no declaration", noDecl: true, plain: true, want: "instance declaration is missing"},
		{name: "retry after a Helm step that failed, services running", release: true, writer: true, registry: active, events: standing},
		{name: "running writer and no release", writer: true, registry: active, events: "[]", want: "may still write", stop: true},
		{name: "unreadable release", helmBroken: true, plain: true, registry: active, events: "[]", want: "reading the instance's Helm release"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const instance = "restore-test"
			ns := InstanceNamespace(instance)
			decl := &unstructured.Unstructured{Object: map[string]any{"apiVersion": instanceGVR.GroupVersion().String(), "kind": "Instance",
				"metadata": map[string]any{"name": instance}, "spec": map[string]any{"restored": !tc.fresh && !tc.shared && !tc.partial, "profile": tc.profile}}}
			cluster := func(ns, name string) *unstructured.Unstructured {
				spec := map[string]any{}
				if (tc.shared || tc.partial) && name == RdbClusterName {
					spec["plugins"] = []any{map[string]any{"name": barmanPluginName, "isWALArchiver": true,
						"parameters": map[string]any{"serverName": "shared-restored-20261201T000000Z"}}}
				}
				return &unstructured.Unstructured{Object: map[string]any{"apiVersion": clusterGVR.GroupVersion().String(), "kind": "Cluster",
					"metadata": map[string]any{"namespace": ns, "name": name, "uid": name + "-uid"}, "spec": spec}}
			}
			objects := []runtime.Object{decl, cluster("infra", RdbClusterName), cluster(ns, TsdbClusterName)}
			if tc.noDecl {
				objects = objects[1:]
			}
			dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
				{Group: "apps", Version: "v1", Resource: "deployments"}: "DeploymentList",
				{Group: "batch", Version: "v1", Resource: "cronjobs"}:   "CronJobList",
			}, objects...)
			one, controller := int32(1), true
			broker := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: natsStatefulSetName, Namespace: ns, UID: "broker"}, Spec: appsv1.StatefulSetSpec{Replicas: &one}}
			pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "broker-0", Namespace: ns, OwnerReferences: []metav1.OwnerReference{{Kind: "StatefulSet", UID: broker.UID, Controller: &controller}}}}
			restoreFenceClients = func(string) (dynamic.Interface, kubernetes.Interface, error) {
				if tc.shared {
					return dyn, kubefake.NewSimpleClientset(), nil // no broker yet
				}
				objs := []runtime.Object{broker, pod}
				if tc.writer {
					objs = append(objs, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "ingest-1-abc", Namespace: ns,
						OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "ingest-1", UID: "ingest-uid", Controller: &controller}}}})
				}
				if tc.job != "" {
					owner := metav1.OwnerReference{Kind: "Cluster", Name: TsdbClusterName, UID: TsdbClusterName + "-uid", Controller: &controller}
					if tc.job == "other" {
						owner = metav1.OwnerReference{Kind: "CronJob", Name: "sweeper", UID: "sweeper-uid", Controller: &controller}
					}
					objs = append(objs,
						&batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "join-1", Namespace: ns, OwnerReferences: []metav1.OwnerReference{owner}}},
						&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "join-1-abc", Namespace: ns, OwnerReferences: []metav1.OwnerReference{{Kind: "Job", Name: "join-1", UID: "join-1-uid", Controller: &controller}}}})
				}
				return dyn, kubefake.NewSimpleClientset(objs...), nil
			}
			helmActionConfigFor = func(string) (*action.Configuration, error) {
				if tc.helmBroken {
					return nil, errors.New("cluster unreachable")
				}
				cfg := fleetTestConfig()
				if tc.release {
					require.NoError(t, cfg.Releases.Create(&release.Release{Name: helmReleaseNameFor(instance), Version: 1,
						Info: &release.Info{Status: release.StatusFailed}}))
				}
				return cfg, nil
			}
			readRestoreBrokerConnections = func(context.Context, kubernetes.Interface, string, string) ([]byte, error) {
				if tc.busy == "blank" {
					return []byte(`{}`), nil
				}
				if tc.busy == "broker" {
					return []byte(`{"total":1}`), nil
				}
				return []byte(`{"total":0}`), nil
			}
			holds := 0
			readRestoreFenceSQL = func(_ checkpointDatabases, _ context.Context, cl *unstructured.Unstructured, db string, stmts ...string) (string, error) {
				if tc.fresh {
					t.Fatal("fresh bootstrap read PostgreSQL restore evidence")
				}
				if strings.Contains(stmts[0], "RESTORE_HOLD") {
					require.Equal(t, TsdbClusterName, cl.GetName())
					require.Equal(t, instance, db)
					holds++
					if tc.holdFails {
						return "", errors.New("hold failed")
					}
					return "", nil
				}
				switch stmts[0] {
				case restoreRegistrySQL:
					return tc.registry, nil
				case restoreEventsSQL:
					return tc.events, nil
				case restoreEventSchemaSQL:
					if tc.noEventSchema || tc.shared {
						return "f", nil
					}
					return "t", nil
				case restoreRegistrySchemaSQL:
					if tc.noUsersSchema {
						return "f", nil
					}
					return "t", nil
				case "SELECT NOT pg_is_in_recovery()":
					if tc.unavailable && cl.GetName() == TsdbClusterName {
						return "f", nil
					}
					return "t", nil
				}
				if tc.busy == "active" {
					return tc.busy, nil
				}
				if tc.noEventSchema && cl.GetName() == TsdbClusterName || tc.noUsersSchema && cl.GetName() == RdbClusterName {
					return "empty", nil
				}
				return "ready", nil
			}
			st := &State{Instance: instance, Install: &InstallRecord{Phase: installPhaseInstalled, Outputs: InstallOutputs{Rdb: ClusterRdb{Namespace: "infra", ClusterName: RdbClusterName}}}}
			if !tc.flagless && !tc.fresh && !tc.shared && !tc.partial {
				st.Restore.TsdbFrom = "archive"
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			starts := 0
			p := Pipeline{Steps: []Step{{ID: installflow.StepBootstrapHelm, Run: func(context.Context, *State) error {
				if tc.fresh || tc.shared || tc.release || tc.noEventSchema || tc.noUsersSchema {
					require.Zero(t, holds)
				} else {
					require.Equal(t, 1, holds, "Parquet hold must commit before Helm")
				}
				starts++
				return nil
			}}}}
			err := p.Run(ctx, st)
			if tc.want == "" && (err != nil || starts != 1) || tc.want != "" && (starts != 0 || err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("Helm starts=%d, error=%v, want %q", starts, err, tc.want)
			}
			if tc.want != "" {
				// Say what works (rerunning bootstrap does not), but only for a held restore.
				msg := err.Error()
				held := strings.Contains(msg, "restore held before Helm")
				rebuild := strings.Contains(msg, "never restored again") && strings.Contains(msg, "--restore-tsdb-from")
				stop := strings.Contains(msg, "Stop it") && strings.Contains(msg, "then rerun dcctl bootstrap")
				if held == tc.plain || tc.stop && (!stop || rebuild) || !tc.stop && !tc.plain && (stop || !rebuild) {
					t.Fatalf("held=%v rebuild=%v stop=%v, want plain=%v stop=%v: %v", held, rebuild, stop, tc.plain, tc.stop, err)
				}
			}
		})
	}
}
