// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestUpgradeRejectsRootKeyEnvCarry(t *testing.T) {
	for _, tc := range []struct {
		area, secret, key string
	}{
		{"sparkplug-ingest", rootKeySecretName("upgrade"), rootKeySecretKey},
		{"lwm2m-ingest", instanceConfigSecretName("upgrade"), "instance"},
	} {
		t.Run(tc.area+"/"+tc.secret, func(t *testing.T) {
			st := profileState(false, false, "default")("upgrade")
			st.Evolving = true
			previous := map[string]interface{}{}
			setValue(previous, "functionalAreas."+tc.area+".extraEnv", []interface{}{
				map[string]interface{}{"name": "PLANTED", "valueFrom": map[string]interface{}{
					"secretKeyRef": map[string]interface{}{"name": tc.secret, "key": tc.key},
				}},
			})
			_, _, err := releaseValues(t.Context(), chartForTest(t), st, previous)
			if err == nil || !strings.Contains(err.Error(), "functionalAreas."+tc.area+".extraEnv") {
				t.Fatalf("expected refusal of carried root-key reference, got %v", err)
			}
		})
	}
}

// A release as the previous install would have recorded it: monitoring wired to the
// namespaces an infrastructure apply reported, and a provisioned device credential.
func aPreviousRelease() map[string]interface{} {
	return map[string]interface{}{
		"metrics": map[string]interface{}{
			"enabled":           true,
			"databaseBackups":   true,
			"databaseNamespace": "dc-system",
			"cnpgNamespace":     "cnpg-system",
		},
		"extraSecrets": []interface{}{
			map[string]interface{}{"name": "dci-devicechain-lwm2m-psk"},
		},
		"functionalAreas": map[string]interface{}{
			"lwm2m-ingest": map[string]interface{}{
				"config": map[string]interface{}{
					"security": map[string]interface{}{
						"identities": []interface{}{
							map[string]interface{}{"identity": "sensor-1"},
						},
					},
				},
				"extraEnv": []interface{}{map[string]interface{}{"name": "DC_LWM2M_PSK_1"}},
			},
		},
	}
}

// 🔴 THE ALERTS AN INSTANCE HAD MUST SURVIVE A VERSION BUMP. These three values came
// out of an infrastructure apply that this verb does not run, so recomputing them
// yields their zero values — and every zero value here renders cleanly as an instance
// that simply is not monitored. No error, no warning, four alerts that stop existing.
func TestAnUpgradeKeepsTheDatabaseMonitoringTheInstanceHad(t *testing.T) {
	st := &State{Values: map[string]string{}}
	carryForwardFromRelease(st, aPreviousRelease())

	for key, want := range map[string]string{
		databaseBackupsKey:   "true",
		databaseNamespaceKey: "dc-system",
		cnpgNamespaceKey:     "cnpg-system",
	} {
		if got := st.Values[key]; got != want {
			t.Errorf("%s came across as %q, want %q: an upgrade would silently drop the rules "+
				"this value gates", key, got, want)
		}
	}
}

// ...and the counterweight, because "carry everything" is only safe while it cannot
// invent anything. An instance installed without monitoring has no such values, and
// manufacturing them would render rules against series that do not exist.
func TestAnUpgradeDoesNotInventMonitoringTheInstanceNeverHad(t *testing.T) {
	st := &State{Values: map[string]string{}}
	carryForwardFromRelease(st, map[string]interface{}{})

	for _, key := range []string{databaseBackupsKey, databaseNamespaceKey, cnpgNamespaceKey} {
		if got, ok := st.Values[key]; ok {
			t.Errorf("%s was invented as %q for an instance whose release records none", key, got)
		}
	}
}

// 🔴 A VERSION BUMP MUST NOT UNPROVISION EVERY DEVICE. The LwM2M identities come from a
// file supplied once, and nothing records that file. Recomputing the values without
// them would leave lwm2m-ingest with no bindings and no reference to the keys.
func TestAnUpgradeKeepsTheProvisionedDeviceCredentials(t *testing.T) {
	vals := map[string]interface{}{"image": map[string]interface{}{"tag": "v2"}}
	carryReleaseValues(vals, aPreviousRelease())

	areas, _ := vals["functionalAreas"].(map[string]interface{})
	lwm2m, ok := areas["lwm2m-ingest"].(map[string]interface{})
	if !ok {
		t.Fatal("the LwM2M area lost its identity bindings, so the keys that survived would " +
			"no longer be bound to anything")
	}
	if _, ok := lwm2m["extraEnv"]; !ok {
		t.Error("the LwM2M area lost the projection of its keys, so no handshake could be answered")
	}
}

// ...and it must not overwrite what this run actually decided. An operator who
// supplied the identities file again means the newer answer; taking the release's
// copy over it would make the flag inert.
func TestWhatThisRunDecidedWinsOverWhatTheReleaseHeld(t *testing.T) {
	vals := map[string]interface{}{
		"extraSecrets": []interface{}{map[string]interface{}{"name": "the-new-one"}},
		"functionalAreas": map[string]interface{}{
			"lwm2m-ingest": map[string]interface{}{"config": map[string]interface{}{
				"security": map[string]interface{}{"identities": "the-new-one"}}},
		},
	}
	carryReleaseValues(vals, aPreviousRelease())

	secrets, _ := vals["extraSecrets"].([]interface{})
	first, _ := secrets[0].(map[string]interface{})
	if first["name"] != "the-new-one" {
		t.Error("the carried block displaced the one this run computed, which would make " +
			"supplying the identities file have no effect")
	}
	areas, _ := vals["functionalAreas"].(map[string]interface{})
	lwm2m, _ := areas["lwm2m-ingest"].(map[string]interface{})
	cfg, _ := lwm2m["config"].(map[string]interface{})
	sec, _ := cfg["security"].(map[string]interface{})
	if sec["identities"] != "the-new-one" {
		t.Error("the carried identities displaced the ones this run computed")
	}
}

// Carrying must not disturb a sibling it was not asked about. The functional-areas
// block holds every area's configuration, and a carry that replaced the map rather
// than reaching into it would take the rest of the instance's areas with it.
func TestCarryingOneAreaLeavesTheOthersAlone(t *testing.T) {
	vals := map[string]interface{}{
		"functionalAreas": map[string]interface{}{
			"user-management": map[string]interface{}{"config": "computed-this-run"},
		},
	}
	carryReleaseValues(vals, aPreviousRelease())

	areas, _ := vals["functionalAreas"].(map[string]interface{})
	um, _ := areas["user-management"].(map[string]interface{})
	if um["config"] != "computed-this-run" {
		t.Errorf("carrying the LwM2M area displaced user-management's configuration (%v)", areas)
	}
	if _, ok := areas["lwm2m-ingest"]; !ok {
		t.Error("the carried area did not land alongside it")
	}
}

// A release with nothing to carry must not leave empty scaffolding behind. An empty
// functionalAreas map is not the same as none, and the chart's schema is entitled to
// tell the difference.
func TestNothingIsCarriedFromAReleaseThatHeldNothing(t *testing.T) {
	vals := map[string]interface{}{}
	carryReleaseValues(vals, map[string]interface{}{})

	if len(vals) != 0 {
		t.Errorf("carrying from an empty release produced %v", vals)
	}
}

// upgradeReleaseValues returns the values helmInstall would install when moving an
// existing instance whose release holds previous: the same sequence helmInstall runs
// (carryForwardFromRelease into the State, then releaseValues), so a test reading the
// result sees what an upgrade installs and not a second copy of the composition.
func upgradeReleaseValues(t *testing.T, previous map[string]interface{}) map[string]interface{} {
	t.Helper()
	st := profileState(false, false, "default")("dci-upgrade")
	st.Evolving = true
	carryForwardFromRelease(st, previous)
	vals, _, err := releaseValues(t.Context(), chartForTest(t), st, previous)
	if err != nil {
		t.Fatalf("composing the upgrade's release values: %v", err)
	}
	return vals
}

// 🔴 THE CARRY HAS TO HAPPEN IN THE FUNCTION HELMINSTALL CALLS. carryReleaseValues is
// tested on its own above; this pins that releaseValues — the one composition both
// helmInstall and the rendered-profile checks use — actually applies it when the State
// is moving an instance. Without it, an upgrade would compute fresh values and drop
// the LwM2M identity bindings.
func TestReleaseValuesCarriesThePreviousReleaseOnAnUpgrade(t *testing.T) {
	t.Parallel()
	previous := aPreviousRelease()
	previous["extraSecrets"] = []interface{}{map[string]interface{}{"name": lwm2mLegacyPSKSecretName("dci-upgrade")}}
	vals := upgradeReleaseValues(t, previous)

	if v, ok := vals["extraSecrets"]; ok {
		t.Fatalf("extraSecrets = %v: the legacy key Secret entry must leave the values (it is replaced "+
			"by the Secret dcctl writes), or the release would keep holding the keys", v)
	}
	areas, _ := vals["functionalAreas"].(map[string]interface{})
	lwm2m, _ := areas["lwm2m-ingest"].(map[string]interface{})
	cfg, _ := lwm2m["config"].(map[string]interface{})
	sec, _ := cfg["security"].(map[string]interface{})
	ids, _ := sec["identities"].([]interface{})
	if len(ids) != 1 {
		t.Fatalf("lwm2m-ingest identities = %v, want the previous release's one binding", ids)
	}
	if id, _ := ids[0].(map[string]interface{})["identity"].(string); id != "sensor-1" {
		t.Errorf("carried identity = %q, want sensor-1", id)
	}
}

// ...and the counterweight: a run that is BUILDING an instance carries nothing, even
// handed a release map, because there is no release whose values it may inherit.
func TestReleaseValuesCarriesNothingOnAFreshInstall(t *testing.T) {
	t.Parallel()
	st := profileState(false, false, "default")("dci-fresh")
	vals, _, err := releaseValues(t.Context(), chartForTest(t), st, aPreviousRelease())
	if err != nil {
		t.Fatalf("composing the release values: %v", err)
	}
	if v, ok := vals["extraSecrets"]; ok {
		t.Errorf("a fresh install carried extraSecrets %v from a release it does not have", v)
	}
	areas, _ := vals["functionalAreas"].(map[string]interface{})
	if lwm2m, ok := areas["lwm2m-ingest"].(map[string]interface{}); ok && lwm2m["config"] != nil {
		t.Errorf("a fresh install carried an lwm2m-ingest config: %v", lwm2m["config"])
	}
}

// Every versioned mount copy holds the instance document, root key included, and a render that
// cannot read the cluster cannot tell a copy from an operator's Secret of the same shape: a
// carried reference to the `instance` entry of any name of that shape is refused by the shape,
// selected or not, before any write, with the fix named.
func TestUpgradeRefusesACarriedReferenceToACopyShapedName(t *testing.T) {
	copyName := instanceConfigMountSecretName("upgrade", strings.Repeat("0", 64))
	carried := func(key string) map[string]interface{} {
		vals := map[string]interface{}{}
		setValue(vals, "functionalAreas.lwm2m-ingest.extraEnv", []interface{}{
			map[string]interface{}{"name": "PLANTED", "valueFrom": map[string]interface{}{
				"secretKeyRef": map[string]interface{}{"name": copyName, "key": key},
			}},
		})
		return vals
	}
	selected := carried("instance")
	setValue(selected, "instance.configMountSecret", copyName)
	for name, vals := range map[string]map[string]interface{}{"selected": selected, "not selected": carried("instance")} {
		err := validateCarriedRootKeyEnv("upgrade", vals)
		if err == nil || !strings.Contains(err.Error(), "functionalAreas.lwm2m-ingest.extraEnv entry \"PLANTED\"") ||
			!strings.Contains(err.Error(), "--lwm2m-identities <file>") {
			t.Fatalf("%s: a carried reference to a copy-shaped name's instance entry was not refused with the fix: %v", name, err)
		}
	}
	// carriedRelease, which the upgrade runs before its first write, refuses it too.
	st := profileState(false, false, "full")("upgrade")
	st.Evolving = true
	if _, _, err := carriedRelease(st, carried("instance")); err == nil || !strings.Contains(err.Error(), "--lwm2m-identities <file>") {
		t.Fatalf("carriedRelease carried a reference to a copy-shaped name's instance entry: %v", err)
	}
	runtimeEntry := carried(instanceRuntimeConfigKey)
	setValue(runtimeEntry, "instance.configMountSecret", copyName)
	if err := validateCarriedRootKeyEnv("upgrade", runtimeEntry); err != nil {
		t.Fatalf("the selected copy's key-free entry was refused: %v", err)
	}
}

// The counterweight: a mount copy's key-free runtime entry, and an unrelated Secret whose name
// merely resembles one, carry nothing that holds the root key.
func TestUpgradeCarriesNonKeyEnv(t *testing.T) {
	for _, ref := range [][2]string{
		{instanceConfigMountSecretName("upgrade", strings.Repeat("0", 64)), instanceRuntimeConfigKey},
		{"dci-upgrade-configuration", "instance"},
		// Not the staged shape (16 lowercase hex characters).
		{"dci-upgrade-config-mount-monitoring", "instance"},
		{"dci-upgrade-config-mount-0123456789ABCDEF", "instance"},
		{"dci-upgrade-config-mount-0123456789abcdef0", "instance"},
	} {
		previous := map[string]interface{}{}
		setValue(previous, "functionalAreas.lwm2m-ingest.extraEnv", []interface{}{
			map[string]interface{}{"name": "PLANTED", "valueFrom": map[string]interface{}{
				"secretKeyRef": map[string]interface{}{"name": ref[0], "key": ref[1]},
			}},
		})
		if err := validateCarriedRootKeyEnv("upgrade", previous); err != nil {
			t.Fatalf("%s/%s refused: %v", ref[0], ref[1], err)
		}
	}
}

// 🔴 AN UPGRADE FROM v1.14.0 KEEPS WHAT v1.14.0 ACCEPTED, OR REFUSES IT BY NAME. Its chart
// rendered an operator's extraSecrets entry named dci-<id>-config-mount-<16 hex>, an extraEnv
// reference to that Secret's `instance` key, and an extraEnv DC_POD_UID, none of which any v1.14
// chart set. The release values below are what v1.14.0 recorded for them. The upgrade carries
// the Secret unchanged, drops DC_POD_UID (the chart now sets it and refuses it from extraEnv;
// nothing in the carried configuration names it), and the chart renders the result. The
// reference to the Secret's `instance` key is the one thing refused: no render that cannot read
// the cluster can tell it from a staged copy's root-key entry, so the upgrade stops, before any
// write, and names the fix.
func TestUpgradeFromV114KeepsAnOperatorSecretShapedLikeAMountCopy(t *testing.T) {
	const instance = "dci-upgrade"
	name := instanceConfigMountSecretName(instance, strings.Repeat("a", 64))
	// It holds the key the carried reference below reads, as a release that started would have.
	secret := map[string]interface{}{"name": name, "stringData": map[string]interface{}{"instance": "operator data", "other": "operator value"}}
	ref := map[string]interface{}{"name": "OPERATOR_INSTANCE", "valueFrom": map[string]interface{}{
		"secretKeyRef": map[string]interface{}{"name": name, "key": "other"}}}
	compose := func(t *testing.T, ref map[string]interface{}) (map[string]interface{}, map[string]interface{}, error) {
		previous := aPreviousRelease()
		previous["extraSecrets"] = []interface{}{secret}
		setValue(previous, "functionalAreas.lwm2m-ingest.extraEnv", []interface{}{
			ref, map[string]interface{}{"name": "DC_POD_UID", "value": "operator"}})
		before := fmt.Sprint(previous)
		// The full profile, so lwm2m-ingest is rendered and its extraEnv judged by the chart.
		st := profileState(false, false, "full")(instance)
		st.Evolving = true
		carryForwardFromRelease(st, previous)
		vals, _, err := releaseValues(t.Context(), chartForTest(t), st, previous)
		if fmt.Sprint(previous) != before {
			t.Fatal("the upgrade edited the release's own record")
		}
		return previous, vals, err
	}

	t.Run("a reference to another entry carries", func(t *testing.T) {
		_, vals, err := compose(t, ref)
		if err != nil {
			t.Fatalf("composing the upgrade's release values: %v", err)
		}
		if got := vals["extraSecrets"]; !reflect.DeepEqual(got, []interface{}{secret}) {
			t.Fatalf("extraSecrets = %v, want the operator's entry carried unchanged", got)
		}
		areas, _ := vals["functionalAreas"].(map[string]interface{})
		lwm2m, _ := areas["lwm2m-ingest"].(map[string]interface{})
		if got := lwm2m["extraEnv"]; !reflect.DeepEqual(got, []interface{}{ref}) {
			t.Fatalf("lwm2m-ingest extraEnv = %v, want the reference carried and DC_POD_UID dropped", got)
		}
		docs, err := renderChartDocsE(t, chartForTest(t), vals)
		if err != nil {
			t.Fatalf("the chart refused the carried values: %v", err)
		}
		secretRendered, refRendered := false, false
		for _, d := range docs {
			meta, _ := d["metadata"].(map[string]interface{})
			secretRendered = secretRendered || d["kind"] == "Secret" && meta["name"] == name
			if d["kind"] == "Deployment" && meta["name"] == "lwm2m-ingest" {
				refRendered = strings.Contains(fmt.Sprint(d), "OPERATOR_INSTANCE")
			}
		}
		if !secretRendered || !refRendered {
			t.Fatalf("rendered the operator's Secret %v, its lwm2m-ingest reference %v; want both", secretRendered, refRendered)
		}
	})

	t.Run("a reference to its instance entry is refused, named", func(t *testing.T) {
		instanceRef := map[string]interface{}{"name": "OPERATOR_INSTANCE", "valueFrom": map[string]interface{}{
			"secretKeyRef": map[string]interface{}{"name": name, "key": "instance"}}}
		_, _, err := compose(t, instanceRef)
		if err == nil || !strings.Contains(err.Error(), "Nothing has been changed") || !strings.Contains(err.Error(), "--lwm2m-identities <file>") {
			t.Fatalf("a carried reference to a copy-shaped name's instance entry was not refused with the fix: %v", err)
		}
		// The named fix works: a run given the identities carries none of the area's extraEnv.
		previous := aPreviousRelease()
		setValue(previous, "functionalAreas.lwm2m-ingest.extraEnv", []interface{}{instanceRef})
		st := profileState(false, false, "full")(instance)
		st.Evolving, st.Lwm2mIdentitiesGiven = true, true
		if _, _, err := carriedRelease(st, previous); err != nil {
			t.Fatalf("the named fix did not let the upgrade proceed: %v", err)
		}
	})
}

// 🔴 A v1.14 RELEASE COULD NAME DC_POD_UID AS A CREDENTIAL'S VARIABLE. No v1.14 chart set it, so
// an LwM2M identity's pskEnv (or a Sparkplug source's passwordEnv) could name it and an extraEnv
// entry project the key into it. Dropping that entry would hand the identity the pod's UID, which
// the chart now sets, and lwm2m-ingest would refuse to start on it. So the upgrade refuses, before
// any write, and names the fix; supplying the identities again carries nothing of the old block,
// so that upgrade proceeds. An entry nothing names is still dropped (the control).
func TestUpgradeRefusesToDropAReservedVariableTheConfigurationNames(t *testing.T) {
	podUID := map[string]interface{}{"name": "DC_POD_UID", "valueFrom": map[string]interface{}{
		"secretKeyRef": map[string]interface{}{"name": "operator-psk", "key": "psk"}}}
	for _, tc := range []struct {
		area, path string
		block      []interface{}
		fix        string
	}{
		{"lwm2m-ingest", "functionalAreas.lwm2m-ingest.config.security.identities",
			[]interface{}{map[string]interface{}{"identity": "sensor-1", "pskEnv": "DC_POD_UID", "tenant": "acme", "externalId": "s1"}},
			"--lwm2m-identities <file>"},
		{"sparkplug-ingest", "functionalAreas.sparkplug-ingest.config.sources",
			[]interface{}{map[string]interface{}{"name": "acme", "broker": map[string]interface{}{"passwordEnv": "DC_POD_UID"}}},
			"--sparkplug-source <file>"},
	} {
		t.Run(tc.area, func(t *testing.T) {
			previous := map[string]interface{}{}
			setValue(previous, "functionalAreas."+tc.area+".extraEnv", []interface{}{podUID})
			setValue(previous, tc.path, tc.block)
			before := fmt.Sprint(previous)
			_, _, err := withoutReservedCarriedEnv(previous)
			if err == nil || !strings.Contains(err.Error(), "functionalAreas."+tc.area+".extraEnv sets DC_POD_UID") || !strings.Contains(err.Error(), tc.fix) {
				t.Fatalf("a DC_POD_UID the carried configuration names was not refused with the fix: %v", err)
			}
			if fmt.Sprint(previous) != before {
				t.Fatal("the refusal edited the release's own record")
			}

			// The upgrade composes its values through releaseValues, which must stop on the
			// refusal rather than carry the release forward without it.
			st := profileState(false, false, "full")("dci-upgrade")
			st.Evolving = true
			carryForwardFromRelease(st, previous)
			if _, _, err := releaseValues(t.Context(), chartForTest(t), st, previous); err == nil || !strings.Contains(err.Error(), "extraEnv sets DC_POD_UID") {
				t.Fatalf("releaseValues carried the release past the refusal: %v", err)
			}

			// The named fix works: a run that supplies (or withdraws) the block carries none of it.
			fixed := profileState(false, false, "full")("dci-upgrade")
			fixed.Evolving, fixed.Lwm2mIdentitiesGiven, fixed.SparkplugSourcesGiven = true, true, true
			if _, _, err := carriedRelease(fixed, previous); err != nil {
				t.Fatalf("the named fix did not let the upgrade proceed: %v", err)
			}

			// Another entry that expands $(DC_POD_UID) reads it as surely as a pskEnv does.
			expanding := map[string]interface{}{}
			setValue(expanding, "functionalAreas."+tc.area+".extraEnv", []interface{}{podUID,
				map[string]interface{}{"name": "SENSOR_PSK", "value": "$(DC_POD_UID)"}})
			setValue(expanding, tc.path, []interface{}{map[string]interface{}{"pskEnv": "SENSOR_PSK", "passwordEnv": "SENSOR_PSK"}})
			if _, _, err := withoutReservedCarriedEnv(expanding); err == nil || !strings.Contains(err.Error(), "$(DC_POD_UID)") {
				t.Fatalf("an entry expanding $(DC_POD_UID) did not refuse the drop: %v", err)
			}
			// $$ is Kubernetes' escaped literal $: $$(DC_POD_UID) reads nothing, so the entry is
			// dropped; $$$(DC_POD_UID) is a literal $ and then a reference, which refuses.
			for value, refuses := range map[string]bool{"$$(DC_POD_UID)": false, "x$$(DC_POD_UID)y": false, "$$$(DC_POD_UID)": true} {
				escaped := map[string]interface{}{}
				setValue(escaped, "functionalAreas."+tc.area+".extraEnv", []interface{}{podUID,
					map[string]interface{}{"name": "SENSOR_PSK", "value": value}})
				setValue(escaped, tc.path, []interface{}{map[string]interface{}{"pskEnv": "SENSOR_PSK", "passwordEnv": "SENSOR_PSK"}})
				if _, _, err := withoutReservedCarriedEnv(escaped); (err != nil) != refuses {
					t.Fatalf("value %q: refused = %v (%v), want %v", value, err != nil, err, refuses)
				}
			}

			// Nothing in extraEnv sets it, but the configuration or an entry reads it: under the
			// chart that reserves it, that read becomes the pod's UID, so the upgrade refuses.
			// An escaped $$(DC_POD_UID) reads nothing, so it does not.
			for name, unset := range map[string]struct {
				env     []interface{}
				block   []interface{}
				refuses bool
			}{
				"named by the configuration": {nil, tc.block, true},
				"expanded by an entry": {[]interface{}{map[string]interface{}{"name": "SENSOR_PSK", "value": "$(DC_POD_UID)"}},
					[]interface{}{map[string]interface{}{"pskEnv": "SENSOR_PSK", "passwordEnv": "SENSOR_PSK"}}, true},
				"escaped by an entry": {[]interface{}{map[string]interface{}{"name": "SENSOR_PSK", "value": "$$(DC_POD_UID)"}},
					[]interface{}{map[string]interface{}{"pskEnv": "SENSOR_PSK", "passwordEnv": "SENSOR_PSK"}}, false},
				"read by nothing": {nil, []interface{}{map[string]interface{}{"pskEnv": "SENSOR_PSK", "passwordEnv": "SENSOR_PSK"}}, false},
			} {
				read := map[string]interface{}{}
				if unset.env != nil {
					setValue(read, "functionalAreas."+tc.area+".extraEnv", unset.env)
				}
				setValue(read, tc.path, unset.block)
				_, _, err := withoutReservedCarriedEnv(read)
				if unset.refuses != (err != nil) || err != nil && (!strings.Contains(err.Error(), "which nothing in extraEnv sets") || !strings.Contains(err.Error(), tc.fix)) {
					t.Fatalf("%s: refused = %v (%v), want %v with the fix", name, err != nil, err, unset.refuses)
				}
			}

			// Control: the same entry, named by nothing, is dropped with a notice. A value that
			// only reads like the variable (an identity, a name) under a key that names no
			// variable is not a reference.
			unnamed := map[string]interface{}{}
			setValue(unnamed, "functionalAreas."+tc.area+".extraEnv", []interface{}{podUID})
			setValue(unnamed, tc.path, []interface{}{map[string]interface{}{"identity": "DC_POD_UID", "name": "DC_POD_UID", "pskEnv": "DC_LWM2M_PSK_1", "passwordEnv": "SP_PW"}})
			out, notice, err := withoutReservedCarriedEnv(unnamed)
			if err != nil || !strings.Contains(notice, "functionalAreas."+tc.area+".extraEnv DC_POD_UID") {
				t.Fatalf("an unnamed DC_POD_UID was not dropped with a notice: %q, %v", notice, err)
			}
			areas, _ := out["functionalAreas"].(map[string]interface{})
			if env := areas[tc.area].(map[string]interface{})["extraEnv"].([]interface{}); len(env) != 0 {
				t.Fatalf("extraEnv = %v, want DC_POD_UID dropped", env)
			}
		})
	}
}
