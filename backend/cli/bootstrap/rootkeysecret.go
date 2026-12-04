// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/devicechain-io/dc-microservice/config"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

const instanceRuntimeConfigKey = "instance-runtime"
const rootKeySecretKey = "rootKey"

func rootKeySecretName(instance string) string {
	return fmt.Sprintf("dci-%s-root-key", instance)
}

// instanceRuntimeDocument keeps the legacy document intact for older pods and
// derives the key-free entry selected by the v1.12 chart's volume projection.
func instanceRuntimeDocument(doc []byte) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(doc))
	decoder.UseNumber()
	var cfg map[string]interface{}
	if err := decoder.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("deriving the runtime instance configuration: %w", err)
	}
	for name, value := range cfg {
		if !strings.EqualFold(name, "infrastructure") {
			continue
		}
		infra, _ := value.(map[string]interface{})
		for name, value := range infra {
			if !strings.EqualFold(name, "secrets") {
				continue
			}
			secrets, _ := value.(map[string]interface{})
			for key := range secrets {
				if strings.EqualFold(key, "rootKey") {
					delete(secrets, key)
				}
			}
		}
	}
	return json.Marshal(cfg)
}

// readRootKeySecret prefers the dedicated key. Falling back only on NotFound
// prevents a malformed Secret or a failed API read from masquerading as a legacy instance.
func readRootKeySecret(ctx context.Context, typed kubernetes.Interface, namespace, instance, legacy string) (string, error) {
	name := rootKeySecretName(instance)
	secret, err := typed.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return legacy, nil
	}
	if err != nil {
		return "", fmt.Errorf("reading Secret %s/%s: %w", namespace, name, err)
	}
	return matchingRootKey(secret, legacy)
}

func matchingRootKey(secret *corev1.Secret, legacy string) (string, error) {
	encoded := strings.TrimSpace(string(secret.Data[rootKeySecretKey]))
	raw, err := (config.SecretsConfiguration{RootKey: encoded}).DecodedRootKey()
	if err != nil {
		return "", fmt.Errorf("invalid instance root key in Secret %s/%s: %w", secret.Namespace, secret.Name, err)
	}
	if legacy != "" {
		old, err := (config.SecretsConfiguration{RootKey: legacy}).DecodedRootKey()
		if err != nil || !bytes.Equal(raw, old) {
			return "", fmt.Errorf("Secret %s/%s and the legacy instance configuration have different root keys. A rolling upgrade requires the same key in both locations", secret.Namespace, secret.Name)
		}
	}
	return encoded, nil
}

// ensureRootKeySecret copies the existing key once. Matching Secrets are reused
// as-is, including externally managed ones. A racing creator is checked as well.
func ensureRootKeySecret(ctx context.Context, typed kubernetes.Interface, instance, key string) error {
	if _, err := (config.SecretsConfiguration{RootKey: key}).DecodedRootKey(); err != nil {
		return err
	}
	ns, name := InstanceNamespace(instance), rootKeySecretName(instance)
	api := typed.CoreV1().Secrets(ns)
	existing, err := api.Get(ctx, name, metav1.GetOptions{})
	if err == nil {
		_, err = matchingRootKey(existing, key)
		return err
	}
	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("reading Secret %s/%s: %w", ns, name, err)
	}
	_, err = api.Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: ns,
			Labels: map[string]string{"devicechain.io/instance": instance},
		},
		Type: corev1.SecretTypeOpaque,
		Data: map[string][]byte{rootKeySecretKey: []byte(key)},
	}, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		existing, err = api.Get(ctx, name, metav1.GetOptions{})
		if err == nil {
			_, err = matchingRootKey(existing, key)
			return err
		}
	}
	if err != nil {
		return fmt.Errorf("creating the instance root-key Secret %s/%s: %w", ns, name, err)
	}
	return nil
}
