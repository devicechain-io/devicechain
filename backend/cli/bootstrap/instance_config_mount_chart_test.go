// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"helm.sh/helm/v3/pkg/releaseutil"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/yaml"
)

// The oldest overlapping pod against the candidate mounts.
//
// A rolling upgrade restarts pods of the PREVIOUS release under the new release's Secrets: a
// node drain, an eviction or a crash brings one back while the new ReplicaSet is still
// rolling, and it starts from whatever its own pod template names. The pods that matter here
// are the ones the new chart renders, read by the oldest loader still supported for overlap:
// that loader knows only /etc/dci-config/instance and decodes it strictly. So each workload's
// projection is resolved the way the kubelet would (its volume, its items, its mount path)
// against the Secrets the cluster holds after staging (the supplier's canonical Secret, never
// changed, and dcctl's versioned copy) and the file it finds is judged by the old loader's key
// set (testdata/instance_config_keys_v1.13.0.json, until the final v1.14.0 snapshot is
// pinned), by the current strict loader, and for the replay key in any spelling.

type mountedWorkload struct {
	kind, name, area string
	pod              corev1.PodSpec
}

func mountedWorkloads(t *testing.T, manifest string) []mountedWorkload {
	t.Helper()
	var out []mountedWorkload
	for _, doc := range releaseutil.SplitManifests(manifest) {
		var obj struct {
			Kind     string `json:"kind"`
			Metadata struct {
				Name   string            `json:"name"`
				Labels map[string]string `json:"labels"`
			} `json:"metadata"`
			Spec struct {
				Template corev1.PodTemplateSpec `json:"template"`
			} `json:"spec"`
		}
		if err := yaml.Unmarshal([]byte(doc), &obj); err != nil {
			continue
		}
		if obj.Kind != "Deployment" && obj.Kind != "Job" {
			continue
		}
		out = append(out, mountedWorkload{kind: obj.Kind, name: obj.Metadata.Name,
			area: obj.Metadata.Labels["devicechain.io/functional-area"], pod: obj.Spec.Template.Spec})
	}
	return out
}

// projectedInstanceFile is the file a container finds at /etc/dci-config/instance, read from
// secrets (name -> entry -> bytes). ok is false when the workload mounts no instance
// document; err names a projection the cluster cannot satisfy.
func projectedInstanceFile(w mountedWorkload, secrets map[string]map[string][]byte) (secret string, doc []byte, ok bool, err error) {
	if len(w.pod.Containers) == 0 {
		return "", nil, false, nil
	}
	for _, mount := range w.pod.Containers[0].VolumeMounts {
		if mount.MountPath != "/etc/dci-config" {
			continue
		}
		for _, volume := range w.pod.Volumes {
			if volume.Name != mount.Name || volume.Secret == nil {
				continue
			}
			src := volume.Secret
			data, found := secrets[src.SecretName]
			if !found {
				return src.SecretName, nil, true, fmt.Errorf("%s %s mounts Secret %s, which does not exist", w.kind, w.name, src.SecretName)
			}
			if len(src.Items) == 0 {
				return src.SecretName, data["instance"], true, nil
			}
			for _, item := range src.Items {
				if path.Join(mount.MountPath, item.Path) == "/etc/dci-config/instance" {
					raw, found := data[item.Key]
					if !found {
						return src.SecretName, nil, true, fmt.Errorf("%s %s mounts entry %s of Secret %s, which has no such entry", w.kind, w.name, item.Key, src.SecretName)
					}
					return src.SecretName, raw, true, nil
				}
			}
		}
	}
	return "", nil, false, nil
}

// judgeOldPodDocument is what the oldest overlapping loader makes of a mounted document.
func judgeOldPodDocument(snapshot v130ConfigSnapshot, raw []byte, wantsKey bool) error {
	scan, err := scanFailedReplayDocument(raw)
	if err != nil {
		return err
	}
	if scan.occurrences != 0 {
		return fmt.Errorf("carries infrastructure.messaging.failedEventReplay")
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return err
	}
	if paths := unknownV130ConfigPaths(doc, snapshot.Tree, snapshot.Retired, ""); len(paths) != 0 {
		return fmt.Errorf("the old loader refuses keys %s", strings.Join(paths, ", "))
	}
	if err := core.LoadConfiguration(raw, &config.InstanceConfiguration{}); err != nil {
		return err
	}
	keys, err := documentRootKeys(raw)
	if err != nil {
		return err
	}
	switch {
	case wantsKey && !slices.Equal(keys, []string{testRootKey}):
		return fmt.Errorf("a key-using area does not find the original root key")
	case !wantsKey && len(keys) != 0:
		return fmt.Errorf("a key-free area receives the root key")
	}
	return nil
}

func gitopsReleaseValues(checksum, mount string) map[string]interface{} {
	vals := externalValues(checksum)
	if mount != "" {
		vals["instance"].(map[string]interface{})["configMountSecret"] = mount
	}
	return vals
}

func TestOldestOverlappingPodStartsOnTheCandidateMount(t *testing.T) {
	snapshot := loadV130ConfigSnapshot(t)
	ch := chartForTest(t)
	keyAreas := strings.Split("user-management,notification-management,outbound-connectors,ai-inference,update-management,device-management,event-sources,dashboard-management", ",")

	// The supplier's Secret still carries the replay key, explicitly false, in both entries.
	supplied := editDocument(t, gitopsInstanceDocument(t), withReplayFalse)
	canonical, rootKey, _ := gitopsSecrets(t, supplied)
	canonical.Data[instanceRuntimeConfigKey] = editDocument(t, canonical.Data[instanceRuntimeConfigKey], withReplayFalse)
	sum := instanceConfigChecksum(canonical.Data[instanceRuntimeConfigKey])
	check, err := checkInstanceConfigSecret(gitopsInstance, canonical, rootKey, sum)
	if err != nil {
		t.Fatal(err)
	}
	if !check.Sanitise {
		t.Fatal("the replay key did not ask for a versioned mount")
	}
	cluster := map[string]map[string][]byte{
		canonical.Name:    canonical.Data,
		check.MountSecret: check.mountData,
	}

	judge := func(t *testing.T, manifest string) (judged int, failures []string) {
		t.Helper()
		for _, w := range mountedWorkloads(t, manifest) {
			secret, doc, ok, err := projectedInstanceFile(w, cluster)
			if !ok {
				continue
			}
			label := w.kind + " " + w.name
			if err != nil {
				failures = append(failures, err.Error())
				continue
			}
			if strings.HasPrefix(secret, canonical.Name+"-") && secret != check.MountSecret {
				continue // an area-bound or per-purpose Secret, out of scope here
			}
			judged++
			if err := judgeOldPodDocument(snapshot, doc, w.kind == "Deployment" && slices.Contains(keyAreas, w.area)); err != nil {
				failures = append(failures, fmt.Sprintf("%s (Secret %s): %v", label, secret, err))
			}
		}
		return judged, failures
	}

	t.Run("candidate mount", func(t *testing.T) {
		manifest, err := renderChartClientSide(t.Context(), ch, gitopsReleaseValues(sum, check.MountSecret))
		if err != nil {
			t.Fatal(err)
		}
		judged, failures := judge(t, manifest)
		if len(failures) != 0 {
			t.Fatalf("an old pod restarted on the candidate mounts would not start:\n%s", strings.Join(failures, "\n"))
		}
		if judged < 10 {
			t.Fatalf("only %d workloads judged; the default profile mounts the instance document in many more", judged)
		}
		if strings.Contains(manifest, "secretName: "+canonical.Name+"\n") || strings.Contains(manifest, "secretName: \""+canonical.Name+"\"") {
			t.Fatal("a workload still mounts the canonical Secret while a versioned mount is set")
		}
	})

	// The negative control: the same Secret without the versioned mount reaches old pods with
	// the replay key, and the judge says so. Without this the test above could pass by
	// judging nothing that mattered.
	t.Run("control: canonical mount", func(t *testing.T) {
		manifest, err := renderChartClientSide(t.Context(), ch, gitopsReleaseValues(sum, ""))
		if err != nil {
			t.Fatal(err)
		}
		if _, failures := judge(t, manifest); len(failures) == 0 {
			t.Fatal("the judge passed old pods reading the replay key from the canonical Secret")
		}
	})

	// A runtime entry the check would have refused, planted into the copy, is caught by the
	// judge too: the old pods read instance-runtime, not only instance.
	t.Run("control: bad runtime entry in the mount", func(t *testing.T) {
		manifest, err := renderChartClientSide(t.Context(), ch, gitopsReleaseValues(sum, check.MountSecret))
		if err != nil {
			t.Fatal(err)
		}
		saved := cluster[check.MountSecret][instanceRuntimeConfigKey]
		defer func() { cluster[check.MountSecret][instanceRuntimeConfigKey] = saved }()
		cluster[check.MountSecret][instanceRuntimeConfigKey] = editDocument(t, saved, func(d map[string]any) { d["plantedKey"] = true })
		if _, failures := judge(t, manifest); len(failures) == 0 {
			t.Fatal("the judge passed a bad instance-runtime entry")
		}
	})
}

// The value is additive and narrow: it is honoured only beside instance.existingSecret, only
// in the shape dcctl stages, and it can never be written by extraSecrets.
func TestConfigMountSecretValueRefusals(t *testing.T) {
	ch := chartForTest(t)
	good := "dci-dctest-config-mount-0123456789abcdef"
	for _, tc := range []struct {
		name string
		vals func() map[string]interface{}
		want string
	}{
		{"without existingSecret", func() map[string]interface{} {
			v := inlineValues()
			v["instance"].(map[string]interface{})["configMountSecret"] = good
			return v
		}, "instance.configMountSecret is set without instance.existingSecret"},
		{"another instance's copy", func() map[string]interface{} {
			return gitopsReleaseValues(digest("a"), "dci-other-config-mount-0123456789abcdef")
		}, "instance.configMountSecret must be"},
		{"the canonical name", func() map[string]interface{} {
			return gitopsReleaseValues(digest("a"), "dci-dctest-config")
		}, "/instance/configMountSecret"},
		{"not hex", func() map[string]interface{} {
			return gitopsReleaseValues(digest("a"), "dci-dctest-config-mount-0123456789ABCDEF")
		}, "/instance/configMountSecret"},
		{"written by extraSecrets", func() map[string]interface{} {
			v := gitopsReleaseValues(digest("a"), good)
			v["extraSecrets"] = []interface{}{map[string]interface{}{"name": good, "stringData": map[string]interface{}{"instance": "{}"}}}
			return v
		}, "reserved Secret " + good},
		{"its instance entry projected by extraEnv", func() map[string]interface{} {
			v := gitopsReleaseValues(digest("a"), good)
			v["functionalAreas"] = map[string]interface{}{"device-state": map[string]interface{}{"extraEnv": []interface{}{
				map[string]interface{}{"name": "PLANTED", "valueFrom": map[string]interface{}{
					"secretKeyRef": map[string]interface{}{"name": good, "key": "instance"}}}}}}
			return v
		}, "references Secret " + good},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := renderChartClientSide(t.Context(), ch, tc.vals())
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want a refusal containing %q, got %v", tc.want, err)
			}
			if strings.Contains(err.Error(), "ADR-") {
				t.Fatal("a printed refusal cites an internal decision record")
			}
		})
	}
	// The counterweight: the shape dcctl stages renders.
	if _, err := renderChartClientSide(t.Context(), ch, gitopsReleaseValues(digest("a"), good)); err != nil {
		t.Fatalf("the staged shape was refused: %v", err)
	}
}

// Unset, the value changes nothing: a release that does not set it renders byte for byte as
// before, so an older dcctl's values and a GitOps release that never stages a copy keep their
// exact pod templates (and roll nothing on this upgrade).
func TestConfigMountSecretUnsetRendersAsBefore(t *testing.T) {
	ch := chartForTest(t)
	without, err := renderChartClientSide(t.Context(), ch, gitopsReleaseValues(digest("a"), ""))
	if err != nil {
		t.Fatal(err)
	}
	empty := gitopsReleaseValues(digest("a"), "")
	empty["instance"].(map[string]interface{})["configMountSecret"] = ""
	with, err := renderChartClientSide(t.Context(), ch, empty)
	if err != nil {
		t.Fatal(err)
	}
	if without != with {
		t.Fatal("an empty instance.configMountSecret changed the render")
	}
	if strings.Contains(without, "-config-mount-") {
		t.Fatal("a release without a versioned mount names one")
	}
}
