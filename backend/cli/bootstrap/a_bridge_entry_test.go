// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dcctl/operator"
	"github.com/devicechain-io/dcctl/releasemanifest"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/release"
	appsv1 "k8s.io/api/apps/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/dynamic"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes"
	kubefake "k8s.io/client-go/kubernetes/fake"
	typedcorev1 "k8s.io/client-go/kubernetes/typed/core/v1"
	k8stesting "k8s.io/client-go/testing"
)

const bridgeTestProfile = "default"

func bridgeTestCRD() *apiextensionsv1.CustomResourceDefinition {
	crd := betaStorageCRD()
	crd.ResourceVersion = "12"
	crd.Generation = 2
	crd.Spec.Versions[0].Storage, crd.Spec.Versions[1].Storage = true, false
	crd.Status.StoredVersions = []string{"v1"}
	return crd
}

func bridgeTestDynamic(t *testing.T, crd *apiextensionsv1.CustomResourceDefinition, objects ...runtime.Object) *dynamicfake.FakeDynamicClient {
	t.Helper()
	raw, err := runtime.DefaultUnstructuredConverter.ToUnstructured(crd)
	if err != nil {
		t.Fatal(err)
	}
	objects = append(objects, &unstructured.Unstructured{Object: raw})
	return dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		instanceGVR:  "InstanceList",
		operationGVR: "InstanceOperationList",
	}, objects...)
}

func bridgeTestInstance(t *testing.T, version string) *unstructured.Unstructured {
	t.Helper()
	inst := &dcv1beta1.Instance{
		TypeMeta:   metav1.TypeMeta{APIVersion: instanceGVR.GroupVersion().String(), Kind: "Instance"},
		ObjectMeta: metav1.ObjectMeta{Name: "i", UID: "live-instance", ResourceVersion: "13"},
		Spec:       dcv1beta1.InstanceSpec{Profile: bridgeTestProfile, ImageVersion: version, ImageRegistry: DefaultImageRegistry},
	}
	raw, err := runtime.DefaultUnstructuredConverter.ToUnstructured(inst)
	if err != nil {
		t.Fatal(err)
	}
	return &unstructured.Unstructured{Object: raw}
}

func bridgeTestReceipt(ns string) *corev1.ConfigMap {
	cm := storageSnapshotReceipt()
	cm.Namespace = ns
	cm.UID = "verified-snapshot"
	return cm
}

func bridgeTestTyped(ns string, extras ...runtime.Object) *kubefake.Clientset {
	typed := kubefake.NewClientset(append([]runtime.Object{
		bridgeTestReceipt(ns),
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: identityNamespace, UID: "live-cluster"}},
	}, extras...)...)
	allowExecutorReviews(typed, func(*authorizationv1.SelfSubjectAccessReview) bool { return true })
	return typed
}

func addBridgeTestCheckpoint(t *testing.T, typed kubernetes.Interface, ns string, crd *apiextensionsv1.CustomResourceDefinition) {
	t.Helper()
	binding, err := storageRewriteBinding(t.Context(), typed, ns, crd)
	if err != nil {
		t.Fatal(err)
	}
	binding["state"], binding["rewriteID"] = "complete", "rewrite-01"
	if _, err := typed.CoreV1().ConfigMaps(ns).Create(t.Context(), &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: instanceStorageCheckpoint},
		Data:       binding,
	}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
}

func bridgeTestPod(area, version, digest string) *corev1.Pod {
	pod := skipAreaPod(area, area, DefaultImageRegistry+"/"+area+":"+version, corev1.PodRunning)
	if area == "user-management" && isBridgeRelease(version) {
		pod.Spec.Containers[0].Env = []corev1.EnvVar{{Name: unscopedEnv, Value: "enforce"}}
	}
	pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
		Name: area, ImageID: "docker-pullable://" + DefaultImageRegistry + "/" + area + "@" + digest,
		State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
	}}
	return pod
}

func stampBridgeTestReleases(t *testing.T, areas []string, target string) {
	t.Helper()
	digest := func(char string) string { return "sha256:" + strings.Repeat(char, 64) }
	stamp := func(version, char string) string {
		manifest := releasemanifest.Manifest{
			Schema: releasemanifest.Schema, Release: version, Registry: DefaultImageRegistry,
			Artifacts: []releasemanifest.Artifact{{Name: "chart", Kind: releasemanifest.KindChart, Repository: "charts/devicechain", Digest: digest(char)}},
		}
		for _, area := range areas {
			manifest.Artifacts = append(manifest.Artifacts, releasemanifest.Artifact{
				Name: area, Kind: releasemanifest.KindImage, Repository: area, Digest: digest(char),
			})
		}
		value, err := releasemanifest.Encode(manifest)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	oldBridge, oldTarget, oldVersion := ApprovedBridgeRelease, DefaultReleaseManifest, DefaultImageVersion
	t.Cleanup(func() {
		ApprovedBridgeRelease, DefaultReleaseManifest, DefaultImageVersion = oldBridge, oldTarget, oldVersion
	})
	ApprovedBridgeRelease = "v1.18.1:" + stamp("v1.18.1", "a")
	DefaultReleaseManifest, DefaultImageVersion = stamp(target, "b"), target
}

func bridgeEntryFixture(t *testing.T, declared string, crd *apiextensionsv1.CustomResourceDefinition,
	extras ...runtime.Object,
) (*dynamicfake.FakeDynamicClient, *kubefake.Clientset, *State, string, []string) {
	t.Helper()
	ns, err := operator.Namespace()
	if err != nil {
		t.Fatal(err)
	}
	areas, err := functionalarea.ResolveProfileAreas(bridgeTestProfile, nil)
	if err != nil {
		t.Fatal(err)
	}
	stampBridgeTestReleases(t, areas, "v2.0.0")
	st := &State{Instance: "i", InstanceUID: "live-instance", Profile: bridgeTestProfile,
		ImageVersion: DefaultImageVersion, FromImageVersion: declared, ImageRegistry: DefaultImageRegistry}
	for _, area := range areas {
		extras = append(extras, bridgeTestPod(area, "v1.18.1", "sha256:"+strings.Repeat("a", 64)))
	}
	typed := bridgeTestTyped(ns, extras...)
	addBridgeTestCheckpoint(t, typed, ns, crd)
	cfg, _ := inMemoryHelm(t, &release.Release{
		Name: helmReleaseNameFor("i"), Namespace: helmReleaseNamespace, Version: 7,
		Info:   &release.Info{Status: release.StatusDeployed},
		Chart:  &chart.Chart{Metadata: &chart.Metadata{Name: helmChartName, AppVersion: "0.0.1", Version: "0.1.0"}},
		Config: map[string]any{"instance": map[string]any{"id": "i"}},
	})
	old := helmActionConfigFor
	t.Cleanup(func() { helmActionConfigFor = old })
	helmActionConfigFor = func(string) (*action.Configuration, error) { return cfg, nil }
	return bridgeTestDynamic(t, crd, bridgeTestInstance(t, declared)), typed, st, ns, areas
}

func assertV2EntryReadOnly(t *testing.T, actions []k8stesting.Action) {
	t.Helper()
	for _, a := range actions {
		if a.GetVerb() != "get" && a.GetVerb() != "list" {
			t.Errorf("refused entry performed %s on %s", a.GetVerb(), a.GetResource().Resource)
		}
	}
}

func TestV2UpgradeRefusesPlantedEvidenceBeforeMutation(t *testing.T) {
	for _, name := range []string{"old terminating pod", "forged declaration", "mixed storedVersions", "missing area",
		"unknown digest", "unapproved bridge manifest", "missing checkpoint", "unfinished checkpoint", "checkpoint for another CRD",
		"unrolled deployment", "surge beside an old replica", "observing OAuth replica", "v2 chart stamp without storage proof"} {
		for _, dryRun := range []bool{false, true} {
			t.Run(name+map[bool]string{true: "/rehearsal", false: "/apply"}[dryRun], func(t *testing.T) {
				crd := bridgeTestCRD()
				if name == "mixed storedVersions" {
					crd.Status.StoredVersions = []string{"v1beta1", "v1"}
				}
				declared := "v1.18.1"
				if name == "forged declaration" {
					declared = "v2.0.0"
				}
				dyn, typed, st, ns, areas := bridgeEntryFixture(t, declared, crd)
				want := "has not completed v1.18"
				pods := typed.CoreV1().Pods(InstanceNamespace(st.Instance))
				badDigest := "sha256:" + strings.Repeat("f", 64)
				switch name {
				case "old terminating pod":
					pod := bridgeTestPod(areas[0], "v1.17.3", badDigest)
					pod.Name = "old-terminating"
					pod.DeletionTimestamp = new(metav1.Now())
					if _, err := pods.Create(t.Context(), pod, metav1.CreateOptions{}); err != nil {
						t.Fatal(err)
					}
					want = "old-terminating"
				case "forged declaration", "unknown digest":
					pod := bridgeTestPod(areas[0], "v1.18.1", badDigest)
					if name == "forged declaration" {
						pod.Spec.Containers[0].Image = DefaultImageRegistry + "/" + areas[0] + ":v1.17.3"
					}
					pod.ResourceVersion = ""
					if _, err := pods.Update(t.Context(), pod, metav1.UpdateOptions{}); err != nil {
						t.Fatal(err)
					}
					want = "unknown or unapproved running image"
				case "mixed storedVersions":
					want = "storedVersions [v1]"
				case "missing area":
					if err := pods.Delete(t.Context(), areas[0], metav1.DeleteOptions{}); err != nil {
						t.Fatal(err)
					}
					want = "required ready Pods"
				case "unrolled deployment":
					// Every Pod is still the approved bridge and ready, but the template
					// changed and the controller has not acted on it yet.
					deploy := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
						Name: areas[0], Namespace: InstanceNamespace(st.Instance), Generation: 5,
						Labels: map[string]string{areaLabel: areas[0]},
					}, Status: appsv1.DeploymentStatus{ObservedGeneration: 4, UpdatedReplicas: 1}}
					if _, err := typed.AppsV1().Deployments(deploy.Namespace).Create(t.Context(), deploy, metav1.CreateOptions{}); err != nil {
						t.Fatal(err)
					}
					want = "has not finished rolling out"
				case "surge beside an old replica":
					// The controller has seen the template and made one updated Pod, but the
					// ready Pod is the previous ReplicaSet's: the update is not finished.
					deploy := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
						Name: areas[0], Namespace: InstanceNamespace(st.Instance), Generation: 3,
						Labels: map[string]string{areaLabel: areas[0]},
					}, Status: appsv1.DeploymentStatus{ObservedGeneration: 3, Replicas: 2, UpdatedReplicas: 1}}
					if _, err := typed.AppsV1().Deployments(deploy.Namespace).Create(t.Context(), deploy, metav1.CreateOptions{}); err != nil {
						t.Fatal(err)
					}
					want = "has not finished rolling out"
				case "observing OAuth replica":
					pod := bridgeTestPod("user-management", "v1.18.1", "sha256:"+strings.Repeat("a", 64))
					pod.Name = "user-management-observing"
					pod.Spec.Containers[0].Env[0].Value = "observe"
					_, err := pods.Create(t.Context(), pod, metav1.CreateOptions{})
					require.NoError(t, err)
					want = "Pod user-management-observing in area \"user-management\" must enforce the OAuth scope rule"
				case "v2 chart stamp without storage proof":
					// A deployed chart claiming v2 is no evidence of how the CRD stores its
					// objects: the storage proof is asked first.
					cfg, err := helmActionConfigFor("")
					if err != nil {
						t.Fatal(err)
					}
					rel, err := cfg.Releases.Deployed(helmReleaseNameFor(st.Instance))
					if err != nil {
						t.Fatal(err)
					}
					rel.Chart.Metadata.AppVersion, rel.Chart.Metadata.Version = "v2.0.0", "v2.0.0"
					if err := cfg.Releases.Update(rel); err != nil {
						t.Fatal(err)
					}
					if err := typed.CoreV1().ConfigMaps(ns).Delete(t.Context(), instanceStorageCheckpoint, metav1.DeleteOptions{}); err != nil {
						t.Fatal(err)
					}
					want = "reading the rewrite checkpoint"
				case "unapproved bridge manifest":
					ApprovedBridgeRelease = ""
					want = "no approved v1.18 bridge release manifest"
				case "missing checkpoint":
					if err := typed.CoreV1().ConfigMaps(ns).Delete(t.Context(), instanceStorageCheckpoint, metav1.DeleteOptions{}); err != nil {
						t.Fatal(err)
					}
					want = "reading the rewrite checkpoint"
				case "unfinished checkpoint", "checkpoint for another CRD":
					key, value := "state", "rewriting"
					if name == "checkpoint for another CRD" {
						key, value = "crdUID", "an-earlier-crd"
					}
					cms := typed.CoreV1().ConfigMaps(ns)
					cm, err := cms.Get(t.Context(), instanceStorageCheckpoint, metav1.GetOptions{})
					if err != nil {
						t.Fatal(err)
					}
					cm.Data[key] = value
					if _, err := cms.Update(t.Context(), cm, metav1.UpdateOptions{}); err != nil {
						t.Fatal(err)
					}
					want = "unfinished or belongs to another"
				}
				typed.ClearActions()
				runBridgeUpgradeToEntry(t, dyn, typed, st)
				err := Upgrade(t.Context(), localProvider{}, UpgradeOptions{
					Options:      Options{Instance: st.Instance, KubeContext: testKubeContext, DryRun: dryRun},
					DcctlVersion: "2.0.0", AllowSkippedMinor: true, AllowEnvelopeDowngrade: true, SkipInfrastructure: true,
				})
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Fatalf("upgrade = %v, want refusal containing %q", err, want)
				}
				assertV2EntryReadOnly(t, dyn.Actions())
				assertV2EntryReadOnly(t, typed.Actions())
			})
		}
	}
}

func runBridgeUpgradeToEntry(t *testing.T, dyn dynamic.Interface, typed kubernetes.Interface, st *State) {
	t.Helper()
	fakeHome(t)
	oldClients, oldHydrate := upgradeClients, upgradeHydrateState
	t.Cleanup(func() { upgradeClients, upgradeHydrateState = oldClients, oldHydrate })
	upgradeClients = func(string) (dynamic.Interface, kubernetes.Interface, error) { return dyn, typed, nil }
	upgradeHydrateState = func(_ context.Context, _ kubernetes.Interface, _ Provider, binding ClusterBinding, opts UpgradeOptions) (*State, error) {
		st.KubeContext, st.DryRun = binding.KubeContext, opts.DryRun
		return st, nil
	}
}

func stubWriterIsolation(t *testing.T) *error {
	t.Helper()
	old := checkBridgeIsolation
	t.Cleanup(func() { checkBridgeIsolation = old })
	var refusal error
	checkBridgeIsolation = func(context.Context, dynamic.Interface, *State) error { return refusal }
	return &refusal
}

func TestV2DrainsBridgeWritersBeforeHelm(t *testing.T) {
	rollingCrossing(t)
	const area = deviceWriterArea
	ns := InstanceNamespace("i")
	d := writerDeployment()
	*d.Spec.Replicas = 2
	d.Status.Replicas, d.Status.UpdatedReplicas, d.Status.ReadyReplicas, d.Status.AvailableReplicas = 2, 2, 2, 2
	second := bridgeTestPod(area, "v1.18.1", "sha256:"+strings.Repeat("a", 64))
	second.Name = "second"
	dyn, typed, st, operatorNS, _ := bridgeEntryFixture(t, "v1.18.1", bridgeTestCRD(), d, second)
	entry, err := precheckV2Upgrade(t.Context(), dyn, typed, operatorNS, st)
	require.NoError(t, err)
	require.NotNil(t, entry)
	_, err = typed.CoreV1().ConfigMaps(operatorNS).Create(t.Context(), entry, metav1.CreateOptions{})
	require.NoError(t, err)
	resizeCalls(t, nil)
	refusal := stubWriterIsolation(t)
	var raiseOnPatch error
	helm, patches := 0, 0
	apply := func() error { helm++; return nil }
	retry := func() {
		next, err := precheckV2Upgrade(t.Context(), dyn, typed, operatorNS, st)
		require.NoError(t, err)
		require.Nil(t, next)
	}
	pods := typed.CoreV1().Pods(ns)
	deployments := typed.AppsV1().Deployments(ns)
	typed.PrependReactor("patch", "deployments", func(a k8stesting.Action) (bool, runtime.Object, error) {
		patches++
		*refusal = raiseOnPatch
		var patch appsv1.Deployment
		require.NoError(t, json.Unmarshal(a.(k8stesting.PatchAction).GetPatch(), &patch))
		for _, name := range []string{area, second.Name} {
			pod := second.DeepCopy()
			pod.Name = name
			pod.Annotations = patch.Spec.Template.Annotations
			require.NotEmpty(t, pod.Annotations[restartedAt])
			require.NoError(t, typed.Tracker().Update(corev1.SchemeGroupVersion.WithResource("pods"), pod, ns))
		}
		return false, nil, nil
	})
	synctest.Test(t, func(t *testing.T) {
		// Both replacement pods exist. Only stale status holds Helm back.
		d.Status.ObservedGeneration--
		_, err := deployments.UpdateStatus(t.Context(), d, metav1.UpdateOptions{})
		require.NoError(t, err)
		start := time.Now()
		err = rolloutWithLoginResize(t.Context(), st, apply)
		require.ErrorContains(t, err, "replacement replicas")
		require.Equal(t, 15*time.Minute, time.Since(start))
		require.Zero(t, helm)
		require.Equal(t, 1, patches)

		// Now only the extra terminating pod holds Helm back. This run restarts again: a pod
		// of the last run's restart may have connected while the default was raised.
		current, err := deployments.Get(t.Context(), area, metav1.GetOptions{})
		require.NoError(t, err)
		current.Status.ObservedGeneration = current.Generation
		_, err = deployments.UpdateStatus(t.Context(), current, metav1.UpdateOptions{})
		require.NoError(t, err)
		old := second.DeepCopy()
		old.Name = "terminating"
		old.DeletionTimestamp = &metav1.Time{Time: time.Now()}
		old.Finalizers = []string{"test/draining"}
		// A copy that carries the area label but is not the Deployment's own: the refusal names its owner.
		old.OwnerReferences = []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "ReplicaSet", Name: "copy-7f9", Controller: new(true)}}
		require.NoError(t, typed.Tracker().Create(corev1.SchemeGroupVersion.WithResource("pods"), old, ns))
		retry()
		err = rolloutWithLoginResize(t.Context(), st, apply)
		require.ErrorContains(t, err, "waiting for old pod terminating (owned by ReplicaSet copy-7f9) to exit")
		require.Zero(t, helm)
		require.Equal(t, 2, patches)
		require.NoError(t, pods.Delete(t.Context(), old.Name, metav1.DeleteOptions{}))
		retry()
		require.NoError(t, rolloutWithLoginResize(t.Context(), st, apply))
		require.Equal(t, 1, helm)
		require.Equal(t, 3, patches)

		*refusal = errors.New("serializable")
		retry()
		require.ErrorIs(t, rolloutWithLoginResize(t.Context(), st, apply), *refusal)
		require.Equal(t, 1, helm)
		require.Equal(t, 3, patches)
		*refusal = nil
		retry()
		require.NoError(t, rolloutWithLoginResize(t.Context(), st, apply))
		require.Equal(t, 4, patches)
		require.Equal(t, 2, helm)

		// A default raised while the pods roll reached the sessions they opened.
		raised := errors.New("raised during the restart")
		raiseOnPatch = raised
		retry()
		require.ErrorIs(t, rolloutWithLoginResize(t.Context(), st, apply), raised)
		require.Equal(t, 5, patches)
		require.Equal(t, 2, helm)
	})
}

// DCCTL_TEST_POSTGRES_URL points to a disposable PostgreSQL 16 or 17.
// Only the Kubernetes port forward is replaced. Each check signs in anew
// as the non-superuser instance owner used for startup migrations.
func TestInstanceDatabaseBridgeWriterIsolation(t *testing.T) {
	admin, base := superuserConn(t)
	name := fmt.Sprintf("dciso%d", time.Now().UnixNano())
	member, group := name+"_member", name+"_group"
	ctx := t.Context()
	run := func(q string) {
		t.Helper()
		_, err := admin.Exec(ctx, q)
		require.NoError(t, err)
	}
	run("CREATE ROLE " + name + " LOGIN PASSWORD 'instance-pw'")
	t.Cleanup(func() {
		for _, q := range []string{"DROP DATABASE IF EXISTS " + name + " WITH (FORCE)", "DROP ROLE IF EXISTS " + member + ", " + group + ", " + name} {
			_, err := admin.Exec(context.Background(), q)
			require.NoError(t, err)
		}
	})
	run("CREATE ROLE " + member + " LOGIN NOINHERIT")
	run("CREATE ROLE " + group)
	run("GRANT " + group + " TO " + member)
	run("CREATE DATABASE " + name + " OWNER " + name)
	conn, err := connectAs(t, base, name, "instance-pw", name)
	require.NoError(t, err)
	defer conn.Close(context.Background())
	_, err = conn.Exec(ctx, `CREATE SCHEMA "device-management";
 CREATE TABLE "device-management".entity_attributes (id int);
 GRANT USAGE ON SCHEMA "device-management" TO `+group+`;
 GRANT UPDATE ON "device-management".entity_attributes TO `+group)
	require.NoError(t, err)
	old := bridgePrimary
	t.Cleanup(func() { bridgePrimary = old })
	bridgePrimary = func(ctx context.Context, _ string, _ dynamic.Interface, _ ClusterRdb, database, role, password string, fn func(*sql.DB) error) error {
		u := *base
		u.User = url.UserPassword(role, password)
		u.Path = "/" + database
		db, err := sql.Open("pgx", u.String())
		require.NoError(t, err)
		defer db.Close()
		return fn(db)
	}
	rec := aCompleteInstall()
	st := &State{Instance: name, Credentials: &credentialSet{RDBInstancePassword: "instance-pw"}}
	st.Install = &rec
	check := func() error { return checkBridgeIsolation(ctx, nil, st) }
	require.NoError(t, check())
	run("ALTER DATABASE " + name + " SET default_transaction_isolation='serializable'")
	require.ErrorContains(t, check(), "ALTER DATABASE "+name+" RESET default_transaction_isolation;")
	run("ALTER ROLE " + name + " SET default_transaction_isolation='read committed'")
	err = check()
	require.ErrorContains(t, err, `"serializable" for login "`+member+`"`)
	run("ALTER ROLE " + member + " SET default_transaction_isolation='repeatable read'")
	require.ErrorContains(t, check(), "ALTER ROLE "+member+" RESET default_transaction_isolation;")
	run("ALTER ROLE " + member + " IN DATABASE " + name + " SET default_transaction_isolation='read uncommitted'")
	require.ErrorContains(t, check(), "ALTER ROLE "+member+" IN DATABASE "+name+" RESET default_transaction_isolation;")
	for _, q := range []string{"ALTER DATABASE " + name, "ALTER ROLE " + name, "ALTER ROLE " + member, "ALTER ROLE " + member + " IN DATABASE " + name} {
		run(q + " RESET default_transaction_isolation")
	}
	require.NoError(t, check())

	// The member's own raised default counts only while it can reach the table. Each case
	// closes one path and must pass, then reopens it and must refuse again.
	run("ALTER ROLE " + member + " SET default_transaction_isolation='serializable'")
	require.Error(t, check())
	inDB := func(q string) {
		t.Helper()
		_, err := conn.Exec(ctx, q)
		require.NoError(t, err)
	}
	run("GRANT " + group + " TO " + member + " WITH INHERIT FALSE, SET FALSE")
	require.NoError(t, check())
	run("GRANT " + group + " TO " + member + " WITH INHERIT TRUE, SET FALSE")
	require.Error(t, check())
	run("GRANT " + group + " TO " + member + " WITH INHERIT FALSE, SET TRUE")
	require.Error(t, check())
	inDB(`REVOKE USAGE ON SCHEMA "device-management" FROM ` + group)
	require.NoError(t, check())
	inDB(`GRANT USAGE ON SCHEMA "device-management" TO ` + group)
	require.Error(t, check())
	run("REVOKE CONNECT ON DATABASE " + name + " FROM PUBLIC")
	require.NoError(t, check())
	run("GRANT CONNECT ON DATABASE " + name + " TO " + member)
	require.Error(t, check())
	run("ALTER ROLE " + member + " RESET default_transaction_isolation")
	require.NoError(t, check())

	// A server-wide default. CloudNativePG refuses ALTER SYSTEM, so the remedy must be a
	// statement its operator can run. Apply exactly what the refusal prints.
	server := func(q string) {
		t.Helper()
		for _, q := range []string{q, "SELECT pg_reload_conf()"} {
			_, err := admin.Exec(context.Background(), q)
			require.NoError(t, err)
		}
	}
	t.Cleanup(func() { server("ALTER SYSTEM RESET default_transaction_isolation") })
	server("ALTER SYSTEM SET default_transaction_isolation='serializable'")
	require.Eventually(t, func() bool { return check() != nil }, 10*time.Second, 50*time.Millisecond)
	remedy := "ALTER DATABASE " + name + " SET default_transaction_isolation TO 'read committed'"
	err = check()
	require.ErrorContains(t, err, "Run "+remedy+";")
	require.NotContains(t, err.Error(), "ALTER SYSTEM")
	run(remedy)
	require.NoError(t, check())
	// The database setting does not reach a login with its own, so that one must be named.
	run("ALTER ROLE " + member + " SET default_transaction_isolation='repeatable read'")
	require.ErrorContains(t, check(), "Run ALTER ROLE "+member+" RESET default_transaction_isolation;")
	run("ALTER ROLE " + member + " RESET default_transaction_isolation")
	require.NoError(t, check())
}

// writerDeployment is a converged bridge Deployment with the chart's own strategy.
func writerDeployment() *appsv1.Deployment {
	d := rolledDeployment(InstanceNamespace("i"), deviceWriterArea, 2, rolloutDone)
	d.Labels = map[string]string{areaLabel: deviceWriterArea}
	d.Spec.Strategy.RollingUpdate.MaxSurge = new(intstr.FromInt32(1))
	d.Spec.Strategy.RollingUpdate.MaxUnavailable = new(intstr.FromInt32(0))
	return d
}

func TestBridgeRestartStrategy(t *testing.T) {
	stubWriterIsolation(t)
	number, percent := intstr.FromInt32, intstr.FromString
	for _, tc := range []struct {
		name               string
		replicas           int32
		surge, unavailable intstr.IntOrString
		edit               func(*appsv1.Deployment)
		want               string
	}{
		{"chart default", 1, number(1), number(0), nil, ""},
		{"API default", 1, percent("25%"), percent("25%"), nil, ""},
		{"unset limits", 1, number(1), number(0), func(d *appsv1.Deployment) { d.Spec.Strategy.RollingUpdate = nil }, ""},
		{"both round to zero", 1, number(0), percent("25%"), nil, "maxUnavailable=25% and maxSurge=0"},
		{"both round to zero with a spare", 2, number(0), percent("25%"), nil, ""},
		{"absolute", 2, number(1), number(2), nil, "maxUnavailable=2"},
		{"percent", 2, number(1), percent("100%"), nil, "maxUnavailable=100%"},
		{"recreate", 2, number(1), number(0), func(d *appsv1.Deployment) {
			d.Spec.Strategy = appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType}
		}, "Recreate"},
		{"paused", 2, number(1), number(0), func(d *appsv1.Deployment) { d.Spec.Paused = true },
			"kubectl -n dci-i rollout resume deployment/device-management"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := writerDeployment()
			d.Spec.Replicas = &tc.replicas
			d.Spec.Strategy.RollingUpdate.MaxSurge = &tc.surge
			d.Spec.Strategy.RollingUpdate.MaxUnavailable = &tc.unavailable
			if tc.edit != nil {
				tc.edit(d)
			}
			typed := kubefake.NewClientset(d)
			b := bridgeWriterCheck{typed: typed}
			if tc.want == "" {
				require.NoError(t, b.check(t.Context(), &State{Instance: "i"}))
				return
			}
			require.ErrorContains(t, b.check(t.Context(), &State{Instance: "i"}), tc.want)
			synctest.Test(t, func(t *testing.T) {
				require.ErrorContains(t, b.drain(t.Context(), &State{Instance: "i"}), tc.want)
			})
			assertV2EntryReadOnly(t, typed.Actions())
		})
	}
}

// stalledPods answers no pod list until the request's own deadline passes.
type stalledPods struct{ kubernetes.Interface }
type stalledCore struct{ typedcorev1.CoreV1Interface }
type stalledList struct{ typedcorev1.PodInterface }

func (s stalledPods) CoreV1() typedcorev1.CoreV1Interface { return stalledCore{s.Interface.CoreV1()} }
func (s stalledCore) Pods(ns string) typedcorev1.PodInterface {
	return stalledList{s.CoreV1Interface.Pods(ns)}
}
func (stalledList) List(ctx context.Context, _ metav1.ListOptions) (*corev1.PodList, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestBridgeDrainBoundsItsRequests(t *testing.T) {
	stubWriterIsolation(t)
	b := bridgeWriterCheck{typed: stalledPods{kubefake.NewClientset(writerDeployment())}}
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
		defer cancel()
		start := time.Now()
		require.ErrorContains(t, b.drain(ctx, &State{Instance: "i"}), "draining old device-management connections")
		require.Equal(t, writerDrainTimeout, time.Since(start))
	})
}

// A bare pod with the area label has nothing that would restart it; say so rather than name no one.
func TestBridgeDrainNamesAPodWithoutAController(t *testing.T) {
	pod := bridgeTestPod(deviceWriterArea, "v1.18.1", "")
	pod.OwnerReferences = []metav1.OwnerReference{{APIVersion: "v1", Kind: "Node", Name: "n", Controller: new(false)}}
	require.Equal(t, "no controller", podController(pod))
}

// A killed run can leave a surge pod that has not started. It has no digest to
// compare, so a retry judges the image it asks for; a first run still refuses.
func TestV2RetryAcceptsAnUnstartedApprovedPod(t *testing.T) {
	rollingCrossing(t)
	dyn, typed, st, ns, _ := bridgeEntryFixture(t, "v1.18.1", bridgeTestCRD(), writerDeployment())
	entry, err := precheckV2Upgrade(t.Context(), dyn, typed, ns, st)
	require.NoError(t, err)
	pods := typed.CoreV1().Pods(InstanceNamespace(st.Instance))
	surge := bridgeTestPod(deviceWriterArea, "v1.18.1", "")
	surge.Name, surge.Spec.NodeName = "surge", ""
	surge.Status = corev1.PodStatus{Phase: corev1.PodPending}
	_, err = pods.Create(t.Context(), surge, metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = precheckV2Upgrade(t.Context(), dyn, typed, ns, st)
	require.ErrorContains(t, err, "Pod surge")

	_, err = typed.CoreV1().ConfigMaps(ns).Create(t.Context(), entry, metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = precheckV2Upgrade(t.Context(), dyn, typed, ns, st)
	require.NoError(t, err)

	surge.Spec.Containers[0].Image = DefaultImageRegistry + "/" + deviceWriterArea + ":v1.17.3"
	_, err = pods.Update(t.Context(), surge, metav1.UpdateOptions{})
	require.NoError(t, err)
	_, err = precheckV2Upgrade(t.Context(), dyn, typed, ns, st)
	require.ErrorContains(t, err, "Pod surge")

	// A running pod with no digest is not excused: something is running, unidentified.
	surge = bridgeTestPod(deviceWriterArea, "v1.18.1", "")
	surge.Name = "surge"
	surge.Status.ContainerStatuses = nil
	_, err = pods.Update(t.Context(), surge, metav1.UpdateOptions{})
	require.NoError(t, err)
	_, err = precheckV2Upgrade(t.Context(), dyn, typed, ns, st)
	require.ErrorContains(t, err, "Pod surge")
}

func TestBridgeZeroReplicas(t *testing.T) {
	stubWriterIsolation(t)
	ns := InstanceNamespace("i")
	d := rolledDeployment(ns, deviceWriterArea, 2, appsv1.DeploymentStatus{ObservedGeneration: 2})
	d.Labels = map[string]string{areaLabel: deviceWriterArea}
	*d.Spec.Replicas = 0
	dyn, typed, st, operatorNS, _ := bridgeEntryFixture(t, "v1.18.1", bridgeTestCRD(), d)
	_, err := precheckV2Upgrade(t.Context(), dyn, typed, operatorNS, st)
	require.ErrorContains(t, err, "live pod")
	require.NoError(t, typed.CoreV1().Pods(ns).Delete(t.Context(), deviceWriterArea, metav1.DeleteOptions{}))
	typed.ClearActions()
	_, err = precheckV2Upgrade(t.Context(), dyn, typed, operatorNS, st)
	require.NoError(t, err)
	synctest.Test(t, func(t *testing.T) {
		require.NoError(t, st.bridgeWriters.drain(t.Context(), st))
	})
	assertV2EntryReadOnly(t, typed.Actions())
}

func TestV2EntryResumesOnlyAnAdmittedTarget(t *testing.T) {
	rollingCrossing(t)
	crd := bridgeTestCRD()
	dyn, typed, st, ns, areas := bridgeEntryFixture(t, "v1.18.1", crd)
	entry, err := precheckV2Upgrade(t.Context(), dyn, typed, ns, st)
	if err != nil || entry == nil {
		t.Fatalf("converged bridge did not earn an attempt: %v", err)
	}
	api := typed.CoreV1().Pods(InstanceNamespace(st.Instance))
	pod := bridgeTestPod(areas[0], "v2.0.0", "sha256:"+strings.Repeat("b", 64))
	if _, err := api.Update(t.Context(), pod, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := precheckV2Upgrade(t.Context(), dyn, typed, ns, st); err == nil {
		t.Fatal("mixed rollout without an admitted attempt passed")
	}
	cms := typed.CoreV1().ConfigMaps(ns)
	if _, err := cms.Create(t.Context(), entry, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if next, err := precheckV2Upgrade(t.Context(), dyn, typed, ns, st); err != nil || next != nil {
		t.Fatalf("resuming admitted target: %v, %v", next, err)
	}
	for _, key := range []string{"targetVersion", "targetRegistry", "targetManifest", "instanceUID", "crdUID", "clusterUID", "rewriteID", "helmRevision"} {
		t.Run(key, func(t *testing.T) {
			cm, err := cms.Get(t.Context(), entry.Name, metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			cm.Data[key] = "forged"
			if _, err := cms.Update(t.Context(), cm, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			if _, err := precheckV2Upgrade(t.Context(), dyn, typed, ns, st); err == nil {
				t.Fatalf("mismatched attempt %s authorized a retry", key)
			}
			cm.Data[key] = entry.Data[key]
			if _, err := cms.Update(t.Context(), cm, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestV2EntryChecksOAuthParityDuringMixedRollout(t *testing.T) {
	rollingCrossing(t)
	for _, tc := range []struct {
		name string
		env  []corev1.EnvVar
		want string
	}{
		{name: "enforce", env: []corev1.EnvVar{{Name: unscopedEnv, Value: "enforce"}}},
		{name: "observe", env: []corev1.EnvVar{{Name: unscopedEnv, Value: "observe"}}, want: "must enforce the OAuth scope rule"},
		{name: "unset", want: "must enforce the OAuth scope rule"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			dyn, typed, st, ns, _ := bridgeEntryFixture(t, "v1.18.1", bridgeTestCRD())
			entry, err := precheckV2Upgrade(ctx, dyn, typed, ns, st)
			require.NoError(t, err)
			require.NotNil(t, entry)
			_, err = typed.CoreV1().ConfigMaps(ns).Create(ctx, entry, metav1.CreateOptions{})
			require.NoError(t, err)

			pods := typed.CoreV1().Pods(InstanceNamespace(st.Instance))
			replacement := bridgeTestPod("user-management", "v2.0.0", "sha256:"+strings.Repeat("b", 64))
			_, err = pods.Update(ctx, replacement, metav1.UpdateOptions{})
			require.NoError(t, err)
			bridge := bridgeTestPod("user-management", "v1.18.1", "sha256:"+strings.Repeat("a", 64))
			bridge.Name = "user-management-v118"
			bridge.Spec.Containers[0].Env = tc.env
			_, err = pods.Create(ctx, bridge, metav1.CreateOptions{})
			require.NoError(t, err)

			typed.ClearActions()
			next, err := precheckV2Upgrade(ctx, dyn, typed, ns, st)
			require.Nil(t, next)
			if tc.want == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, "Pod user-management-v118")
				require.ErrorContains(t, err, tc.want)
			}
			assertV2EntryReadOnly(t, typed.Actions())
		})
	}
}

func TestV2InstallRefusesNginxOnlyBeforeReturningWriteClients(t *testing.T) {
	ctx := t.Context()
	crd := bridgeTestCRD()
	ing := ownedByRelease(classedIngress(InstanceNamespace("i"), "devicechain-api", "nginx"), "i")
	_, typed, st, ns, _ := bridgeEntryFixture(t, "v1.18.1", crd, &ing)
	st.OperatorNamespace = ns
	inst := bridgeTestInstance(t, "v1.18.1")
	inst.SetAnnotations(map[string]string{AnnotationIngressController: frontEndNginx})
	dyn := bridgeTestDynamic(t, crd, inst)
	old := installClients
	t.Cleanup(func() { installClients = old })
	installClients = func(string) (dynamic.Interface, kubernetes.Interface, error) { return dyn, typed, nil }

	t.Run("before the install can claim the cluster", func(t *testing.T) {
		typed.ClearActions()
		dyn.ClearActions()
		provider := &fakeProvider{name: "local", ensureBind: ClusterBinding{KubeContext: st.KubeContext}}
		opts := InstallOptions{
			Options:      Options{ImageRegistry: st.ImageRegistry, ImageVersion: st.ImageVersion},
			DcctlVersion: st.ImageVersion,
		}
		err := Install(t.Context(), provider, opts)
		require.ErrorAs(t, err, new(*ErrCutoverUnfinished))
		require.ErrorContains(t, err, cutoverStepsV118)
		assertV2EntryReadOnly(t, dyn.Actions())
		assertV2EntryReadOnly(t, typed.Actions())
	})

	refused := func() {
		t.Helper()
		typed.ClearActions()
		dyn.ClearActions()
		d, k, err := connectAndRefuse(ctx, st, installSettingsFor(st), stateHere())
		require.ErrorAs(t, err, new(*ErrCutoverUnfinished))
		require.ErrorContains(t, err, cutoverStepsV118)
		require.Nil(t, d)
		require.Nil(t, k)
		assertV2EntryReadOnly(t, dyn.Actions())
		assertV2EntryReadOnly(t, typed.Actions())
	}
	refused()

	// Helm still prunes a named Ingress whose ownership annotations were removed.
	cfg, err := helmActionConfigFor("")
	require.NoError(t, err)
	rel, err := cfg.Releases.Deployed(helmReleaseNameFor("i"))
	require.NoError(t, err)
	rel.Manifest = "kind: Ingress\nmetadata:\n  name: " + ing.Name
	require.NoError(t, cfg.Releases.Update(rel))
	ing.Annotations = nil
	_, err = typed.NetworkingV1().Ingresses(ing.Namespace).Update(ctx, &ing, metav1.UpdateOptions{})
	require.NoError(t, err)
	refused()

	// A dual-serving instance can still finish the drop with v2.
	_, err = dyn.Resource(gatewayGVR).Namespace(ing.Namespace).Create(ctx, gwObj(ing.Namespace, nil, ""), metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = precheckV2Install(ctx, dyn, typed, st, false)
	require.NoError(t, err)
}

func TestV2InstallRefusesIfAnotherInstanceHasNotConverged(t *testing.T) {
	crd := bridgeTestCRD()
	_, typed, st, ns, areas := bridgeEntryFixture(t, "v1.18.1", crd)
	st.OperatorNamespace = ns
	first := bridgeTestInstance(t, "v1.18.1")
	second := bridgeTestInstance(t, "v1.18.1")
	second.SetName("another")
	second.SetUID("another-instance")
	dyn := bridgeTestDynamic(t, crd, first, second)
	cfg, err := helmActionConfigFor("")
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Releases.Create(&release.Release{
		Name: helmReleaseNameFor("another"), Namespace: helmReleaseNamespace, Version: 2,
		Info:   &release.Info{Status: release.StatusDeployed},
		Chart:  &chart.Chart{Metadata: &chart.Metadata{Name: helmChartName}},
		Config: map[string]any{"instance": map[string]any{"id": "another"}},
	}); err != nil {
		t.Fatal(err)
	}
	pod := bridgeTestPod(areas[0], "v1.17.1", "sha256:"+strings.Repeat("f", 64))
	pod.Namespace = InstanceNamespace("another")
	if _, err := typed.CoreV1().Pods(pod.Namespace).Create(t.Context(), pod, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	typed.ClearActions()
	old := installClients
	t.Cleanup(func() { installClients = old })
	installClients = func(string) (dynamic.Interface, kubernetes.Interface, error) { return dyn, typed, nil }
	gotDyn, gotTyped, err := connectAndRefuse(t.Context(), st, installSettingsFor(st), stateHere())
	if err == nil || !strings.Contains(err.Error(), "Instance \"another\" has not completed v1.18") || gotDyn != nil || gotTyped != nil {
		t.Fatalf("v2 installer returned write clients or omitted the refusal for the other instance: %v", err)
	}
	assertV2EntryReadOnly(t, dyn.Actions())
	assertV2EntryReadOnly(t, typed.Actions())
}

// An existing CRD with no Instance and no release left on it still needs its storage proven
// before the operator moves to v2: an empty cluster is not a fresh one.
func TestV2InstallRefusesAnEmptyClusterWithoutStorageProof(t *testing.T) {
	ns, err := operator.Namespace()
	if err != nil {
		t.Fatal(err)
	}
	crd := bridgeTestCRD()
	dyn := bridgeTestDynamic(t, crd)
	typed := bridgeTestTyped(ns)
	cfg, _ := inMemoryHelm(t)
	old := helmActionConfigFor
	t.Cleanup(func() { helmActionConfigFor = old })
	helmActionConfigFor = func(string) (*action.Configuration, error) { return cfg, nil }
	st := &State{OperatorNamespace: ns, ImageVersion: DefaultImageVersion, ImageRegistry: DefaultImageRegistry}
	if _, err := precheckV2Install(t.Context(), dyn, typed, st, false); err == nil || !strings.Contains(err.Error(), "reading the rewrite checkpoint") {
		t.Fatalf("an empty cluster with [v1] and no storage record was admitted to v2: %v", err)
	}
	addBridgeTestCheckpoint(t, typed, ns, crd)
	got, err := precheckV2Install(t.Context(), dyn, typed, st, false)
	if err != nil || got == nil || got.UID != crd.UID {
		t.Fatalf("an empty cluster with proven storage = %v, %v", got, err)
	}
}

func TestV1UpgradeKeepsLegacyPreflightAndSkipOverride(t *testing.T) {
	dyn := storagePreflightDynamic(t, betaStorageCRD())
	typed := kubefake.NewClientset(skipAreaPod("old", "event-management", DefaultImageRegistry+"/event-management:v1.15.0", corev1.PodRunning))
	st := compactState(true)
	st.Instance, st.FromImageVersion, st.ImageVersion = "i", "v1.15.0", "v1.17.1"
	st.SkipInfrastructure = true
	st.LiveVolumes.JetStream = "100Gi"
	runBridgeUpgradeToEntry(t, dyn, typed, st)
	cfg, _ := inMemoryHelm(t)
	old := helmActionConfigFor
	t.Cleanup(func() { helmActionConfigFor = old })
	helmActionConfigFor = func(string) (*action.Configuration, error) { return cfg, nil }
	opts := UpgradeOptions{
		Options:      Options{Instance: "i", KubeContext: testKubeContext, ImageVersion: st.ImageVersion, DryRun: true},
		DcctlVersion: "1.17.1",
	}
	if err := Upgrade(t.Context(), localProvider{}, opts); err == nil || !strings.Contains(err.Error(), "skips a minor release") {
		t.Fatalf("legacy skip was allowed or refused for another reason: %v", err)
	}
	probes := stubMajorPauseProbe(t, nil)
	for _, target := range []string{"v1.17.1", "v1.15.1", "v1.16.0"} {
		opts.AllowSkippedMinor = target == "v1.17.1"
		st.ImageVersion, opts.ImageVersion, opts.DcctlVersion = target, target, target
		var err error
		shown := captureOutput(t, func() { err = Upgrade(t.Context(), localProvider{}, opts) })
		require.NoError(t, err)
		require.Zero(t, *probes)
		require.NotContains(t, shown, "service pause (advisory preview)")
	}
	assertV2EntryReadOnly(t, dyn.Actions())
	assertV2EntryReadOnly(t, typed.Actions())
}

func TestRollingV2UpgradesSkipPausePreview(t *testing.T) {
	const source = "v2.0.0"
	dyn, typed, st, ns, areas := bridgeEntryFixture(t, source, bridgeTestCRD())
	cfg, _ := helmActionConfigFor("")
	rel, err := cfg.Releases.Deployed(helmReleaseNameFor(st.Instance))
	require.NoError(t, err)
	rel.Chart.Metadata.AppVersion, rel.Chart.Metadata.Version = source, source
	rel.Chart.Metadata.Annotations = map[string]string{chartReleaseManifest: DefaultReleaseManifest}
	require.NoError(t, cfg.Releases.Update(rel))
	for _, area := range areas {
		pod := bridgeTestPod(area, source, "sha256:"+strings.Repeat("b", 64))
		_, err := typed.CoreV1().Pods(pod.Namespace).Update(t.Context(), pod, metav1.UpdateOptions{})
		require.NoError(t, err)
	}
	probes := stubMajorPauseProbe(t, nil)
	for _, target := range []string{"v2.0.1", "v2.1.0"} {
		stampBridgeTestReleases(t, areas, target)
		st.ImageVersion = target
		_, err := precheckV2Upgrade(t.Context(), dyn, typed, ns, st)
		require.NoError(t, err, target)
		shown := captureOutput(t, func() { previewMajorPause(t.Context(), typed, st) })
		require.Empty(t, shown, target)
		require.Zero(t, *probes, target)
	}
}

func TestV2UpgradeRechecksAndRecordsItsAttemptUnderClaim(t *testing.T) {
	rollingCrossing(t)
	t.Run("isolation refused", func(t *testing.T) { testLeaseHeldV2Upgrade(t, "isolation refused") })
	t.Run("strategy refused", func(t *testing.T) { testLeaseHeldV2Upgrade(t, "strategy refused") })
	t.Run("paused", func(t *testing.T) { testLeaseHeldV2Upgrade(t, "paused") })
	t.Run("late old pod", func(t *testing.T) { testLeaseHeldV2Upgrade(t, "late old pod") })
	t.Run("certified attempt", func(t *testing.T) { testLeaseHeldV2Upgrade(t, "certified attempt") })
	// A refusal after the lease-held recheck (here the database login check) records no
	// attempt: one left behind would pin a retry to a target nothing moved to.
	t.Run("login refused", func(t *testing.T) { testLeaseHeldV2Upgrade(t, "login refused") })
}

func testLeaseHeldV2Upgrade(t *testing.T, mode string) {
	refusal := stubWriterIsolation(t)
	if mode == "isolation refused" {
		*refusal = errors.New("isolation refused")
	}
	plantOldPod := mode == "late old pod"
	loginRefused := errors.New("login refused")
	writer := writerDeployment()
	refusedRollout := ""
	switch mode {
	case "strategy refused":
		refusedRollout, writer.Spec.Strategy.Type = "Recreate", appsv1.RecreateDeploymentStrategyType
	case "paused":
		refusedRollout, writer.Spec.Paused = "rollout resume", true
	}
	dyn, typed, st, ns, areas := bridgeEntryFixture(t, "v1.18.1", bridgeTestCRD(), writer)
	st.Values = compactState(true).Values
	st.Compact, st.NoTLS, st.NoMonitoring, st.SkipInfrastructure = true, true, true, true
	st.LiveVolumes.JetStream = "100Gi"
	// The upgrade judges the install record again under the lock, so the one it planned
	// against is on the cluster.
	rec := aCompleteInstall()
	rec.Outputs.Rdb.MaxConnections = 1000
	if err := writeInstalled(t.Context(), typed, rec, installClock); err != nil {
		t.Fatal(err)
	}
	st.ClusterUID = testClusterUID
	var err error
	if st.Install, err = readInstallRecord(t.Context(), typed, testClusterUID); err != nil {
		t.Fatal(err)
	}
	runBridgeUpgradeToEntry(t, dyn, typed, st)
	attempt, err := precheckV2Upgrade(t.Context(), dyn, typed, ns, st)
	if err != nil || attempt == nil {
		t.Fatalf("eligible bridge did not produce an attempt: %v", err)
	}
	stubMajorPauseProbe(t, errors.New("broker unreachable"))

	oldRequire, oldLogin := requireOperatorFor, upgradeLoginSession
	oldClients, oldAcquire := claimClientsFor, acquireClaimFor
	t.Cleanup(func() {
		requireOperatorFor, upgradeLoginSession = oldRequire, oldLogin
		claimClientsFor, acquireClaimFor = oldClients, oldAcquire
	})
	requireOperatorFor = func(context.Context, string, string, string) error { return nil }
	upgradeLoginSession = func(context.Context, *State, func(instanceDBQuerier) error) error {
		require.Nil(t, *refusal, "provisioned before checking isolation")
		require.Empty(t, refusedRollout, "provisioned before checking the rollout")
		if mode == "login refused" {
			return loginRefused
		}
		return nil
	}
	claimClientsFor = func(string) (string, kubernetes.Interface, error) { return ns, typed, nil }
	acquireClaimFor = func(ctx context.Context, kube kubernetes.Interface, ns, name, kubeContext string) (*Claim, error) {
		claim, err := AcquireClaim(ctx, kube, ns, name, kubeContext)
		if err != nil || !plantOldPod {
			return claim, err
		}
		old := bridgeTestPod(areas[0], "v1.17.1", "sha256:"+strings.Repeat("f", 64))
		old.Name = "planted-under-claim"
		if err := typed.Tracker().Create(corev1.SchemeGroupVersion.WithResource("pods"), old, old.Namespace); err != nil {
			t.Fatal(err)
		}
		return claim, nil
	}
	typed.ClearActions()
	shown := captureOutput(t, func() {
		err = Upgrade(t.Context(), localProvider{}, UpgradeOptions{
			Options:      Options{Instance: st.Instance, KubeContext: testKubeContext, ImageVersion: st.ImageVersion},
			DcctlVersion: "2.0.0", AllowSkippedMinor: true, SkipInfrastructure: true,
		})
	})
	if mode == "isolation refused" {
		require.ErrorIs(t, err, *refusal)
		_, err := typed.CoreV1().ConfigMaps(ns).Get(t.Context(), attempt.Name, metav1.GetOptions{})
		require.True(t, apierrors.IsNotFound(err))
	} else if refusedRollout != "" {
		require.ErrorContains(t, err, refusedRollout)
		_, err := typed.CoreV1().ConfigMaps(ns).Get(t.Context(), attempt.Name, metav1.GetOptions{})
		require.True(t, apierrors.IsNotFound(err))
	} else if mode == "login refused" {
		if !errors.Is(err, loginRefused) {
			t.Fatalf("upgrade = %v, want the login refusal", err)
		}
		if _, err := typed.CoreV1().ConfigMaps(ns).Get(t.Context(), attempt.Name, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			t.Fatalf("a refused upgrade left a v2 entry attempt behind: %v", err)
		}
	} else if !plantOldPod {
		// The stubbed hydration has no plan, so the next step stops at the
		// declaration boundary. The admitted attempt must be durable by then.
		if err == nil || !strings.Contains(err.Error(), "has no declaration plan") {
			t.Fatalf("upgrade did not reach the declaration boundary: %v", err)
		}
		require.Contains(t, shown, "Today's command still performs a rolling upgrade")
		require.Contains(t, shown, "could not measure MQTT capture. broker unreachable")
		if _, err := typed.CoreV1().ConfigMaps(ns).Get(t.Context(), attempt.Name, metav1.GetOptions{}); err != nil {
			t.Fatalf("upgrade reached the declaration boundary without recording the attempt: %v", err)
		}
	} else if err == nil || !strings.Contains(err.Error(), "planted-under-claim") {
		t.Fatalf("the lease-held recheck did not find the planted Pod: %v", err)
	}
	assertV2EntryReadOnly(t, dyn.Actions())
	for _, a := range typed.Actions() {
		if a.GetResource().Resource != "leases" && (plantOldPod || !a.Matches("create", "configmaps")) {
			assertV2EntryReadOnly(t, []k8stesting.Action{a})
		}
	}
}

// settleImmediately removes the rewrite's settle wait for a test that is not about it.
func settleImmediately(t *testing.T) {
	t.Helper()
	orig := storageRewriteSettle
	storageRewriteSettle = 0
	t.Cleanup(func() { storageRewriteSettle = orig })
}

func TestStorageRewriteResumesBeforeRetiringBeta(t *testing.T) {
	resumeStorageRewrite(t, false)
}

func TestStorageRewriteResumesWithNewMarksAfterACRDEdit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		resumeStorageRewrite(t, true)
	})
}

func resumeStorageRewrite(t *testing.T, editCRD bool) {
	t.Helper()
	settleImmediately(t)
	// As `dcctl install` leaves it: v1 storage, both versions still in the stored history.
	crd := v1StorageCRD("v1beta1", "v1")
	crd.ResourceVersion = "14"
	crd.Generation = 2
	first := bridgeTestInstance(t, "v1.18.1")
	first.SetAPIVersion(instanceV1Resource.GroupVersion().String())
	first.SetName("a")
	first.SetAnnotations(map[string]string{"preserve": "this"})
	second := first.DeepCopy()
	second.SetName("b")
	second.SetUID("another-instance")
	dyn := bridgeTestDynamic(t, crd, first, second)
	typed := bridgeTestTyped(testClaimNS)
	confirm := func(context.Context) error { return nil }
	fault := errors.New("rewrite interrupted")
	stopped := false
	updates := map[string]int{}
	dyn.PrependReactor("update", "instances", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if a.GetResource().Version != "v1" {
			t.Fatal("rewrite did not use the v1 endpoint")
		}
		obj := a.(k8stesting.UpdateAction).GetObject().(*unstructured.Unstructured)
		updates[obj.GetName()]++
		if obj.GetName() == "b" && !stopped {
			stopped = true
			return true, nil, fault
		}
		return false, nil, nil
	})
	if err := rewriteInstanceStorage(t.Context(), dyn, typed, testClaimNS, confirm); !errors.Is(err, fault) {
		t.Fatalf("interrupted rewrite = %v", err)
	}
	if updates["a"] != 1 {
		t.Fatalf("the first Instance was not rewritten before the interruption: %v", updates)
	}
	live, storage, err := readLiveInstanceCRD(t.Context(), dyn, false)
	if err != nil || storage != "v1" || !strings.Contains(strings.Join(live.Status.StoredVersions, ","), "v1beta1") {
		t.Fatalf("interrupted rewrite advertised converged storage: %v, %s, %v", live, storage, err)
	}
	if _, err := checkInstanceStorageProof(t.Context(), typed, testClaimNS, live, storage); err == nil {
		t.Fatal("partial storage rewrite was accepted")
	}
	wantFirstUpdates := 1
	if editCRD {
		bumpBridgeTestCRDGeneration(t, dyn, 3)
		wantFirstUpdates = 2
	}
	if err := rewriteInstanceStorage(t.Context(), dyn, typed, testClaimNS, confirm); err != nil {
		t.Fatal(err)
	}
	live, storage, err = readLiveInstanceCRD(t.Context(), dyn, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := checkInstanceStorageProof(t.Context(), typed, testClaimNS, live, storage); err != nil {
		t.Fatalf("completed rewrite did not certify storage: %v", err)
	}
	for _, name := range []string{"a", "b"} {
		obj, err := dyn.Resource(instanceV1Resource).Get(t.Context(), name, metav1.GetOptions{})
		if err != nil || obj.GetAnnotations()[storageRewriteAnnotation] == "" || obj.GetAnnotations()["preserve"] != "this" {
			t.Fatalf("Instance %s lost its metadata or was not rewritten: %v, %v", name, obj, err)
		}
	}
	if updates["a"] != wantFirstUpdates || updates["b"] != 2 {
		t.Fatalf("rewrite updates = %v, want a:%d b:2 (CRD edited: %t)", updates, wantFirstUpdates, editCRD)
	}
}

func TestStorageRewriteRefusesBeforeWritingWithoutSnapshot(t *testing.T) {
	dyn := storagePreflightDynamic(t, v1StorageCRD("v1beta1", "v1"))
	typed := kubefake.NewClientset(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: identityNamespace, UID: "live-cluster"}})
	allowExecutorReviews(typed, func(*authorizationv1.SelfSubjectAccessReview) bool { return true })
	err := rewriteInstanceStorage(t.Context(), dyn, typed, testClaimNS, func(context.Context) error { return nil })
	if !apierrors.IsNotFound(err) {
		t.Fatalf("missing verified receipt produced %v", err)
	}
	assertV2EntryReadOnly(t, dyn.Actions())
	assertV2EntryReadOnly(t, withoutAccessReviews(typed.Actions()))
}

// The rewrite does not flip storage: that is `dcctl install`'s, behind the snapshot receipt.
func TestStorageRewriteRefusesBetaStorageWithTheInstallThatMovesIt(t *testing.T) {
	dyn := storagePreflightDynamic(t, betaStorageCRD())
	typed := bridgeTestTyped(testClaimNS)
	err := rewriteInstanceStorage(t.Context(), dyn, typed, testClaimNS, func(context.Context) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "dcctl install") {
		t.Fatalf("a v1beta1-storage CRD was not sent to dcctl install: %v", err)
	}
	assertV2EntryReadOnly(t, dyn.Actions())
	assertV2EntryReadOnly(t, typed.Actions())
}

// storedVersions [v1] with no record behind it was cleared by hand: nothing proves what it hid.
func TestStorageRewriteRefusesStoredVersionsClearedByHand(t *testing.T) {
	settleImmediately(t)
	dyn := storagePreflightDynamic(t, v1StorageCRD("v1"))
	typed := bridgeTestTyped(testClaimNS)
	err := rewriteInstanceStorage(t.Context(), dyn, typed, testClaimNS, func(context.Context) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "Restore v1beta1") {
		t.Fatalf("hand-cleared storedVersions were accepted: %v", err)
	}
	live, storage, err := readLiveInstanceCRD(t.Context(), dyn, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := checkInstanceStorageProof(t.Context(), typed, testClaimNS, live, storage); err == nil {
		t.Fatal("hand-cleared storedVersions passed as a completed migration")
	}
}

// A CRD the install created stores v1 from birth: its fresh-install record is proof, and a
// record for another CRD UID is not.
func TestFreshV1StorageRecordIsProofOnlyForItsOwnCRD(t *testing.T) {
	crd := v1StorageCRD("v1")
	dyn := storagePreflightDynamic(t, crd)
	typed := kubefake.NewClientset(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: identityNamespace, UID: "live-cluster"}})
	if err := recordFreshV1Storage(t.Context(), dyn, typed, testClaimNS, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := checkInstanceStorageProof(t.Context(), typed, testClaimNS, crd, "v1"); err != nil {
		t.Fatalf("a fresh v1 CRD's record was not accepted: %v", err)
	}
	other := crd.DeepCopy()
	other.UID = "recreated-crd"
	if _, err := checkInstanceStorageProof(t.Context(), typed, testClaimNS, other, "v1"); err == nil {
		t.Fatal("a fresh-install record proved another CRD's storage")
	}

	// A CRD with beta history is never recorded as fresh.
	beta := storagePreflightDynamic(t, v1StorageCRD("v1beta1", "v1"))
	typed2 := kubefake.NewClientset(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: identityNamespace, UID: "live-cluster"}})
	if err := recordFreshV1Storage(t.Context(), beta, typed2, testClaimNS, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := typed2.CoreV1().ConfigMaps(testClaimNS).Get(t.Context(), instanceStorageCheckpoint, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("a CRD with v1beta1 history got a fresh-install record: %v", err)
	}

	// A CRD replaced between the install's recheck and its record is not recorded.
	typed3 := kubefake.NewClientset(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: identityNamespace, UID: "live-cluster"}})
	if err := recordFreshV1Storage(t.Context(), dyn, typed3, testClaimNS, "the-crd-the-recheck-saw"); err == nil || !strings.Contains(err.Error(), "replaced") {
		t.Fatalf("a replaced CRD was recorded as this install's: %v", err)
	}
	if _, err := typed3.CoreV1().ConfigMaps(testClaimNS).Get(t.Context(), instanceStorageCheckpoint, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("a replaced CRD got a fresh-install record: %v", err)
	}
}

// An update the API server acknowledged without storing it leaves the Instance unmarked; the
// fresh inventory catches it and storedVersions keeps v1beta1.
func TestStorageRewriteProvesAFreshInventoryBeforeRetiringBeta(t *testing.T) {
	settleImmediately(t)
	crd := v1StorageCRD("v1beta1", "v1")
	crd.ResourceVersion = "14"
	inst := bridgeTestInstance(t, "v1.18.1")
	inst.SetAPIVersion(instanceV1Resource.GroupVersion().String())
	inst.SetCreationTimestamp(metav1.NewTime(time.Now().Add(-time.Hour)))
	dyn := bridgeTestDynamic(t, crd, inst)
	typed := bridgeTestTyped(testClaimNS)
	dyn.PrependReactor("update", "instances", func(a k8stesting.Action) (bool, runtime.Object, error) {
		return true, a.(k8stesting.UpdateAction).GetObject(), nil // acknowledged, never stored
	})
	err := rewriteInstanceStorage(t.Context(), dyn, typed, testClaimNS, func(context.Context) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "was not rewritten") {
		t.Fatalf("an unstored rewrite passed the inventory proof: %v", err)
	}
	live, _, err := readLiveInstanceCRD(t.Context(), dyn, false)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(live.Status.StoredVersions, "v1beta1") {
		t.Fatal("v1beta1 was retired without a proven inventory")
	}
}

// Instances are not rewritten until v1 storage has been in force for the settle period, as
// the checkpoint first observed it; a resume waits only for what is left.
func TestStorageRewriteWaitsForTheSettleBeforeRewriting(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	origNow, origSleep := storageRewriteNow, storageRewriteSleep
	t.Cleanup(func() { storageRewriteNow, storageRewriteSleep = origNow, origSleep })
	storageRewriteNow = func() time.Time { return now }
	var slept []time.Duration
	stop := errors.New("stop after the wait")
	storageRewriteSleep = func(_ context.Context, d time.Duration) error {
		slept = append(slept, d)
		return stop
	}
	crd := v1StorageCRD("v1beta1", "v1")
	crd.ResourceVersion = "14"
	inst := bridgeTestInstance(t, "v1.18.1")
	inst.SetAPIVersion(instanceV1Resource.GroupVersion().String())
	dyn := bridgeTestDynamic(t, crd, inst)
	typed := bridgeTestTyped(testClaimNS)
	updated := false
	dyn.PrependReactor("update", "instances", func(k8stesting.Action) (bool, runtime.Object, error) {
		updated = true
		return false, nil, nil
	})
	confirm := func(context.Context) error { return nil }
	if err := rewriteInstanceStorage(t.Context(), dyn, typed, testClaimNS, confirm); !errors.Is(err, stop) {
		t.Fatalf("first run = %v, want it to wait", err)
	}
	now = now.Add(20 * time.Second)
	if err := rewriteInstanceStorage(t.Context(), dyn, typed, testClaimNS, confirm); !errors.Is(err, stop) {
		t.Fatalf("resume = %v, want it to wait", err)
	}
	if len(slept) != 2 || slept[0] != storageRewriteSettle || slept[1] != storageRewriteSettle-20*time.Second {
		t.Fatalf("settle waits = %v, want the full settle and then what was left", slept)
	}
	if updated {
		t.Fatal("an Instance was rewritten before the settle")
	}
	// Once the settle has passed, the same resume rewrites without waiting again: the
	// negative control for the wait above, which a walk with nothing to rewrite cannot be.
	now = now.Add(storageRewriteSettle)
	if err := rewriteInstanceStorage(t.Context(), dyn, typed, testClaimNS, confirm); err != nil {
		t.Fatalf("rewrite after the settle = %v", err)
	}
	if !updated || len(slept) != 2 {
		t.Fatalf("after the settle: updated=%v, waits=%v; want a rewrite and no further wait", updated, slept)
	}
}

// bumpBridgeTestCRDGeneration edits the CRD the way an applied manifest does: a new
// generation, here with v1beta1 put back in storedVersions when beta is true.
func bumpBridgeTestCRDGeneration(t *testing.T, dyn dynamic.Interface, generation int64) {
	t.Helper()
	api := dyn.Resource(instanceCRDResource)
	obj, err := api.Get(t.Context(), instanceCRDName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	obj.SetGeneration(generation)
	if _, err := api.Update(t.Context(), obj, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
}

// A rewrite interrupted, then resumed after the CRD was edited (its storage marker put back
// and flipped forward again), waits the whole settle again: the first settle says nothing
// about the CRD as it is now, however long ago it ran out.
func TestStorageRewriteRestartsTheSettleAfterACRDEdit(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	origNow, origSleep := storageRewriteNow, storageRewriteSleep
	t.Cleanup(func() { storageRewriteNow, storageRewriteSleep = origNow, origSleep })
	storageRewriteNow = func() time.Time { return now }
	var slept []time.Duration
	stop := errors.New("stop after the wait")
	storageRewriteSleep = func(_ context.Context, d time.Duration) error {
		slept = append(slept, d)
		return stop
	}
	crd := v1StorageCRD("v1beta1", "v1")
	crd.ResourceVersion = "14"
	crd.Generation = 1
	dyn := bridgeTestDynamic(t, crd)
	typed := bridgeTestTyped(testClaimNS)
	confirm := func(context.Context) error { return nil }
	if err := rewriteInstanceStorage(t.Context(), dyn, typed, testClaimNS, confirm); !errors.Is(err, stop) {
		t.Fatalf("first run = %v, want it to wait", err)
	}
	bumpBridgeTestCRDGeneration(t, dyn, 2)
	now = now.Add(time.Hour)
	if err := rewriteInstanceStorage(t.Context(), dyn, typed, testClaimNS, confirm); !errors.Is(err, stop) {
		t.Fatalf("resume after a CRD edit = %v, want it to wait the settle again", err)
	}
	if len(slept) != 2 || slept[1] != storageRewriteSettle {
		t.Fatalf("settle waits = %v, want a full settle after the CRD edit", slept)
	}
	cp, err := typed.CoreV1().ConfigMaps(testClaimNS).Get(t.Context(), instanceStorageCheckpoint, metav1.GetOptions{})
	if err != nil || cp.Data["v1ObservedGeneration"] != "2" {
		t.Fatalf("checkpoint did not move its settle to the edited CRD: %v, %v", cp, err)
	}
}

// A run that retired v1beta1 and stopped before marking its checkpoint complete is finished
// by a rerun, not refused as a hand-cleared history.
func TestStorageRewriteFinishesARetirementCutShort(t *testing.T) {
	settleImmediately(t)
	crd := v1StorageCRD("v1beta1", "v1")
	crd.ResourceVersion = "14"
	inst := bridgeTestInstance(t, "v1.18.1")
	inst.SetAPIVersion(instanceV1Resource.GroupVersion().String())
	dyn := bridgeTestDynamic(t, crd, inst)
	typed := bridgeTestTyped(testClaimNS)
	fault := errors.New("lost the Lease after retiring")
	failComplete := true
	typed.PrependReactor("update", "configmaps", func(a k8stesting.Action) (bool, runtime.Object, error) {
		cm := a.(k8stesting.UpdateAction).GetObject().(*corev1.ConfigMap)
		if failComplete && cm.Data["state"] == "complete" {
			return true, nil, fault
		}
		return false, nil, nil
	})
	confirm := func(context.Context) error { return nil }
	if err := rewriteInstanceStorage(t.Context(), dyn, typed, testClaimNS, confirm); !errors.Is(err, fault) {
		t.Fatalf("cut-short retirement = %v", err)
	}
	live, storage, err := readLiveInstanceCRD(t.Context(), dyn, false)
	if err != nil || !slices.Equal(live.Status.StoredVersions, []string{"v1"}) {
		t.Fatalf("v1beta1 was not retired before the cut: %v, %v", live, err)
	}
	failComplete = false
	if err := rewriteInstanceStorage(t.Context(), dyn, typed, testClaimNS, confirm); err != nil {
		t.Fatalf("rerun after a cut-short retirement = %v", err)
	}
	if _, err := checkInstanceStorageProof(t.Context(), typed, testClaimNS, live, storage); err != nil {
		t.Fatalf("the finished retirement did not certify storage: %v", err)
	}

	// The same recorded retirement under another CRD generation proves nothing.
	cp, err := typed.CoreV1().ConfigMaps(testClaimNS).Get(t.Context(), instanceStorageCheckpoint, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	cp.Data["state"], cp.Data["v1ObservedGeneration"] = "retiring", "7"
	if _, err := typed.CoreV1().ConfigMaps(testClaimNS).Update(t.Context(), cp, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := rewriteInstanceStorage(t.Context(), dyn, typed, testClaimNS, confirm); err == nil || !strings.Contains(err.Error(), "Restore v1beta1") {
		t.Fatalf("a retirement recorded for another CRD generation was finished: %v", err)
	}
}

// A completed record made obsolete by v1beta1 coming back into storedVersions does not block
// a new rewrite, and nothing proven under it carries over.
func TestStorageRewriteStartsAgainOverAnObsoleteCompletedRecord(t *testing.T) {
	settleImmediately(t)
	crd := v1StorageCRD("v1beta1", "v1")
	crd.ResourceVersion = "14"
	inst := bridgeTestInstance(t, "v1.18.1")
	inst.SetAPIVersion(instanceV1Resource.GroupVersion().String())
	inst.SetAnnotations(map[string]string{storageRewriteAnnotation: "rewrite-01/0"})
	inst.SetCreationTimestamp(metav1.NewTime(time.Now().Add(-time.Hour)))
	dyn := bridgeTestDynamic(t, crd, inst)
	typed := bridgeTestTyped(testClaimNS)
	addBridgeTestCheckpoint(t, typed, testClaimNS, crd)
	updates := 0
	dyn.PrependReactor("update", "instances", func(k8stesting.Action) (bool, runtime.Object, error) {
		updates++
		return false, nil, nil
	})
	if err := rewriteInstanceStorage(t.Context(), dyn, typed, testClaimNS, func(context.Context) error { return nil }); err != nil {
		t.Fatalf("rewrite over an obsolete completed record = %v", err)
	}
	cp, err := typed.CoreV1().ConfigMaps(testClaimNS).Get(t.Context(), instanceStorageCheckpoint, metav1.GetOptions{})
	if err != nil || cp.Data["rewriteID"] == "rewrite-01" || cp.Data["state"] != "complete" {
		t.Fatalf("the obsolete record was reused rather than replaced: %v, %v", cp, err)
	}
	if updates != 1 {
		t.Fatalf("an Instance marked under the obsolete record was not rewritten again: %d updates", updates)
	}
}

// withoutAccessReviews drops the rewrite's self-subject access reviews, which ask and
// change nothing, so a read-only judge sees only the cluster requests.
func withoutAccessReviews(actions []k8stesting.Action) []k8stesting.Action {
	var kept []k8stesting.Action
	for _, a := range actions {
		if !a.Matches("create", "selfsubjectaccessreviews") {
			kept = append(kept, a)
		}
	}
	return kept
}

// The rewrite confirms every permission it will use before its first write, and asks
// for exactly these: a run refused halfway would leave a checkpoint for nothing.
func TestStorageRewriteConfirmsItsPermissionsBeforeWriting(t *testing.T) {
	want := []authorizationv1.ResourceAttributes{
		{Verb: "list", Group: "core.devicechain.io", Version: "v1", Resource: "instances"},
		{Verb: "get", Group: "core.devicechain.io", Version: "v1", Resource: "instances"},
		{Verb: "update", Group: "core.devicechain.io", Version: "v1", Resource: "instances"},
		{Verb: "get", Version: "v1", Resource: "configmaps", Namespace: testClaimNS, Name: instanceSnapshotReceipt},
		{Verb: "get", Version: "v1", Resource: "configmaps", Namespace: testClaimNS, Name: instanceStorageCheckpoint},
		{Verb: "create", Version: "v1", Resource: "configmaps", Namespace: testClaimNS},
		{Verb: "update", Version: "v1", Resource: "configmaps", Namespace: testClaimNS, Name: instanceStorageCheckpoint},
		{Verb: "patch", Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions", Subresource: "status", Name: instanceCRDName},
	}
	for _, missing := range want {
		t.Run(missing.Verb+" "+missing.Resource+" "+missing.Name, func(t *testing.T) {
			dyn := storagePreflightDynamic(t, v1StorageCRD("v1beta1", "v1"))
			typed := bridgeTestTyped(testClaimNS)
			var asked []authorizationv1.ResourceAttributes
			allowExecutorReviews(typed, func(r *authorizationv1.SelfSubjectAccessReview) bool {
				asked = append(asked, *r.Spec.ResourceAttributes)
				return *r.Spec.ResourceAttributes != missing
			})
			err := rewriteInstanceStorage(t.Context(), dyn, typed, testClaimNS, func(context.Context) error { return nil })
			if err == nil || !strings.Contains(err.Error(), "permission to "+missing.Verb) || !strings.Contains(err.Error(), "RBAC") {
				t.Fatalf("rewrite=%v, want a refusal naming %s and RBAC", err, missing.Verb)
			}
			if len(asked) == 0 || asked[len(asked)-1] != missing {
				t.Fatalf("the refusal did not stop at the missing permission: asked %+v", asked)
			}
			assertV2EntryReadOnly(t, dyn.Actions())
			assertV2EntryReadOnly(t, withoutAccessReviews(typed.Actions()))
		})
	}
	t.Run("all asked", func(t *testing.T) {
		crd := v1StorageCRD("v1beta1", "v1")
		crd.ResourceVersion = "14"
		dyn := bridgeTestDynamic(t, crd)
		typed := bridgeTestTyped(testClaimNS)
		var asked []authorizationv1.ResourceAttributes
		allowExecutorReviews(typed, func(r *authorizationv1.SelfSubjectAccessReview) bool {
			asked = append(asked, *r.Spec.ResourceAttributes)
			return true
		})
		settleImmediately(t)
		if err := rewriteInstanceStorage(t.Context(), dyn, typed, testClaimNS, func(context.Context) error { return nil }); err != nil {
			t.Fatalf("a rewrite with every permission confirmed = %v", err)
		}
		if !reflect.DeepEqual(asked, want) {
			t.Fatalf("access reviews = %+v, want %+v", asked, want)
		}
	})
}

func TestStorageRewriteRefusesAnUnconfirmedAccessReview(t *testing.T) {
	for _, tt := range []struct {
		name   string
		status authorizationv1.SubjectAccessReviewStatus
		err    error
	}{
		{name: "API error", err: errors.New("review unavailable")},
		{name: "evaluation error", status: authorizationv1.SubjectAccessReviewStatus{Allowed: true, EvaluationError: "authorizer unavailable"}},
		{name: "explicit denial", status: authorizationv1.SubjectAccessReviewStatus{Allowed: true, Denied: true}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dyn := storagePreflightDynamic(t, v1StorageCRD("v1beta1", "v1"))
			typed := bridgeTestTyped(testClaimNS)
			typed.PrependReactor("create", "selfsubjectaccessreviews", func(k8stesting.Action) (bool, runtime.Object, error) {
				return true, &authorizationv1.SelfSubjectAccessReview{Status: tt.status}, tt.err
			})
			err := rewriteInstanceStorage(t.Context(), dyn, typed, testClaimNS, func(context.Context) error { return nil })
			if err == nil || !strings.Contains(err.Error(), "permission to list instances.core.devicechain.io") {
				t.Fatalf("rewrite=%v, want a refusal on the unconfirmed list permission", err)
			}
			assertV2EntryReadOnly(t, dyn.Actions())
			assertV2EntryReadOnly(t, withoutAccessReviews(typed.Actions()))
		})
	}
}

// A completed rewrite stays proof when the snapshot receipt is rotated or recreated after it:
// the receipt was the rewrite's precondition, not part of what it proved.
func TestCompletedStorageProofSurvivesARotatedReceipt(t *testing.T) {
	crd := bridgeTestCRD()
	typed := bridgeTestTyped(testClaimNS)
	addBridgeTestCheckpoint(t, typed, testClaimNS, crd)
	receipts := typed.CoreV1().ConfigMaps(testClaimNS)
	if err := receipts.Delete(t.Context(), instanceSnapshotReceipt, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := checkInstanceStorageProof(t.Context(), typed, testClaimNS, crd, "v1"); err != nil {
		t.Fatalf("a completed rewrite lost its proof with its receipt: %v", err)
	}
	other := crd.DeepCopy()
	other.UID = "recreated-crd"
	if _, err := checkInstanceStorageProof(t.Context(), typed, testClaimNS, other, "v1"); err == nil {
		t.Fatal("a completed rewrite proved another CRD's storage")
	}
}

// A retry of an admitted entry checks image identity only: a rollout the first attempt left
// unready is repaired by the upgrade that would repair it. A later v2.0 patch replaces an
// attempt nothing moved under, and a Pod already on the old target still refuses.
func TestV2EntryRetryRepairsAndReplacesItsAttempt(t *testing.T) {
	rollingCrossing(t)
	dyn, typed, st, ns, areas := bridgeEntryFixture(t, "v1.18.1", bridgeTestCRD())
	runBridgeUpgradeToEntry(t, dyn, typed, st)
	attempt, err := precheckV2Upgrade(t.Context(), dyn, typed, ns, st)
	if err != nil || attempt == nil {
		t.Fatalf("eligible bridge did not produce an attempt: %v", err)
	}
	if _, err := typed.CoreV1().ConfigMaps(ns).Create(t.Context(), attempt, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	pods := typed.CoreV1().Pods(InstanceNamespace(st.Instance))
	pod, err := pods.Get(t.Context(), areas[0], metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	pod.Status.Conditions = nil // left unready by the first attempt
	if _, err := pods.Update(t.Context(), pod, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if again, err := precheckV2Upgrade(t.Context(), dyn, typed, ns, st); err != nil || again != nil {
		t.Fatalf("a retry of the admitted attempt = %v, %v; want it to proceed to the repair", again, err)
	}

	// Another target: a different attempt, and every Pod still the approved bridge.
	cms := typed.CoreV1().ConfigMaps(ns)
	recorded, err := cms.Get(t.Context(), attempt.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	recorded.Data["targetVersion"] = "v2.0.0-an-earlier-candidate"
	recorded.ResourceVersion = "42" // the fake keeps what it is given; a real API server stamps one
	if _, err := cms.Update(t.Context(), recorded, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
	if _, err := pods.Update(t.Context(), pod, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	replacement, err := precheckV2Upgrade(t.Context(), dyn, typed, ns, st)
	if err != nil || replacement == nil || replacement.ResourceVersion == "" {
		t.Fatalf("an attempt nothing moved under was not replaced conditionally: %v, %v", replacement, err)
	}
	// ...but not once a Pod has moved to that earlier target.
	moved := bridgeTestPod(areas[0], "v2.0.0-an-earlier-candidate", "sha256:"+strings.Repeat("e", 64))
	moved.Name = "moved-to-the-old-target"
	if _, err := pods.Create(t.Context(), moved, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := precheckV2Upgrade(t.Context(), dyn, typed, ns, st); err == nil || !strings.Contains(err.Error(), "moved-to-the-old-target") {
		t.Fatalf("an attempt was replaced while a Pod ran its old target: %v", err)
	}
}

// A first v2 install interrupted after it created the CRD (v1 from birth, [v1], no record
// yet) is not refused by its own retry; anything but a first install still needs the proof.
func TestV2InstallRetryAcceptsTheCRDItsEarlierAttemptCreated(t *testing.T) {
	ns, err := operator.Namespace()
	if err != nil {
		t.Fatal(err)
	}
	crd := bridgeTestCRD()
	dyn := bridgeTestDynamic(t, crd)
	typed := bridgeTestTyped(ns)
	cfg, _ := inMemoryHelm(t)
	old := helmActionConfigFor
	t.Cleanup(func() { helmActionConfigFor = old })
	helmActionConfigFor = func(string) (*action.Configuration, error) { return cfg, nil }
	st := &State{OperatorNamespace: ns, ImageVersion: DefaultImageVersion, ImageRegistry: DefaultImageRegistry}
	if got, err := precheckV2Install(t.Context(), dyn, typed, st, true); err != nil || got == nil {
		t.Fatalf("the retry of an interrupted first install = %v, %v", got, err)
	}
	if _, err := precheckV2Install(t.Context(), dyn, typed, st, false); err == nil {
		t.Fatal("a cluster with a completed install was admitted with no storage proof")
	}
	beta := bridgeTestCRD()
	beta.Status.StoredVersions = []string{"v1beta1", "v1"}
	if _, err := precheckV2Install(t.Context(), bridgeTestDynamic(t, beta), typed, st, true); err == nil {
		t.Fatal("a first install accepted a CRD with v1beta1 history and no proof")
	}
}

// Only the dcctl build decides the v2 path: a v1 dcctl handed a private tag that looks like 2.x
// keeps its v1 behaviour.
func TestV2PathIsChosenByTheBuildNotTheTargetFlag(t *testing.T) {
	old := DefaultImageVersion
	t.Cleanup(func() { DefaultImageVersion = old })
	DefaultImageVersion = "v1.17.0"
	if isV2Build("1.17.0") {
		t.Fatal("a v1 build took the v2 path")
	}
	DefaultImageVersion = "v2.0.0"
	if !isV2Build("2.0.0") {
		t.Fatal("a v2 build skipped the v2 path")
	}
}
