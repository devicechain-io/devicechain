// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"strconv"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

// spoolPod is the part of a rendered Deployment the evidence spool is about.
type spoolPod struct {
	Metadata struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Spec struct {
		Template struct {
			Spec struct {
				Containers []struct {
					Env []struct {
						Name  string `json:"name"`
						Value string `json:"value"`
					} `json:"env"`
					VolumeMounts []struct {
						Name      string `json:"name"`
						MountPath string `json:"mountPath"`
						ReadOnly  bool   `json:"readOnly"`
					} `json:"volumeMounts"`
					SecurityContext struct {
						ReadOnlyRootFilesystem *bool `json:"readOnlyRootFilesystem"`
					} `json:"securityContext"`
				} `json:"containers"`
				Volumes []struct {
					Name     string `json:"name"`
					EmptyDir *struct {
						Medium    string `json:"medium"`
						SizeLimit string `json:"sizeLimit"`
					} `json:"emptyDir"`
				} `json:"volumes"`
			} `json:"spec"`
		} `json:"template"`
	} `json:"spec"`
}

// spoolFindings checks every Deployment of a manifest: device-management, and nothing else,
// has a disk-backed emptyDir of mib MiB mounted writable where DC_EVIDENCE_SPOOL_DIR says,
// with DC_EVIDENCE_SPOOL_BYTES equal to the volume's limit, and keeps its read-only root.
func spoolFindings(t *testing.T, manifest string, mib int) []string {
	t.Helper()
	var out []string
	seen := false
	for _, doc := range splitManifests(manifest) {
		if !strings.Contains(doc, "kind: Deployment") {
			continue
		}
		var d spoolPod
		if err := yaml.Unmarshal([]byte(doc), &d); err != nil {
			t.Fatal(err)
		}
		pod := d.Spec.Template.Spec
		isDM := false
		for _, c := range pod.Containers {
			env := map[string]string{}
			for _, e := range c.Env {
				env[e.Name] = e.Value
			}
			mounts := map[string]string{}
			for _, m := range c.VolumeMounts {
				mounts[m.Name] = m.MountPath
				if m.Name == "evidence-spool" && m.ReadOnly {
					out = append(out, d.Metadata.Name+": the spool is mounted read-only")
				}
			}
			_, hasDir := env["DC_EVIDENCE_SPOOL_DIR"]
			_, hasMount := mounts["evidence-spool"]
			if !hasDir && !hasMount {
				continue
			}
			isDM = true
			if !strings.HasSuffix(d.Metadata.Name, "device-management") {
				out = append(out, d.Metadata.Name+": an area other than device-management has the evidence spool")
				continue
			}
			seen = true
			if env["DC_EVIDENCE_SPOOL_DIR"] == "" || env["DC_EVIDENCE_SPOOL_DIR"] != mounts["evidence-spool"] {
				out = append(out, d.Metadata.Name+": DC_EVIDENCE_SPOOL_DIR "+env["DC_EVIDENCE_SPOOL_DIR"]+" is not the spool's mount "+mounts["evidence-spool"])
			}
			if want := strconv.Itoa(mib << 20); env["DC_EVIDENCE_SPOOL_BYTES"] != want {
				out = append(out, d.Metadata.Name+": DC_EVIDENCE_SPOOL_BYTES "+env["DC_EVIDENCE_SPOOL_BYTES"]+", want "+want)
			}
			if ro := c.SecurityContext.ReadOnlyRootFilesystem; ro == nil || !*ro {
				out = append(out, d.Metadata.Name+": the root filesystem is no longer read-only")
			}
		}
		for _, v := range pod.Volumes {
			if v.Name != "evidence-spool" {
				continue
			}
			if !isDM {
				out = append(out, d.Metadata.Name+": an evidence-spool volume without the spool's mount and variables")
			}
			switch {
			case v.EmptyDir == nil:
				out = append(out, d.Metadata.Name+": the spool is not an emptyDir")
			case v.EmptyDir.Medium != "":
				out = append(out, d.Metadata.Name+": the spool is medium "+v.EmptyDir.Medium+", not disk")
			case v.EmptyDir.SizeLimit != strconv.Itoa(mib)+"Mi":
				out = append(out, d.Metadata.Name+": the spool's sizeLimit is "+v.EmptyDir.SizeLimit)
			}
		}
	}
	if !seen {
		out = append(out, "no device-management Deployment carries the evidence spool")
	}
	return out
}

// Both ways the chart gets its instance document — inline (the bare chart) and an
// externally supplied Secret (every dcctl profile) — render the same spool, because the
// spool never goes through that document.
func TestTheEvidenceSpoolIsDeviceManagementsAloneAndBounded(t *testing.T) {
	t.Parallel()
	inline, err := renderChart(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range spoolFindings(t, inline, 320) {
		t.Errorf("inline instance document: %s", f)
	}
	ch, err := loadEmbeddedChart()
	if err != nil {
		t.Fatal(err)
	}
	for i, p := range renderProfiles {
		manifest, err := renderChartClientSide(t.Context(), ch, profileValues(t, ch, p, profileInstance(i)))
		if err != nil {
			t.Fatalf("%s: %v", p.name, err)
		}
		for _, f := range spoolFindings(t, manifest, 320) {
			t.Errorf("%s: %s", p.name, f)
		}
		if strings.Contains(manifest, "evidenceSpool") {
			t.Errorf("%s: the spool's setting leaked into a rendered document", p.name)
		}
	}
}

func TestTheEvidenceSpoolSizeIsAValueWithAFloor(t *testing.T) {
	t.Parallel()
	area := func(mib int) map[string]interface{} {
		return map[string]interface{}{"functionalAreas": map[string]interface{}{
			"device-management": map[string]interface{}{"evidenceSpoolMiB": mib}}}
	}
	manifest, err := renderChart(t, area(1024))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range spoolFindings(t, manifest, 1024) {
		t.Error(f)
	}
	// Below two slots at the file ceiling the service would refuse the spool; the schema
	// refuses it first, at install.
	if _, err := renderChart(t, area(255)); err == nil || !strings.Contains(err.Error(), "evidenceSpoolMiB") {
		t.Fatalf("a spool below its floor rendered: %v", err)
	}
	if _, err := renderChart(t, area(256)); err != nil {
		t.Fatalf("the floor itself was refused: %v", err)
	}
}
