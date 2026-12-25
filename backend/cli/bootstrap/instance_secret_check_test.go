// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

const gitopsInstance = "dctest"

var (
	gitopsDocOnce sync.Once
	gitopsDoc     []byte
	gitopsDocErr  error
)

// gitopsInstanceDocument is a real instance document, rendered by the chart from inline
// values, with the instance root key in it: what a GitOps supplier would copy into the
// `instance` entry.
func gitopsInstanceDocument(t *testing.T) []byte {
	t.Helper()
	gitopsDocOnce.Do(func() {
		ch, err := loadEmbeddedChart()
		if err != nil {
			gitopsDocErr = err
			return
		}
		gitopsDoc, gitopsDocErr = renderInstanceConfigDocument(t.Context(), ch, map[string]interface{}{"instance": map[string]interface{}{
			"id": gitopsInstance,
			"config": map[string]interface{}{"infrastructure": map[string]interface{}{
				"secrets": map[string]interface{}{"rootKey": testRootKey},
			}},
		}})
	})
	if gitopsDocErr != nil {
		t.Fatal(gitopsDocErr)
	}
	return slices.Clone(gitopsDoc)
}

// editDocument applies edit to a decoded copy of raw and re-encodes it.
func editDocument(t *testing.T, raw []byte, edit func(map[string]any)) []byte {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	edit(doc)
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func withReplayFalse(doc map[string]any) {
	infra := doc["infrastructure"].(map[string]any)
	messaging, _ := infra["messaging"].(map[string]any)
	if messaging == nil {
		messaging = map[string]any{}
		infra["messaging"] = messaging
	}
	messaging["failedEventReplay"] = false
}

// gitopsSecrets is a Secret pair as a GitOps supplier writes it: both entries, the runtime
// one derived from the instance one, and the dedicated root-key Secret.
func gitopsSecrets(t *testing.T, instance []byte) (config, rootKey *corev1.Secret, checksum string) {
	t.Helper()
	runtime, err := instanceRuntimeDocument(instance)
	if err != nil {
		t.Fatal(err)
	}
	ns := InstanceNamespace(gitopsInstance)
	config = &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: instanceConfigSecretName(gitopsInstance), Namespace: ns},
		Data:       map[string][]byte{"instance": instance, instanceRuntimeConfigKey: runtime},
	}
	rootKey = &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: rootKeySecretName(gitopsInstance), Namespace: ns},
		Data:       map[string][]byte{rootKeySecretKey: []byte(testRootKey)},
	}
	return config, rootKey, instanceConfigChecksum(runtime)
}

// The negative control for every refusal below: a Secret written the way dcctl writes it
// passes, and needs no versioned mount.
func TestInstanceSecretCheckPassesAWellFormedSecret(t *testing.T) {
	config, rootKey, sum := gitopsSecrets(t, gitopsInstanceDocument(t))
	got, err := checkInstanceConfigSecret(gitopsInstance, config, rootKey, sum)
	if err != nil {
		t.Fatal(err)
	}
	if got.Sanitise || got.MountSecret != "" || got.Checksum != sum || instanceConfigMountValues(got) != nil {
		t.Fatalf("a clean Secret asked for a mount: %+v", got)
	}
}

// Every way a supplied Secret can stop pods or leave them on stale configuration is refused,
// naming the entry. The runtime-entry cases are the planted "validated only the instance
// entry" defect: the `instance` entry is good in each, so only a check of BOTH catches them.
func TestInstanceSecretCheckRefusals(t *testing.T) {
	good := gitopsInstanceDocument(t)
	for _, tc := range []struct {
		name  string
		plant func(t *testing.T, config, rootKey *corev1.Secret, sum *string)
		want  string
	}{
		{"runtime entry missing", func(t *testing.T, c, _ *corev1.Secret, _ *string) {
			delete(c.Data, instanceRuntimeConfigKey)
		}, "no instance-runtime entry"},
		{"instance entry missing", func(t *testing.T, c, _ *corev1.Secret, sum *string) {
			delete(c.Data, "instance")
		}, "no instance entry"},
		{"runtime entry not JSON", func(t *testing.T, c, _ *corev1.Secret, sum *string) {
			c.Data[instanceRuntimeConfigKey] = []byte("{not json")
			*sum = instanceConfigChecksum(c.Data[instanceRuntimeConfigKey])
		}, "entry instance-runtime"},
		{"runtime entry has an unknown key", func(t *testing.T, c, _ *corev1.Secret, sum *string) {
			c.Data[instanceRuntimeConfigKey] = editDocument(t, c.Data[instanceRuntimeConfigKey], func(d map[string]any) { d["plantedKey"] = 1 })
			*sum = instanceConfigChecksum(c.Data[instanceRuntimeConfigKey])
		}, "entry instance-runtime is a document the services will refuse"},
		{"runtime entry turns replay on", func(t *testing.T, c, _ *corev1.Secret, sum *string) {
			c.Data[instanceRuntimeConfigKey] = editDocument(t, c.Data[instanceRuntimeConfigKey], func(d map[string]any) {
				withReplayFalse(d)
				d["infrastructure"].(map[string]any)["messaging"].(map[string]any)["failedEventReplay"] = true
			})
			*sum = instanceConfigChecksum(c.Data[instanceRuntimeConfigKey])
		}, "dcctl upgrade --failed-event-replay"},
		{"runtime entry carries the root key", func(t *testing.T, c, _ *corev1.Secret, sum *string) {
			c.Data[instanceRuntimeConfigKey] = c.Data["instance"]
			*sum = instanceConfigChecksum(c.Data[instanceRuntimeConfigKey])
		}, "carries infrastructure.secrets.rootKey"},
		{"runtime entry differs from instance", func(t *testing.T, c, _ *corev1.Secret, sum *string) {
			c.Data[instanceRuntimeConfigKey] = editDocument(t, c.Data[instanceRuntimeConfigKey], func(d map[string]any) {
				d["infrastructure"].(map[string]any)["shutdown"].(map[string]any)["terminationGracePeriodSeconds"] = 91
			})
			*sum = instanceConfigChecksum(c.Data[instanceRuntimeConfigKey])
		}, "is not entry instance without its root key"},
		{"instance entry has an unknown key", func(t *testing.T, c, _ *corev1.Secret, sum *string) {
			c.Data["instance"] = editDocument(t, c.Data["instance"], func(d map[string]any) { d["plantedKey"] = 1 })
		}, "entry instance is a document the services will refuse"},
		{"instance entry lost its root key", func(t *testing.T, c, _ *corev1.Secret, sum *string) {
			c.Data["instance"] = c.Data[instanceRuntimeConfigKey]
		}, "must carry the original root key"},
		{"instance entry carries the key twice", func(t *testing.T, c, _ *corev1.Secret, sum *string) {
			c.Data["instance"] = editDocument(t, c.Data["instance"], func(d map[string]any) {
				d["infrastructure"].(map[string]any)["secrets"].(map[string]any)["RootKey"] = testRootKey
			})
		}, "must carry the original root key once"},
		{"instance entry key is empty", func(t *testing.T, c, _ *corev1.Secret, sum *string) {
			c.Data["instance"] = editDocument(t, c.Data["instance"], func(d map[string]any) {
				d["infrastructure"].(map[string]any)["secrets"].(map[string]any)["rootKey"] = ""
			})
		}, "must carry the original root key once"},
		{"instance entry key differs from the dedicated Secret", func(t *testing.T, _, rk *corev1.Secret, _ *string) {
			rk.Data[rootKeySecretKey] = []byte(base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 32))))
		}, "have different root keys"},
		{"dedicated root-key Secret missing", nil, "dci-dctest-root-key does not exist"},
		{"checksum stale", func(t *testing.T, _, _ *corev1.Secret, sum *string) {
			*sum = digest("stale")
		}, "has sha256"},
		{"checksum of the instance entry instead", func(t *testing.T, c, _ *corev1.Secret, sum *string) {
			*sum = instanceConfigChecksum(c.Data["instance"])
		}, "has sha256"},
		{"checksum malformed", func(t *testing.T, _, _ *corev1.Secret, sum *string) {
			*sum = strings.ToUpper(*sum)
		}, "not a sha256 digest"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config, rootKey, sum := gitopsSecrets(t, slices.Clone(good))
			if tc.plant != nil {
				tc.plant(t, config, rootKey, &sum)
			} else {
				rootKey = nil
			}
			_, err := checkInstanceConfigSecret(gitopsInstance, config, rootKey, sum)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want a refusal containing %q, got %v", tc.want, err)
			}
			if strings.Contains(err.Error(), testRootKey) {
				t.Fatal("the refusal prints the root key")
			}
		})
	}
}

// A Secret that still carries the replay key (false) passes, and asks for a versioned copy
// without it: the canonical entries and their root key are left exactly as supplied, and the
// copy differs from them in the replay key alone.
func TestInstanceSecretCheckSanitisesIntoAVersionedCopy(t *testing.T) {
	for _, where := range []string{"both", "instance", "instance-runtime"} {
		t.Run(where, func(t *testing.T) {
			base := gitopsInstanceDocument(t)
			config, rootKey, _ := gitopsSecrets(t, base)
			if where != "instance-runtime" {
				config.Data["instance"] = editDocument(t, config.Data["instance"], withReplayFalse)
			}
			if where != "instance" {
				config.Data[instanceRuntimeConfigKey] = editDocument(t, config.Data[instanceRuntimeConfigKey], withReplayFalse)
			}
			original := map[string][]byte{"instance": slices.Clone(config.Data["instance"]), instanceRuntimeConfigKey: slices.Clone(config.Data[instanceRuntimeConfigKey])}
			sum := instanceConfigChecksum(config.Data[instanceRuntimeConfigKey])
			got, err := checkInstanceConfigSecret(gitopsInstance, config, rootKey, sum)
			if err != nil {
				t.Fatal(err)
			}
			if !got.Sanitise || !strings.HasPrefix(got.MountSecret, "dci-dctest-config-mount-") || len(got.MountSecret) != len("dci-dctest-config-mount-")+16 {
				t.Fatalf("no versioned mount asked for: %+v", got)
			}
			for entry, raw := range original {
				if string(config.Data[entry]) != string(raw) {
					t.Fatalf("the check changed the canonical %s entry", entry)
				}
				staged := got.mountData[entry]
				if scan, err := scanFailedReplayDocument(staged); err != nil || scan.occurrences != 0 {
					t.Fatalf("staged %s still carries the replay key (%v)", entry, err)
				}
				want, err := checkedFailedReplayDocument(raw, true)
				if err != nil {
					t.Fatal(err)
				}
				if string(staged) != string(want) {
					t.Fatalf("staged %s differs from the supplied entry beyond the replay key", entry)
				}
			}
			if keys, err := documentRootKeys(got.mountData["instance"]); err != nil || !slices.Equal(keys, []string{testRootKey}) {
				t.Fatalf("staged instance entry lost the original key material: %v %v", len(keys), err)
			}
			if keys, _ := documentRootKeys(got.mountData[instanceRuntimeConfigKey]); len(keys) != 0 {
				t.Fatal("staged runtime entry carries the root key")
			}
			overlay := instanceConfigMountValues(got)
			if overlay["instance"].(map[string]any)["configMountSecret"] != got.MountSecret {
				t.Fatalf("values overlay %v does not name %s", overlay, got.MountSecret)
			}
		})
	}
}

// The copy is named by its content: a different document is a different name, and the same
// document is the same name on every run.
func TestInstanceConfigMountNameFollowsContent(t *testing.T) {
	name := func(t *testing.T, grace int) string {
		doc := editDocument(t, gitopsInstanceDocument(t), func(d map[string]any) {
			withReplayFalse(d)
			d["infrastructure"].(map[string]any)["shutdown"].(map[string]any)["terminationGracePeriodSeconds"] = grace
		})
		config, rootKey, sum := gitopsSecrets(t, doc)
		got, err := checkInstanceConfigSecret(gitopsInstance, config, rootKey, sum)
		if err != nil {
			t.Fatal(err)
		}
		return got.MountSecret
	}
	if a, b := name(t, 60), name(t, 60); a != b {
		t.Fatalf("the same content named %s and %s", a, b)
	}
	if a, b := name(t, 60), name(t, 61); a == b {
		t.Fatalf("different content shares the name %s", a)
	}
}

// Staging creates the copy once, immutable and labelled, reuses an identical one, refuses one
// that holds anything else, writes nothing for a clean Secret, and never touches the
// canonical Secret.
func TestStageInstanceConfigMount(t *testing.T) {
	config, rootKey, _ := gitopsSecrets(t, editDocument(t, gitopsInstanceDocument(t), withReplayFalse))
	sum := instanceConfigChecksum(config.Data[instanceRuntimeConfigKey])
	kube := fake.NewSimpleClientset(config, rootKey)
	check, err := readInstanceConfigSecret(t.Context(), kube, gitopsInstance, sum)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := stageInstanceConfigMount(t.Context(), kube, gitopsInstance, check); err != nil {
			t.Fatal(err)
		}
	}
	ns := InstanceNamespace(gitopsInstance)
	staged, err := kube.CoreV1().Secrets(ns).Get(t.Context(), check.MountSecret, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if staged.Immutable == nil || !*staged.Immutable || staged.Labels[instanceConfigMountLabel] != "true" {
		t.Fatalf("staged copy is not an immutable, labelled Secret: %+v", staged.ObjectMeta)
	}
	for _, a := range kube.Actions() {
		if a.GetVerb() != "get" && a.GetVerb() != "create" {
			t.Fatalf("staging did %s", a.GetVerb())
		}
	}
	canonical, _ := kube.CoreV1().Secrets(ns).Get(t.Context(), config.Name, metav1.GetOptions{})
	if string(canonical.Data["instance"]) != string(config.Data["instance"]) {
		t.Fatal("staging changed the canonical Secret")
	}

	// A copy under the same name with other content is refused, not overwritten.
	tampered := staged.DeepCopy()
	tampered.Data["instance"] = []byte("{}")
	other := fake.NewSimpleClientset(config, rootKey, tampered)
	if err := stageInstanceConfigMount(t.Context(), other, gitopsInstance, check); err == nil || !strings.Contains(err.Error(), "different content") {
		t.Fatalf("a foreign copy was accepted: %v", err)
	}
	extra := staged.DeepCopy()
	extra.Data["planted"] = []byte("x")
	if err := stageInstanceConfigMount(t.Context(), fake.NewSimpleClientset(extra), gitopsInstance, check); err == nil {
		t.Fatal("a copy with an extra entry was accepted")
	}

	// A clean Secret stages nothing.
	clean, cleanKey, cleanSum := gitopsSecrets(t, gitopsInstanceDocument(t))
	quiet := fake.NewSimpleClientset(clean, cleanKey)
	cleanCheck, err := readInstanceConfigSecret(t.Context(), quiet, gitopsInstance, cleanSum)
	if err != nil {
		t.Fatal(err)
	}
	if err := stageInstanceConfigMount(t.Context(), quiet, gitopsInstance, cleanCheck); err != nil {
		t.Fatal(err)
	}
	for _, a := range quiet.Actions() {
		if a.GetVerb() != "get" {
			t.Fatalf("a clean Secret caused a %s", a.GetVerb())
		}
	}
}

func TestReadInstanceConfigSecretMissing(t *testing.T) {
	_, err := readInstanceConfigSecret(t.Context(), fake.NewSimpleClientset(), gitopsInstance, digest("a"))
	if !apierrors.IsNotFound(err) {
		t.Fatalf("want the NotFound read error, got %v", err)
	}
}

// withLogging writes the infrastructure.logging object into a document as literal text, in
// the order given: editDocument re-encodes through a map, which sorts keys, and the order of
// case variants is exactly what these tests are about.
func withLogging(t *testing.T, raw []byte, logging string) []byte {
	t.Helper()
	cleared := editDocument(t, raw, func(d map[string]any) { delete(d["infrastructure"].(map[string]any), "logging") })
	out := strings.Replace(string(cleared), `"infrastructure":{`, `"infrastructure":{"logging":`+logging+`,`, 1)
	if out == string(cleared) {
		t.Fatal("the document has no infrastructure object")
	}
	return []byte(out)
}

func loadedLogLevel(t *testing.T, raw []byte) string {
	t.Helper()
	cfg, err := loadInstanceDocument(raw)
	if err != nil {
		t.Fatalf("the document does not load: %v", err)
	}
	return cfg.Infrastructure.Logging.Level
}

// The services apply case variants of one key in document order, so removing the replay key
// must leave every other byte where it was. A re-encoding through a map sorts "Level" before
// "level" and turns a document that loads as info into one that does not load at all. The
// check judges the bytes it stages, not only the bytes it was given.
func TestInstanceSecretCheckStagesBytesThatLoadAsSupplied(t *testing.T) {
	for _, tc := range []struct{ logging, want string }{
		{`{"level":"bogus","Level":"info"}`, "info"},
		{`{"level":"error","Level":"warn"}`, "warn"},
	} {
		t.Run(tc.logging, func(t *testing.T) {
			base := editDocument(t, gitopsInstanceDocument(t), withReplayFalse)
			instance := withLogging(t, base, tc.logging)
			runtimeDoc, err := instanceRuntimeDocument(base)
			if err != nil {
				t.Fatal(err)
			}
			runtimeDoc = withLogging(t, editDocument(t, runtimeDoc, withReplayFalse), tc.logging)
			config, rootKey, _ := gitopsSecrets(t, gitopsInstanceDocument(t))
			config.Data = map[string][]byte{"instance": instance, instanceRuntimeConfigKey: runtimeDoc}
			got, err := checkInstanceConfigSecret(gitopsInstance, config, rootKey, instanceConfigChecksum(runtimeDoc))
			if err != nil {
				t.Fatal(err)
			}
			if !got.Sanitise {
				t.Fatal("no copy asked for")
			}
			for entry, supplied := range config.Data {
				if level := loadedLogLevel(t, supplied); level != tc.want {
					t.Fatalf("fixture: supplied %s loads as %q", entry, level)
				}
				staged := got.mountData[entry]
				if level := loadedLogLevel(t, staged); level != tc.want {
					t.Fatalf("staged %s loads with log level %q, supplied %q", entry, level, tc.want)
				}
				if !strings.Contains(string(staged), `"logging":`+tc.logging) {
					t.Fatalf("staged %s moved bytes it had no reason to touch", entry)
				}
			}
		})
	}
}

// The two entries are compared as the services load them. A pair equal as JSON maps can load
// differently (case variants in different orders) and is refused; a pair that differs only in
// the spelling of a key loads the same and passes.
func TestInstanceSecretCheckComparesEffectiveConfiguration(t *testing.T) {
	build := func(t *testing.T, instanceLogging, runtimeLogging string) (*corev1.Secret, *corev1.Secret, string) {
		base := gitopsInstanceDocument(t)
		runtimeDoc, err := instanceRuntimeDocument(base)
		if err != nil {
			t.Fatal(err)
		}
		runtimeDoc = withLogging(t, runtimeDoc, runtimeLogging)
		config, rootKey, _ := gitopsSecrets(t, base)
		config.Data = map[string][]byte{"instance": withLogging(t, base, instanceLogging), instanceRuntimeConfigKey: runtimeDoc}
		return config, rootKey, instanceConfigChecksum(runtimeDoc)
	}
	config, rootKey, sum := build(t, `{"level":"warn","Level":"info"}`, `{"Level":"info","level":"warn"}`)
	if _, err := checkInstanceConfigSecret(gitopsInstance, config, rootKey, sum); err == nil || !strings.Contains(err.Error(), "is not entry instance without its root key") {
		t.Fatalf("entries that load as info and warn were accepted: %v", err)
	}
	// The counterweight: the same setting under two spellings is one configuration.
	config, rootKey, sum = build(t, `{"level":"info"}`, `{"Level":"info"}`)
	if _, err := checkInstanceConfigSecret(gitopsInstance, config, rootKey, sum); err != nil {
		t.Fatalf("entries that load identically were refused: %v", err)
	}
}

// A copy under the content-derived name is reused only when it is immutable: a mutable one can
// be changed later under a pod that restarts on it.
func TestStageInstanceConfigMountRefusesAMutableCopy(t *testing.T) {
	config, rootKey, _ := gitopsSecrets(t, editDocument(t, gitopsInstanceDocument(t), withReplayFalse))
	sum := instanceConfigChecksum(config.Data[instanceRuntimeConfigKey])
	check, err := checkInstanceConfigSecret(gitopsInstance, config, rootKey, sum)
	if err != nil {
		t.Fatal(err)
	}
	planted := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: check.MountSecret, Namespace: InstanceNamespace(gitopsInstance)},
		Data:       check.mountData,
	}
	err = stageInstanceConfigMount(t.Context(), fake.NewSimpleClientset(planted), gitopsInstance, check)
	if err == nil || !strings.Contains(err.Error(), "not immutable") {
		t.Fatalf("a mutable copy with the right content was accepted: %v", err)
	}
	immutable := true
	planted.Immutable = &immutable
	if err := stageInstanceConfigMount(t.Context(), fake.NewSimpleClientset(planted), gitopsInstance, check); err != nil {
		t.Fatalf("an immutable copy with the right content was refused: %v", err)
	}
}

// The runtime entry may leave out a secrets block that removing the root key leaves empty in
// the instance entry: the services load the two the same, so they are one configuration.
func TestInstanceSecretCheckAcceptsAnOmittedEmptySecretsBlock(t *testing.T) {
	// The instance entry's secrets block holds the root key and nothing else, so removing the
	// key leaves it empty; the runtime entry has no secrets block at all.
	instance := editDocument(t, gitopsInstanceDocument(t), func(d map[string]any) {
		d["infrastructure"].(map[string]any)["secrets"] = map[string]any{"rootKey": testRootKey}
	})
	config, rootKey, _ := gitopsSecrets(t, instance)
	runtimeDoc := editDocument(t, config.Data[instanceRuntimeConfigKey], func(d map[string]any) {
		infra := d["infrastructure"].(map[string]any)
		if secrets, ok := infra["secrets"].(map[string]any); !ok || len(secrets) != 0 {
			t.Fatalf("fixture: the derived runtime secrets block is not an empty object: %v", infra["secrets"])
		}
		delete(infra, "secrets")
	})
	config.Data[instanceRuntimeConfigKey] = runtimeDoc
	if _, err := checkInstanceConfigSecret(gitopsInstance, config, rootKey, instanceConfigChecksum(runtimeDoc)); err != nil {
		t.Fatalf("a runtime entry without the empty secrets block was refused: %v", err)
	}
}
