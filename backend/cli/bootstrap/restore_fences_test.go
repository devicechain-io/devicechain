// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dcctl/internal/installflow"
	appsv1 "k8s.io/api/apps/v1"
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
	clients, sql, connections := restoreFenceClients, readRestoreFenceSQL, readRestoreBrokerConnections
	t.Cleanup(func() {
		restoreFenceClients, readRestoreFenceSQL, readRestoreBrokerConnections = clients, sql, connections
	})
	for _, tc := range []struct {
		name, registry, events, want         string
		flagless, fresh, unavailable, shared bool
		busy                                 string
	}{
		{name: "live", registry: active, events: "[]"},
		{name: "deleted", registry: complete, events: standing},
		{name: "unfinished", registry: open, events: standing},
		{name: "event store ahead", registry: active, events: standing, want: "standing event-store deletion fence"},
		{name: "registry ahead", registry: complete, events: "[]", want: "has no matching event-store fence"},
		{name: "live plus completed", registry: active[:len(active)-1] + "," + complete[1:], events: standing, want: "standing event-store deletion fence"},
		{name: "unavailable primary", unavailable: true, want: "waiting for a promoted primary"},
		{name: "flagless retry", flagless: true, registry: active, events: standing, want: "standing event-store deletion fence"},
		{name: "unreadable evidence", registry: "[]", events: "null", want: "unreadable tenant deletion evidence"},
		{name: "active writer", busy: "active", want: "primary state"},
		{name: "active broker client", busy: "broker", want: "has client connections"},
		{name: "two standing fences for one token", registry: `[{"token":"site","epoch":"6","state":"complete"},{"token":"site","epoch":"7","state":"complete"}]`,
			events: `[{"token":"site","epoch":"6","state":"standing"},{"token":"site","epoch":"7","state":"standing"}]`, want: "standing event-store deletion fence"},
		{name: "broker count missing", busy: "blank", want: "has client connections"},
		{name: "fresh", fresh: true},
		{name: "new instance on a registry an earlier restore left", shared: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const instance = "restore-test"
			ns := InstanceNamespace(instance)
			decl := &unstructured.Unstructured{Object: map[string]any{"apiVersion": instanceGVR.GroupVersion().String(), "kind": "Instance",
				"metadata": map[string]any{"name": instance}, "spec": map[string]any{"restored": !tc.fresh && !tc.shared}}}
			cluster := func(ns, name string) *unstructured.Unstructured {
				spec := map[string]any{}
				if tc.shared && name == RdbClusterName {
					spec["plugins"] = []any{map[string]any{"name": barmanPluginName, "isWALArchiver": true,
						"parameters": map[string]any{"serverName": "shared-restored-20261201T000000Z"}}}
				}
				return &unstructured.Unstructured{Object: map[string]any{"apiVersion": clusterGVR.GroupVersion().String(), "kind": "Cluster",
					"metadata": map[string]any{"namespace": ns, "name": name}, "spec": spec}}
			}
			dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
				{Group: "apps", Version: "v1", Resource: "deployments"}: "DeploymentList",
				{Group: "batch", Version: "v1", Resource: "cronjobs"}:   "CronJobList",
			}, decl, cluster("infra", RdbClusterName), cluster(ns, TsdbClusterName))
			one, controller := int32(1), true
			broker := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: natsStatefulSetName, Namespace: ns, UID: "broker"}, Spec: appsv1.StatefulSetSpec{Replicas: &one}}
			pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "broker-0", Namespace: ns, OwnerReferences: []metav1.OwnerReference{{Kind: "StatefulSet", UID: broker.UID, Controller: &controller}}}}
			restoreFenceClients = func(string) (dynamic.Interface, kubernetes.Interface, error) {
				if tc.shared {
					return dyn, kubefake.NewSimpleClientset(), nil // no broker yet
				}
				return dyn, kubefake.NewSimpleClientset(broker, pod), nil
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
			readRestoreFenceSQL = func(_ checkpointDatabases, _ context.Context, cl *unstructured.Unstructured, db string, stmts ...string) (string, error) {
				if tc.fresh {
					t.Fatal("fresh bootstrap read PostgreSQL restore evidence")
				}
				switch stmts[0] {
				case restoreRegistrySQL:
					return tc.registry, nil
				case restoreEventsSQL:
					return tc.events, nil
				case restoreEventSchemaSQL:
					return "f", nil
				case "SELECT NOT pg_is_in_recovery()":
					if tc.unavailable && cl.GetName() == TsdbClusterName {
						return "f", nil
					}
					return "t", nil
				}
				if tc.busy == "active" {
					return tc.busy, nil
				}
				return "ready", nil
			}
			st := &State{Instance: instance, Install: &InstallRecord{Phase: installPhaseInstalled, Outputs: InstallOutputs{Rdb: ClusterRdb{Namespace: "infra", ClusterName: RdbClusterName}}}}
			if !tc.flagless && !tc.fresh && !tc.shared {
				st.Restore.TsdbFrom = "archive"
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			starts := 0
			p := Pipeline{Steps: []Step{{ID: installflow.StepBootstrapHelm, Run: func(context.Context, *State) error { starts++; return nil }}}}
			err := p.Run(ctx, st)
			if tc.want == "" && (err != nil || starts != 1) || tc.want != "" && (starts != 0 || err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "rerun dcctl bootstrap")) {
				t.Fatalf("Helm starts=%d, error=%v, want %q", starts, err, tc.want)
			}
		})
	}
}
