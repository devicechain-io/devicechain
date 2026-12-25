// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-deploy/charttest/rootkeytest"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestRootKeyPlacementParity(t *testing.T) {
	ns := InstanceNamespace(gitopsInstance)
	key := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: rootKeySecretName(gitopsInstance), Namespace: ns},
		Data:       map[string][]byte{rootKeySecretKey: []byte(rootkeytest.FakeKey())},
	}
	configSecret := func(c rootkeytest.Case) *corev1.Secret {
		return &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: instanceConfigSecretName(gitopsInstance), Namespace: ns},
			Data:       map[string][]byte{"instance": []byte(c.Legacy), instanceRuntimeConfigKey: []byte(c.Runtime)},
		}
	}
	check := func(secret *corev1.Secret) (instanceSecretCheck, error) {
		return checkInstanceConfigSecret(gitopsInstance, secret, key, instanceConfigChecksum(secret.Data[instanceRuntimeConfigKey]))
	}
	fixtures := rootkeytest.Cases()
	for _, fixture := range fixtures {
		t.Run(fixture.Name, func(t *testing.T) {
			if fixture.Inline {
				testInlineRootKeyPlacement(t, fixture)
				return
			}
			config := configSecret(fixture)
			t.Run("canonical", func(t *testing.T) {
				_, err := check(config)
				if fixture.RefuseEntry == "" {
					if err != nil {
						t.Fatal(err)
					}
				} else if where := config.Name + " entry " + fixture.RefuseEntry; err == nil ||
					(!strings.Contains(err.Error(), where+" ") && !strings.Contains(err.Error(), where+":")) {
					t.Fatalf("expected refusal of %s, got %v", where, err)
				}
			})
			t.Run("mounted", func(t *testing.T) {
				canonical := config
				if fixture.RefuseEntry != "" {
					canonical = configSecret(fixtures[0]) // Leave the defect in the mount copy alone.
				}
				want, err := check(canonical)
				if err != nil {
					t.Fatalf("checking the canonical Secret: %v", err)
				}
				mount := config.DeepCopy()
				mount.Name = want.contentMount
				immutable := true
				mount.Immutable = &immutable
				blocker, err := replayConfigMountCopy(t.Context(), fake.NewSimpleClientset(mount), ns, "event-sources", mount.Name, want)
				if err != nil {
					t.Fatal(err)
				}
				if fixture.RefuseEntry == "" && blocker != nil {
					t.Fatalf("the mount copy was refused: %s", blocker.Detail)
				}
				if fixture.RefuseEntry != "" && (blocker == nil || !strings.Contains(blocker.Detail, "does not hold the instance config Secret's current content")) {
					t.Fatalf("the changed mount copy was not refused for its content: %+v", blocker)
				}
			})
		})
	}
}

func testInlineRootKeyPlacement(t *testing.T, fixture rootkeytest.Case) {
	t.Helper()
	var values map[string]any
	if err := json.Unmarshal([]byte(`{"instance":{"config":`+fixture.Legacy+`}}`), &values); err != nil {
		t.Fatal(err)
	}
	chart, err := loadEmbeddedChart()
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := composeInstanceConfig(t.Context(), chart, values)
	if fixture.RefuseEntry != "" {
		if err == nil || !strings.Contains(err.Error(), "root-key fields") && !strings.Contains(err.Error(), "rootKey is required") {
			t.Fatalf("expected inline root-key refusal, got %v", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	keys, err := documentRootKeys(legacy)
	if err != nil || len(keys) != 1 || keys[0] != rootkeytest.FakeKey() {
		t.Fatalf("inline legacy document must keep exactly the original root key: %v", err)
	}
	runtime, err := instanceRuntimeDocument(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateInstanceRuntimeDocument(runtime); err != nil {
		t.Fatalf("inline runtime document was refused: %v", err)
	}
}
