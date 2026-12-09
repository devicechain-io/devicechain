// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// The values an upgrade takes from the release it is replacing.
//
// 🔴 THESE ARE WHAT AN INFRASTRUCTURE APPLY REPORTED, AND EVERY ONE OF THEM FAILS
// SILENTLY. They are not credentials and not topology; they are recorded in the
// release because nothing else keeps them. When the upgrade applies the instance's
// infrastructure itself, that apply's outputs supersede the two it reports (the backup
// flags — see carryForwardFromRelease); under --skip-infrastructure there is no apply,
// and an upgrade that recomputed them would compute their zero values, and a zero value
// here is never an error:
//
//   - metrics.databaseBackups gates the WAL-archiving alerts. False renders no rules
//     at all, which looks exactly like an instance that does not archive.
//   - metrics.databaseBackupSnapshots says the base backups are volume snapshots with
//     a weekly object-store copy. False drops the snapshot alerts and puts the
//     base-backup alert back on a daily threshold, where it fires six days a week.
//   - metrics.databaseNamespace scopes those rules to where the database Clusters
//     actually run. Wrong, and every rule selects no series and never fires.
//   - metrics.cnpgNamespace gates the database operator's PodMonitor and the
//     control-plane rules as a unit.
//
// 🔑 THE SHAPE TO NOTICE: each of these turns monitoring OFF by looking like a
// perfectly ordinary install. That is the reason they are carried explicitly and
// named here rather than left to whatever helmValues happens to produce from an empty
// State — an absence that renders cleanly is the kind this codebase has been bitten
// by most.

// carryForwardFromRelease lifts those values out of the previous release's recorded
// values and into the State the new one is composed from.
//
// Absence is tolerated on purpose: an instance installed with monitoring off has no
// metrics values to carry and wants none. What must not happen is an upgrade
// INVENTING any of them, so every one of these is copied or left alone — never
// defaulted.
//
// 🔴 EXCEPT OVER WHAT THIS RUN'S OWN APPLY REPORTED. When the upgrade applied the
// instance root (st.InfraApplied), readInstanceInfraOutputs has already set the two
// backup flags from what that apply says exists — the newer answer, and the one the
// alerting rules must match. Carrying the release's copy over it would let a store
// whose backups the apply reports off keep rules that can never fire.
func carryForwardFromRelease(st *State, previous map[string]interface{}) {
	metrics, _ := previous["metrics"].(map[string]interface{})
	if !st.InfraApplied {
		if enabled, ok := metrics["databaseBackups"].(bool); ok && enabled {
			st.Values[databaseBackupsKey] = "true"
		}
		if on, ok := metrics["databaseBackupSnapshots"].(bool); ok && on {
			st.Values[databaseBackupSnapshotsKey] = "true"
		}
	}
	if ns, ok := metrics["databaseNamespace"].(string); ok && ns != "" {
		st.Values[databaseNamespaceKey] = ns
	}
	if ns, ok := metrics["cnpgNamespace"].(string); ok && ns != "" {
		st.Values[cnpgNamespaceKey] = ns
	}
}

// carriedValuePaths are the value blocks an upgrade copies WHOLE from the previous
// release, because the State they were rendered from cannot be reconstructed.
//
// 🔴 THE LwM2M IDENTITIES ARE THE REASON THIS MECHANISM EXISTS AT ALL. They are
// supplied by a file (--lwm2m-identities) and nothing records the file. Recomputing
// helmValues without them would leave lwm2m-ingest with no identity bindings and no
// reference to the keys: every provisioned device would lose its credential on an
// ordinary version bump. What is carried is the NON-secret half (the bindings and the
// extraEnv that names the Secret); the keys are in a Secret dcctl wrote, outside the
// release, which an upgrade does not touch (see lwm2m_secret.go).
//
// Copied as opaque structures rather than parsed back into State: reconstructing the
// identities from their own rendering would mean depending on the exact shape
// lwm2mProvisioning emits, which is the fragile direction. The values are carried
// forward byte for byte, and the next run given the file is what changes them. Only the
// two leaves are carried, as for Sparkplug, so an operator's tuning of the same area
// (replicas, resources) is not displaced, and its profiler block is never carried.
//
// extraSecrets is carried for operator-supplied entries; the legacy LwM2M one is dropped
// before the carry (withoutLegacyLwm2mSecret).
//
// The Sparkplug sources (--sparkplug-source) are carried the same way and for the same reason,
// but by their two leaves and not the area's whole block: an operator's tuning overlay may set
// that area's replicas or resources, which makes the block exist in the fresh values, and a
// carry that skipped an area it found already present would drop the sources on exactly the
// instance that is tuned.
var carriedValuePaths = [][]string{
	{"extraSecrets"},
	{"functionalAreas", "lwm2m-ingest", "config", "security", "identities"},
	{"functionalAreas", "lwm2m-ingest", "extraEnv"},
	{"functionalAreas", "sparkplug-ingest", "config", "sources"},
	{"functionalAreas", "sparkplug-ingest", "extraEnv"},
}

// carryReleaseValues copies those blocks into the freshly computed values, leaving
// anything the new computation already decided alone.
//
// 🔴 IT MUST NOT OVERWRITE. The fresh values are what this upgrade has DECIDED; the
// carried ones are what it has no opinion about. An LwM2M block computed by this run
// — because the operator supplied the file again — is the newer answer, and taking
// the release's copy over it would make the flag inert.
func carryReleaseValues(vals, previous map[string]interface{}) {
	for _, path := range carriedValuePaths {
		src := previous
		ok := true
		for _, step := range path[:len(path)-1] {
			if src, ok = src[step].(map[string]interface{}); !ok {
				break
			}
		}
		if !ok || src == nil {
			continue
		}
		leaf := path[len(path)-1]
		value, present := src[leaf]
		if !present {
			continue
		}

		dst := vals
		for _, step := range path[:len(path)-1] {
			next, isMap := dst[step].(map[string]interface{})
			if !isMap {
				next = map[string]interface{}{}
				dst[step] = next
			}
			dst = next
		}
		if _, already := dst[leaf]; already {
			continue
		}
		if path[0] == "functionalAreas" {
			value = withoutProfiler(value)
		}
		dst[leaf] = value
	}
}

// Only the two ingest areas carry extraEnv between releases. Refuse a key-bearing
// reference even when that area is currently disabled.
//
// isCopy answers whether a Secret named like a versioned mount copy is one, which its name
// alone cannot say: dci-<id>-config-mount-<16 hex> was an operator's to use before the copies
// existed, so a release of an earlier version may reference an operator Secret of that name,
// and refusing it would refuse that upgrade. releaseValues runs offline and passes
// selectedMountCopy (the copy these values point the pods at); a copy already in the cluster is
// told apart by the chart (devicechain.isInstanceConfigSecret), which reads the live Secret.
func validateCarriedRootKeyEnv(instance string, vals map[string]interface{}, isCopy func(name string) (bool, error)) error {
	areas, _ := vals["functionalAreas"].(map[string]interface{})
	for _, area := range []string{"lwm2m-ingest", "sparkplug-ingest"} {
		values, _ := areas[area].(map[string]interface{})
		env, _ := values["extraEnv"].([]interface{})
		for _, entry := range env {
			item, _ := entry.(map[string]interface{})
			from, _ := item["valueFrom"].(map[string]interface{})
			ref, _ := from["secretKeyRef"].(map[string]interface{})
			name, _ := ref["name"].(string)
			key, _ := ref["key"].(string)
			refused := name == rootKeySecretName(instance) || key == "instance" && name == instanceConfigSecretName(instance)
			if !refused && key == "instance" && isInstanceConfigMountSecret(instance, name) {
				// Every versioned mount copy holds the `instance` entry too, the root key in it:
				// the current one and each earlier one kept for an older ReplicaSet.
				copied, err := isCopy(name)
				if err != nil {
					return err
				}
				refused = copied
			}
			if refused {
				return fmt.Errorf("functionalAreas.%s.extraEnv references Secret %s entry %s, which can expose the instance root key. Remove the reference before upgrading", area, name, key)
			}
		}
	}
	return nil
}

// selectedMountCopy is validateCarriedRootKeyEnv's offline answer: only the copy vals select
// (instance.configMountSecret) is known to be one without reading the cluster.
func selectedMountCopy(vals map[string]interface{}) func(string) (bool, error) {
	inst, _ := vals["instance"].(map[string]interface{})
	selected, _ := inst["configMountSecret"].(string)
	return func(name string) (bool, error) { return selected != "" && name == selected, nil }
}

// reservedCarriedEnv are variables the chart sets on the carried areas and refuses from
// extraEnv. No release before the one that reserved each read it, so an entry a release of an
// earlier version holds did nothing there: withoutReservedCarriedEnv drops it from what is
// carried, so that it cannot refuse the upgrade, and names it.
var reservedCarriedEnv = []string{"DC_POD_UID"}

// withoutReservedCarriedEnv returns previous without the carried areas' extraEnv entries named
// in reservedCarriedEnv, and a notice naming each dropped one ("" when none was). It copies
// rather than edits: previous is the release's own record.
func withoutReservedCarriedEnv(previous map[string]interface{}) (map[string]interface{}, string) {
	areas, _ := previous["functionalAreas"].(map[string]interface{})
	var dropped []string
	outAreas := map[string]interface{}{}
	for _, area := range []string{"lwm2m-ingest", "sparkplug-ingest"} {
		values, _ := areas[area].(map[string]interface{})
		env, ok := values["extraEnv"].([]interface{})
		if !ok {
			continue
		}
		kept := make([]interface{}, 0, len(env))
		for _, entry := range env {
			item, _ := entry.(map[string]interface{})
			name, _ := item["name"].(string)
			if slices.Contains(reservedCarriedEnv, name) {
				dropped = append(dropped, fmt.Sprintf("functionalAreas.%s.extraEnv %s", area, name))
				continue
			}
			kept = append(kept, entry)
		}
		if len(kept) != len(env) {
			copied := maps.Clone(values)
			copied["extraEnv"] = kept
			outAreas[area] = copied
		}
	}
	if len(dropped) == 0 {
		return previous, ""
	}
	out := maps.Clone(previous)
	merged := maps.Clone(areas)
	maps.Copy(merged, outAreas)
	out["functionalAreas"] = merged
	return out, fmt.Sprintf("Not carried: %s. The chart now sets it itself and refuses it from extraEnv; no earlier release read it, so dropping it changes nothing the release did.", strings.Join(dropped, ", "))
}

// withoutProfiler drops an area's profiler block from what is carried.
//
// The profiling listener is a measuring knob set on the release by hand (dcctl has no
// option for it and records nothing about it), so an upgrade turns it off for every
// area whose block it recomputes — which is every area but the one carried above.
// Carrying it for that one would make lwm2m-ingest the single area a dcctl upgrade
// left profiling, for no reason but where its pre-shared keys happen to live. Off is
// also the safe direction for a listener nobody asked this run for.
//
// It copies rather than edits: previous is the release's own record.
func withoutProfiler(value interface{}) interface{} {
	area, ok := value.(map[string]interface{})
	if !ok {
		return value
	}
	if _, has := area["profiler"]; !has {
		return value
	}
	out := make(map[string]interface{}, len(area))
	for k, v := range area {
		if k != "profiler" {
			out[k] = v
		}
	}
	return out
}

// isInstanceConfigMountSecret reports whether name is a versioned mount copy dcctl stages for
// instance: instanceConfigMountSecretName's exact shape, 16 lowercase hex characters after
// dci-<id>-config-mount-.
func isInstanceConfigMountSecret(instance, name string) bool {
	suffix, ok := strings.CutPrefix(name, instanceConfigSecretName(instance)+"-mount-")
	if !ok || len(suffix) != 16 {
		return false
	}
	for _, c := range suffix {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
