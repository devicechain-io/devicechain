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
	"reflect"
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
	// contentMount is the name a versioned copy of the CURRENT content has, set whether or
	// not one is needed: a workload that mounts any other copy reads stale configuration.
	contentMount string
	// mountData is the versioned copy's content: both entries with the replay key removed
	// and everything else, the root key included, byte for byte as the canonical Secret
	// holds it.
	mountData map[string][]byte
}

// instanceSecretRefusal is a verdict that the Secret as written must not be applied: the
// supplier has something to fix. Anything else from readInstanceConfigSecret is a failure
// to read it, which says nothing about the Secret.
type instanceSecretRefusal struct{ err error }

func (r *instanceSecretRefusal) Error() string { return r.err.Error() }
func (r *instanceSecretRefusal) Unwrap() error { return r.err }

// checkInstanceConfigSecret judges the instance config Secret; every error it returns is an
// *instanceSecretRefusal.
func checkInstanceConfigSecret(instance string, secret, rootKey *corev1.Secret, declared string) (instanceSecretCheck, error) {
	check, err := judgeInstanceConfigSecret(instance, secret, rootKey, declared)
	if err != nil {
		return instanceSecretCheck{}, &instanceSecretRefusal{err}
	}
	return check, nil
}

// loadInstanceDocument decodes a document exactly as the services do and returns the
// configuration they would run.
func loadInstanceDocument(raw []byte) (*config.InstanceConfiguration, error) {
	cfg := &config.InstanceConfiguration{}
	if err := core.LoadConfiguration(raw, cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

// judgeInstanceConfigSecret judges the instance config Secret and the dedicated root-key
// Secret against the digest the release states. rootKey may be nil, which is refused: under
// an external Secret the dedicated root-key Secret is required.
func judgeInstanceConfigSecret(instance string, secret, rootKey *corev1.Secret, declared string) (instanceSecretCheck, error) {
	where := fmt.Sprintf("Secret %s/%s", secret.Namespace, secret.Name)
	if !instanceConfigChecksumPattern.MatchString(declared) {
		return instanceSecretCheck{}, fmt.Errorf("the release states instance.existingSecretChecksum %q for %s, which is not a sha256 digest (64 lowercase hex characters)", declared, where)
	}
	sanitised := map[string][]byte{}
	effective := map[string]*config.InstanceConfiguration{}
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
		supplied, err := loadInstanceDocument(raw)
		if err != nil {
			return instanceSecretCheck{}, fmt.Errorf("%s entry %s is a document the services will refuse to start on: %w", where, entry, err)
		}
		clean, err := checkedFailedReplayDocument(raw, true)
		if err != nil {
			return instanceSecretCheck{}, fmt.Errorf("%s entry %s: %w", where, entry, err)
		}
		// The bytes a pod will mount are judged, not only the bytes supplied: what is
		// staged must load, and load as the same configuration, the replay setting aside
		// (it is false or absent, and false is its zero value).
		staged, err := loadInstanceDocument(clean)
		if err != nil {
			return instanceSecretCheck{}, fmt.Errorf("%s entry %s without infrastructure.messaging.failedEventReplay is a document the services will refuse to start on: %w", where, entry, err)
		}
		if !reflect.DeepEqual(supplied, staged) {
			return instanceSecretCheck{}, fmt.Errorf("%s entry %s loads as different configuration once infrastructure.messaging.failedEventReplay is removed. Remove the setting from the entry yourself", where, entry)
		}
		sanitised[entry] = clean
		effective[entry] = staged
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
	// configuration and a change to `instance` rolls nothing. They are compared as the
	// services load them, not as JSON values: the services fold the case of keys and apply
	// case variants of one key in document order, so two documents equal as maps can load
	// differently ({"level":"warn","Level":"info"} and the same pair reversed), and two
	// that differ as maps can load the same ({"level":"info"} and {"Level":"info"}).
	derived := *effective["instance"]
	derived.Infrastructure.Secrets.RootKey = ""
	if !reflect.DeepEqual(&derived, effective[instanceRuntimeConfigKey]) {
		return instanceSecretCheck{}, fmt.Errorf("%s entry instance-runtime is not entry instance without its root key. The two must differ in infrastructure.secrets.rootKey alone: otherwise the areas reading each run different configuration, and instance.existingSecretChecksum, which covers instance-runtime only, does not roll the areas that mount instance when it changes. Write instance-runtime as instance with that one field removed", where)
	}

	if got := instanceConfigChecksum(runtime); got != declared {
		return instanceSecretCheck{}, fmt.Errorf("%s entry instance-runtime has sha256 %s and the release states instance.existingSecretChecksum %s. The digest is what rolls the pods onto a changed document, so a stale one applies cleanly and restarts nothing. Set instance.existingSecretChecksum to the entry's sha256", where, got, declared)
	}

	sum := sha256.New()
	for _, entry := range []string{"instance", instanceRuntimeConfigKey} {
		fmt.Fprintf(sum, "%s\x00%d\x00", entry, len(sanitised[entry]))
		sum.Write(sanitised[entry])
	}
	check := instanceSecretCheck{Checksum: declared, Sanitise: needs,
		contentMount: instanceConfigMountSecretName(instance, fmt.Sprintf("%x", sum.Sum(nil))), mountData: sanitised}
	if needs {
		check.MountSecret = check.contentMount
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

// readInstanceConfigSecret reads the instance config Secret and the dedicated root-key
// Secret and judges them. A missing config Secret is refused; a missing root-key Secret is
// judged (and refused) by checkInstanceConfigSecret. A judgement against the Secret is an
// *instanceSecretRefusal; a failure to read either Secret is returned as the API gave it.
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

// refuseStagedMountCopyWrites refuses values whose extraSecrets would write a versioned mount
// copy dcctl staged: one of the copy's shape that the live Secret's instanceConfigMountLabel
// marks as staged. The chart refuses the same entry (validate-root-key.yaml), but only in the
// live Helm render, which runs after dcctl has written the credentials and the instance
// configuration; this reads the same Secrets before the first write, so the refusal leaves the
// instance as it was. A Secret of the shape that is absent or unlabelled is an operator's own and
// passes, as it does in the chart. The copy instance.configMountSecret selects is refused by name
// in the offline render that runs before this.
func refuseStagedMountCopyWrites(ctx context.Context, typed kubernetes.Interface, instance string, vals map[string]interface{}) error {
	ns := InstanceNamespace(instance)
	entries, _ := vals["extraSecrets"].([]interface{})
	for _, entry := range entries {
		item, _ := entry.(map[string]interface{})
		name, _ := item["name"].(string)
		if name == rootKeySecretName(instance) || name == instanceConfigSecretName(instance) {
			// The chart refuses these in every render; refused here too, while nothing is written.
			return fmt.Errorf("extraSecrets cannot write the reserved Secret %s, which holds the instance root key. "+
				"Nothing has been changed. extraSecrets is carried from the previous release, which no dcctl option or overlay edits: remove the entry from the release's own values with Helm, then run the upgrade again", name)
		}
		for _, area := range config.MigrateDocumentAreas() {
			if name == areaConfigSecretName(instance, area, config.PurposeMigrate) {
				// dcctl writes it before the release and states its digest; a carried entry
				// would overwrite it with bytes that no longer match.
				return fmt.Errorf("extraSecrets cannot write the reserved Secret %s, which holds %s's database document for the upgrade's preflight. "+
					"Nothing has been changed. extraSecrets is carried from the previous release, which no dcctl option or overlay edits: remove the entry from the release's own values with Helm, then run the upgrade again", name, area)
			}
		}
		if !isInstanceConfigMountSecret(instance, name) {
			continue
		}
		live, err := typed.CoreV1().Secrets(ns).Get(ctx, name, metav1.GetOptions{})
		switch {
		case apierrors.IsNotFound(err):
			continue
		case err != nil:
			return fmt.Errorf("reading Secret %s/%s, to tell whether extraSecrets would write a staged copy of the instance configuration: %w", ns, name, err)
		}
		if live.Labels[instanceConfigMountLabel] == "true" {
			return fmt.Errorf("extraSecrets cannot write the reserved Secret %s: dcctl staged it as a copy of the instance configuration, which holds the instance root key. "+
				"Nothing has been changed. extraSecrets is carried from the previous release, which no dcctl option or overlay edits: remove the entry from the release's own values with Helm, then run the upgrade again", name)
		}
	}
	return nil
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
		// Immutability is what makes the content-derived name a promise: a mutable Secret
		// under the name can be changed later, under a pod of an older ReplicaSet that
		// restarts on it.
		if existing.Immutable == nil || !*existing.Immutable {
			return fmt.Errorf("Secret %s/%s exists but is not immutable. It is named by its content, which only an immutable Secret can promise, so it was not written by dcctl: remove it and retry", ns, check.MountSecret)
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
