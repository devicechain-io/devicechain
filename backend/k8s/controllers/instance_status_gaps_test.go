// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controllers

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/event"

	dc "github.com/devicechain-io/dc-k8s/api/v1"
	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
)

func statusClient(t *testing.T, objects ...client.Object) *fake.ClientBuilder {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, register := range []func(*runtime.Scheme) error{dc.AddToScheme, appsv1.AddToScheme, corev1.AddToScheme} {
		if err := register(scheme); err != nil {
			t.Fatal(err)
		}
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&dc.Instance{}, &appsv1.Deployment{}).WithObjects(objects...)
}

func readStatus(t *testing.T, r *InstanceReconciler) dc.InstanceStatus {
	t.Helper()
	req := ctrl.Request{NamespacedName: client.ObjectKey{Name: "x"}}
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	var instance dc.Instance
	if err := r.Get(context.Background(), req.NamespacedName, &instance); err != nil {
		t.Fatal(err)
	}
	return instance.Status
}

func statusInstance(version string) *dc.Instance {
	i := &dc.Instance{ObjectMeta: metav1.ObjectMeta{Name: "x", Generation: 1}}
	i.Spec.Profile = "ingest-only"
	i.Spec.ImageVersion = version
	return i
}

func statusPods(d appsv1.Deployment, suffix, image string) (*appsv1.ReplicaSet, *corev1.Pod) {
	rs := &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{
		Name:            d.Name + "-" + suffix,
		Namespace:       d.Namespace,
		Labels:          d.Labels,
		UID:             types.UID(d.Name + "-" + suffix),
		OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(&d, appsv1.SchemeGroupVersion.WithKind("Deployment"))},
	}}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:            rs.Name + "-pod",
			Namespace:       d.Namespace,
			Labels:          d.Labels,
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(rs, appsv1.SchemeGroupVersion.WithKind("ReplicaSet"))},
		},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "main", Image: image}}},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: "main", Image: image, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
			}},
		},
	}
	return rs, pod
}

func TestInstanceStatusReportsCatalogRows(t *testing.T) {
	i := statusInstance("1.12.0")
	i.Spec.ExtraFunctionalAreas = []string{"update-management"}
	d := dep("device-management", "reg/device-management:1.12.0", 1, 1, 1, 1, 1, 1)
	r := &InstanceReconciler{Client: statusClient(t, i, &d).Build()}
	st := readStatus(t, r)
	if c := meta.FindStatusCondition(st.Conditions, "Degraded"); c == nil || c.Status != metav1.ConditionTrue || c.Reason != "AreaMissing" {
		t.Errorf("Degraded = %+v, want True/AreaMissing", c)
	}
	body, err := json.Marshal(st.Areas)
	if err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		Name                    string
		Enabled, Present, Ready *bool
	}
	if err := json.Unmarshal(body, &rows); err != nil {
		t.Fatal(err)
	}
	want := map[string][3]bool{
		"device-management": {true, true, true},
		"user-management":   {true, false, false},
		"update-management": {true, false, false},
		"automation":        {false, false, false},
	}
	for _, row := range rows {
		if row.Enabled == nil || row.Present == nil || row.Ready == nil {
			t.Errorf("row %s omits workload flags", row.Name)
			continue
		}
		if flags, ok := want[row.Name]; ok && [3]bool{*row.Enabled, *row.Present, *row.Ready} != flags {
			t.Errorf("row %s has incorrect workload flags", row.Name)
		}
		delete(want, row.Name)
	}
	if len(rows) < 16 || len(want) != 0 {
		t.Fatalf("incomplete catalog, got %d rows and missing %v", len(rows), want)
	}
}

func TestInstanceStatusTracksObservedUpgrade(t *testing.T) {
	ctx := context.Background()
	i := statusInstance("1.11.0")
	d := dep("device-management", "reg/device-management:1.11.0", 1, 1, 1, 1, 1, 1)
	d.UID = "deployment"
	oldRS, oldPod := statusPods(d, "old", "reg/device-management:1.11.0")
	now := time.Unix(1_800_000_000, 0).UTC()
	objects := []client.Object{i, oldRS, oldPod}
	for _, workload := range withInactiveAreas(i, []appsv1.Deployment{d}) {
		objects = append(objects, &workload)
	}
	r := &InstanceReconciler{Client: statusClient(t, objects...).Build(), Now: func() time.Time { return now }}
	readStatus(t, r)
	if err := r.Get(ctx, client.ObjectKeyFromObject(i), i); err != nil {
		t.Fatal(err)
	}
	i.Spec.ImageVersion = "1.12.0"
	if err := r.Update(ctx, i); err != nil {
		t.Fatal(err)
	}
	check := func(st dc.InstanceStatus, typ string, value metav1.ConditionStatus, reason string) {
		t.Helper()
		c := meta.FindStatusCondition(st.Conditions, typ)
		if c == nil || c.Status != value || c.Reason != reason {
			t.Errorf("%s = %+v, want %s/%s", typ, c, value, reason)
		}
	}
	check(readStatus(t, r), "UpgradeInProgress", metav1.ConditionFalse, "NoUpgradeObserved")
	if err := r.Get(ctx, client.ObjectKeyFromObject(&d), &d); err != nil {
		t.Fatal(err)
	}
	d.Spec.Template.Spec.Containers[0].Image = "reg/device-management:1.12.0"
	d.Generation++
	if err := r.Update(ctx, &d); err != nil {
		t.Fatal(err)
	}
	// Even after the template changes, the old Pod still supplies the only running version.
	st := readStatus(t, r)
	if st.Version.Running != "1.11.0" {
		t.Errorf("running with only the old Pod = %q", st.Version.Running)
	}
	newRS, newPod := statusPods(d, "new", "reg/device-management:1.12.0")
	stray := newPod.DeepCopy()
	stray.Name = "stray"
	stray.OwnerReferences[0].UID = "absent-replicaset"
	stray.Status.ContainerStatuses[0].Image = "reg/device-management:9.99.0"
	running := newPod.Status.DeepCopy()
	newPod.Status = corev1.PodStatus{Phase: corev1.PodPending}
	for _, obj := range []client.Object{newRS, newPod, stray} {
		if err := r.Create(ctx, obj); err != nil {
			t.Fatal(err)
		}
	}
	if got := readStatus(t, r).Version.Running; got != "1.11.0" {
		t.Errorf("pending and unowned Pods changed running version to %q", got)
	}
	newPod.Status = *running
	if err := r.Status().Update(ctx, newPod); err != nil {
		t.Fatal(err)
	}
	st = readStatus(t, r)
	body, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if st.Version.Running != dc.VersionMixed || !strings.Contains(string(body), `"runningVersions":["1.11.0","1.12.0"]`) {
		t.Errorf("running version during overlap = %+v", st.Version)
	}
	check(st, "Progressing", metav1.ConditionTrue, "RolloutInProgress")
	check(st, "UpgradeInProgress", metav1.ConditionTrue, "UpgradeObserved")
	if err := r.Delete(ctx, oldPod); err != nil {
		t.Fatal(err)
	}
	check(readStatus(t, r), "UpgradeInProgress", metav1.ConditionTrue, "UpgradeObserved")
	d.Status.ObservedGeneration = d.Generation
	if err := r.Status().Update(ctx, &d); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	st = readStatus(t, r)
	check(st, "UpgradeInProgress", metav1.ConditionFalse, "UpgradeSucceeded")
	body, err = json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"from":"1.11.0"`, `"to":"1.12.0"`, `"startedAt":"2027-01-15T08:00:00Z"`, `"completedAt":"2027-01-15T08:01:00Z"`, `"result":"Succeeded"`} {
		if !strings.Contains(string(body), want) {
			t.Errorf("completed upgrade missing %s", want)
		}
	}
}

func TestInstanceStatusRetriesConflict(t *testing.T) {
	i := statusInstance("1.11.0")
	patches := 0
	c := statusClient(t, i).WithInterceptorFuncs(interceptor.Funcs{
		SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, p client.Patch, opts ...client.SubResourcePatchOption) error {
			if _, ok := obj.(*dc.Instance); !ok || sub != "status" {
				t.Fatalf("reconciler patched %T subresource %q, want *v1.Instance status", obj, sub)
			}
			patches++
			data, err := p.Data(obj)
			if err != nil {
				return err
			}
			if !strings.Contains(string(data), `"resourceVersion":"`+obj.GetResourceVersion()+`"`) {
				t.Errorf("status patch has no resourceVersion precondition")
			}
			if patches == 1 {
				var live dc.Instance
				if err := c.Get(ctx, client.ObjectKeyFromObject(i), &live); err != nil {
					return err
				}
				live.Spec.ImageVersion = "1.12.0"
				live.Generation++
				if err := c.Update(ctx, &live); err != nil {
					return err
				}
				err := c.SubResource(sub).Patch(ctx, obj, p, opts...)
				if !apierrors.IsConflict(err) {
					t.Errorf("stale patch error = %v, want conflict", err)
				}
				return err
			}
			return c.SubResource(sub).Patch(ctx, obj, p, opts...)
		},
	}).Build()
	r := &InstanceReconciler{Client: c}
	st := readStatus(t, r)
	if patches != 2 || st.ObservedGeneration != 2 || st.Version.Requested != "1.12.0" {
		t.Fatalf("after conflict: %d patches, generation %d, version %+v", patches, st.ObservedGeneration, st.Version)
	}
	readStatus(t, r)
	if patches != 2 {
		t.Fatalf("unchanged status caused a third patch")
	}
}

func TestInstanceStatusWatchFiltersStatusUpdates(t *testing.T) {
	before := statusInstance("1.11.0")
	after := before.DeepCopy()
	after.ResourceVersion = "2"
	after.Status.ObservedGeneration = 1
	after.Status.Conditions = []metav1.Condition{{Type: dc.ConditionReady, Status: metav1.ConditionTrue}}
	p := instanceStatusPredicate()
	if p.Update(event.UpdateEvent{ObjectOld: before, ObjectNew: after}) {
		t.Fatal("a status-only update passed the Instance watch predicate")
	}
	spec := after.DeepCopy()
	spec.Generation++
	spec.Spec.ImageVersion = "1.12.0"
	if !p.Update(event.UpdateEvent{ObjectOld: after, ObjectNew: spec}) {
		t.Error("a spec update failed the Instance watch predicate")
	}
	for _, key := range []string{dc.AnnotationBrokerCertificateNotAfter, dc.AnnotationBrokerCANotAfter, dcv1beta1.AnnotationAlertRouting} {
		published := after.DeepCopy()
		published.Annotations = map[string]string{key: ""}
		if !p.Update(event.UpdateEvent{ObjectOld: after, ObjectNew: published}) ||
			!p.Update(event.UpdateEvent{ObjectOld: published, ObjectNew: after}) {
			t.Errorf("publishing or removing annotation %s failed the Instance watch predicate", key)
		}
	}
}

func TestInstanceStatusDoesNotPublishSecrets(t *testing.T) {
	const credentialedURL = "https://test-user:planted-password@registry.example/service"
	const rootKey = "ZYX9876543210abcdeZYX9876543210abcdeZYX98765="
	const token = "secret-looking-planted-token"
	i := statusInstance(rootKey)
	i.Spec.Profile = credentialedURL
	i.Spec.ExtraFunctionalAreas = []string{token}
	i.Spec.Monitoring = true
	i.Annotations = map[string]string{
		dc.AnnotationBrokerCertificateNotAfter: rootKey,
		dc.AnnotationBrokerCANotAfter:          credentialedURL,
		dcv1beta1.AnnotationAlertRouting:       "webhook," + token,
	}
	d := dep(token, credentialedURL+":1.12.0", 1, 1, 1, 1, 1, 1)
	d.UID = "untrusted-deployment"
	d.Status.Conditions = []appsv1.DeploymentCondition{{Type: appsv1.DeploymentProgressing, Status: corev1.ConditionFalse, Reason: token, Message: credentialedURL}}
	known := dep("device-management", credentialedURL+":1.12.0", 1, 1, 1, 1, 1, 1)
	known.UID = "known-deployment"
	rs, pod := statusPods(known, "current", "reg/device-management:"+rootKey)
	r := &InstanceReconciler{Client: statusClient(t, i, &d, &known, rs, pod).Build()}
	check := func(st dc.InstanceStatus) {
		t.Helper()
		data, err := json.Marshal(st)
		if err != nil {
			t.Fatal(err)
		}
		for _, forbidden := range []string{"test-user", "planted-password", rootKey, token} {
			if strings.Contains(string(data), forbidden) {
				t.Errorf("published planted value %q", forbidden)
			}
		}
	}
	check(readStatus(t, r))
	// Exercise the mismatch message with an invalid requested tag and a known running tag.
	if err := r.Get(context.Background(), client.ObjectKeyFromObject(pod), pod); err != nil {
		t.Fatal(err)
	}
	pod.Status.ContainerStatuses[0].Image = "reg/device-management:1.11.0"
	if err := r.Status().Update(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
	check(readStatus(t, r))
}
