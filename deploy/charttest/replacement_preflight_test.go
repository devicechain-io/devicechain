// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package charttest

import (
	"strings"
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	"k8s.io/apimachinery/pkg/util/yaml"
)

// A startup-only migration leaves a window for a legacy replacement while
// the first new pods are already serving.
func TestReplacementVetoPrecedesRollout(t *testing.T) {
	files, err := renderWithRootKeyLookup(t, "instance:\n  config:\n    infrastructure:\n      secrets:\n        rootKey: "+rootKeyFixture+"\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	var job batchv1.Job
	raw := files["devicechain/templates/replacement-preflight.yaml"]
	if err := yaml.NewYAMLOrJSONDecoder(strings.NewReader(raw), 4096).Decode(&job); err != nil {
		t.Fatal(err)
	}
	spec := job.Spec.Template.Spec
	if job.Annotations["helm.sh/hook"] != "pre-upgrade" || len(spec.Containers) != 1 ||
		!strings.Contains(spec.Containers[0].Image, "/device-management:") ||
		strings.Join(spec.Containers[0].Args, " ") != "replacement-preflight" ||
		len(spec.Volumes) != 1 || spec.Volumes[0].Secret == nil ||
		len(spec.Volumes[0].Secret.Items) != 1 || spec.Volumes[0].Secret.Items[0].Key != "instance-runtime" {
		t.Fatalf("expected a pre-upgrade DM migration with the key-free document: %s", raw)
	}
}
