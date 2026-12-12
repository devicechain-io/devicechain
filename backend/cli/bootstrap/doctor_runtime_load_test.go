// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/brokerprobe"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"
)

// The release the healthy fixture's pods run, and the digest that release pushed its automation
// image at. testOtherDigest is any other build: an earlier release, a rebuilt tag.
const (
	testLoaderRelease = "v1.11.0"
	testLoaderImage   = DefaultImageRegistry + "/" + doctorArea + ":" + testLoaderRelease
	testLoaderDigest  = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	testOtherDigest   = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
)

// asRelease makes this test's dcctl the build testLoaderRelease's release produced: stamped with
// that release's tag and with the digest of the automation image it pushed. Without it dcctl is the
// unstamped build every other test runs as.
func asRelease(t *testing.T) {
	t.Helper()
	savedDigest, savedVersion := DefaultAutomationImageDigest, DefaultImageVersion
	t.Cleanup(func() { DefaultAutomationImageDigest, DefaultImageVersion = savedDigest, savedVersion })
	DefaultAutomationImageDigest, DefaultImageVersion = testLoaderDigest, testLoaderRelease
}

// clonePod is another pod of the same Deployment, under its own name.
func clonePod(p *corev1.Pod, name string) *corev1.Pod {
	c := p.DeepCopy()
	c.Name = name
	return c
}

// olderPod is a pod of an earlier build that is otherwise indistinguishable from a current one:
// same tag in its spec, same mounts, same stamp. Only the digest its container runs differs, and
// it was created first.
func olderPod(p *corev1.Pod, name string) *corev1.Pod {
	c := clonePod(p, name)
	c.CreationTimestamp = metav1.NewTime(time.Unix(500, 0))
	c.Status.ContainerStatuses[0].ImageID = DefaultImageRegistry + "/" + doctorArea + "@" + testOtherDigest
	return c
}

// overlay mounts an emptyDir (as an init container would have filled) into the application
// container at mountPath. It names no Secret, so config-wiring has nothing to say about it.
func overlay(p *corev1.Pod, mountPath, subPath string) {
	p.Spec.Volumes = append(p.Spec.Volumes, corev1.Volume{Name: "overlay", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}})
	c := &p.Spec.Containers[0]
	c.VolumeMounts = append(c.VolumeMounts, corev1.VolumeMount{Name: "overlay", MountPath: mountPath, SubPath: subPath})
}

// A volume beside the binary's directory, as the chart's own mounts are, does not hold the check
// back: only a mount that can change what is found under that directory does.
func TestDoctorRuntimeLoadAllowsMountsThatDoNotCoverTheBinary(t *testing.T) {
	asRelease(t)
	w := newDoctorWorld(t)
	p := w.pods[0]
	p.Spec.Volumes = append(p.Spec.Volumes, corev1.Volume{Name: "beside", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}})
	for _, at := range []string{"/etc/dct-config", "/etc/dci-mint/automation", "/var/lib/blobs", "/ko-app-data", "/ko"} {
		p.Spec.Containers[0].VolumeMounts = append(p.Spec.Containers[0].VolumeMounts, corev1.VolumeMount{Name: "beside", MountPath: at})
	}
	if r := w.run(t); r.Status(CheckRuntimeLoad) != DoctorPass {
		t.Fatalf("runtime-load = %q (%s)", r.Status(CheckRuntimeLoad), detail(r, CheckRuntimeLoad))
	}
}

func TestDoctorRuntimeLoadPinnedAutomation(t *testing.T) {
	asRelease(t)
	m := pinTestManifest(testLoaderRelease, doctorArea)
	stampPinTestManifest(t, m)
	index := m.Images()[0].Digest
	DefaultAutomationImageDigest = index
	ref := testLoaderImage + "@" + index
	child := pinTestChild(testLoaderRelease, doctorArea, "amd64")
	for _, tc := range []struct {
		name, image, digest string
		want                DoctorStatus
	}{
		{"index", ref, index, DoctorPass},
		{"node child", ref, child, DoctorPass},
		{"published alias", strings.Replace(ref, "ghcr.io/", "ghcr.io:443/", 1), child, DoctorPass},
		{"wrong child", ref, pinTestChild(testLoaderRelease, doctorArea, "arm64"), DoctorUnknown},
		{"foreign digest", ref, testOtherDigest, DoctorUnknown},
		{"tag only", testLoaderImage, index, DoctorUnknown},
		{"child pin", testLoaderImage + "@" + child, child, DoctorUnknown},
		{"mirror", "mirror.example/automation:" + testLoaderRelease + "@" + index, index, DoctorUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newDoctorWorld(t)
			p := w.pods[0]
			p.Spec.NodeName = "amd"
			p.Spec.Containers[0].Image = tc.image
			p.Status.ContainerStatuses[0].ImageID = DefaultImageRegistry + "/automation@" + tc.digest
			r := w.run(t, func(a k8stesting.Action) (bool, runtime.Object, error) {
				if a.Matches("get", "nodes") {
					return true, &corev1.Node{Status: corev1.NodeStatus{NodeInfo: corev1.NodeSystemInfo{
						OperatingSystem: "linux", Architecture: "amd64",
					}}}, nil
				}
				return false, nil, nil
			})
			if r.Status(CheckRuntimeLoad) != tc.want {
				t.Fatalf("runtime-load = %q, want %q (%s)", r.Status(CheckRuntimeLoad), tc.want, detail(r, CheckRuntimeLoad))
			}
		})
	}
}

// The positive baseline. On a release build, with every pod running the release's image as the
// chart renders it, runtime-load passes; and the run STILL exits 2, because privileges is never
// decided. Nothing here may be read as a path to exit 0.
func TestDoctorRuntimeLoadPassesWhenEveryPodShowsIt(t *testing.T) {
	asRelease(t)
	w := newDoctorWorld(t)
	w.pods = append(w.pods, clonePod(w.pods[0], "automation-1"))
	r := w.run(t)
	if r.Status(CheckRuntimeLoad) != DoctorPass {
		t.Fatalf("runtime-load = %q (%s)", r.Status(CheckRuntimeLoad), detail(r, CheckRuntimeLoad))
	}
	onlyDiffers(t, r, CheckRuntimeLoad)
	d := detail(r, CheckRuntimeLoad)
	for _, want := range []string{"all 2 pod(s)", testLoaderDigest, "not a record of the bytes"} {
		if !strings.Contains(d, want) {
			t.Errorf("the detail does not say %q: %s", want, d)
		}
	}
	if r.Exit != 2 {
		t.Errorf("exit = %d, want 2: privileges is still unknown, so a healthy report is never 0", r.Exit)
	}
}

// A build with nothing to recognise an image by never passes, whatever the pods look like.
func TestDoctorRuntimeLoadIsUnknownWithoutAReleaseDigest(t *testing.T) {
	stamp := func(t *testing.T, digest, version string) {
		savedDigest, savedVersion := DefaultAutomationImageDigest, DefaultImageVersion
		t.Cleanup(func() { DefaultAutomationImageDigest, DefaultImageVersion = savedDigest, savedVersion })
		DefaultAutomationImageDigest, DefaultImageVersion = digest, version
	}
	for name, c := range map[string]struct{ digest, version, image string }{
		"no digest stamped":            {"", testLoaderRelease, testLoaderImage},
		"a malformed digest":           {"sha256:abc", testLoaderRelease, testLoaderImage},
		"a tag where a digest belongs": {testLoaderRelease, testLoaderRelease, testLoaderImage},
		"an unpublished version":       {testLoaderDigest, "dev", DefaultImageRegistry + "/" + doctorArea + ":dev"},
	} {
		t.Run(name, func(t *testing.T) {
			stamp(t, c.digest, c.version)
			w := newDoctorWorld(t)
			w.pods[0].Spec.Containers[0].Image = c.image
			r := w.run(t)
			if r.Status(CheckRuntimeLoad) != DoctorUnknown || !strings.Contains(detail(r, CheckRuntimeLoad), "not a release build") {
				t.Errorf("runtime-load = %q (%s)", r.Status(CheckRuntimeLoad), detail(r, CheckRuntimeLoad))
			}
			onlyDiffers(t, r)
		})
	}
}

// One pod of another build beside one of this one is unknown, wherever it sits in the list and
// whichever is newer: every pod is read, not the first, the last or the most recent.
func TestDoctorRuntimeLoadMixedPodsAreUnknownInEitherOrder(t *testing.T) {
	asRelease(t)
	w := newDoctorWorld(t)
	current := *w.pods[0]
	old := *olderPod(w.pods[0], "automation-old")
	// A pod of another build that was created LAST, so "the newest pod" is the wrong one to trust
	// too.
	late := *olderPod(w.pods[0], "automation-late")
	late.CreationTimestamp = metav1.NewTime(time.Unix(9000, 0))
	current.CreationTimestamp = metav1.NewTime(time.Unix(1500, 0))

	doc, gap := readRuntimeDocument(w.runtimeDoc)
	if gap != "" {
		t.Fatal(gap)
	}
	known, ok := knownLoaderImage(t.Context(), nil)
	if !ok {
		t.Fatal("the release build recognises no image")
	}
	judge := func(pods ...corev1.Pod) (DoctorStatus, string) {
		return judgeRuntimeLoad(runtimeLoadEvidence{known: known, knownOK: true, pods: pods, doc: doc, secretName: w.runtimeDoc.Name})
	}
	if st, d := judge(current, current); st != DoctorPass {
		t.Fatalf("two current pods = %q (%s): the cases below prove nothing without this", st, d)
	}
	for name, pods := range map[string][]corev1.Pod{
		"old first":                 {old, current},
		"old last":                  {current, old},
		"old in the middle":         {current, old, current},
		"other build created last":  {current, late},
		"other build created first": {late, current},
	} {
		st, d := judge(pods...)
		if st != DoctorUnknown {
			t.Errorf("%s: runtime-load = %q, want unknown (%s)", name, st, d)
		}
		if !strings.Contains(d, testOtherDigest) {
			t.Errorf("%s: the detail does not name the other build: %s", name, d)
		}
	}
}

// One thing a pod does not show, and nothing else changed: runtime-load is unknown, never a pass
// and never a failure, and every other check keeps the status its own evidence gives it.
func TestDoctorRuntimeLoadUnknownForAPodThatDoesNotShowIt(t *testing.T) {
	configMapVolume := func(name string) corev1.Volume {
		return corev1.Volume{Name: name, VolumeSource: corev1.VolumeSource{
			ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: name}}}}
	}
	cases := []struct {
		name  string
		plant func(w *doctorWorld)
		says  string
		// others are the checks whose own evidence this also moves.
		others []string
	}{
		// Mixed and terminating pods, through the cluster read.
		{name: "an old pod beside a current one", says: testOtherDigest, plant: func(w *doctorWorld) {
			w.pods = append(w.pods, olderPod(w.pods[0], "automation-old"))
		}},
		{name: "a terminating old pod", says: "pod automation-old", plant: func(w *doctorWorld) {
			old := olderPod(w.pods[0], "automation-old")
			now := metav1.Now()
			old.DeletionTimestamp = &now
			old.Finalizers = []string{"test/held"}
			w.pods = append(w.pods, old)
		}},
		{name: "a pod that has not started", says: "is not running", plant: func(w *doctorWorld) {
			p := clonePod(w.pods[0], "automation-pending")
			p.Status = corev1.PodStatus{Phase: corev1.PodPending}
			w.pods = append(w.pods, p)
		}, others: []string{CheckServingPods}},

		// Image provenance.
		{name: "the release's tag resolving to another digest", says: testOtherDigest, plant: func(w *doctorWorld) {
			w.pods[0].Status.ContainerStatuses[0].ImageID = DefaultImageRegistry + "/" + doctorArea + "@" + testOtherDigest
		}},
		{name: "a running image reported without a digest", says: "without a digest", plant: func(w *doctorWorld) {
			w.pods[0].Status.ContainerStatuses[0].ImageID = "sha256:" + strings.Repeat("3", 64)
		}},
		{name: "a running image reported by tag", says: "without a digest", plant: func(w *doctorWorld) {
			w.pods[0].Status.ContainerStatuses[0].ImageID = testLoaderImage
		}},
		{name: "no container status", says: "is not running", plant: func(w *doctorWorld) {
			w.pods[0].Status.ContainerStatuses = nil
		}},
		{name: "a container waiting to start", says: "is not running", plant: func(w *doctorWorld) {
			w.pods[0].Status.ContainerStatuses[0].State = corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}
		}},
		{name: "an image override, even one that resolves to the release's digest", says: "image override", plant: func(w *doctorWorld) {
			w.pods[0].Spec.Containers[0].Image = "registry.example/custom/automation:patched"
		}},
		{name: "another release's tag", says: "another release", plant: func(w *doctorWorld) {
			w.pods[0].Spec.Containers[0].Image = DefaultImageRegistry + "/" + doctorArea + ":v1.10.0"
		}},

		// Started as the area.
		{name: "no area named", says: envFunctionalArea, plant: func(w *doctorWorld) {
			w.pods[0].Spec.Containers[0].Env = w.pods[0].Spec.Containers[0].Env[:2]
		}},
		{name: "another area named", says: envFunctionalArea, plant: func(w *doctorWorld) {
			w.pods[0].Spec.Containers[0].Env[2].Value = "device-management"
		}},
		{name: "the area named twice", says: "2 times", plant: func(w *doctorWorld) {
			c := &w.pods[0].Spec.Containers[0]
			c.Env = append(c.Env, corev1.EnvVar{Name: envFunctionalArea, Value: doctorArea})
		}},
		{name: "the area taken from a reference", says: "literally", plant: func(w *doctorWorld) {
			w.pods[0].Spec.Containers[0].Env[2] = corev1.EnvVar{Name: envFunctionalArea, ValueFrom: &corev1.EnvVarSource{
				FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.labels['devicechain.io/functional-area']"}}}
		}},
		{name: "an overridden command", says: "command or arguments", plant: func(w *doctorWorld) {
			w.pods[0].Spec.Containers[0].Command = []string{"/ko-app/automation"}
		}},
		{name: "overridden arguments", says: "command or arguments", plant: func(w *doctorWorld) {
			w.pods[0].Spec.Containers[0].Args = []string{"migrate"}
		}},

		// A volume over the binary. The image digest, the command, the area and the configuration are
		// all as the chart renders them; what the container executes is no longer the image's.
		{name: "an emptyDir over the directory the binary is run from", says: "does not show what the container executes", plant: func(w *doctorWorld) {
			overlay(w.pods[0], imageEntrypointDir, "")
		}},
		{name: "a volume inside the directory the binary is run from", says: "does not show what the container executes", plant: func(w *doctorWorld) {
			overlay(w.pods[0], imageEntrypointDir+"/sub", "")
		}},
		{name: "a single file mounted over the binary", says: "does not show what the container executes", plant: func(w *doctorWorld) {
			overlay(w.pods[0], imageEntrypointDir+"/"+doctorArea, doctorArea)
		}},
		{name: "a volume over the root", says: "does not show what the container executes", plant: func(w *doctorWorld) {
			overlay(w.pods[0], "/", "")
		}},
		{name: "a volume over the directory spelled another way", says: "does not show what the container executes", plant: func(w *doctorWorld) {
			overlay(w.pods[0], "/etc/.."+imageEntrypointDir, "")
		}},

		// The mount. The instance-config volume still names the runtime document in each of these, so
		// config-wiring, which reads volumes and not what the container mounts where, still passes.
		{name: "another volume mounted at the configuration path", says: "is not a Secret volume", plant: func(w *doctorWorld) {
			p := w.pods[0]
			p.Spec.Volumes = append(p.Spec.Volumes, configMapVolume("elsewhere"))
			p.Spec.Containers[0].VolumeMounts[0].Name = "elsewhere"
		}},
		{name: "another Secret the area may hold mounted at the configuration path", says: "not " + "dci-", plant: func(w *doctorWorld) {
			p := w.pods[0]
			p.Spec.Volumes = append(p.Spec.Volumes, corev1.Volume{Name: "login", VolumeSource: corev1.VolumeSource{
				Secret: &corev1.SecretVolumeSource{SecretName: w.db.Name}}})
			p.Spec.Containers[0].VolumeMounts[0].Name = "login"
		}},
		{name: "the document mounted somewhere the loader does not read", says: "0 mounts", plant: func(w *doctorWorld) {
			w.pods[0].Spec.Containers[0].VolumeMounts[0].MountPath = "/etc/other-config"
		}},
		{name: "no mount at all", says: "0 mounts", plant: func(w *doctorWorld) {
			w.pods[0].Spec.Containers[0].VolumeMounts = nil
		}},
		{name: "a file mounted over the document", says: "over the configuration document", plant: func(w *doctorWorld) {
			p := w.pods[0]
			p.Spec.Volumes = append(p.Spec.Volumes, configMapVolume("shadow"))
			p.Spec.Containers[0].VolumeMounts = append(p.Spec.Containers[0].VolumeMounts,
				corev1.VolumeMount{Name: "shadow", MountPath: instanceConfigMountPath + "/instance", SubPath: "instance"})
		}},
		{name: "a second mount at the same path", says: "2 mounts", plant: func(w *doctorWorld) {
			p := w.pods[0]
			p.Spec.Volumes = append(p.Spec.Volumes, configMapVolume("shadow"))
			p.Spec.Containers[0].VolumeMounts = append(p.Spec.Containers[0].VolumeMounts,
				corev1.VolumeMount{Name: "shadow", MountPath: instanceConfigMountPath + "/"})
		}},
		{name: "a sub-path of the volume", says: "sub-path", plant: func(w *doctorWorld) {
			w.pods[0].Spec.Containers[0].VolumeMounts[0].SubPath = "instance"
		}},
		{name: "another key mapped onto the document's path", says: "re-maps", plant: func(w *doctorWorld) {
			w.pods[0].Spec.Volumes[0].Secret.Items = []corev1.KeyToPath{{Key: "other", Path: instanceConfigKey}}
		}},

		// The document.
		{name: "a correct Deployment and a pod stamped with an earlier document", says: podConfigChecksumKey, plant: func(w *doctorWorld) {
			w.pods[0].Annotations[podConfigChecksumKey] = strings.Repeat("0", 64)
		}},
		{name: "a pod with no stamp", says: podConfigChecksumKey, plant: func(w *doctorWorld) {
			w.pods[0].Annotations = nil
		}},
		{name: "the document written after the pod started", says: "written after", plant: func(w *doctorWorld) {
			later := metav1.NewTime(time.Unix(3000, 0))
			w.runtimeDoc.ManagedFields = append(w.runtimeDoc.ManagedFields, metav1.ManagedFieldsEntry{Manager: "kubectl-edit", Time: &later})
		}},
		{name: "a document that does not record its writes", says: "does not record", plant: func(w *doctorWorld) {
			w.runtimeDoc.ManagedFields = nil
		}},
		{name: "a document outside the area's allow-list, stamped consistently everywhere", says: "does not accept", plant: func(w *doctorWorld) {
			w.runtimeDoc.Data["instance"] = w.instance.Data["instance"]
			sum := sha256.Sum256(w.runtimeDoc.Data["instance"])
			stamp := hex.EncodeToString(sum[:])
			w.deploy.Spec.Template.Annotations[podConfigChecksumKey] = stamp
			w.pods[0].Annotations[podConfigChecksumKey] = stamp
		}, others: []string{CheckConfigDocument}},
		{name: "no document key", says: "has no", plant: func(w *doctorWorld) {
			w.runtimeDoc.Data = map[string][]byte{"other": []byte("x")}
		}, others: []string{CheckConfigDocument}},

		// Nothing to read.
		{name: "only a pod whose containers have stopped", says: "no pod is running", plant: func(w *doctorWorld) {
			w.pods[0].Status.Phase = corev1.PodSucceeded
		}, others: []string{CheckServingPods}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			asRelease(t)
			w := newDoctorWorld(t)
			c.plant(w)
			r := w.run(t)
			if r.Status(CheckRuntimeLoad) != DoctorUnknown {
				t.Fatalf("runtime-load = %q, want unknown (%s)", r.Status(CheckRuntimeLoad), detail(r, CheckRuntimeLoad))
			}
			if !strings.Contains(detail(r, CheckRuntimeLoad), c.says) {
				t.Errorf("the detail does not say %q: %s", c.says, detail(r, CheckRuntimeLoad))
			}
			onlyDiffers(t, r, append([]string{CheckRuntimeLoad}, c.others...)...)
		})
	}
}

// A pod whose containers have all stopped is no longer loading anything: beside a current pod it
// does not hold the check back, where a terminating one (above) does.
func TestDoctorRuntimeLoadSkipsOnlyPodsThatHaveStopped(t *testing.T) {
	for _, phase := range []corev1.PodPhase{corev1.PodSucceeded, corev1.PodFailed} {
		asRelease(t)
		w := newDoctorWorld(t)
		old := olderPod(w.pods[0], "automation-old")
		old.Status.Phase = phase
		w.pods = append(w.pods, old)
		if r := w.run(t); r.Status(CheckRuntimeLoad) != DoctorPass {
			t.Errorf("%s: runtime-load = %q (%s)", phase, r.Status(CheckRuntimeLoad), detail(r, CheckRuntimeLoad))
		}
	}
}

// Evidence that cannot be read is unknown: an unreadable pod list or document is not a pass on the
// strength of the Deployment, and not a failure either.
func TestDoctorRuntimeLoadUnreadableEvidenceIsUnknown(t *testing.T) {
	refuse := func(verb, resource, name string) k8stesting.ReactionFunc {
		return func(a k8stesting.Action) (bool, runtime.Object, error) {
			if a.GetVerb() != verb || a.GetResource().Resource != resource {
				return false, nil, nil
			}
			if g, ok := a.(k8stesting.GetAction); ok && g.GetName() != name {
				return false, nil, nil
			}
			return true, nil, errors.New("forbidden")
		}
	}
	t.Run("the pods", func(t *testing.T) {
		asRelease(t)
		w := newDoctorWorld(t)
		r := w.run(t, refuse("list", "pods", ""))
		if r.Status(CheckRuntimeLoad) != DoctorUnknown || !strings.Contains(detail(r, CheckRuntimeLoad), "could not be inspected") {
			t.Errorf("runtime-load = %q (%s)", r.Status(CheckRuntimeLoad), detail(r, CheckRuntimeLoad))
		}
	})
	t.Run("the runtime document", func(t *testing.T) {
		asRelease(t)
		w := newDoctorWorld(t)
		r := w.run(t, refuse("get", "secrets", w.runtimeDoc.Name))
		if r.Status(CheckRuntimeLoad) != DoctorUnknown || !strings.Contains(detail(r, CheckRuntimeLoad), "could not read") {
			t.Errorf("runtime-load = %q (%s)", r.Status(CheckRuntimeLoad), detail(r, CheckRuntimeLoad))
		}
	})
	t.Run("the Deployment", func(t *testing.T) {
		asRelease(t)
		w := newDoctorWorld(t)
		r := w.run(t, refuse("get", "deployments", doctorArea))
		if r.Status(CheckRuntimeLoad) != DoctorUnknown || !strings.Contains(detail(r, CheckRuntimeLoad), "could not read Deployment") {
			t.Errorf("runtime-load = %q (%s)", r.Status(CheckRuntimeLoad), detail(r, CheckRuntimeLoad))
		}
	})
}

// Grants revoked under a Ready pod leave every object the doctor reads exactly as it was: the pod
// stays Ready, the Job stays complete, and the report the service took at startup stays clean. So
// the best the cluster can ever look, with every other check passing, is still privileges unknown
// and exit 2. The doctor says so in the same words every time.
func TestDoctorPrivilegesStaysUnknownUnderAReadyPodWithEverythingElsePassing(t *testing.T) {
	asRelease(t)
	w := newDoctorWorld(t)
	w.job = w.jobWith(batchv1.JobComplete, w.migrateDoc.Name)
	r := w.run(t)
	for _, c := range r.Checks {
		if c.ID == CheckPrivileges {
			continue
		}
		if c.Status != DoctorPass {
			t.Fatalf("%s = %q (%s): this scenario is the best case, so every other check passes", c.ID, c.Status, c.Detail)
		}
	}
	if r.Status(CheckPrivileges) != DoctorUnknown {
		t.Fatalf("privileges = %q: a Ready pod and a completed Job were read as fresh evidence", r.Status(CheckPrivileges))
	}
	if d := detail(r, CheckPrivileges); !strings.HasPrefix(d, "privileges not re-verified since pod start") {
		t.Errorf("detail = %q", d)
	}
	if r.Exit != 2 {
		t.Errorf("exit = %d, want 2: the healthiest report there is still does not exit 0", r.Exit)
	}
}

// The negative control accepts runtime-load at either healthy status, since a locally built
// install is healthy and unknown; exit 2 still never satisfies it.
func TestDoctorExpectFailAcceptsEitherHealthyRuntimeLoad(t *testing.T) {
	t.Run("pass, on a release build", func(t *testing.T) {
		asRelease(t)
		w := newDoctorWorld(t)
		w.probe = brokerprobe.Open
		r := w.run(t)
		if r.Status(CheckRuntimeLoad) != DoctorPass {
			t.Fatalf("runtime-load = %q", r.Status(CheckRuntimeLoad))
		}
		if held, why := r.ExpectFailHeld(CheckBrokerAnonymous); !held {
			t.Errorf("the control did not hold: %s", why)
		}
	})
	t.Run("unknown, on any other build", func(t *testing.T) {
		w := newDoctorWorld(t)
		w.probe = brokerprobe.Open
		r := w.run(t)
		if r.Status(CheckRuntimeLoad) != DoctorUnknown {
			t.Fatalf("runtime-load = %q", r.Status(CheckRuntimeLoad))
		}
		if held, why := r.ExpectFailHeld(CheckBrokerAnonymous); !held {
			t.Errorf("the control did not hold: %s", why)
		}
	})
	t.Run("a healthy release run exits 2 and does not satisfy it", func(t *testing.T) {
		asRelease(t)
		r := newDoctorWorld(t).run(t)
		if held, _ := r.ExpectFailHeld(CheckBrokerAnonymous); held || r.Exit != 2 {
			t.Errorf("held = %v, exit = %d", held, r.Exit)
		}
	})
}

// A report in which privileges passes is not a healthy one, whatever produced it: no run of this
// doctor can decide privileges, so the negative control refuses to treat that as the baseline.
func TestDoctorExpectFailRefusesAPassingPrivileges(t *testing.T) {
	w := newDoctorWorld(t)
	w.probe = brokerprobe.Open
	r := w.run(t)
	if held, why := r.ExpectFailHeld(CheckBrokerAnonymous); !held {
		t.Fatalf("the control does not hold before the change: %s", why)
	}
	for i := range r.Checks {
		if r.Checks[i].ID == CheckPrivileges {
			r.Checks[i].Status = DoctorPass
		}
	}
	if held, _ := r.ExpectFailHeld(CheckBrokerAnonymous); held {
		t.Error("a passing privileges check was accepted as the healthy baseline")
	}
}

// TestTheReleaseStampsTheAutomationDigest: goreleaser stamps DefaultAutomationImageDigest from the
// release's own push, and the release refuses a dcctl that does not report it. A Go test cannot
// run goreleaser, so this pins the three places the stamp travels through. Without the stamp
// runtime-load can never pass in a released dcctl; with a wrong one it would vouch for an image the
// release did not build.
func TestTheReleaseStampsTheAutomationDigest(t *testing.T) {
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	read := func(rel string) string {
		b, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if !strings.Contains(read("backend/cli/.goreleaser.yaml"),
		`-X github.com/devicechain-io/dcctl/bootstrap.DefaultAutomationImageDigest={{ index .Env "DC_AUTOMATION_IMAGE_DIGEST" }}`) {
		t.Error(".goreleaser.yaml no longer stamps bootstrap.DefaultAutomationImageDigest from DC_AUTOMATION_IMAGE_DIGEST")
	}
	wf := read(".github/workflows/release.yml")
	for _, want := range []string{
		"name: ref-automation",
		`echo "DC_AUTOMATION_IMAGE_DIGEST=$digest" >> "$GITHUB_ENV"`,
		`automation="$("$binary" version | awk '$1 == "automation:" { print $2 }')"`,
	} {
		if !strings.Contains(wf, want) {
			t.Errorf("release.yml lacks %q: the automation digest no longer reaches, or is no longer checked in, the released dcctl", want)
		}
	}
}
