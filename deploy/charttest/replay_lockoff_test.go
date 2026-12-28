// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package charttest

import (
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/yaml"
)

func TestChartRefusesFailedReplayInTheDocument(t *testing.T) {
	const message = "Failed-event replay cannot be set in the configuration document, Helm values or a values overlay. Switch it on with dcctl upgrade --failed-event-replay."
	const root = "      secrets:\n        rootKey: " + rootKeyFixture + "\n"
	for _, tc := range []struct{ name, values string }{
		{"toggle", "failedEventReplayEnabled: true\ninstance:\n  config:\n    infrastructure:\n" + root},
		{"external", "failedEventReplayEnabled: true\ninstance:\n  existingSecret: dci-devicechain-config\n  " +
			"existingRootKeySecret: dci-devicechain-root-key\n  areaMigrateConfigChecksums: {device-management: cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc}\n  existingSecretChecksum: \"" + strings.Repeat("0", 64) + "\"\n"},
		{"inline", "instance:\n  config:\n    infrastructure:\n" + root + "      messaging:\n        failedEventReplay: true\n"},
		{"inline-case-folded", "instance:\n  config:\n    infrastructure:\n" + root + "    INFRASTRUCTURE:\n      MESSAGING:\n        FailedEventReplay: true\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := renderWithRootKeyLookup(t, tc.values, nil)
			if err == nil || !strings.Contains(err.Error(), message) {
				t.Fatalf("expected the refusal that names the command, got %v", err)
			}
		})
	}
}

func TestChartOmitsReplayKeyFromBothInstanceDocuments(t *testing.T) {
	for _, tc := range []struct{ name, block string }{
		{"unset", ""},
		{"false", "      messaging:\n        failedEventReplay: false\n"},
		{"odd-case-false", "      messaging:\n        fAILEDEventReplay: false\n    INFRASTRUCTURE:\n      MESSAGING:\n        FailedEventReplay: false\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := "instance:\n  config:\n    infrastructure:\n      secrets:\n        rootKey: " + rootKeyFixture + "\n" + tc.block
			files, err := renderWithRootKeyLookup(t, input, nil)
			if err != nil {
				t.Fatal(err)
			}
			var secret corev1.Secret
			if err := yaml.NewYAMLOrJSONDecoder(strings.NewReader(files["devicechain/templates/instance-config.yaml"]), 4096).Decode(&secret); err != nil {
				t.Fatal(err)
			}
			for _, key := range []string{"instance", "instance-runtime"} {
				doc := secret.StringData[key]
				if doc == "" || strings.Contains(strings.ToLower(doc), `"failedeventreplay"`) {
					t.Errorf("rendered %s is absent or contains the replay key", key)
				}
			}
		})
	}
}
