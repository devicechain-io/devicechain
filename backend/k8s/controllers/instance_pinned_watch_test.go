// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controllers

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/event"

	dc "github.com/devicechain-io/dc-k8s/api/v1"
)

// pinnedFixture is a review instance whose device-management Pod is pinned to a
// two-platform image index and runs the amd64 child on an amd64 node.
func pinnedFixture(t *testing.T) (child, foreign string, objects []client.Object) {
	t.Helper()
	amd64 := "sha256:" + strings.Repeat("a", 64)
	arm64 := "sha256:" + strings.Repeat("b", 64)
	foreign = "sha256:" + strings.Repeat("c", 64)
	raw := fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[
{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":%q,"platform":{"os":"linux","architecture":"amd64"}},
{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":%q,"platform":{"os":"linux","architecture":"arm64"}}]}`, amd64, arm64)
	pinned := reviewRepo + newTag + fmt.Sprintf("@sha256:%x", sha256.Sum256([]byte(raw)))

	i, d, objects := reviewObjects(newTag)
	i.Status.LastUpgrade = &dc.ObservedUpgrade{From: oldTag, To: newTag, Result: upgradeActive}
	d.Spec.Template.Spec.Containers[0].Image = pinned
	objects[1] = &d
	pod := objects[3].(*corev1.Pod)
	pod.Spec.Containers[0].Image = pinned
	pod.Annotations = map[string]string{imageIndexAnnotation: base64.StdEncoding.EncodeToString([]byte(raw))}
	pod.Status.ContainerStatuses[0].Image = pinned
	pod.Status.ContainerStatuses[0].ImageID = "containerd://" + amd64
	pod.Spec.NodeName = "amd64-node"
	return amd64, foreign, objects
}

// The watch predicate reads no node, so a valid platform child and a foreign digest
// both read as no version there. A running image moving between them must still queue
// a reconcile: dropping it leaves RolloutComplete=True over a foreign image, or an
// upgrade waiting on a child that is already running.
func TestPinnedChildForeignTransitionsQueueReconcile(t *testing.T) {
	child, foreign, objects := pinnedFixture(t)
	pod := objects[3].(*corev1.Pod)
	p := childWorkloadPredicate(statusClient(t, objects...).Build())

	toForeign := pod.DeepCopy()
	toForeign.Status.ContainerStatuses[0].ImageID = "containerd://" + foreign
	if !p.Update(event.UpdateEvent{ObjectOld: pod, ObjectNew: toForeign}) {
		t.Error("valid child -> foreign digest was dropped")
	}
	if !p.Update(event.UpdateEvent{ObjectOld: toForeign, ObjectNew: pod}) {
		t.Error("foreign digest -> valid child was dropped")
	}
	toIndexless := pod.DeepCopy()
	toIndexless.Annotations = map[string]string{imageIndexAnnotation: base64.StdEncoding.EncodeToString([]byte("{}"))}
	if !p.Update(event.UpdateEvent{ObjectOld: pod, ObjectNew: toIndexless}) {
		t.Error("a changed index record was dropped")
	}
	// The kubelet may still report the same child after only the declared pin changes.
	repinned := pod.DeepCopy()
	repinned.Spec.Containers[0].Image = reviewRepo + newTag + "@" + foreign
	if !p.Update(event.UpdateEvent{ObjectOld: pod, ObjectNew: repinned}) {
		t.Error("a pin that no longer authenticates the running child's index was dropped")
	}
	if !p.Update(event.UpdateEvent{ObjectOld: repinned, ObjectNew: pod}) {
		t.Error("restoring the pin for the running child was dropped")
	}

	// The counterweight: evidence that did not move still filters.
	ready := pod.DeepCopy()
	ready.Status.ContainerStatuses[0].Ready = true
	if p.Update(event.UpdateEvent{ObjectOld: pod, ObjectNew: ready}) {
		t.Errorf("an unrelated status update on a pinned Pod running %s passed", child)
	}
}

func TestRolloutWithoutPlatformSkipsNode(t *testing.T) {
	for _, tc := range []struct {
		name, want string
	}{
		{"tag only", newTag},
		{"index digest", newTag},
		{"foreign digest", ""},
		{"mismatched pin", ""},
		{"pinned sidecar", newTag},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, foreign, objects := pinnedFixture(t)
			pod := objects[3].(*corev1.Pod)
			status := &pod.Status.ContainerStatuses[0]
			switch tc.name {
			case "tag only":
				pod.Annotations = nil
				pod.Spec.Containers[0].Image = reviewRepo + newTag
				status.Image = reviewRepo + newTag
			case "index digest":
				status.ImageID = status.Image
			case "foreign digest":
				status.ImageID = "containerd://" + foreign
			case "mismatched pin":
				pod.Spec.Containers[0].Image = reviewRepo + newTag + "@" + foreign
			case "pinned sidecar":
				sidecar := *status
				sidecar.Name = "sidecar"
				status.ImageID = status.Image
				pod.Spec.Containers = append(pod.Spec.Containers, corev1.Container{Name: sidecar.Name, Image: sidecar.Image})
				pod.Status.ContainerStatuses = append(pod.Status.ContainerStatuses, sidecar)
			}
			c := statusClient(t, objects...).WithInterceptorFuncs(interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if _, ok := obj.(*corev1.Node); ok {
						t.Errorf("unexpected Node read for %q", key.Name)
					}
					return c.Get(ctx, key, obj, opts...)
				},
			}).Build()
			r := &InstanceReconciler{Client: c}
			req := ctrl.Request{NamespacedName: client.ObjectKey{Name: "x"}}
			res, err := r.Reconcile(context.Background(), req)
			reviewOp(t, err)
			if res.RequeueAfter == nodeRecheck {
				t.Errorf("unexpected node recheck after %s", res.RequeueAfter)
			}
			var instance dc.Instance
			reviewOp(t, c.Get(context.Background(), req.NamespacedName, &instance))
			if got := instance.Status.Version.Running; got != tc.want {
				t.Errorf("running = %q, want %q", got, tc.want)
			}
		})
	}
}

// Nodes are not watched, so a pass that could not read a Pod's node schedules its own
// next look, and the child counts once the node is readable.
func TestPinnedChildCountsAfterNodeRecovers(t *testing.T) {
	_, _, objects := pinnedFixture(t)
	r := &InstanceReconciler{Client: statusClient(t, objects...).Build()}
	req := ctrl.Request{NamespacedName: client.ObjectKey{Name: "x"}}

	res, err := r.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if res.RequeueAfter != nodeRecheck {
		t.Errorf("unreadable node: RequeueAfter = %s, want %s", res.RequeueAfter, nodeRecheck)
	}
	var instance dc.Instance
	reviewOp(t, r.Get(context.Background(), req.NamespacedName, &instance))
	if instance.Status.Version.Running != "" {
		t.Fatalf("running = %q before the node is readable, want none", instance.Status.Version.Running)
	}

	reviewOp(t, r.Create(context.Background(), reviewNode("amd64-node", "amd64")))
	res, err = r.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if res.RequeueAfter == nodeRecheck {
		t.Errorf("readable node still asks for the node recheck")
	}
	reviewOp(t, r.Get(context.Background(), req.NamespacedName, &instance))
	if instance.Status.Version.Running != newTag {
		t.Errorf("running = %q after the node is readable, want %s", instance.Status.Version.Running, newTag)
	}
	reviewCondition(t, instance.Status, dc.ConditionRolloutComplete, metav1.ConditionTrue, dc.ReasonRolloutComplete)
}
