// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controllers

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/event"

	dc "github.com/devicechain-io/dc-k8s/api/v1"
)

const (
	reviewArea = "device-management"
	reviewRepo = "reg/device-management:"
	oldTag     = "1.11.0"
	newTag     = "1.12.0"
)

func reviewDeployment(tag string) appsv1.Deployment {
	d := dep(reviewArea, reviewRepo+tag, 1, 1, 1, 1, 1, 1)
	d.UID = "review-deployment"
	d.Annotations = map[string]string{"deployment.kubernetes.io/revision": "1"}
	return d
}

func reviewObjects(tag string) (*dc.Instance, appsv1.Deployment, []client.Object) {
	i := statusInstance(tag)
	d := reviewDeployment(tag)
	rs, pod := statusPods(d, "initial", reviewRepo+tag)
	user := dep("user-management", "reg/user-management:1.10.0", 0, 0, 0, 0, 1, 1)
	source := dep("event-sources", "reg/event-sources:1.10.0", 0, 0, 0, 0, 1, 1)
	return i, d, []client.Object{i, &d, rs, pod, &user, &source}
}

func reviewOp(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func reviewRoll(t *testing.T, c client.Client, d *appsv1.Deployment, tag, revision string, available int32) {
	t.Helper()
	ctx := context.Background()
	reviewOp(t, c.Get(ctx, client.ObjectKeyFromObject(d), d))
	d.Generation++
	d.Spec.Template.Spec.Containers[0].Image = reviewRepo + tag
	d.Annotations["deployment.kubernetes.io/revision"] = revision
	reviewOp(t, c.Update(ctx, d))
	d.Status.ObservedGeneration = d.Generation
	d.Status.Replicas, d.Status.UpdatedReplicas = 1, 1
	d.Status.ReadyReplicas, d.Status.AvailableReplicas = available, available
	d.Status.Conditions = nil
	reviewOp(t, c.Status().Update(ctx, d))
}

func reviewRequireUpgrade(t *testing.T, s dc.InstanceStatus, result string) {
	t.Helper()
	if s.LastUpgrade == nil || s.LastUpgrade.Result != result || s.LastUpgrade.From != oldTag || s.LastUpgrade.To != newTag {
		t.Fatalf("last upgrade = %+v, want %s → %s %s", s.LastUpgrade, oldTag, newTag, result)
	}
}

func reviewCondition(t *testing.T, s dc.InstanceStatus, typ string, status metav1.ConditionStatus, reason string) {
	t.Helper()
	if c := meta.FindStatusCondition(s.Conditions, typ); c == nil || c.Status != status || c.Reason != reason {
		t.Errorf("%s = %+v, want %s/%s", typ, c, status, reason)
	}
}

func TestReviewRollbackAndRetry(t *testing.T) {
	ctx := context.Background()
	for _, deadline := range []bool{false, true} {
		name := "rollback while target still runs"
		if deadline {
			name = "deadline then same target revision"
		}
		t.Run(name, func(t *testing.T) {
			i, d, objects := reviewObjects(oldTag)
			now := time.Unix(1_800_000_000, 0)
			r := &InstanceReconciler{Client: statusClient(t, objects...).Build(), Now: func() time.Time { return now }}
			readStatus(t, r)
			reviewOp(t, r.Get(ctx, client.ObjectKeyFromObject(i), i))
			i.Spec.ImageVersion = newTag
			reviewOp(t, r.Update(ctx, i))
			reviewRoll(t, r.Client, &d, newTag, "2", 0)
			reviewRequireUpgrade(t, readStatus(t, r), upgradeActive)

			newRS, newPod := statusPods(d, "target", reviewRepo+newTag)
			reviewOp(t, r.Create(ctx, newRS))
			reviewOp(t, r.Create(ctx, newPod))
			reviewOp(t, r.Delete(ctx, objects[3]))
			reviewRequireUpgrade(t, readStatus(t, r), upgradeActive)
			now = now.Add(time.Minute)
			if deadline {
				// The revision annotation and deadline can arrive in the same
				// observation. That revision belongs to the failed attempt.
				reviewRoll(t, r.Client, &d, newTag, "3", 0)
				d.Status.Conditions = []appsv1.DeploymentCondition{{Type: appsv1.DeploymentProgressing, Status: corev1.ConditionFalse, Reason: "ProgressDeadlineExceeded"}}
				reviewOp(t, r.Status().Update(ctx, &d))
			} else {
				reviewRoll(t, r.Client, &d, oldTag, "3", 0)
			}
			failed := readStatus(t, r)
			reviewRequireUpgrade(t, failed, upgradeFailed)
			now = now.Add(time.Minute)
			repeated := readStatus(t, r)
			reviewRequireUpgrade(t, repeated, upgradeFailed)
			if !repeated.LastUpgrade.StartedAt.Equal(failed.LastUpgrade.StartedAt) {
				t.Error("the already failed revision was recorded as a new attempt")
			}
			if !deadline {
				reviewOp(t, r.Delete(ctx, newPod))
				backRS, backPod := statusPods(d, "rollback", reviewRepo+oldTag)
				reviewOp(t, r.Create(ctx, backRS))
				reviewOp(t, r.Create(ctx, backPod))
				reviewRequireUpgrade(t, readStatus(t, r), upgradeFailed)
				reviewOp(t, r.Delete(ctx, backPod))
				newRS, newPod = statusPods(d, "retry", reviewRepo+newTag)
				reviewOp(t, r.Create(ctx, newRS))
				reviewOp(t, r.Create(ctx, newPod))
			}
			now = now.Add(time.Minute)
			reviewRoll(t, r.Client, &d, newTag, "4", 1)
			st := readStatus(t, r)
			reviewRequireUpgrade(t, st, upgradeSucceeded)
			if !st.LastUpgrade.StartedAt.Time.Equal(now) {
				t.Errorf("retry kept the original start time: %s", st.LastUpgrade.StartedAt)
			}
		})
	}
}

func TestReviewSupersedingUpgrade(t *testing.T) {
	const nextTag = "1.13.0"
	ctx := context.Background()
	for _, keepOldPod := range []bool{false, true} {
		name := "target pod running"
		if keepOldPod {
			name = "old and target pods running"
		}
		t.Run(name, func(t *testing.T) {
			i, d, objects := reviewObjects(oldTag)
			now := time.Unix(1_800_000_000, 0)
			r := &InstanceReconciler{Client: statusClient(t, objects...).Build(), Now: func() time.Time { return now }}
			readStatus(t, r)
			reviewRoll(t, r.Client, &d, newTag, "2", 0)
			reviewRequireUpgrade(t, readStatus(t, r), upgradeActive)

			newRS, newPod := statusPods(d, "target", reviewRepo+newTag)
			reviewOp(t, r.Create(ctx, newRS))
			reviewOp(t, r.Create(ctx, newPod))
			if !keepOldPod {
				reviewOp(t, r.Delete(ctx, objects[3]))
			}
			reviewRequireUpgrade(t, readStatus(t, r), upgradeActive)

			now = now.Add(time.Minute)
			reviewOp(t, r.Get(ctx, client.ObjectKeyFromObject(i), i))
			i.Spec.ImageVersion = nextTag
			reviewOp(t, r.Update(ctx, i))
			reviewRoll(t, r.Client, &d, nextTag, "3", 0)
			readStatus(t, r)
			st := readStatus(t, r)
			if u := st.LastUpgrade; u == nil || u.From != newTag || u.To != nextTag || u.Result != upgradeActive ||
				u.StartedAt == nil || !u.StartedAt.Time.Equal(now) {
				t.Fatalf("superseding upgrade = %+v, want fresh %s → %s in progress", u, newTag, nextTag)
			}

			reviewOp(t, r.Delete(ctx, newPod))
			if keepOldPod {
				reviewOp(t, r.Delete(ctx, objects[3]))
			}
			nextRS, nextPod := statusPods(d, "superseding", reviewRepo+nextTag)
			reviewOp(t, r.Create(ctx, nextRS))
			reviewOp(t, r.Create(ctx, nextPod))
			d.Status.ReadyReplicas, d.Status.AvailableReplicas = 1, 1
			reviewOp(t, r.Status().Update(ctx, &d))
			st = readStatus(t, r)
			if u := st.LastUpgrade; u == nil || u.From != newTag || u.To != nextTag || u.Result != upgradeSucceeded {
				t.Fatalf("last upgrade = %+v, want %s → %s succeeded", u, newTag, nextTag)
			}
			reviewCondition(t, st, dc.ConditionReady, metav1.ConditionTrue, dc.ReasonReady)
		})
	}
}

func TestReviewPinnedArea(t *testing.T) {
	ctx := context.Background()
	for _, pinnedTag := range []string{oldTag, "1.10.0"} {
		t.Run(pinnedTag, func(t *testing.T) {
			_, d, objects := reviewObjects(newTag)
			d.Spec.Template.Spec.Containers[0].Image = reviewRepo + oldTag
			objects[1] = &d
			objects[2], objects[3] = statusPods(d, "initial", reviewRepo+oldTag)
			pinned := dep("user-management", "reg/user-management:"+pinnedTag, 1, 1, 1, 1, 1, 1)
			pinned.UID = "pinned"
			objects[4] = &pinned
			rs, pod := statusPods(pinned, "pinned", "reg/user-management:"+pinnedTag)
			r := &InstanceReconciler{Client: statusClient(t, append(objects, rs, pod)...).Build()}
			readStatus(t, r)
			reviewRoll(t, r.Client, &d, newTag, "2", 0)
			reviewRequireUpgrade(t, readStatus(t, r), upgradeActive)
			reviewRoll(t, r.Client, &d, newTag, "3", 1)
			reviewOp(t, r.Delete(ctx, objects[3]))
			rs, pod = statusPods(d, "target", reviewRepo+newTag)
			reviewOp(t, r.Create(ctx, rs))
			reviewOp(t, r.Create(ctx, pod))
			st := readStatus(t, r)
			reviewRequireUpgrade(t, st, upgradeSucceeded)
			reviewCondition(t, st, dc.ConditionProgressing, metav1.ConditionFalse, dc.ReasonRolloutIdle)
			if st.Version.Running != dc.VersionMixed {
				t.Errorf("running = %q, want mixed", st.Version.Running)
			}
		})
	}
}

func TestReviewMissingAreaBlocksCompletion(t *testing.T) {
	ctx := context.Background()
	_, d, objects := reviewObjects(oldTag)
	r := &InstanceReconciler{Client: statusClient(t, objects...).Build()}
	readStatus(t, r)
	reviewRoll(t, r.Client, &d, newTag, "2", 0)
	reviewRequireUpgrade(t, readStatus(t, r), upgradeActive)
	reviewRoll(t, r.Client, &d, newTag, "3", 1)
	reviewOp(t, r.Delete(ctx, objects[3]))
	reviewOp(t, r.Delete(ctx, objects[4]))
	rs, pod := statusPods(d, "target", reviewRepo+newTag)
	reviewOp(t, r.Create(ctx, rs))
	reviewOp(t, r.Create(ctx, pod))
	// Once the request matches the target, the missing area must be the blocker.
	i := objects[0].(*dc.Instance)
	reviewOp(t, r.Get(ctx, client.ObjectKeyFromObject(i), i))
	i.Spec.ImageVersion = newTag
	reviewOp(t, r.Update(ctx, i))
	st := readStatus(t, r)
	for _, cond := range []string{dc.ConditionReady, dc.ConditionWorkloadsAvailable, dc.ConditionRolloutComplete} {
		reviewCondition(t, st, cond, metav1.ConditionFalse, dc.ReasonAreaMissing)
	}
	reviewRequireUpgrade(t, st, upgradeActive)
	scaledToZero := objects[4].DeepCopyObject().(*appsv1.Deployment)
	scaledToZero.ResourceVersion = ""
	reviewOp(t, r.Create(ctx, scaledToZero))
	st = readStatus(t, r)
	reviewCondition(t, st, dc.ConditionReady, metav1.ConditionTrue, dc.ReasonReady)
	reviewRequireUpgrade(t, st, upgradeSucceeded)
}

func TestReviewFreshInstanceWithStaleWorkloadCache(t *testing.T) {
	ctx := context.Background()
	_, d, objects := reviewObjects(oldTag)
	live := statusClient(t, objects...).Build()
	r := &InstanceReconciler{Client: live}
	readStatus(t, r)
	reviewRoll(t, r.Client, &d, newTag, "2", 1)
	reviewOp(t, r.Delete(ctx, objects[3]))
	rs, pod := statusPods(d, "target", reviewRepo+newTag)
	reviewOp(t, r.Create(ctx, rs))
	reviewOp(t, r.Create(ctx, pod))
	reviewRequireUpgrade(t, readStatus(t, r), upgradeSucceeded)
	for _, mode := range []string{"stale cache with replaced UID", "API observation with older revision"} {
		t.Run(mode, func(t *testing.T) {
			staleObjects := append([]client.Object(nil), objects...)
			staleDeployment := objects[1].DeepCopyObject().(*appsv1.Deployment)
			if mode == "stale cache with replaced UID" {
				staleDeployment.UID = "replaced-deployment"
			} else {
				staleDeployment.Generation = d.Generation
			}
			staleObjects[1] = staleDeployment
			staleObjects[2], staleObjects[3] = statusPods(*staleDeployment, "stale", reviewRepo+oldTag)
			stale := statusClient(t, staleObjects...).Build()
			cached := interceptor.NewClient(live, interceptor.Funcs{
				List: func(ctx context.Context, _ client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
					return stale.List(ctx, list, opts...)
				},
			})
			r := &InstanceReconciler{Client: cached, APIReader: live}
			if mode == "API observation with older revision" {
				r.APIReader = cached
			}
			st := readStatus(t, r)
			reviewRequireUpgrade(t, st, upgradeSucceeded)
			if st.Version.Running != newTag {
				t.Errorf("stale workload list changed running version to %q", st.Version.Running)
			}
		})
	}
}

func TestReviewUpgradeRevalidatesDeploymentAfterPodList(t *testing.T) {
	ctx := context.Background()
	_, d, objects := reviewObjects(oldTag)
	live := statusClient(t, objects...).Build()
	r := &InstanceReconciler{Client: live}
	readStatus(t, r)
	reviewRoll(t, live, &d, newTag, "2", 1)
	reviewOp(t, live.Delete(ctx, objects[3]))
	rs, pod := statusPods(d, "target", reviewRepo+newTag)
	reviewOp(t, live.Create(ctx, rs))
	reviewOp(t, live.Create(ctx, pod))
	r.APIReader = interceptor.NewClient(live, interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			err := c.List(ctx, list, opts...)
			if _, ok := list.(*corev1.PodList); ok && err == nil {
				reviewRoll(t, live, &d, oldTag, "3", 0)
			}
			return err
		},
	})
	if st := readStatus(t, r); st.LastUpgrade != nil {
		t.Errorf("published an attempt after its Deployment changed: %+v", st.LastUpgrade)
	}
}

func TestReviewStatusMessagesAllowOnlyPublicIdentifiers(t *testing.T) {
	i, _, objects := reviewObjects("coffee-pine-27")
	unknown := dep("coffee-pine-27", "reg/unknown:1.11.0", 1, 1, 1, 0, 1, 1)
	i.Spec.Profile = "ingest-only"
	r := &InstanceReconciler{Client: statusClient(t, append(objects, &unknown)...).Build()}
	for _, condition := range readStatus(t, r).Conditions {
		if strings.Contains(condition.Message, "coffee-pine-27") {
			t.Errorf("%s published arbitrary text: %s", condition.Type, condition.Message)
		}
	}
	// A mismatch with the arbitrary string in the request must also be generic.
	i.Spec.ImageVersion = "coffee-pine-27"
	d := reviewDeployment(oldTag)
	rs, pod := statusPods(d, "public", reviewRepo+oldTag)
	objects[1], objects[2], objects[3] = &d, rs, pod
	r.Client = statusClient(t, objects...).Build()
	st := readStatus(t, r)
	reviewCondition(t, st, dc.ConditionRolloutComplete, metav1.ConditionFalse, dc.ReasonVersionMismatch)
	for _, condition := range st.Conditions {
		if strings.Contains(condition.Message, "coffee-pine-27") {
			t.Errorf("%s published arbitrary text: %s", condition.Type, condition.Message)
		}
	}
	// The actual observed tag can also be arbitrary. Its structured value is
	// still available for inspection, while condition messages stay generic.
	i.Spec.ImageVersion = oldTag
	tagged := reviewDeployment("coffee-pine-27")
	rs, pod = statusPods(tagged, "custom", reviewRepo+"coffee-pine-27")
	objects[1], objects[2], objects[3] = &tagged, rs, pod
	r.Client = statusClient(t, objects...).Build()
	st = readStatus(t, r)
	reviewCondition(t, st, dc.ConditionRolloutComplete, metav1.ConditionFalse, dc.ReasonVersionMismatch)
	if st.Version.Running != "coffee-pine-27" {
		t.Errorf("structured running tag = %q", st.Version.Running)
	}
	for _, condition := range st.Conditions {
		if strings.Contains(condition.Message, "coffee-pine-27") {
			t.Errorf("%s published arbitrary text: %s", condition.Type, condition.Message)
		}
	}
}

func TestReviewUncataloguedReleaseShapedTag(t *testing.T) {
	const custom = "912345.678901.234567"
	for _, tc := range []struct {
		name, requested, running, message string
		status                            metav1.ConditionStatus
		reason                            string
	}{
		{"requested", custom, oldTag, "the requested image tag differs", metav1.ConditionFalse, dc.ReasonVersionMismatch},
		{"running", oldTag, custom, "device-management runs a different image tag", metav1.ConditionFalse, dc.ReasonVersionMismatch},
		{"converged", custom, custom, "all areas converged on their current image tags", metav1.ConditionTrue, dc.ReasonRolloutComplete},
		{"catalogued", "v" + oldTag, oldTag, "all areas converged on " + oldTag, metav1.ConditionTrue, dc.ReasonRolloutComplete},
		// A release tagged after this operator was built is still named: the
		// check is the release shape, not a list kept in step with releases.
		{"future release", "1.42.3-rc.2", "1.42.3-rc.2", "all areas converged on 1.42.3-rc.2", metav1.ConditionTrue, dc.ReasonRolloutComplete},
	} {
		t.Run(tc.name, func(t *testing.T) {
			i, _, objects := reviewObjects(tc.running)
			i.Spec.ImageVersion = tc.requested
			st := readStatus(t, &InstanceReconciler{Client: statusClient(t, objects...).Build()})
			reviewCondition(t, st, dc.ConditionRolloutComplete, tc.status, tc.reason)
			if st.Version.Requested != tc.requested || st.Version.Running != tc.running {
				t.Errorf("structured version = %+v, want %s and %s", st.Version, tc.requested, tc.running)
			}
			if c := meta.FindStatusCondition(st.Conditions, dc.ConditionRolloutComplete); c == nil || !strings.Contains(c.Message, tc.message) {
				t.Errorf("rollout condition = %+v, want message containing %q", c, tc.message)
			}
			for _, condition := range st.Conditions {
				if strings.Contains(condition.Message, custom) {
					t.Errorf("%s published an uncatalogued tag: %s", condition.Type, condition.Message)
				}
			}
		})
	}
}

func TestReviewMixedVersionRequest(t *testing.T) {
	for _, tc := range []struct {
		name, requested, first, second string
		ready                          bool
	}{
		{"aggregate mixed", dc.VersionMixed, oldTag, newTag, false},
		{"literal mixed among different tags", dc.VersionMixed, dc.VersionMixed, newTag, false},
		{"literal mixed everywhere", dc.VersionMixed, dc.VersionMixed, dc.VersionMixed, true},
		{"no request", "", oldTag, newTag, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			i, _, objects := reviewObjects(tc.first)
			i.Spec.ImageVersion = tc.requested
			image := "reg/user-management:" + tc.second
			d := dep("user-management", image, 1, 1, 1, 1, 1, 1)
			d.UID = "user-deployment"
			rs, pod := statusPods(d, "initial", image)
			objects[4] = &d
			st := readStatus(t, &InstanceReconciler{Client: statusClient(t, append(objects, rs, pod)...).Build()})
			if st.Version.Requested != tc.requested || st.Version.Running != dc.VersionMixed {
				t.Errorf("version = %+v, want request %q and running %q", st.Version, tc.requested, dc.VersionMixed)
			}
			if tc.ready {
				reviewCondition(t, st, dc.ConditionRolloutComplete, metav1.ConditionTrue, dc.ReasonRolloutComplete)
				reviewCondition(t, st, dc.ConditionReady, metav1.ConditionTrue, dc.ReasonReady)
			} else {
				reviewCondition(t, st, dc.ConditionRolloutComplete, metav1.ConditionFalse, dc.ReasonVersionMismatch)
				reviewCondition(t, st, dc.ConditionReady, metav1.ConditionFalse, dc.ReasonVersionMismatch)
			}
		})
	}
}

func TestReviewSupportedImageTags(t *testing.T) {
	for _, tag := range []string{"release-tokenizer-fix", "0123456789abcdef0123456789abcdef01234567"} {
		t.Run(tag, func(t *testing.T) {
			_, _, objects := reviewObjects(tag)
			st := readStatus(t, &InstanceReconciler{Client: statusClient(t, objects...).Build()})
			reviewCondition(t, st, dc.ConditionReady, metav1.ConditionTrue, dc.ReasonReady)
			if st.Version.Running != tag || st.Version.Requested != tag {
				t.Errorf("version = %+v, want %s", st.Version, tag)
			}
		})
	}
}

func TestReviewPodMainImage(t *testing.T) {
	for _, digestOnly := range []bool{false, true} {
		name := "prepended sidecar"
		if digestOnly {
			name = "digest-only runtime image"
		}
		t.Run(name, func(t *testing.T) {
			_, _, objects := reviewObjects(newTag)
			pod := objects[3].(*corev1.Pod)
			if digestOnly {
				pod.Status.ContainerStatuses[0].Image = "reg/device-management@sha256:" + strings.Repeat("a", 64)
			} else {
				pod.Spec.Containers = append([]corev1.Container{{Name: "sidecar", Image: "reg/sidecar:2.0.0"}}, pod.Spec.Containers...)
				pod.Status.ContainerStatuses = append([]corev1.ContainerStatus{{
					Name: "sidecar", Image: "reg/sidecar:2.0.0", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
				}}, pod.Status.ContainerStatuses...)
			}
			st := readStatus(t, &InstanceReconciler{Client: statusClient(t, objects...).Build()})
			reviewCondition(t, st, dc.ConditionReady, metav1.ConditionTrue, dc.ReasonReady)
			if st.Version.Running != newTag {
				t.Errorf("running = %q, want %s", st.Version.Running, newTag)
			}
		})
	}
}

func TestReviewBareRuntimeDigest(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	for _, tc := range []struct{ name, declared, imageID, want string }{
		{"matching declared digest", reviewRepo + newTag + "@" + digest, "", newTag},
		{"matching repository in image ID", reviewRepo + newTag, "docker-pullable://reg/device-management@" + digest, newTag},
		{"missing repository evidence", reviewRepo + newTag, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, objects := reviewObjects(newTag)
			pod := objects[3].(*corev1.Pod)
			pod.Spec.Containers[0].Image = tc.declared
			pod.Status.ContainerStatuses[0].Image = digest
			pod.Status.ContainerStatuses[0].ImageID = tc.imageID
			st := readStatus(t, &InstanceReconciler{Client: statusClient(t, objects...).Build()})
			if st.Version.Running != tc.want {
				t.Errorf("running = %q, want %q", st.Version.Running, tc.want)
			}
		})
	}
}

func TestReviewPinnedIndexRollout(t *testing.T) {
	amd64 := "sha256:" + strings.Repeat("a", 64)
	arm64 := "sha256:" + strings.Repeat("b", 64)
	foreign := "sha256:" + strings.Repeat("c", 64)
	raw := fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[
{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":%q,"platform":{"os":"linux","architecture":"amd64"}},
{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":%q,"platform":{"os":"linux","architecture":"arm64"}}]}`, amd64, arm64)
	index := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(raw)))
	pinned := reviewRepo + newTag + "@" + index
	record := base64.StdEncoding.EncodeToString([]byte(raw))
	other := base64.StdEncoding.EncodeToString([]byte(strings.Replace(raw, amd64, foreign, 1)))

	for _, tc := range []struct {
		name, declared, image, imageID, annotation, want string
	}{
		{"index", pinned, index, index, record, newTag},
		{"index without record", pinned, index, index, "", newTag},
		{"amd64 child", pinned, amd64, amd64, record, newTag},
		{"arm64 child", pinned, arm64, "docker-pullable://reg/device-management@" + arm64, record, newTag},
		{"containerd child", pinned, pinned, "containerd://" + amd64, record, newTag},
		{"foreign digest", pinned, foreign, foreign, record, ""},
		{"tag cannot mask foreign ID", pinned, pinned, foreign, record, ""},
		{"index cannot mask foreign ID", pinned, index, foreign, record, ""},
		{"malformed ID", pinned, pinned, "sha256:bad", record, ""},
		{"wrong repository", pinned, amd64, "reg/another@" + amd64, record, ""},
		{"other index lists foreign digest", pinned, foreign, foreign, other, ""},
		{"missing record", pinned, amd64, amd64, "", ""},
		{"invalid record", pinned, amd64, amd64, "!", ""},
		{"tag only", reviewRepo + newTag, reviewRepo + newTag, foreign, "", newTag},
		// A pinned Pod with no index record (another renderer, an operator override) is
		// read exactly as before the record existed: its reported tag still counts.
		{"no record keeps the tag reading", pinned, pinned, foreign, "", newTag},
		{"tag only ignores a record", reviewRepo + newTag, reviewRepo + newTag, foreign, record, newTag},
		// Image only echoes the request: with a record and no ImageID nothing is claimed.
		{"echoed index without ID", pinned, index, "", record, ""},
		{"echoed tag without ID", pinned, pinned, "", record, ""},
		// A child counts only on a node of its own platform.
		{"arm64 child on amd64 node", pinned, arm64, arm64, record, ""},
		{"amd64 child on arm64 node", pinned, amd64, amd64, record, ""},
		{"child on unreadable node", pinned, amd64, amd64, record, ""},
		{"child on unscheduled pod", pinned, amd64, amd64, record, ""},
	} {
		node := map[string]string{
			"arm64 child":               "arm64-node",
			"amd64 child on arm64 node": "arm64-node",
			"child on unreadable node":  "missing-node",
			"child on unscheduled pod":  "",
		}
		nodeName, ok := node[tc.name]
		if !ok {
			nodeName = "amd64-node"
		}
		t.Run(tc.name, func(t *testing.T) {
			i, d, objects := reviewObjects(newTag)
			i.Status.LastUpgrade = &dc.ObservedUpgrade{From: oldTag, To: newTag, Result: upgradeActive}
			d.Spec.Template.Spec.Containers[0].Image = tc.declared
			pod := objects[3].(*corev1.Pod)
			pod.Spec.Containers[0].Image = tc.declared
			pod.Annotations = map[string]string{"devicechain.io/image-index": tc.annotation}
			pod.Status.ContainerStatuses[0].Image = tc.image
			pod.Status.ContainerStatuses[0].ImageID = tc.imageID
			pod.Spec.NodeName = nodeName
			objects = append(objects, reviewNode("amd64-node", "amd64"), reviewNode("arm64-node", "arm64"))
			st := readStatus(t, &InstanceReconciler{Client: statusClient(t, objects...).Build()})
			if st.Version.Running != tc.want {
				t.Errorf("running = %q, want %q", st.Version.Running, tc.want)
			}
			if tc.want == "" {
				reviewCondition(t, st, dc.ConditionRolloutComplete, metav1.ConditionUnknown, dc.ReasonVersionUnknown)
				reviewRequireUpgrade(t, st, upgradeActive)
			} else {
				reviewCondition(t, st, dc.ConditionRolloutComplete, metav1.ConditionTrue, dc.ReasonRolloutComplete)
				reviewRequireUpgrade(t, st, upgradeSucceeded)
			}
		})
	}
}

func reviewNode(name, arch string) *corev1.Node {
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Status:     corev1.NodeStatus{NodeInfo: corev1.NodeSystemInfo{OperatingSystem: "linux", Architecture: arch}},
	}
}

func TestReviewCompletedRevisionAvailabilityRegression(t *testing.T) {
	_, d, objects := reviewObjects(newTag)
	d.Status.Conditions = []appsv1.DeploymentCondition{{Type: appsv1.DeploymentProgressing, Status: corev1.ConditionTrue, Reason: "NewReplicaSetAvailable"}}
	objects[1] = &d
	r := &InstanceReconciler{Client: statusClient(t, objects...).Build()}
	reviewCondition(t, readStatus(t, r), dc.ConditionReady, metav1.ConditionTrue, dc.ReasonReady)
	d.Status.AvailableReplicas, d.Status.ReadyReplicas = 0, 0
	reviewOp(t, r.Status().Update(context.Background(), &d))
	st := readStatus(t, r)
	reviewCondition(t, st, dc.ConditionProgressing, metav1.ConditionFalse, dc.ReasonRolloutIdle)
	reviewCondition(t, st, dc.ConditionDegraded, metav1.ConditionTrue, dc.ReasonAreaUnavailable)
}

func TestReviewChildUpdatePredicates(t *testing.T) {
	_, _, objects := reviewObjects(oldTag)
	d := objects[1].(*appsv1.Deployment)
	rs, pod := objects[2].(*appsv1.ReplicaSet), objects[3].(*corev1.Pod)
	d.Spec.Template.Spec.Containers[0].Name = reviewArea
	pod.Spec.Containers[0].Name = reviewArea
	pod.Status.ContainerStatuses[0].Name = reviewArea
	p := childWorkloadPredicate(statusClient(t, objects...).Build())
	for _, old := range []client.Object{rs, pod} {
		after := old.DeepCopyObject().(client.Object)
		after.SetAnnotations(map[string]string{"unrelated": "changed"})
		if p.Update(event.UpdateEvent{ObjectOld: old, ObjectNew: after}) {
			t.Errorf("%T metadata-only event passed", old)
		}
		if !p.Create(event.CreateEvent{Object: old}) || !p.Delete(event.DeleteEvent{Object: old}) {
			t.Errorf("%T create or delete was dropped", old)
		}
		after.SetOwnerReferences(nil)
		if !p.Update(event.UpdateEvent{ObjectOld: old, ObjectNew: after}) {
			t.Errorf("%T ownership change was dropped", old)
		}
	}
	after := pod.DeepCopy()
	after.Status.ContainerStatuses[0].Ready = true
	if p.Update(event.UpdateEvent{ObjectOld: pod, ObjectNew: after}) {
		t.Error("irrelevant container status update passed")
	}
	after.Status.ContainerStatuses[0].State.Running = nil
	if !p.Update(event.UpdateEvent{ObjectOld: pod, ObjectNew: after}) {
		t.Error("main container stopping was dropped")
	}
	chartPod := pod.DeepCopy()
	chartPod.Spec.Containers = append(chartPod.Spec.Containers, corev1.Container{Name: "sidecar", Image: "reg/sidecar:1.0.0"})
	chartPod.Status.ContainerStatuses = append(chartPod.Status.ContainerStatuses, corev1.ContainerStatus{
		Name: "sidecar", Image: "reg/sidecar:1.0.0", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
	})
	after = chartPod.DeepCopy()
	after.Status.ContainerStatuses[1].State.Running = nil
	if p.Update(event.UpdateEvent{ObjectOld: chartPod, ObjectNew: after}) {
		t.Error("only a sidecar stopped, so the chart workload version did not change")
	}
	after.Status.ContainerStatuses[0].Image = reviewRepo + newTag
	if !p.Update(event.UpdateEvent{ObjectOld: chartPod, ObjectNew: after}) {
		t.Error("the chart workload version changed")
	}
	chartPod.Labels[areaLabel] = "sidecar"
	after = chartPod.DeepCopy()
	after.Status.ContainerStatuses[0].Image = reviewRepo + newTag
	if !p.Update(event.UpdateEvent{ObjectOld: chartPod, ObjectNew: after}) {
		t.Error("the main container changed while the Pod's area label names a sidecar")
	}
}

func TestReviewObserverRBACMarkers(t *testing.T) {
	markers, err := os.ReadFile("instance_controller.go")
	if err != nil {
		t.Fatal(err)
	}
	source := strings.ReplaceAll(string(markers), "\r\n", "\n")
	for _, workload := range []string{"pods", "replicasets"} {
		if !strings.Contains(source, "resources="+workload+",verbs=list;watch\n") {
			t.Errorf("the RBAC generator marker for %s must grant list and watch", workload)
		}
	}
}
