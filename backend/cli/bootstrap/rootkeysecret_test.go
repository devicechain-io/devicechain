// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestRootKeySecretMigration(t *testing.T) {
	ctx := t.Context()
	client := fake.NewSimpleClientset()
	const instance = "acme"
	const otherKey = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	if got, err := readRootKeySecret(ctx, client, InstanceNamespace(instance), instance, testRootKey); err != nil || got != testRootKey {
		t.Fatalf("could not read the legacy key: %v", err)
	}
	for range 2 {
		if err := ensureRootKeySecret(ctx, client, instance, testRootKey); err != nil {
			t.Fatal(err)
		}
	}
	if err := ensureRootKeySecret(ctx, client, instance, otherKey); err == nil {
		t.Fatal("allowed a conflicting migration")
	}
	sec, err := client.CoreV1().Secrets("dci-acme").Get(ctx, "dci-acme-root-key", metav1.GetOptions{})
	if err != nil || string(sec.Data["rootKey"]) != testRootKey {
		t.Fatalf("dedicated Secret does not hold the original key: %v", err)
	}
	if sec.Immutable == nil || !*sec.Immutable {
		t.Fatal("dedicated Secret must be immutable")
	}
	if got, err := readRootKeySecret(ctx, client, InstanceNamespace(instance), instance, ""); err != nil || got != testRootKey {
		t.Fatalf("could not read the dedicated key without the legacy field: %v", err)
	}
}
