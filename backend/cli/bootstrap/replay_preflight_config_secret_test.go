// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8stesting "k8s.io/client-go/testing"
)

var (
	replayRunConfigOnce sync.Once
	replayRunConfig     map[string][]byte
)

// replayRunConfigSecrets is the instance config Secret pair of the preflight's healthy
// instance: both entries, derived from one chart-rendered document, and the root-key Secret.
func replayRunConfigSecrets() (config, rootKey *corev1.Secret) {
	replayRunConfigOnce.Do(func() {
		ch, err := loadEmbeddedChart()
		if err != nil {
			panic(err)
		}
		doc, err := renderInstanceConfigDocument(context.Background(), ch, map[string]interface{}{"instance": map[string]interface{}{
			"id":     replayRunInstance,
			"config": map[string]interface{}{"infrastructure": map[string]interface{}{"secrets": map[string]interface{}{"rootKey": testRootKey}}},
		}})
		if err != nil {
			panic(err)
		}
		runtime, err := instanceRuntimeDocument(doc)
		if err != nil {
			panic(err)
		}
		replayRunConfig = map[string][]byte{"instance": doc, instanceRuntimeConfigKey: runtime}
	})
	ns := InstanceNamespace(replayRunInstance)
	config = &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: instanceConfigSecretName(replayRunInstance), Namespace: ns},
		Data: map[string][]byte{"instance": slices.Clone(replayRunConfig["instance"]), instanceRuntimeConfigKey: slices.Clone(replayRunConfig[instanceRuntimeConfigKey])}}
	rootKey = &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: rootKeySecretName(replayRunInstance), Namespace: ns},
		Data: map[string][]byte{rootKeySecretKey: []byte(testRootKey)}}
	return config, rootKey
}

func replayRunConfigSum() string {
	config, _ := replayRunConfigSecrets()
	return instanceConfigChecksum(config.Data[instanceRuntimeConfigKey])
}

// replaceSecret swaps a Secret in the fake cluster before the run, out of the recorded actions.
func (c *replayRunCase) replaceSecret(t *testing.T, s *corev1.Secret) {
	t.Helper()
	if err := c.kube.Tracker().Update(corev1.SchemeGroupVersion.WithResource("secrets"), s, s.Namespace); err != nil {
		t.Fatal(err)
	}
}

func configSecretBlockers(r ReplayPreflightResult) []ReplayPreflightBlocker {
	var out []ReplayPreflightBlocker
	for _, b := range r.Blockers {
		if b.Reason == ReplayConfigSecretInvalid {
			out = append(out, b)
		}
	}
	return out
}

// The preflight judges the instance config Secret with both entries against the digest the
// running workloads were rolled with, and a bad one blocks. Each case leaves the cluster
// unwritten. The runtime-entry cases are the planted "validated only the instance entry"
// defect; the healthy run (TestReplayPreflightRunHealthyInstanceIsReadyButLocked) is the
// negative control.
func TestReplayPreflightRunJudgesTheInstanceConfigSecret(t *testing.T) {
	for _, tc := range []struct {
		name  string
		plant func(t *testing.T, c *replayRunCase)
		want  string
	}{
		{"bad runtime entry", func(t *testing.T, c *replayRunCase) {
			config, _ := replayRunConfigSecrets()
			config.Data[instanceRuntimeConfigKey] = editDocument(t, config.Data[instanceRuntimeConfigKey], func(d map[string]any) { d["plantedKey"] = 1 })
			c.replaceSecret(t, config)
		}, "entry instance-runtime is a document the services will refuse"},
		{"runtime entry missing", func(t *testing.T, c *replayRunCase) {
			config, _ := replayRunConfigSecrets()
			delete(config.Data, instanceRuntimeConfigKey)
			c.replaceSecret(t, config)
		}, "no instance-runtime entry"},
		{"checksum mismatch", func(t *testing.T, c *replayRunCase) {
			config, _ := replayRunConfigSecrets()
			config.Data[instanceRuntimeConfigKey] = append(config.Data[instanceRuntimeConfigKey], '\n')
			c.replaceSecret(t, config)
		}, "has sha256"},
		{"root key differs", func(t *testing.T, c *replayRunCase) {
			_, rootKey := replayRunConfigSecrets()
			rootKey.Data[rootKeySecretKey] = []byte(strings.Repeat("A", 43) + "=")
			c.replaceSecret(t, rootKey)
		}, "have different root keys"},
		{"config Secret missing", func(t *testing.T, c *replayRunCase) {
			config, _ := replayRunConfigSecrets()
			if err := c.kube.Tracker().Delete(corev1.SchemeGroupVersion.WithResource("secrets"), config.Namespace, config.Name); err != nil {
				t.Fatal(err)
			}
		}, "not found"},
		{"workloads disagree on the digest", func(t *testing.T, c *replayRunCase) {
			d, err := c.kube.AppsV1().Deployments(InstanceNamespace(replayRunInstance)).Get(t.Context(), "event-sources", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			d.Spec.Template.Annotations[instanceSecretChecksumAnnotation] = digest("other")
			if err := c.kube.Tracker().Update(schemeDeployments, d, d.Namespace); err != nil {
				t.Fatal(err)
			}
		}, "between two configurations"},
		{"no digest annotation", func(t *testing.T, c *replayRunCase) {
			d, err := c.kube.AppsV1().Deployments(InstanceNamespace(replayRunInstance)).Get(t.Context(), "device-management", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			delete(d.Spec.Template.Annotations, instanceSecretChecksumAnnotation)
			if err := c.kube.Tracker().Update(schemeDeployments, d, d.Namespace); err != nil {
				t.Fatal(err)
			}
		}, "states no checksum/instance-secret annotation"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newReplayRunCase()
			c.probes = passingReplayProbes()
			tc.plant(t, c)
			c.kube.ClearActions()
			got, err := c.run(t)
			if err != nil {
				t.Fatal(err)
			}
			blockers := configSecretBlockers(got)
			if got.Ready || len(blockers) != 1 || !strings.Contains(blockers[0].Detail, tc.want) {
				t.Fatalf("want one %s blocker containing %q, got %+v", ReplayConfigSecretInvalid, tc.want, got.Blockers)
			}
			if got.ConfigMount != nil {
				t.Fatal("a refused Secret still names a mount")
			}
			c.assertReadOnly(t)
		})
	}
}

// A Secret that passes but still carries the replay key (false) is not a blocker: the
// preflight names the versioned copy activation would stage, and stages nothing.
func TestReplayPreflightRunNamesTheVersionedMount(t *testing.T) {
	c := newReplayRunCase()
	c.probes = passingReplayProbes()
	config, _ := replayRunConfigSecrets()
	config.Data["instance"] = editDocument(t, config.Data["instance"], withReplayFalse)
	c.replaceSecret(t, config)
	c.kube.ClearActions()
	got, err := c.run(t)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Ready || len(got.Blockers) != 0 {
		t.Fatalf("a sanitisable Secret blocked: %+v", got.Blockers)
	}
	if got.ConfigMount == nil || !strings.HasPrefix(got.ConfigMount.Secret, "dci-"+replayRunInstance+"-config-mount-") {
		t.Fatalf("no versioned mount named: %+v", got.ConfigMount)
	}
	c.assertReadOnly(t)
}

// An API failure reading the Secret is an error, never a pass and never a blocker that reads
// like a verdict on the Secret.
func TestReplayPreflightRunConfigSecretReadFailureIsAnError(t *testing.T) {
	c := newReplayRunCase()
	c.probes = passingReplayProbes()
	c.kube.PrependReactor("get", "secrets", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errForbidden
	})
	if _, err := c.run(t); err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Fatalf("want the read failure, got %v", err)
	}
}

var (
	schemeDeployments = appsv1.SchemeGroupVersion.WithResource("deployments")
	errForbidden      = apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, "dci-replay-run-config", errors.New("denied"))
)

// A transport failure reading the Secret carries no Kubernetes status. It is still an error:
// read as a verdict it would tell the operator to fix a Secret that is fine.
func TestReplayPreflightRunConfigSecretTransportFailureIsAnError(t *testing.T) {
	c := newReplayRunCase()
	c.probes = passingReplayProbes()
	c.kube.PrependReactor("get", "secrets", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, io.ErrUnexpectedEOF
	})
	got, err := c.run(t)
	if err == nil || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("want the transport failure as an error, got %v with blockers %+v", err, got.Blockers)
	}
}

// mountInstanceConfig points every required area's pods at name, as the chart does under
// instance.configMountSecret.
func (c *replayRunCase) mountInstanceConfig(t *testing.T, name string) {
	t.Helper()
	for _, area := range replayRunAreas {
		d, err := c.kube.AppsV1().Deployments(InstanceNamespace(replayRunInstance)).Get(t.Context(), area, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		// "" mounts none: the volume is gone.
		var volumes []corev1.Volume
		if name != "" {
			volumes = []corev1.Volume{instanceConfigVolume(name)}
		}
		d.Spec.Template.Spec.Volumes = volumes
		if err := c.kube.Tracker().Update(schemeDeployments, d, d.Namespace); err != nil {
			t.Fatal(err)
		}
		// The rollout is complete: the current ReplicaSet and its Pod carry the same template.
		rs, err := c.kube.AppsV1().ReplicaSets(d.Namespace).Get(t.Context(), area+"-current", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		rs.Spec.Template.Spec.Volumes = volumes
		if err := c.kube.Tracker().Update(appsv1.SchemeGroupVersion.WithResource("replicasets"), rs, rs.Namespace); err != nil {
			t.Fatal(err)
		}
		pod, err := c.kube.CoreV1().Pods(d.Namespace).Get(t.Context(), area+"-0", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		pod.Spec.Volumes = volumes
		if err := c.kube.Tracker().Update(corev1.SchemeGroupVersion.WithResource("pods"), pod, pod.Namespace); err != nil {
			t.Fatal(err)
		}
	}
}

// The digest the workloads state is the canonical Secret's, but a workload under
// instance.configMountSecret reads the copy. The preflight judges the copy the pods actually
// mount: it must be the copy of the canonical content as it is now, immutable, holding exactly
// that content. A workload that mounts no instance config Secret, or a Secret that is neither,
// runs a configuration nothing judged. Mounting the current copy, or the canonical Secret
// itself, is the control.
func TestReplayPreflightRunJudgesTheMountedCopy(t *testing.T) {
	config, rootKey := replayRunConfigSecrets()
	config.Data["instance"] = editDocument(t, config.Data["instance"], withReplayFalse)
	current, err := checkInstanceConfigSecret(replayRunInstance, config, rootKey, replayRunConfigSum())
	if err != nil {
		t.Fatal(err)
	}
	ns := InstanceNamespace(replayRunInstance)
	immutable, mutable := true, false
	copyOf := func(name string, data map[string][]byte, imm *bool) *corev1.Secret {
		return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}, Immutable: imm, Data: data}
	}
	// A stale copy: an older document, with another log level, under its own content name.
	stale, staleKey := replayRunConfigSecrets()
	stale.Data["instance"] = editDocument(t, stale.Data["instance"], func(d map[string]any) {
		withReplayFalse(d)
		d["infrastructure"].(map[string]any)["logging"] = map[string]any{"level": "warn"}
	})
	staleRuntime, err := instanceRuntimeDocument(stale.Data["instance"])
	if err != nil {
		t.Fatal(err)
	}
	stale.Data[instanceRuntimeConfigKey] = staleRuntime
	old, err := checkInstanceConfigSecret(replayRunInstance, stale, staleKey, instanceConfigChecksum(staleRuntime))
	if err != nil {
		t.Fatal(err)
	}
	if old.MountSecret == current.MountSecret {
		t.Fatal("fixture: the stale copy has the current copy's name")
	}
	tampered := maps.Clone(current.mountData)
	tampered[instanceRuntimeConfigKey] = old.mountData[instanceRuntimeConfigKey]

	for _, tc := range []struct {
		name  string
		mount string
		plant []*corev1.Secret
		want  string // "" is a pass
	}{
		{"canonical Secret mounted", instanceConfigSecretName(replayRunInstance), nil, ""},
		{"current copy mounted", current.MountSecret, []*corev1.Secret{copyOf(current.MountSecret, current.mountData, &immutable)}, ""},
		{"stale copy mounted", old.MountSecret, []*corev1.Secret{copyOf(old.MountSecret, old.mountData, &immutable)}, "is not the copy of the instance config Secret as it is now"},
		{"current copy missing", current.MountSecret, nil, "does not exist"},
		{"current copy mutable", current.MountSecret, []*corev1.Secret{copyOf(current.MountSecret, current.mountData, &mutable)}, "is not immutable"},
		{"current name, other content", current.MountSecret, []*corev1.Secret{copyOf(current.MountSecret, tampered, &immutable)}, "does not hold the instance config Secret's current content"},
		{"no instance config mounted", "", nil, "mounts no instance config Secret"},
		{"some other Secret mounted", "operator-config", []*corev1.Secret{copyOf("operator-config", current.mountData, &immutable)}, "is not the copy of the instance config Secret as it is now"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newReplayRunCase()
			c.probes = passingReplayProbes()
			c.replaceSecret(t, config)
			for _, s := range tc.plant {
				if err := c.kube.Tracker().Add(s); err != nil {
					t.Fatal(err)
				}
			}
			c.mountInstanceConfig(t, tc.mount)
			c.kube.ClearActions()
			got, err := c.run(t)
			if err != nil {
				t.Fatal(err)
			}
			blockers := configSecretBlockers(got)
			if tc.want == "" {
				if !got.Ready || len(blockers) != 0 {
					t.Fatalf("a correctly mounted instance blocked: %+v", got.Blockers)
				}
			} else if got.Ready || len(blockers) != 1 || !strings.Contains(blockers[0].Detail, tc.want) {
				t.Fatalf("want one %s blocker containing %q, got %+v", ReplayConfigSecretInvalid, tc.want, got.Blockers)
			}
			c.assertReadOnly(t)
		})
	}
}

// The live Pods judged are the ones that may still run the area: those its selector matches and
// those one of its ReplicaSets still controls (a Pod relabelled out of the selector keeps running
// until the ReplicaSet releases it). A Pod that has finished runs nothing; a Pod neither selected
// nor controlled is not the area's. Each case plants a second event-management Pod that mounts
// another Secret. A Pod of an older ReplicaSet mid-rollout mounts what its own template did, so
// its Secret is not compared with the current template's (the rollout check reports it), but its
// projection is still judged.
func TestReplayPreflightRunJudgesEveryLivePodOfTheArea(t *testing.T) {
	config, _ := replayRunConfigSecrets()
	ns := InstanceNamespace(replayRunInstance)
	for _, tc := range []struct {
		name  string
		older bool // the Pod belongs to an older ReplicaSet of the Deployment
		plant func(*corev1.Pod)
		want  string // "" is a pass
	}{
		{"selected and running", false, func(*corev1.Pod) {}, "has Pod event-management-planted, which mounts Secret operator-config"},
		{"relabelled out of the selector, still controlled", false, func(p *corev1.Pod) { p.Labels = map[string]string{"quarantined": "true"} },
			"has Pod event-management-planted, which mounts Secret operator-config"},
		{"of an older ReplicaSet, mounting what its template did", true, func(*corev1.Pod) {}, ""},
		{"of an older ReplicaSet, exposing the root key", true, func(p *corev1.Pod) {
			p.Spec.Volumes[0].Secret.SecretName, p.Spec.Volumes[0].Secret.Items = "dci-replay-run-config", nil
		}, "has Pod event-management-planted, which mounts every entry of Secret dci-replay-run-config"},
		{"of an older ReplicaSet, mounting another Secret and reading the root key by env", true, func(p *corev1.Pod) {
			p.Spec.Containers[0].Env = append(p.Spec.Containers[0].Env, corev1.EnvVar{Name: "FULL", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "dci-replay-run-config"}, Key: "instance"}}})
		}, "has Pod event-management-planted, which passes entry instance of Secret dci-replay-run-config"},
		{"neither selected nor controlled", false, func(p *corev1.Pod) { p.Labels, p.OwnerReferences = nil, nil }, ""},
		{"controlled by a ReplicaSet that is not the Deployment's", false, func(p *corev1.Pod) {
			p.Labels = nil
			p.OwnerReferences[0].Name, p.OwnerReferences[0].UID = "stray", "stray-rs"
		}, ""},
		{"failed", false, func(p *corev1.Pod) { p.Status.Phase = corev1.PodFailed }, ""},
		{"succeeded", false, func(p *corev1.Pod) { p.Status.Phase = corev1.PodSucceeded }, ""},
		{"pending", false, func(p *corev1.Pod) { p.Status.Phase = corev1.PodPending }, "has Pod event-management-planted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newReplayRunCase()
			c.probes = passingReplayProbes()
			c.replaceSecret(t, config)
			pod, err := c.kube.CoreV1().Pods(ns).Get(t.Context(), "event-management-0", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			pod = pod.DeepCopy()
			pod.Name, pod.UID = "event-management-planted", "event-management-planted-pod"
			pod.Spec.Volumes[0].Secret.SecretName = "operator-config"
			if tc.older {
				rs, err := c.kube.AppsV1().ReplicaSets(ns).Get(t.Context(), "event-management-current", metav1.GetOptions{})
				if err != nil {
					t.Fatal(err)
				}
				rs = rs.DeepCopy()
				rs.Name, rs.UID = "event-management-previous", "event-management-rs-previous"
				rs.Spec.Template.Spec.Volumes[0].Secret.SecretName = "operator-config"
				if err := c.kube.Tracker().Add(rs); err != nil {
					t.Fatal(err)
				}
				pod.OwnerReferences[0].Name, pod.OwnerReferences[0].UID = rs.Name, rs.UID
			}
			tc.plant(pod)
			if err := c.kube.Tracker().Add(pod); err != nil {
				t.Fatal(err)
			}
			c.kube.ClearActions()
			got, err := c.run(t)
			if err != nil {
				t.Fatal(err)
			}
			blockers := configSecretBlockers(got)
			if tc.want == "" {
				if len(blockers) != 0 {
					t.Fatalf("a Pod that is not the area's running Pod blocked: %+v", got.Blockers)
				}
			} else if got.Ready || len(blockers) != 1 || !strings.Contains(blockers[0].Detail, tc.want) {
				t.Fatalf("want one %s blocker containing %q, got %+v", ReplayConfigSecretInvalid, tc.want, got.Blockers)
			}
			c.assertReadOnly(t)
		})
	}
}

// secondVolume adds source as volume diagnostics, mounted in the area's container beside the
// document, as an admission webhook might.
func secondVolume(source corev1.VolumeSource) func(*corev1.PodSpec) {
	return func(s *corev1.PodSpec) {
		s.Volumes = append(s.Volumes, corev1.Volume{Name: "diagnostics", VolumeSource: source})
		s.Containers[0].VolumeMounts = append(s.Containers[0].VolumeMounts, corev1.VolumeMount{Name: "diagnostics", MountPath: "/etc/diagnostics"})
	}
}

// editPodSpecs applies edit to the pod template of each of areas (every required area when nil)
// and its rolled-out ReplicaSet and Pod, so the rollout stays complete. With podOnly, only the live
// Pod is edited, as an admission webhook would.
func (c *replayRunCase) editPodSpecs(t *testing.T, areas []string, podOnly bool, edit func(*corev1.PodSpec)) {
	t.Helper()
	ns := InstanceNamespace(replayRunInstance)
	if areas == nil {
		areas = replayRunAreas
	}
	for _, area := range areas {
		pod, err := c.kube.CoreV1().Pods(ns).Get(t.Context(), area+"-0", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		edit(&pod.Spec)
		if err := c.kube.Tracker().Update(corev1.SchemeGroupVersion.WithResource("pods"), pod, ns); err != nil {
			t.Fatal(err)
		}
		if podOnly {
			continue
		}
		d, err := c.kube.AppsV1().Deployments(ns).Get(t.Context(), area, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		edit(&d.Spec.Template.Spec)
		if err := c.kube.Tracker().Update(schemeDeployments, d, ns); err != nil {
			t.Fatal(err)
		}
		rs, err := c.kube.AppsV1().ReplicaSets(ns).Get(t.Context(), area+"-current", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		edit(&rs.Spec.Template.Spec)
		if err := c.kube.Tracker().Update(appsv1.SchemeGroupVersion.WithResource("replicasets"), rs, ns); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReplayParquetRootKey(t *testing.T) {
	const area = "event-management"
	enabled := corev1.EnvVar{Name: "DC_PARQUET_EXPORT", Value: "true"}
	for _, tc := range []struct {
		name string
		area string
		env  []corev1.EnvVar
		pass bool
	}{
		{"enabled", area, []corev1.EnvVar{enabled}, true},
		{"missing", area, nil, false},
		{"other area", "device-state", []corev1.EnvVar{enabled}, false},
		{"disabled", area, []corev1.EnvVar{{Name: enabled.Name, Value: "false"}}, false},
		{"wrong case", area, []corev1.EnvVar{{Name: enabled.Name, Value: "TRUE"}}, false},
		{"overridden", area, []corev1.EnvVar{enabled, {Name: enabled.Name, Value: "false"}}, false},
	} {
		for _, target := range []string{"Deployment", "Pod"} {
			t.Run(target+"/"+tc.name, func(t *testing.T) {
				objects := replayRunWorkload(tc.area, replayRunDigest)
				d := objects[0].(*appsv1.Deployment)
				pod := objects[2].(*corev1.Pod)
				spec := &d.Spec.Template.Spec
				if target == "Pod" {
					// Admission can change the Pod. A valid template cannot authorize its key.
					if tc.area == area && !tc.pass {
						spec.Volumes[0].Secret.Items[0].Key = "instance"
						spec.Containers[0].Env = []corev1.EnvVar{enabled}
					}
					spec = &pod.Spec
				}
				spec.Volumes[0].Secret.Items[0].Key = "instance"
				spec.Containers[0].Env = tc.env
				config, root := replayRunConfigSecrets()
				_, blocker, err := replayConfigSecret(t.Context(), fakeTypedWith(d, pod, config, root), replayRunInstance, []string{tc.area})
				if err != nil {
					t.Fatal(err)
				}
				if tc.pass {
					if blocker != nil {
						t.Fatalf("export blocked: %+v", blocker)
					}
					return
				}
				if blocker == nil || blocker.Reason != ReplayConfigSecretInvalid || !strings.Contains(blocker.Detail, "does not use the root key") ||
					strings.Contains(blocker.Detail, "has Pod "+pod.Name) != (target == "Pod") {
					t.Fatalf("want root key refusal for %s, got %+v", target, blocker)
				}
			})
		}
	}
}

// The Secret's name is not the whole projection. A pod reads <instanceConfigDir>/instance, so a
// template that maps another entry of the judged Secret there, mounts the volume elsewhere, or
// mounts something else over the path, runs a document nothing here read: a blocker. The chart's
// projections (either key-free or key-bearing entry, or the whole Secret) are the controls.
func TestReplayPreflightRunJudgesTheProjectionNotJustTheSecret(t *testing.T) {
	config, _ := replayRunConfigSecrets()
	config.Data["planted"] = []byte(`{"infrastructure":{}}`)
	items := func(key, path string) func(*corev1.PodSpec) {
		return func(s *corev1.PodSpec) { s.Volumes[0].Secret.Items = []corev1.KeyToPath{{Key: key, Path: path}} }
	}
	mounts := func(m ...corev1.VolumeMount) func(*corev1.PodSpec) {
		return func(s *corev1.PodSpec) { s.Containers[0].VolumeMounts = m }
	}
	other := corev1.Volume{Name: "planted", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}}
	// The required areas that use the root key (the chart projects them the instance entry) and
	// the one that does not (the chart projects it only instance-runtime).
	keyAreas, keyFree := []string{"device-management", "event-sources"}, []string{"event-management"}
	for _, tc := range []struct {
		name    string
		areas   []string // nil: every required area
		podOnly bool     // only the live Pod, as an admission webhook would
		edit    func(*corev1.PodSpec)
		want    string // "" is a pass
	}{
		{"chart projection, key-free entry", nil, false, func(*corev1.PodSpec) {}, ""},
		{"chart projection, key-bearing entry where the key is used", keyAreas, false, items("instance", "instance"), ""},
		{"whole Secret where the key is used", keyAreas, false, func(s *corev1.PodSpec) { s.Volumes[0].Secret.Items = nil }, ""},
		{"key-bearing entry where the key is not used", keyFree, false, items("instance", "instance"), "does not use the root key"},
		{"whole Secret where the key is not used", keyFree, false, func(s *corev1.PodSpec) { s.Volumes[0].Secret.Items = nil }, "mounts every entry"},
		{"the key-bearing entry at a second path where the key is not used", keyFree, true, func(s *corev1.PodSpec) {
			s.Volumes[0].Secret.Items = append(s.Volumes[0].Secret.Items, corev1.KeyToPath{Key: "instance", Path: "full-config"})
		}, "projects entry instance of Secret dci-replay-run-config, which holds the root key, at path full-config"},
		{"the key-bearing entry at a second path where the key is used", keyAreas, false, func(s *corev1.PodSpec) {
			s.Volumes[0].Secret.Items = append(s.Volumes[0].Secret.Items, corev1.KeyToPath{Key: "instance", Path: "full-config"})
		}, ""},
		{"the key-bearing entry through a second volume where the key is not used", keyFree, true,
			secondVolume(corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "dci-replay-run-config",
				Items: []corev1.KeyToPath{{Key: "instance", Path: "full-config"}}}}),
			"projects entry instance of Secret dci-replay-run-config, which holds the root key, at path full-config through volume diagnostics"},
		{"a copy mounted whole through a second volume where the key is not used", keyFree, true,
			secondVolume(corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "dci-replay-run-config-mount-0123456789abcdef"}}),
			"mounts every entry of Secret dci-replay-run-config-mount-0123456789abcdef through volume diagnostics"},
		{"the key-bearing entry through a projected volume where the key is not used", keyFree, true,
			secondVolume(corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{Sources: []corev1.VolumeProjection{{Secret: &corev1.SecretProjection{
				LocalObjectReference: corev1.LocalObjectReference{Name: "dci-replay-run-config"}, Items: []corev1.KeyToPath{{Key: "instance", Path: "k"}}}}}}}),
			"projects entry instance of Secret dci-replay-run-config, which holds the root key, at path k through volume diagnostics"},
		{"the key-bearing entry as an env var where the key is not used", keyFree, true, func(s *corev1.PodSpec) {
			s.Containers[0].Env = append(s.Containers[0].Env, corev1.EnvVar{Name: "FULL", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "dci-replay-run-config"}, Key: "instance"}}})
		}, "passes entry instance of Secret dci-replay-run-config, which holds the root key, to container event-management as FULL"},
		{"every entry through envFrom in an init container where the key is not used", keyFree, true, func(s *corev1.PodSpec) {
			s.InitContainers = append(s.InitContainers, corev1.Container{Name: "init", EnvFrom: []corev1.EnvFromSource{{
				SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "dci-replay-run-config"}}}}})
		}, "passes every entry of Secret dci-replay-run-config, its instance entry and the root key in it among them, to container init"},
		{"a staged copy through secretKeyRef on a live Pod", keyFree, true, func(s *corev1.PodSpec) {
			s.Containers[0].Env = append(s.Containers[0].Env, corev1.EnvVar{Name: "FULL", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "dci-replay-run-config-mount-0123456789abcdef"}, Key: "instance"}}})
		}, "passes entry instance of Secret dci-replay-run-config-mount-0123456789abcdef, which holds the root key, to container event-management as FULL"},
		{"a staged copy through envFrom on a live Pod", keyFree, true, func(s *corev1.PodSpec) {
			s.InitContainers = append(s.InitContainers, corev1.Container{Name: "init", EnvFrom: []corev1.EnvFromSource{{
				SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "dci-replay-run-config-mount-0123456789abcdef"}}}}})
		}, "passes every entry of Secret dci-replay-run-config-mount-0123456789abcdef, its instance entry and the root key in it among them, to container init"},
		{"the dedicated root-key Secret mounted whole where the key is not used", keyFree, false,
			secondVolume(corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "dci-replay-run-root-key"}}),
			"mounts every entry of Secret dci-replay-run-root-key through volume diagnostics"},
		{"the dedicated root-key entry through a projected volume on a live Pod", keyFree, true,
			secondVolume(corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{Sources: []corev1.VolumeProjection{{Secret: &corev1.SecretProjection{
				LocalObjectReference: corev1.LocalObjectReference{Name: "dci-replay-run-root-key"}, Items: []corev1.KeyToPath{{Key: "rootKey", Path: "k"}}}}}}}),
			"projects entry rootKey of Secret dci-replay-run-root-key, which holds the root key, at path k through volume diagnostics"},
		{"the dedicated root-key Secret projected whole on a live Pod", keyFree, true,
			secondVolume(corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{Sources: []corev1.VolumeProjection{{Secret: &corev1.SecretProjection{
				LocalObjectReference: corev1.LocalObjectReference{Name: "dci-replay-run-root-key"}}}}}}),
			"mounts every entry of Secret dci-replay-run-root-key through volume diagnostics"},
		{"the dedicated root-key entry as an optional env var on a live Pod", keyFree, true, func(s *corev1.PodSpec) {
			optional := true
			s.Containers[0].Env = append(s.Containers[0].Env, corev1.EnvVar{Name: "KEY", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "dci-replay-run-root-key"}, Key: "rootKey", Optional: &optional}}})
		}, "passes entry rootKey of Secret dci-replay-run-root-key, which holds the root key, to container event-management as KEY"},
		{"the dedicated root-key Secret through envFrom in an init container", keyFree, false, func(s *corev1.PodSpec) {
			s.InitContainers = append(s.InitContainers, corev1.Container{Name: "init", EnvFrom: []corev1.EnvFromSource{{
				SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "dci-replay-run-root-key"}}}}})
		}, "passes every entry of Secret dci-replay-run-root-key"},
		{"the dedicated root-key entry as an env var of an ephemeral container on a live Pod", keyFree, true, func(s *corev1.PodSpec) {
			s.EphemeralContainers = append(s.EphemeralContainers, corev1.EphemeralContainer{EphemeralContainerCommon: corev1.EphemeralContainerCommon{
				Name: "debug", Env: []corev1.EnvVar{{Name: "KEY", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: "dci-replay-run-root-key"}, Key: "rootKey"}}}}}})
		}, "passes entry rootKey of Secret dci-replay-run-root-key, which holds the root key, to container debug as KEY"},
		{"the dedicated root-key Secret where the key is used", keyAreas, false,
			secondVolume(corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "dci-replay-run-root-key"}}), ""},
		{"the key-free entry through a second volume where the key is not used", keyFree, false,
			secondVolume(corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "dci-replay-run-config",
				Items: []corev1.KeyToPath{{Key: instanceRuntimeConfigKey, Path: "runtime"}}}}), ""},
		{"another Secret mounted whole through a second volume where the key is not used", keyFree, false,
			secondVolume(corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "dci-replay-run-configuration"}}), ""},
		{"the whole Secret through a second volume where the key is used", keyAreas, false,
			secondVolume(corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "dci-replay-run-config"}}), ""},
		{"the key-bearing entry as an env var of an ephemeral container where the key is not used", keyFree, true, func(s *corev1.PodSpec) {
			s.EphemeralContainers = append(s.EphemeralContainers, corev1.EphemeralContainer{EphemeralContainerCommon: corev1.EphemeralContainerCommon{
				Name: "debug", Env: []corev1.EnvVar{{Name: "FULL", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: "dci-replay-run-config"}, Key: "instance"}}}}}})
		}, "passes entry instance of Secret dci-replay-run-config, which holds the root key, to container debug as FULL"},
		{"every entry through envFrom of an ephemeral container where the key is not used", keyFree, true, func(s *corev1.PodSpec) {
			s.EphemeralContainers = append(s.EphemeralContainers, corev1.EphemeralContainer{EphemeralContainerCommon: corev1.EphemeralContainerCommon{
				Name: "debug", EnvFrom: []corev1.EnvFromSource{{SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "dci-replay-run-config"}}}}}})
		}, "passes every entry of Secret dci-replay-run-config, its instance entry and the root key in it among them, to container debug"},
		{"a Secret named like a copy without a digest, mounted whole where the key is not used", keyFree, false,
			secondVolume(corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "dci-replay-run-config-mount-observability"}}), ""},
		{"a Secret named like a copy with an uppercase digest, mounted whole where the key is not used", keyFree, false,
			secondVolume(corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "dci-replay-run-config-mount-0123456789ABCDEF"}}), ""},
		{"another volume at the same cleaned path, after the projection", nil, false, func(s *corev1.PodSpec) {
			s.Volumes = append(s.Volumes, other)
			s.Containers[0].VolumeMounts = append(s.Containers[0].VolumeMounts, corev1.VolumeMount{Name: "planted", MountPath: instanceConfigDir + "/"})
		}, "mounts two volumes at /etc/dci-config"},
		{"another volume at the same cleaned path, before the projection", nil, false, func(s *corev1.PodSpec) {
			s.Volumes = append(s.Volumes, other)
			s.Containers[0].VolumeMounts = append([]corev1.VolumeMount{{Name: "planted", MountPath: instanceConfigDir + "/"}}, s.Containers[0].VolumeMounts...)
		}, "mounts two volumes at /etc/dci-config"},
		{"two entries at paths that clean to instance", nil, false, func(s *corev1.PodSpec) {
			s.Volumes[0].Secret.Items = []corev1.KeyToPath{{Key: instanceRuntimeConfigKey, Path: "instance"}, {Key: "planted", Path: "./instance"}}
		}, "projects 2 entries of Secret dci-replay-run-config at /etc/dci-config/instance"},
		{"a live Pod changed after its template", keyFree, true, items("planted", "instance"), `has Pod event-management-0, which projects entry "planted"`},
		{"a live Pod mounting another Secret", keyFree, true, func(s *corev1.PodSpec) { s.Volumes[0].Secret.SecretName = "operator-config" },
			"has Pod event-management-0, which mounts Secret operator-config"},
		{"a third entry mapped to instance", nil, false, items("planted", "instance"), `projects entry "planted"`},
		{"nothing mapped to instance", nil, false, items(instanceRuntimeConfigKey, "runtime"), "projects no entry"},
		{"a volume beside the document (the blob store)", nil, false, func(s *corev1.PodSpec) {
			s.Volumes = append(s.Volumes, other)
			s.Containers[0].VolumeMounts = append(s.Containers[0].VolumeMounts, corev1.VolumeMount{Name: "planted", MountPath: instanceConfigDir + "/blobs"})
		}, ""},
		{"a sidecar that does not see the document", nil, false, func(s *corev1.PodSpec) {
			s.Containers = append(s.Containers, corev1.Container{Name: "sidecar"})
		}, ""},
		{"no container mounts it", nil, false, mounts(), "has no container"},
		{"mounted elsewhere", nil, false, mounts(corev1.VolumeMount{Name: "instance-config", MountPath: "/etc/elsewhere"}), "has no container"},
		{"another volume over the document", nil, false, func(s *corev1.PodSpec) {
			s.Volumes = append(s.Volumes, other)
			s.Containers[0].VolumeMounts = append(s.Containers[0].VolumeMounts, corev1.VolumeMount{Name: "planted", MountPath: instanceConfigDir + "/instance"})
		}, "through volume planted mounted at /etc/dci-config/instance"},
		{"another volume at the path, the projection elsewhere", nil, false, func(s *corev1.PodSpec) {
			s.Volumes = append(s.Volumes, other)
			s.Containers[0].VolumeMounts = []corev1.VolumeMount{
				{Name: "instance-config", MountPath: "/etc/elsewhere"}, {Name: "planted", MountPath: instanceConfigDir}}
		}, "through volume planted mounted at /etc/dci-config"},
		{"another volume above the path, the projection nowhere", nil, false, func(s *corev1.PodSpec) {
			s.Volumes = append(s.Volumes, other)
			s.Containers[0].VolumeMounts = []corev1.VolumeMount{{Name: "planted", MountPath: "/etc"}}
		}, "through volume planted mounted at /etc"},
		{"the projection only in a sidecar", nil, false, func(s *corev1.PodSpec) {
			s.Volumes = append(s.Volumes, other)
			s.Containers = append(s.Containers, corev1.Container{Name: "sidecar", VolumeMounts: s.Containers[0].VolumeMounts})
			s.Containers[0].VolumeMounts = []corev1.VolumeMount{{Name: "planted", MountPath: "/etc"}}
		}, "through volume planted mounted at /etc"},
		{"the projection only in a sidecar, nothing in the area's container", nil, false, func(s *corev1.PodSpec) {
			s.Containers = append(s.Containers, corev1.Container{Name: "sidecar", VolumeMounts: s.Containers[0].VolumeMounts})
			s.Containers[0].VolumeMounts = nil
		}, "has no container"},
		{"a subPath of it", nil, false, mounts(corev1.VolumeMount{Name: "instance-config", MountPath: instanceConfigDir, SubPath: "planted"}), "through volume instance-config mounted at /etc/dci-config"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newReplayRunCase()
			c.probes = passingReplayProbes()
			c.replaceSecret(t, config)
			c.editPodSpecs(t, tc.areas, tc.podOnly, tc.edit)
			c.kube.ClearActions()
			got, err := c.run(t)
			if err != nil {
				t.Fatal(err)
			}
			blockers := configSecretBlockers(got)
			if tc.want == "" {
				if !got.Ready || len(blockers) != 0 {
					t.Fatalf("the chart's projection blocked: %+v", got.Blockers)
				}
			} else if got.Ready || len(blockers) != 1 || !strings.Contains(blockers[0].Detail, tc.want) {
				t.Fatalf("want one %s blocker containing %q, got %+v", ReplayConfigSecretInvalid, tc.want, got.Blockers)
			}
			c.assertReadOnly(t)
		})
	}
}

// rootKeyExposure finds the dedicated root-key Secret by deriving its name from the instance
// config Secret's; the two names must stay in step.
func TestRootKeyExposureDerivesTheDedicatedSecretName(t *testing.T) {
	for _, instance := range []string{"replay-run", "a", "config-config", "dci-x"} {
		spec := corev1.PodSpec{Volumes: []corev1.Volume{{Name: "k", VolumeSource: corev1.VolumeSource{
			Secret: &corev1.SecretVolumeSource{SecretName: rootKeySecretName(instance)}}}}}
		if rootKeyExposure(spec, instanceConfigSecretName(instance)) == "" {
			t.Fatalf("instance %q: the dedicated root-key Secret %s was not found", instance, rootKeySecretName(instance))
		}
	}
}
