// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Environment variables the chart projects an area's own relational-store login into, from the
// Secret only that area's Deployment mounts (dci-<instance>-rdb-<area>, keys `username` and
// `password`; deploy/helm/devicechain/templates/deployment.yaml). The area's migration Job is
// never given them: it migrates as the instance's own login.
const (
	EnvRdbUser     = "DC_RDB_USER"
	EnvRdbPassword = "DC_RDB_PASSWORD"
)

// areaDatabaseLoginAreas are the areas whose SERVING pods sign in to the relational store as a
// login of their own, `<instance>_<area>`, which owns nothing and may only read and write rows
// (rdb.ModeVerifyOnly). Their schema is migrated by a migration Job signed in as the instance's
// login, never by a serving pod.
//
// 🔴 THIS LIST IS WHAT MAKES THE LOGIN MANDATORY, AND IT IS A LIST OF GRANTS FOR A REASON. An area
// named here refuses to start without its own login: there is no fallback to the instance's
// credential, which is the one the split exists to keep out of a serving pod. An area not named here
// keeps the instance's credential exactly as before. The same set is held three ways by tests:
// against the chart (devicechain.areaDatabaseLoginAreas), against dcctl's sizing (areaLoginWired in
// backend/cli/bootstrap), and as a subset of the area-bound areas (AreaDocumentAreas).
var areaDatabaseLoginAreas = []string{"automation"}

// schemaOwnerLogins are the areas whose serving pods sign in as a login of their own that ACTS AS the
// role owning the area's schema (`ALTER ROLE login SET role = owner`), and so migrate their own schema
// at startup as before. The value is the key the login is named by (LoginRoleName).
// No other service's login, the instance's included, can write these schemas. The login is as
// mandatory as an areaDatabaseLoginAreas one; that list alone means verify-only pods and a migration Job.
var schemaOwnerLogins = map[string]string{"device-management": "dm-serve", "command-delivery": "cd-serve"}

// SchemaOwnerLoginKey returns the key of the login area's pods own their schema through, or "".
func SchemaOwnerLoginKey(area string) string { return schemaOwnerLogins[area] }

// SchemaOwnerLoginAreas returns the areas with a schema owner login, sorted.
func SchemaOwnerLoginAreas() []string { return slices.Sorted(maps.Keys(schemaOwnerLogins)) }

// HasOwnDatabaseLogin reports whether area's serving pods refuse the instance's login.
func HasOwnDatabaseLogin(area string) bool {
	return NeedsAreaDatabaseLogin(area) || schemaOwnerLogins[area] != ""
}

// AreaDatabaseLoginAreas returns the areas whose serving pods sign in as their own database login,
// sorted.
func AreaDatabaseLoginAreas() []string { return slices.Sorted(slices.Values(areaDatabaseLoginAreas)) }

// NeedsAreaDatabaseLogin reports whether area's serving pods sign in as their own database login.
func NeedsAreaDatabaseLogin(area string) bool { return slices.Contains(areaDatabaseLoginAreas, area) }

// AreaDatabaseRoleName is the database login of an area's serving pods: `<instance>_<area>`. It is
// rdb.AreaRoleName, spelled here because rdb imports this package; a test in rdb holds the two
// together, and dcctl's areaRoleName is held to rdb's.
func AreaDatabaseRoleName(instance, area string) string { return instance + "_" + area }

// TenantPurgeLoginKey names the login that tenant deletion erases with.
const TenantPurgeLoginKey = "tenant-purge"

// LoginRoleName names a login by its key and keeps out of PostgreSQL's reserved pg_ prefix, also
// for the instance named pg.
func LoginRoleName(instance, key string) string {
	if instance == "pg" {
		return "_pg_" + key
	}
	return instance + "_" + key
}

// ApplyAreaDatabaseLogin makes a serving pod of area sign in to the relational store as the area's
// own login instead of the instance's. It is called once, as the instance document is loaded for a
// SERVING pod, so the relational manager and anything else that reads this datastore configuration
// sees only the area's login.
//
// A no-op for an area that does not hold such a login (HasOwnDatabaseLogin). For one that does,
// it REFUSES, rather than falling back to the credential the document carries, when:
//   - either half of the login is missing or empty (both are projected from one Secret, so one
//     without the other is a broken projection, not a partial login);
//   - the username is not `<instance>_<area>` for THIS instance and THIS area: a Secret copied from
//     another instance, or another area's, would otherwise be used as if it were this pod's own;
//   - the document names no relational store at all.
//
// No error carries the password. The username is not a secret, and naming it is what tells an
// operator which Secret was mounted.
func (d *DatastoreConfiguration) ApplyAreaDatabaseLogin(instance, area string, getenv func(string) string) error {
	if key := SchemaOwnerLoginKey(area); key != "" {
		return d.applyDatabaseLogin(instance, area, key, LoginRoleName(instance, key), getenv)
	}
	if !NeedsAreaDatabaseLogin(area) {
		return nil
	}
	return d.ApplyOwnDatabaseLogin(instance, area, getenv)
}

// ApplyOwnDatabaseLogin is ApplyAreaDatabaseLogin without the list: it applies, and refuses on,
// exactly the same terms for any area. It is for an area whose serving pods hold their own login
// in only one of their modes — device-state with projection.deviceAffinity on — and which the
// area therefore decides for itself, after it has read its own configuration. Call it on a copy:
// it rewrites the configuration map in place.
func (d *DatastoreConfiguration) ApplyOwnDatabaseLogin(instance, area string, getenv func(string) string) error {
	return d.applyDatabaseLogin(instance, area, area, AreaDatabaseRoleName(instance, area), getenv)
}

func (d *DatastoreConfiguration) applyDatabaseLogin(instance, area, key, want string, getenv func(string) string) error {
	if instance == "" {
		return fmt.Errorf("area %s signs in to the relational store as a login of its own, and the "+
			"instance id is empty, so which login is its own cannot be decided. Refusing to start", area)
	}
	user, password := getenv(EnvRdbUser), getenv(EnvRdbPassword)
	if user == "" || password == "" {
		return fmt.Errorf("area %s signs in to the relational store as its own login (%s), and it has "+
			"none: %s or %s is empty. They are projected from this area's own Secret (dci-%s-rdb-%s), which "+
			"`dcctl upgrade` creates. Refusing to start rather than sign in as the instance's login",
			area, want, EnvRdbUser, EnvRdbPassword, instance, key)
	}
	if user != want {
		return fmt.Errorf("area %s of instance %s was given the database login %q, which is not its own "+
			"(%s): the Secret mounted here belongs to another instance or another area. Refusing to start",
			area, instance, user, want)
	}
	if d.Configuration == nil {
		return fmt.Errorf("area %s signs in to the relational store as its own login, and the instance "+
			"configuration names no relational store (persistence.rdb.configuration is empty)", area)
	}
	// The store's configuration is decoded case-insensitively (rdb.convertToPostgresConfig), so a
	// spelling such as "Username" would decode into the same field. Every spelling is removed
	// before the area's own is set, so no spelling of the instance's credential survives beside it.
	for k := range d.Configuration {
		if strings.EqualFold(k, "username") || strings.EqualFold(k, "password") {
			delete(d.Configuration, k)
		}
	}
	d.Configuration["username"] = user
	d.Configuration["password"] = password
	return nil
}
