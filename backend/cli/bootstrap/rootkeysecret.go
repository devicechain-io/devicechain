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
	"github.com/devicechain-io/dc-microservice/core"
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
	if _, err := refuseFailedReplayDocument(doc); err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(doc))
	decoder.UseNumber()
	var cfg map[string]interface{}
	if err := decoder.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("deriving the runtime instance configuration: %w", err)
	}
	if _, err := checkFailedReplayDocumentMap(cfg, true); err != nil {
		return nil, err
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

// RootKeyMismatchError identifies the two copies without exposing either key.
type RootKeyMismatchError struct {
	Namespace       string
	DedicatedSecret string
	LegacySecret    string
}

func (e *RootKeyMismatchError) Error() string {
	return fmt.Sprintf("Secret %s/%s entry rootKey and Secret %s/%s entry instance (infrastructure.secrets.rootKey) have different root keys. Recover the original key and make both locations agree before retrying",
		e.Namespace, e.DedicatedSecret, e.Namespace, e.LegacySecret)
}

// validateInstanceRuntimeDocument checks an operator-supplied document as it sits
// in the cluster. JSON field matching here is the same as in the service loader.
func validateInstanceRuntimeDocument(raw []byte) error {
	if err := core.CheckRemovedConfigKeys(raw, (&config.InstanceConfiguration{}).RemovedConfigKeys()); err != nil {
		return err
	}
	if _, err := checkedFailedReplayDocument(raw, false); err != nil {
		return err
	}
	var cfg struct {
		Infrastructure struct {
			Secrets struct {
				RootKey json.RawMessage
			}
		}
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return fmt.Errorf("decoding the runtime instance configuration: %w", err)
	}
	if cfg.Infrastructure.Secrets.RootKey != nil {
		return fmt.Errorf("the runtime document must be key-free. Remove infrastructure.secrets.rootKey and retain the original key in its dedicated Secret and the legacy instance document")
	}
	return nil
}

// readRootKeySecret uses the legacy copy only when the dedicated Secret is
// absent. A dedicated copy must agree with any legacy copy.
func readRootKeySecret(ctx context.Context, typed kubernetes.Interface, namespace, instance, legacy string) (string, error) {
	name := rootKeySecretName(instance)
	secret, err := typed.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return legacy, nil
	}
	if err != nil {
		return "", fmt.Errorf("reading Secret %s/%s: %w", namespace, name, err)
	}
	return matchingRootKey(secret, instance, legacy)
}

func matchingRootKey(secret *corev1.Secret, instance, legacy string) (string, error) {
	encoded := strings.TrimSpace(string(secret.Data[rootKeySecretKey]))
	raw, err := (config.SecretsConfiguration{RootKey: encoded}).DecodedRootKey()
	if err != nil {
		return "", fmt.Errorf("invalid instance root key in Secret %s/%s: %w", secret.Namespace, secret.Name, err)
	}
	defer clear(raw)
	if legacy != "" {
		old, err := (config.SecretsConfiguration{RootKey: legacy}).DecodedRootKey()
		if err != nil {
			return "", fmt.Errorf("invalid legacy instance root key in Secret %s/%s entry instance: %w", secret.Namespace, instanceConfigSecretName(instance), err)
		}
		defer clear(old)
		if !bytes.Equal(raw, old) {
			return "", &RootKeyMismatchError{
				Namespace:       secret.Namespace,
				DedicatedSecret: secret.Name,
				LegacySecret:    instanceConfigSecretName(instance),
			}
		}
	}
	return encoded, nil
}

// ensureRootKeySecret copies the existing key once. Matching Secrets are reused
// as-is, including externally managed ones. A racing creator is checked as well.
func ensureRootKeySecret(ctx context.Context, typed kubernetes.Interface, instance, key string, hold ...*Writers) error {
	if _, err := (config.SecretsConfiguration{RootKey: key}).DecodedRootKey(); err != nil {
		return err
	}
	ns, name := InstanceNamespace(instance), rootKeySecretName(instance)
	api := secretAPI(typed, ns, hold)
	existing, err := api.Get(ctx, name, metav1.GetOptions{})
	if err == nil {
		_, err = matchingRootKey(existing, instance, key)
		return err
	}
	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("reading Secret %s/%s: %w", ns, name, err)
	}
	immutable := true
	_, err = api.Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: ns,
			Labels: map[string]string{"devicechain.io/instance": instance},
		},
		Type:      corev1.SecretTypeOpaque,
		Immutable: &immutable,
		Data:      map[string][]byte{rootKeySecretKey: []byte(key)},
	}, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		existing, err = api.Get(ctx, name, metav1.GetOptions{})
		if err == nil {
			_, err = matchingRootKey(existing, instance, key)
			return err
		}
	}
	if err != nil {
		return fmt.Errorf("creating the instance root-key Secret %s/%s: %w", ns, name, err)
	}
	return nil
}
