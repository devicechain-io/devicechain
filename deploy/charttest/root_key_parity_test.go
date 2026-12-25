// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package charttest

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-deploy/charttest/rootkeytest"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/yaml"
)

func TestRootKeyPlacementParity(t *testing.T) {
	fixtures := rootkeytest.Cases()
	for _, fixture := range fixtures {
		t.Run(fixture.Name, func(t *testing.T) {
			if fixture.Inline {
				testInlineRootKeyPlacement(t, fixture)
				return
			}
			config := rootKeyLookupData(t, map[string][]byte{
				"instance": []byte(fixture.Legacy), "instance-runtime": []byte(fixture.Runtime),
			})
			for _, name := range []string{configSecret, stagedCopy} {
				t.Run(name, func(t *testing.T) {
					runtime := fixture.Runtime
					live := map[string]string{
						configSecret:  config,
						rootKeySecret: rootKeyLookupData(t, map[string][]byte{"rootKey": []byte(rootkeytest.FakeKey())}),
					}
					mount := ""
					if name == stagedCopy {
						mount = "\n  configMountSecret: " + stagedCopy
						live[stagedCopy] = config
						if fixture.RefuseEntry != "" {
							clean := fixtures[0] // Leave the defect in the mount copy alone.
							live[configSecret] = rootKeyLookupData(t, map[string][]byte{
								"instance": []byte(clean.Legacy), "instance-runtime": []byte(clean.Runtime),
							})
							runtime = clean.Runtime
						}
					}
					input := "instance:\n  existingSecret: " + configSecret +
						"\n  existingRootKeySecret: " + rootKeySecret +
						fmt.Sprintf("\n  existingSecretChecksum: %x", sha256.Sum256([]byte(runtime))) +
						"\n  areaMigrateConfigChecksums: {device-management: " + strings.Repeat("c", 64) + "}" + mount +
						"\nmetrics:\n  natsBrokerHost: dc-nats\n"
					_, err := renderWithRootKeyLookup(t, input, live)
					if fixture.RefuseEntry == "" {
						if err != nil {
							t.Fatal(err)
						}
					} else if where := name + " entry " + fixture.RefuseEntry; err == nil ||
						(!strings.Contains(err.Error(), where+" ") && !strings.Contains(err.Error(), where+":")) {
						t.Fatalf("expected refusal of %s, got %v", where, err)
					}
				})
			}
		})
	}
}

func rootKeyLookupData(t *testing.T, entries map[string][]byte) string {
	t.Helper()
	data, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func testInlineRootKeyPlacement(t *testing.T, fixture rootkeytest.Case) {
	t.Helper()
	files, err := renderWithRootKeyLookup(t, `{"instance":{"config":`+fixture.Legacy+`}}`, nil)
	if fixture.RefuseEntry != "" {
		if err == nil || !strings.Contains(err.Error(), "root-key fields") && !strings.Contains(err.Error(), "rootKey is required") {
			t.Fatalf("expected inline root-key refusal, got %v", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	// The same template emits area Secrets after the instance-wide Secret.
	instance, _, _ := strings.Cut(files["devicechain/templates/instance-config.yaml"], "\n---")
	var secret corev1.Secret
	if err := yaml.Unmarshal([]byte(instance), &secret); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{"instance", "instance-runtime"} {
		var doc struct {
			Infrastructure struct {
				Secrets struct{ RootKey json.RawMessage }
			}
		}
		if err := json.Unmarshal([]byte(secret.StringData[entry]), &doc); err != nil {
			t.Fatal(err)
		}
		want := ""
		if entry == "instance" {
			want = fmt.Sprintf("%q", rootkeytest.FakeKey())
		}
		if string(doc.Infrastructure.Secrets.RootKey) != want {
			t.Errorf("%s did not preserve the expected root-key placement", entry)
		}
	}
}
