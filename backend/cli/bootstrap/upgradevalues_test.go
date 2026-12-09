// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"strings"
	"testing"
)

func TestUpgradeRejectsRootKeyEnvCarry(t *testing.T) {
	for _, tc := range []struct {
		area, secret, key string
	}{
		{"sparkplug-ingest", rootKeySecretName("upgrade"), rootKeySecretKey},
		{"lwm2m-ingest", instanceConfigSecretName("upgrade"), "instance"},
		// Every staged mount copy holds the instance document, root key included: an earlier
		// one stays in the namespace after the pods move on.
		{"lwm2m-ingest", instanceConfigMountSecretName("upgrade", strings.Repeat("0", 64)), "instance"},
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

// The counterweight: a mount copy's key-free runtime entry, and an unrelated Secret whose name
// merely resembles one, carry nothing that holds the root key.
func TestUpgradeCarriesNonKeyEnv(t *testing.T) {
	for _, ref := range [][2]string{
		{instanceConfigMountSecretName("upgrade", strings.Repeat("0", 64)), instanceRuntimeConfigKey},
		{"dci-upgrade-configuration", "instance"},
		// An operator's own Secret that only starts like a mount copy, as was usable before
		// the copies existed: not the staged shape (16 lowercase hex characters).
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
