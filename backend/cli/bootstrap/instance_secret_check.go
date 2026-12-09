// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"strings"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// The instance config Secret as it sits in the cluster, judged before anything is applied
// over it.
//
// Under instance.existingSecret the Secret dci-<id>-config is written by whoever supplies
// it: dcctl, or a GitOps controller (External Secrets, a sealed Secret). The chart cannot
// read it (rendering stays offline, with no lookup), so it trusts two things the supplier
// states: the Secret's NAME, which dcctl also reads to find the instance, and
// instance.existingSecretChecksum, the sha256 of the `instance-runtime` entry, which is the
// annotation that rolls pods when the document changes. Two groups of pods read two
// entries of it: the areas that use the instance root key mount `instance`, every other
// area `instance-runtime`. A check that reads only one entry therefore passes a Secret that
// stops half the instance on its next restart, and a check that never compares the digest
// passes a change that rolls nothing.
//
// So checkInstanceConfigSecret judges BOTH entries, each with the services' own strict
// loader, against each other and against the stated digest, and against the dedicated
// root-key Secret. It refuses before any write.
//
// Sanitising. An entry may still carry infrastructure.messaging.failedEventReplay (false:
// true is refused outright). Older services decode the shared documents strictly, so that
// key must not reach a restarting pod of an older release. dcctl does not rewrite the
// canonical Secret: a GitOps controller owns it and would put it back, and it is the
// discovery Secret and the place the original key material lives. Instead it STAGES a
// versioned copy with the key removed, dci-<id>-config-mount-<digest>, immutable and
// named by its content, and the chart's instance.configMountSecret points the pods at it.
// The canonical Secret is never changed; a previous mount copy is never deleted, so a pod
// of an older ReplicaSet that restarts still finds the Secret its template names.

// instanceConfigChecksumPattern is the shape of a stated instance.existingSecretChecksum.
var instanceConfigChecksumPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// instanceConfigMountLabel marks the versioned mount copies dcctl stages.
const instanceConfigMountLabel = "devicechain.io/instance-config-mount"

// instanceConfigMountSecretName is the versioned mount copy for a content digest. Sixteen hex
// characters keep the name inside the Secret name limit for every valid instance id.
func instanceConfigMountSecretName(instance, digest string) string {
	return fmt.Sprintf("dci-%s-config-mount-%s", instance, digest[:16])
}

// instanceSecretCheck is the verdict on a Secret that passed.
type instanceSecretCheck struct {
	// Checksum is the stated instance.existingSecretChecksum, which the `instance-runtime`
	// entry was shown to hash to.
	Checksum string
	// Sanitise is true when either entry carries the failed-event replay key, so pods must
	// mount the versioned copy rather than the canonical Secret.
	Sanitise bool
	// MountSecret names the versioned copy when Sanitise is set; empty otherwise.
	MountSecret string
	// mountData is the versioned copy's content: both entries with the replay key removed
	// and everything else, the root key included, as the canonical Secret holds it.
	mountData map[string][]byte
}

// checkInstanceConfigSecret judges the instance config Secret and the dedicated root-key
// Secret against the digest the release states. rootKey may be nil, which is refused: under
// an external Secret the dedicated root-key Secret is required.
func checkInstanceConfigSecret(instance string, secret, rootKey *corev1.Secret, declared string) (instanceSecretCheck, error) {
	where := fmt.Sprintf("Secret %s/%s", secret.Namespace, secret.Name)
	if !instanceConfigChecksumPattern.MatchString(declared) {
		return instanceSecretCheck{}, fmt.Errorf("the release states instance.existingSecretChecksum %q for %s, which is not a sha256 digest (64 lowercase hex characters)", declared, where)
	}
	sanitised := map[string][]byte{}
	needs := false
	for _, entry := range []string{"instance", instanceRuntimeConfigKey} {
		raw := secret.Data[entry]
		if len(bytes.TrimSpace(raw)) == 0 {
			return instanceSecretCheck{}, fmt.Errorf("%s has no %s entry. The areas that use the instance root key mount `instance` and every other area mounts `instance-runtime`, so both entries are required and both must be current", where, entry)
		}
		scan, err := refuseFailedReplayDocument(raw)
		if err != nil {
			return instanceSecretCheck{}, fmt.Errorf("%s entry %s: %w", where, entry, err)
		}
		if err := core.LoadConfiguration(raw, &config.InstanceConfiguration{}); err != nil {
			return instanceSecretCheck{}, fmt.Errorf("%s entry %s is a document the services will refuse to start on: %w", where, entry, err)
		}
		clean, err := checkedFailedReplayDocument(raw, true)
		if err != nil {
			return instanceSecretCheck{}, fmt.Errorf("%s entry %s: %w", where, entry, err)
		}
		sanitised[entry] = clean
		needs = needs || scan.occurrences > 0
	}

	runtime := secret.Data[instanceRuntimeConfigKey]
	runtimeKeys, err := documentRootKeys(runtime)
	if err != nil {
		return instanceSecretCheck{}, fmt.Errorf("%s entry %s: %w", where, instanceRuntimeConfigKey, err)
	}
	if len(runtimeKeys) != 0 {
		return instanceSecretCheck{}, fmt.Errorf("%s entry %s carries infrastructure.secrets.rootKey. It is mounted by the areas that must not hold the key: remove the field there and keep the key in the dedicated Secret and the `instance` entry", where, instanceRuntimeConfigKey)
	}
	legacyKeys, err := documentRootKeys(secret.Data["instance"])
	if err != nil {
		return instanceSecretCheck{}, fmt.Errorf("%s entry instance: %w", where, err)
	}
	if len(legacyKeys) != 1 || legacyKeys[0] == "" {
		return instanceSecretCheck{}, fmt.Errorf("%s entry instance must carry the original root key once, as infrastructure.secrets.rootKey: the areas that use the key read it from there on a restart into an older release", where)
	}
	if rootKey == nil {
		return instanceSecretCheck{}, fmt.Errorf("Secret %s/%s does not exist. Under instance.existingSecret the dedicated root-key Secret is required: create it with the original root key", secret.Namespace, rootKeySecretName(instance))
	}
	if _, err := matchingRootKey(rootKey, instance, legacyKeys[0]); err != nil {
		return instanceSecretCheck{}, err
	}

	// The two entries must be ONE configuration. The chart's rollout digest covers
	// instance-runtime only, on the premise that the documents differ by the root key
	// alone; when they differ elsewhere, the two groups of areas run different
	// configuration and a change to `instance` rolls nothing.
	derived, err := instanceRuntimeDocument(secret.Data["instance"])
	if err != nil {
		return instanceSecretCheck{}, fmt.Errorf("%s entry instance: %w", where, err)
	}
	same, err := sameJSONDocument(derived, sanitised[instanceRuntimeConfigKey])
	if err != nil {
		return instanceSecretCheck{}, fmt.Errorf("%s: %w", where, err)
	}
	if !same {
		return instanceSecretCheck{}, fmt.Errorf("%s entry instance-runtime is not entry instance without its root key. The two must differ in infrastructure.secrets.rootKey alone: otherwise the areas reading each run different configuration, and instance.existingSecretChecksum, which covers instance-runtime only, does not roll the areas that mount instance when it changes. Write instance-runtime as instance with that one field removed", where)
	}

	if got := instanceConfigChecksum(runtime); got != declared {
		return instanceSecretCheck{}, fmt.Errorf("%s entry instance-runtime has sha256 %s and the release states instance.existingSecretChecksum %s. The digest is what rolls the pods onto a changed document, so a stale one applies cleanly and restarts nothing. Set instance.existingSecretChecksum to the entry's sha256", where, got, declared)
	}

	check := instanceSecretCheck{Checksum: declared, Sanitise: needs}
	if needs {
		sum := sha256.New()
		for _, entry := range []string{"instance", instanceRuntimeConfigKey} {
			fmt.Fprintf(sum, "%s\x00%d\x00", entry, len(sanitised[entry]))
			sum.Write(sanitised[entry])
		}
		check.MountSecret = instanceConfigMountSecretName(instance, fmt.Sprintf("%x", sum.Sum(nil)))
		check.mountData = sanitised
	}
	return check, nil
}

// documentRootKeys returns every infrastructure.secrets.rootKey in a document, at every case
// spelling, as the services' case-folding decoder would see them. A value that is not a
// string is refused.
func documentRootKeys(raw []byte) ([]string, error) {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	var keys []string
	for _, secrets := range foldedConfigMaps(doc, "infrastructure", "secrets") {
		for key, value := range secrets {
			if !strings.EqualFold(key, "rootKey") {
				continue
			}
			s, ok := value.(string)
			if !ok {
				return nil, fmt.Errorf("infrastructure.secrets.rootKey must be a string")
			}
			keys = append(keys, s)
		}
	}
	return keys, nil
}

// sameJSONDocument compares two documents as values, not as bytes: the supplier's
// formatting and key order are theirs. An infrastructure.messaging object with nothing in it
// is the same as none, which is what removing the replay key from one that held only that
// key leaves behind.
func sameJSONDocument(a, b []byte) (bool, error) {
	canon := func(raw []byte) ([]byte, error) {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		if doc, ok := v.(map[string]any); ok {
			for _, infra := range foldedConfigMaps(doc, "infrastructure") {
				for key, value := range infra {
					if m, ok := value.(map[string]any); ok && len(m) == 0 && strings.EqualFold(key, "messaging") {
						delete(infra, key)
					}
				}
			}
		}
		return json.Marshal(v)
	}
	x, err := canon(a)
	if err != nil {
		return false, err
	}
	y, err := canon(b)
	if err != nil {
		return false, err
	}
	return bytes.Equal(x, y), nil
}

// readInstanceConfigSecret reads the instance config Secret and the dedicated root-key
// Secret and judges them. A missing config Secret is refused; a missing root-key Secret is
// judged (and refused) by checkInstanceConfigSecret.
func readInstanceConfigSecret(ctx context.Context, typed kubernetes.Interface, instance, declared string) (instanceSecretCheck, error) {
	ns := InstanceNamespace(instance)
	name := instanceConfigSecretName(instance)
	secret, err := typed.CoreV1().Secrets(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return instanceSecretCheck{}, fmt.Errorf("reading Secret %s/%s: %w", ns, name, err)
	}
	rootKey, err := typed.CoreV1().Secrets(ns).Get(ctx, rootKeySecretName(instance), metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		rootKey = nil
	case err != nil:
		return instanceSecretCheck{}, fmt.Errorf("reading Secret %s/%s: %w", ns, rootKeySecretName(instance), err)
	}
	return checkInstanceConfigSecret(instance, secret, rootKey, declared)
}

// stageInstanceConfigMount creates the versioned mount copy a sanitising check calls for. It
// is idempotent: a copy that already holds the same content is reused, and one that holds
// anything else is refused rather than overwritten. It never touches the canonical Secret
// and never deletes an earlier copy. A check that needs no sanitising stages nothing.
func stageInstanceConfigMount(ctx context.Context, typed kubernetes.Interface, instance string, check instanceSecretCheck) error {
	if !check.Sanitise {
		return nil
	}
	ns := InstanceNamespace(instance)
	api := typed.CoreV1().Secrets(ns)
	immutable := true
	want := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name: check.MountSecret, Namespace: ns,
			Labels: map[string]string{"devicechain.io/instance": instance, instanceConfigMountLabel: "true"},
		},
		Type:      corev1.SecretTypeOpaque,
		Immutable: &immutable,
		Data:      maps.Clone(check.mountData),
	}
	_, err := api.Create(ctx, want, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		existing, getErr := api.Get(ctx, check.MountSecret, metav1.GetOptions{})
		if getErr != nil {
			return fmt.Errorf("reading Secret %s/%s: %w", ns, check.MountSecret, getErr)
		}
		if len(existing.Data) != len(want.Data) {
			return fmt.Errorf("Secret %s/%s exists with different content from the copy this run would stage. It is named by its content, so it was not written by dcctl: remove it and retry", ns, check.MountSecret)
		}
		for entry, value := range want.Data {
			if !bytes.Equal(existing.Data[entry], value) {
				return fmt.Errorf("Secret %s/%s exists with different content from the copy this run would stage. It is named by its content, so it was not written by dcctl: remove it and retry", ns, check.MountSecret)
			}
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("creating the instance config mount Secret %s/%s: %w", ns, check.MountSecret, err)
	}
	return nil
}

// instanceConfigMountValues is the values overlay that points the pods at a staged copy, or
// nil when the check needs none. Merged into the release values for the next apply.
func instanceConfigMountValues(check instanceSecretCheck) map[string]any {
	if !check.Sanitise {
		return nil
	}
	return map[string]any{"instance": map[string]any{"configMountSecret": check.MountSecret}}
}
