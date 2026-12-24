// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"slices"
	"strings"
	"testing"
)

func envOf(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

// Every spelling of the instance's credential is gone after the override: the store decodes its
// configuration case-insensitively, so a "Username" left beside "username" could decode in its
// place. The control is a key that is not a credential, which stays.
func TestTheAreaLoginReplacesEverySpellingOfTheInstancesCredential(t *testing.T) {
	d := DatastoreConfiguration{Type: "postgres", Configuration: map[string]interface{}{
		"hostname": "dc-postgresql", "Username": "acme", "PASSWORD": "the-instance-one", "password": "x",
	}}
	env := envOf(map[string]string{EnvRdbUser: "acme_automation", EnvRdbPassword: "its-own"})
	if err := d.ApplyAreaDatabaseLogin("acme", "automation", env); err != nil {
		t.Fatal(err)
	}
	want := map[string]interface{}{"hostname": "dc-postgresql", "username": "acme_automation", "password": "its-own"}
	if len(d.Configuration) != len(want) {
		t.Fatalf("configuration %v, want %v", d.Configuration, want)
	}
	for k, v := range want {
		if d.Configuration[k] != v {
			t.Errorf("%s = %v, want %v", k, d.Configuration[k], v)
		}
	}
}

// An area without a login of its own is untouched, whatever is in the environment.
func TestAnAreaWithoutADatabaseLoginKeepsTheInstances(t *testing.T) {
	d := DatastoreConfiguration{Configuration: map[string]interface{}{"username": "acme", "password": "p"}}
	env := envOf(map[string]string{EnvRdbUser: "acme_device-state", EnvRdbPassword: "x"})
	if err := d.ApplyAreaDatabaseLogin("acme", "device-state", env); err != nil {
		t.Fatal(err)
	}
	if d.Configuration["username"] != "acme" || d.Configuration["password"] != "p" {
		t.Fatalf("an area with no login of its own had its credential changed: %v", d.Configuration)
	}
}

// A document that names no store is refused for a login area, rather than given a configuration
// holding a login and nothing to sign in to; an empty instance id is refused, since which login is
// the area's own cannot be decided without it.
func TestTheAreaLoginNeedsAStoreAndAnInstance(t *testing.T) {
	env := envOf(map[string]string{EnvRdbUser: "acme_automation", EnvRdbPassword: "its-own"})
	if err := (&DatastoreConfiguration{}).ApplyAreaDatabaseLogin("acme", "automation", env); err == nil ||
		!strings.Contains(err.Error(), "names no relational store") {
		t.Errorf("no store: %v", err)
	}
	d := DatastoreConfiguration{Configuration: map[string]interface{}{}}
	if err := d.ApplyAreaDatabaseLogin("", "automation", env); err == nil {
		t.Error("an empty instance id was accepted")
	}
}

// The areas with a database login of their own are area-bound areas: they are the ones whose
// serving pods are kept from the instance's credentials, so an area given one without being
// area-bound would be holding a boundary nothing else of it respects.
func TestDatabaseLoginAreasAreAreaBound(t *testing.T) {
	if len(AreaDatabaseLoginAreas()) == 0 {
		t.Fatal("no area holds a database login of its own; automation does")
	}
	for _, a := range AreaDatabaseLoginAreas() {
		if !slices.Contains(AreaDocumentAreas(), a) {
			t.Errorf("%s holds a database login of its own but is not an area-bound area", a)
		}
		if !NeedsAreaDatabaseLogin(a) {
			t.Errorf("NeedsAreaDatabaseLogin(%q) = false", a)
		}
	}
	if NeedsAreaDatabaseLogin("Automation") || NeedsAreaDatabaseLogin("") {
		t.Error("the area match is not exact")
	}
}

// ApplyOwnDatabaseLogin applies an area's own login whatever the list says — device-state is not
// on it, and decides for itself — and refuses on the same terms: a missing half, or a login that
// is not `<instance>_<area>`. The control is the list-gated call on the same inputs, which leaves
// device-state's credential alone.
func TestOwnDatabaseLoginAppliesOffTheListOnTheSameTerms(t *testing.T) {
	env := envOf(map[string]string{EnvRdbUser: "acme_device-state", EnvRdbPassword: "its-own"})
	gated := DatastoreConfiguration{Configuration: map[string]interface{}{"username": "acme", "password": "p"}}
	if err := gated.ApplyAreaDatabaseLogin("acme", "device-state", env); err != nil || gated.Configuration["username"] != "acme" {
		t.Fatalf("control: the list-gated call changed device-state's login: %v %v", err, gated.Configuration)
	}
	own := DatastoreConfiguration{Configuration: map[string]interface{}{"username": "acme", "password": "p"}}
	if err := own.ApplyOwnDatabaseLogin("acme", "device-state", env); err != nil {
		t.Fatal(err)
	}
	if own.Configuration["username"] != "acme_device-state" || own.Configuration["password"] != "its-own" {
		t.Fatalf("own login not applied: %v", own.Configuration)
	}
	for name, e := range map[string]map[string]string{
		"missing password": {EnvRdbUser: "acme_device-state"},
		"another area's":   {EnvRdbUser: "acme_automation", EnvRdbPassword: "x"},
	} {
		d := DatastoreConfiguration{Configuration: map[string]interface{}{"username": "acme", "password": "p"}}
		if err := d.ApplyOwnDatabaseLogin("acme", "device-state", envOf(e)); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if d.Configuration["username"] != "acme" {
			t.Errorf("%s: a refused login still changed the configuration: %v", name, d.Configuration)
		}
	}
}

// These names are roles in existing databases. A changed name would leave the old role behind and
// the service without its login.
func TestLoginRoleNamesStayTheSame(t *testing.T) {
	for _, key := range []string{"fence-own", "fence-ops", "fence-reg", "tenant-purge",
		"dm-serve", "dm-migrate", "dm-purge", "cd-serve", "cd-migrate", "cd-purge"} {
		if got := LoginRoleName("acme", key); got != "acme_"+key {
			t.Errorf("acme, %s: %s", key, got)
		}
		if got := LoginRoleName("pg", key); got != "_pg_"+key {
			t.Errorf("pg, %s: %s", key, got)
		}
	}
}
