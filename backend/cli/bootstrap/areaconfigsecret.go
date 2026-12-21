// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"helm.sh/helm/v3/pkg/kube"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// The reduced instance documents of the AREA-BOUND areas (auth.IsAreaBoundCaller), each in a Secret
// of its own.
//
// Every other area mounts the runtime instance document, which carries shared credentials: the
// service-auth secret, the database owner's password, the broker
// logins. An area-bound area must hold none of them, so its pods mount a document REDUCED from
// that one by config.AreaDocument's leaf allow-list, at the same path, from
// dci-<id>-config-<area>. Its migration Job mounts a second reduction, which keeps the database
// configuration in full, from dci-<id>-config-<area>-migrate; nothing that serves traffic mounts
// that one (templates/deployment.yaml never names it; a chart test holds that).
//
// 🔴 BOTH DERIVED DOCUMENTS ARE CHECKED BEFORE ANY SECRET IS WRITTEN. prepareInstanceConfigSecrets
// reduces, re-checks the reduction against the accept list (an error AND a non-empty refused-path
// list are both refusals), and load-checks each document the way the area will load it: the
// runtime one as its pods do, the migrate one as its migration Job does.
// A run that cannot produce a document the area accepts stops with nothing written, rather than
// writing the instance document and then failing on the area's.
//
// 🔑 THE CHECKSUM IS THE RUNTIME BYTES'. The area's pods roll when the document they mount
// changes, and only then: a broker CA change rolls them, while a database owner password, the
// shared service secret or the root key, none of which the runtime document carries, do not.

// areaConfigSecretName is the Secret the chart mounts into area's pods (runtime) or its migration
// Job (migrate): devicechain.areaConfigSecret in templates/_helpers.tpl.
func areaConfigSecretName(instance, area string, purpose config.Purpose) string {
	if purpose == config.PurposeMigrate {
		return fmt.Sprintf("dci-%s-config-%s-migrate", instance, area)
	}
	return fmt.Sprintf("dci-%s-config-%s", instance, area)
}

// instanceConfigSecretSet is every configuration Secret one run writes, derived and checked
// before the first of them is written.
type instanceConfigSecretSet struct {
	// Secrets in write order: the instance document, then each area-bound area's runtime and
	// migrate documents, then each migrate-only area's migrate document.
	Secrets []ownedSecret
	// RuntimeChecksums maps each area-bound area this run deploys to the sha256 of its runtime
	// document: the value of the chart's instance.areaConfigChecksums.<area>.
	RuntimeChecksums map[string]string
	// MigrateChecksums maps the same areas, and the migrate-only areas
	// (config.MigrateDocumentAreas), to the sha256 of their migrate document: the value of
	// instance.areaMigrateConfigChecksums.<area>, without which the chart refuses an external-config
	// release, since it cannot see that the Job's Secret exists.
	MigrateChecksums map[string]string
}

// areaNames returns the area-bound Secret names in the set, the instance document's excluded.
func (s instanceConfigSecretSet) areaNames() []string {
	var out []string
	for _, sec := range s.Secrets[1:] {
		out = append(out, sec.Name)
	}
	return out
}

// prepareInstanceConfigSecrets derives every configuration Secret this run writes from doc, the
// instance document, and refuses (writing nothing; it touches no cluster) when a derived document
// cannot be produced or would not be accepted.
func prepareInstanceConfigSecrets(st *State, doc []byte) (instanceConfigSecretSet, error) {
	doc, err := checkedFailedReplayDocument(doc, true)
	if err != nil {
		return instanceConfigSecretSet{}, err
	}
	runtimeDoc, err := instanceRuntimeDocument(doc)
	if err != nil {
		return instanceConfigSecretSet{}, err
	}
	instance := instanceConfigSecret(st.Instance, doc)
	instance.Data[instanceRuntimeConfigKey] = string(runtimeDoc)
	set := instanceConfigSecretSet{
		Secrets:          []ownedSecret{instance},
		RuntimeChecksums: map[string]string{},
		MigrateChecksums: map[string]string{},
	}
	areas, err := areaMintAreas(st)
	if err != nil {
		return instanceConfigSecretSet{}, err
	}
	for _, area := range areas {
		runtime, err := deriveAreaDocument(doc, area, config.PurposeRuntime)
		if err != nil {
			return instanceConfigSecretSet{}, err
		}
		// Loaded the way the area loads it: the accept-list walk, then decode, defaults and
		// Validate. A runtime document the area would refuse to start on is refused here.
		if _, err := config.AreaBoundInstanceConfiguration(runtime, area, config.PurposeRuntime); err != nil {
			return instanceConfigSecretSet{}, fmt.Errorf("the reduced configuration document for area %s would not load: %w", area, err)
		}
		migrate, err := deriveAreaDocument(doc, area, config.PurposeMigrate)
		if err != nil {
			return instanceConfigSecretSet{}, err
		}
		// ...and the migrate document the way the area's migration Job loads it.
		if _, err := config.AreaBoundInstanceConfiguration(migrate, area, config.PurposeMigrate); err != nil {
			return instanceConfigSecretSet{}, fmt.Errorf("the reduced migrate configuration document for area %s would not load: %w", area, err)
		}
		set.Secrets = append(set.Secrets,
			areaConfigSecret(st.Instance, area, config.PurposeRuntime, runtime),
			areaConfigSecret(st.Instance, area, config.PurposeMigrate, migrate))
		set.RuntimeChecksums[area] = fmt.Sprintf("%x", sha256.Sum256(runtime))
		set.MigrateChecksums[area] = fmt.Sprintf("%x", sha256.Sum256(migrate))
	}
	// The migrate-only areas: device-management's replacement preflight, a pre-upgrade hook
	// that applies its chain before any pod rolls, needs the relational store and nothing
	// else. Every instance runs device-management, so the document is written on every run.
	for _, area := range config.MigrateDocumentAreas() {
		migrate, err := deriveAreaDocument(doc, area, config.PurposeMigrate)
		if err != nil {
			return instanceConfigSecretSet{}, err
		}
		if _, err := config.AreaBoundInstanceConfiguration(migrate, area, config.PurposeMigrate); err != nil {
			return instanceConfigSecretSet{}, fmt.Errorf("the reduced migrate configuration document for area %s would not load: %w", area, err)
		}
		set.Secrets = append(set.Secrets, areaConfigSecret(st.Instance, area, config.PurposeMigrate, migrate))
		set.MigrateChecksums[area] = fmt.Sprintf("%x", sha256.Sum256(migrate))
	}
	return set, nil
}

// deriveAreaDocument reduces doc for area and purpose and checks the result against the purpose's
// accept list. CheckAreaDocument answers with paths AND an error, and both are refusals: a nil
// error with paths in the list is a document the area would refuse.
func deriveAreaDocument(doc []byte, area string, purpose config.Purpose) ([]byte, error) {
	reduced, err := config.AreaDocument(doc, area, purpose)
	if err != nil {
		return nil, fmt.Errorf("deriving the %s configuration document for area %s: %w", purpose, area, err)
	}
	refused, err := checkAreaDocument(reduced, area, purpose)
	if err != nil {
		return nil, fmt.Errorf("checking the %s configuration document for area %s: %w", purpose, area, err)
	}
	if len(refused) > 0 {
		return nil, fmt.Errorf("the %s configuration document derived for area %s carries keys the area does not accept: %s",
			purpose, area, strings.Join(refused, ", "))
	}
	return reduced, nil
}

// checkAreaDocument is config.CheckAreaDocument. A variable only so a test can make it answer with
// refused paths and a nil error, which the real reducer and checker, built from one list, never do.
var checkAreaDocument = config.CheckAreaDocument

// areaConfigSecret is one derived document's Secret. It carries the document under the key the
// instance Secret uses, so the area's loader reads /etc/dci-config/instance as every area does,
// and the keep policy for the reason instanceConfigSecret gives.
func areaConfigSecret(instance, area string, purpose config.Purpose, doc []byte) ownedSecret {
	return ownedSecret{
		Name:      areaConfigSecretName(instance, area, purpose),
		Namespace: InstanceNamespace(instance),
		Type:      corev1.SecretTypeOpaque,
		Labels: map[string]string{
			"devicechain.io/instance":     instance,
			"app.kubernetes.io/component": area,
		},
		Annotations: map[string]string{kube.ResourcePolicyAnno: kube.KeepPolicy},
		Data:        map[string]string{instanceConfigSecretKey: string(doc)},
	}
}

// withAreaConfigChecksums writes instance.areaConfigChecksums and instance.areaMigrateConfigChecksums
// into install values: under instance.existingSecret the chart cannot read the areas' documents, so
// it cannot hash them.
func withAreaConfigChecksums(vals map[string]interface{}, set instanceConfigSecretSet) {
	for key, sums := range map[string]map[string]string{
		"areaConfigChecksums":        set.RuntimeChecksums,
		"areaMigrateConfigChecksums": set.MigrateChecksums,
	} {
		if len(sums) == 0 {
			continue
		}
		inst, _ := vals["instance"].(map[string]interface{})
		if inst == nil {
			inst = map[string]interface{}{}
			vals["instance"] = inst
		}
		m := map[string]interface{}{}
		for area, sum := range sums {
			m[area] = sum
		}
		inst[key] = m
	}
}

// refuseAreaBoundWithoutBrokerAuth refuses a run that deploys an area-bound area onto a broker
// that authenticates nobody. The area's boundary is that it holds no broker login; on a broker
// with authentication off, holding none is no boundary at all, since an anonymous connection can
// publish anything. It covers every path that deploys the area (install, profile full included,
// upgrade, enable-area), since all of them pass through helmInstall. dcctl always mints the
// callout issuer, so in practice this guards a State that lost it.
func refuseAreaBoundWithoutBrokerAuth(st *State) error {
	areas, err := areaMintAreas(st)
	if err != nil {
		return err
	}
	if len(areas) == 0 || st.Values["natsCalloutIssuerPublic"] != "" {
		return nil
	}
	return fmt.Errorf("refusing to deploy %s: an area-bound area relies on the broker refusing any connection that presents no login, "+
		"and this instance's broker runs without authentication (no callout issuer is configured). "+
		"Re-run bootstrap so the broker credentials are minted, or leave %s disabled",
		strings.Join(areas, ", "), strings.Join(areas, ", "))
}

// tofuAreaBoundVar is the OpenTofu variable naming the area-bound areas this run deploys, so the
// instance root's precondition refuses them on a broker without authentication. Empty when none
// is deployed: the root's default is then the same empty list. When the run's areas cannot be
// resolved it names every area-bound area, so the precondition still demands authentication
// rather than going quiet.
func tofuAreaBoundVar(st *State) string {
	areas, err := areaMintAreas(st)
	if err != nil {
		areas = auth.AreaBoundCallerNames()
	}
	if len(areas) == 0 {
		return ""
	}
	quoted := make([]string, 0, len(areas))
	for _, a := range slices.Sorted(slices.Values(areas)) {
		quoted = append(quoted, fmt.Sprintf("%q", a))
	}
	return "area_bound_areas_enabled=[" + strings.Join(quoted, ",") + "]"
}

// refuseForeignAreaConfigSecrets checks ownership of the area documents and cursor Secret before
// the release writes credentials. Area documents may also belong to the chart for this release
// (adoptChartWrittenSecret takes them over).
func refuseForeignAreaConfigSecrets(ctx context.Context, typed kubernetes.Interface, st *State,
	set instanceConfigSecretSet, releaseName, releaseNamespace string,
) error {
	owner := instanceOwner(st.Instance, st.InstanceUID)
	ns := InstanceNamespace(st.Instance)
	if _, enabled := set.RuntimeChecksums["automation"]; enabled {
		if err := refuseForeignSecret(ctx, typed, owner, ns, intentEventKeysSecretName(st.Instance)); err != nil {
			return err
		}
	}
	for _, name := range set.areaNames() {
		if chartWritten, err := chartWrittenSecret(ctx, typed, ns, name, releaseName, releaseNamespace); err != nil {
			return err
		} else if chartWritten {
			continue
		}
		if err := refuseForeignSecret(ctx, typed, owner, ns, name); err != nil {
			return err
		}
	}
	return nil
}

// writeInstanceConfigSecrets writes every Secret in set, in order.
func writeInstanceConfigSecrets(ctx context.Context, typed kubernetes.Interface, st *State, set instanceConfigSecretSet, hold ...*Writers) error {
	owner := instanceOwner(st.Instance, st.InstanceUID)
	if _, enabled := set.RuntimeChecksums["automation"]; enabled {
		if err := writeIntentEventKeys(ctx, typed, st, owner, hold...); err != nil {
			return err
		}
	}
	for _, s := range set.Secrets {
		if err := writeOwnedSecret(ctx, typed, owner, s, time.Now, hold...); err != nil {
			return err
		}
	}
	// Persist the legacy copy first, so a rerun after an interrupted install
	// rediscovers the same key before attempting to create the dedicated Secret.
	return ensureRootKeySecret(ctx, typed, st.Instance, st.Values["secretsRootKey"], hold...)
}

const intentEventKeysEntry = "intent-event-keys"

func intentEventKeysSecretName(instance string) string {
	return fmt.Sprintf("dci-%s-automation-intent-events", instance)
}

// A relational restore starts a new cursor generation because the journal may have rewound.
func writeIntentEventKeys(ctx context.Context, typed kubernetes.Interface, st *State, owner secretOwner, hold ...*Writers) error {
	ns := InstanceNamespace(st.Instance)
	name := intentEventKeysSecretName(st.Instance)
	if owner.UID == "" {
		return fmt.Errorf("refusing to mint %s/%s: the instance declaration has no UID", ns, name)
	}
	secrets := secretAPI(typed, ns, hold)
	current, err := secrets.Get(ctx, name, metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("reading automation's cursor Secret %s: %w", name, err)
	}
	if err == nil {
		if reason := foreignReason(readOwnership(current), owner); reason != "" {
			return &ErrForeignSecret{ns, name, reason}
		}
	}

	var key string
	if !st.Restore.RestoresRelationalStore() {
		if err == nil && len(current.Data[intentEventKeysEntry]) > 0 {
			return nil
		}
		// Move the key from the runtime Secret used by earlier intent feed builds
		// before writeInstanceConfigSecrets replaces that Secret's contents.
		runtime := areaConfigSecretName(st.Instance, "automation", config.PurposeRuntime)
		legacy, err := secrets.Get(ctx, runtime, metav1.GetOptions{})
		if err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("reading automation's runtime Secret %s: %w", runtime, err)
		}
		if err == nil && len(legacy.Data[intentEventKeysEntry]) > 0 {
			if reason := foreignReason(readOwnership(legacy), owner); reason != "" {
				return &ErrForeignSecret{ns, runtime, reason}
			}
			key = string(legacy.Data[intentEventKeysEntry])
		}
	}
	if key == "" {
		var raw [32]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return fmt.Errorf("generating automation's cursor key: %w", err)
		}
		key = fmt.Sprintf("%x", raw)
	}
	spec := ownedSecret{
		Name: name, Namespace: ns, Type: corev1.SecretTypeOpaque,
		Labels: map[string]string{
			"devicechain.io/instance":     st.Instance,
			"app.kubernetes.io/component": "automation",
		},
		Data: map[string]string{intentEventKeysEntry: key},
	}
	// Use the object we checked. A racing create or update must not overwrite a
	// key a different run has just installed.
	if apierrors.IsNotFound(err) {
		return createOwnedSecret(ctx, secrets, owner, spec, time.Now)
	}
	applyOwnedSecretFields(current, spec)
	if _, err := secrets.Update(ctx, current, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("updating automation's cursor Secret %s: %w", name, err)
	}
	return nil
}
