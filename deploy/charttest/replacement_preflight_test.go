// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package charttest

import (
	"strings"
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/yaml"
)

// A startup-only migration leaves a window for a legacy replacement while the first new pods are
// already serving, so the chain runs in a pre-upgrade Job. That Job mounts the instance document
// REDUCED to the relational store, rendered here (inline config) from the release's own values as
// a hook-scoped Secret, never the instance document with its other shared credentials.
func TestReplacementVetoPrecedesRollout(t *testing.T) {
	files, err := renderWithRootKeyLookup(t, "instance:\n  config:\n    infrastructure:\n      secrets:\n        rootKey: "+rootKeyFixture+"\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	raw := files["devicechain/templates/replacement-preflight.yaml"]
	var job batchv1.Job
	var secret corev1.Secret
	for _, part := range strings.Split(raw, "\n---\n") {
		var meta struct{ Kind string }
		if err := yaml.NewYAMLOrJSONDecoder(strings.NewReader(part), 4096).Decode(&meta); err != nil {
			t.Fatal(err)
		}
		var into any
		switch meta.Kind {
		case "Job":
			into = &job
		case "Secret":
			into = &secret
		default:
			t.Fatalf("the preflight template renders a %q", meta.Kind)
		}
		if err := yaml.NewYAMLOrJSONDecoder(strings.NewReader(part), 4096).Decode(into); err != nil {
			t.Fatal(err)
		}
	}
	spec := job.Spec.Template.Spec
	if job.Annotations["helm.sh/hook"] != "pre-upgrade" || len(spec.Containers) != 1 ||
		!strings.Contains(spec.Containers[0].Image, "/device-management:") ||
		strings.Join(spec.Containers[0].Args, " ") != "replacement-preflight" ||
		len(spec.Volumes) != 1 || spec.Volumes[0].Secret == nil || len(spec.Volumes[0].Secret.Items) != 0 {
		t.Fatalf("expected a pre-upgrade DM migration mounting one whole Secret: %s", raw)
	}
	name := spec.Volumes[0].Secret.SecretName
	if !strings.HasSuffix(name, "-config-device-management-migrate") || secret.Name != name {
		t.Fatalf("the Job mounts %q and the chart renders Secret %q", name, secret.Name)
	}
	if secret.Annotations["helm.sh/hook"] != "pre-upgrade" || secret.Annotations["helm.sh/hook-weight"] != "-10" {
		t.Errorf("the document is not a hook-scoped Secret created before the Job: %v", secret.Annotations)
	}
	doc := secret.StringData["instance"]
	if !strings.HasPrefix(doc, `{"persistence":{"rdb":`) || strings.Contains(doc, rootKeyFixture) ||
		strings.Contains(doc, "infrastructure") {
		t.Errorf("the preflight's document is not the database configuration alone: %s", doc)
	}
	if job.Spec.Template.Annotations["checksum/instance-secret"] == "" {
		t.Error("the Job carries no digest of its document")
	}
}

// Under an external configuration Secret the chart cannot render the reduction: it mounts the
// Secret dcctl writes, by the same name, and requires the digest dcctl states, which the Job
// checks its document against before it connects. The volume is optional, so a Secret that is
// missing stops the Job with device-management naming it.
func TestReplacementPreflightMountsDcctlsDocumentUnderAnExternalSecret(t *testing.T) {
	input := func(digest string) string {
		return "instance:\n  existingSecret: dci-devicechain-config\n  existingSecretChecksum: " + strings.Repeat("b", 64) +
			"\n  existingRootKeySecret: dci-devicechain-root-key\n  areaMigrateConfigChecksums:\n    device-management: " + digest +
			"\nmetrics:\n  natsBrokerHost: dc-nats\n"
	}
	digest := strings.Repeat("a", 64)
	files, err := renderWithRootKeyLookup(t, input(digest), nil)
	if err != nil {
		t.Fatal(err)
	}
	raw := files["devicechain/templates/replacement-preflight.yaml"]
	var job batchv1.Job
	if err := yaml.NewYAMLOrJSONDecoder(strings.NewReader(raw), 4096).Decode(&job); err != nil {
		t.Fatal(err)
	}
	vols := job.Spec.Template.Spec.Volumes
	if strings.Contains(raw, "kind: Secret") || job.Spec.Template.Annotations["checksum/instance-secret"] != digest ||
		len(vols) != 1 || vols[0].Secret == nil || vols[0].Secret.SecretName != "dci-devicechain-config-device-management-migrate" ||
		vols[0].Secret.Optional == nil || !*vols[0].Secret.Optional {
		t.Errorf("under an external Secret the chart must render the Job alone, mounting dcctl's document with its digest: %s", raw)
	}
	env := map[string]string{}
	for _, e := range job.Spec.Template.Spec.Containers[0].Env {
		env[e.Name] = e.Value
	}
	if env["DC_REPLACEMENT_PREFLIGHT_DOCUMENT_SHA256"] != digest {
		t.Errorf("the Job is not handed the stated digest to check its document against: %v", env)
	}
	noDigest := strings.Replace(input(digest), "  areaMigrateConfigChecksums:\n    device-management: "+digest+"\n", "", 1)
	if _, err := renderWithRootKeyLookup(t, noDigest, nil); err == nil ||
		!strings.Contains(err.Error(), "areaMigrateConfigChecksums.device-management must be set") ||
		!strings.Contains(err.Error(), "dci-devicechain-config-device-management-migrate") {
		t.Errorf("an external Secret with no stated digest rendered: %v", err)
	}
	if _, err := renderWithRootKeyLookup(t, input("nothex"), nil); err == nil ||
		!strings.Contains(err.Error(), "areaMigrateConfigChecksums/device-management") {
		t.Errorf("a malformed digest was accepted: %v", err)
	}
}
