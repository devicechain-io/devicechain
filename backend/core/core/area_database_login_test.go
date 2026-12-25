// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An area that holds a database login of its own signs in as it from the moment its document is
// LOADED. These go through LoadInstanceConfigurationFrom and PrepareMigrateFrom, the functions the
// service and its migration Job call, because what has to be gated is the wiring: a test of the
// config method passes just as happily with the call missing from the load path.

// storeDoc carries the instance's OWN credential, as the instance document does today.
const storeDoc = `{
  "infrastructure": {
    "nats": {"hostname": "dc-nats.dc-system", "port": 4222},
    "userManagement": {"hostname": "user-management", "port": 8080}
  },
  "persistence": {"rdb": {"type": "postgres", "configuration": {"hostname": "dc-postgresql", "port": 5432,
    "username": "acme", "password": "the-instance-one"}}}
}`

// runtimeDoc is automation's RUNTIME document reduced from storeDoc, as dcctl and the chart write it
// for the area's serving pods: the relational store's endpoint and no credential. An area-bound area's
// serving pod refuses storeDoc itself (area_bound_load_test.go), so its login is exercised on this.
func runtimeDoc(t *testing.T) string {
	t.Helper()
	doc, err := config.AreaDocument([]byte(storeDoc), "automation", config.PurposeRuntime)
	require.NoError(t, err)
	return string(doc)
}

func rdbCredential(ms *Microservice) (user, password any) {
	c := ms.InstanceConfiguration.Persistence.Rdb.Configuration
	return c["username"], c["password"]
}

func serveAs(t *testing.T, area, user, password string) {
	t.Helper()
	t.Setenv(ENV_MS_FUNCTIONAL_AREA, area)
	t.Setenv(config.EnvRdbUser, user)
	t.Setenv(config.EnvRdbPassword, password)
}

// 🔴 THE SERVING POD SIGNS IN AS THE AREA, NOT AS THE INSTANCE: after the load, nothing that reads
// the datastore configuration can see the instance's credential. The control is an area without a
// login of its own, in the same environment, which keeps the instance's.
func TestAServingPodOfALoginAreaSignsInAsItsOwnLogin(t *testing.T) {
	serveAs(t, "automation", "acme_automation", "its-own")
	ms := &Microservice{InstanceId: "acme", FunctionalArea: "automation"}
	require.NoError(t, ms.LoadInstanceConfigurationFrom(instanceDoc(t, runtimeDoc(t))))
	user, password := rdbCredential(ms)
	assert.Equal(t, "acme_automation", user)
	assert.Equal(t, "its-own", password)

	// The control.
	serveAs(t, "device-state", "acme_automation", "its-own")
	ctl := &Microservice{InstanceId: "acme", FunctionalArea: "device-state"}
	require.NoError(t, ctl.LoadInstanceConfigurationFrom(instanceDoc(t, storeDoc)))
	user, password = rdbCredential(ctl)
	assert.Equal(t, "acme", user, "control: an area with no login of its own keeps the instance's")
	assert.Equal(t, "the-instance-one", password)
}

// 🔴 THE FAIL-CLOSED HALF: missing, partial, another instance's and another area's logins are all
// refused, and none of them falls back to the instance's credential the document carries.
func TestAServingPodRefusesEveryLoginThatIsNotItsOwn(t *testing.T) {
	for name, c := range map[string]struct{ user, password, want string }{
		"missing":          {"", "", config.EnvRdbUser},
		"no password":      {"acme_automation", "", config.EnvRdbPassword},
		"no username":      {"", "its-own", config.EnvRdbUser},
		"another instance": {"other_automation", "its-own", "acme_automation"},
		"another area":     {"acme_device-state", "its-own", "acme_automation"},
		"the instance's":   {"acme", "the-instance-one", "acme_automation"},
		"a near miss":      {"acme_automation ", "its-own", "acme_automation"},
	} {
		t.Run(name, func(t *testing.T) {
			serveAs(t, "automation", c.user, c.password)
			ms := &Microservice{InstanceId: "acme", FunctionalArea: "automation"}
			err := ms.LoadInstanceConfigurationFrom(instanceDoc(t, runtimeDoc(t)))
			require.Error(t, err)
			assert.Contains(t, err.Error(), c.want)
			assert.NotContains(t, err.Error(), "its-own", "the password must never be in a refusal")
			assert.NotContains(t, err.Error(), "the-instance-one")
			assert.Nil(t, ms.InstanceConfiguration.Persistence.Rdb.Configuration,
				"a refused load must leave no configuration behind to connect with")
		})
	}
}

// The areas that own their schema through a login of their own take it from the same two variables,
// and refuse every other login, the instance's included.
func TestASchemaOwnersPodSignsInAsItsOwnLogin(t *testing.T) {
	for area, own := range map[string]string{"device-management": "acme_dm-serve", "command-delivery": "acme_cd-serve"} {
		for _, user := range []string{own, "", "acme", "acme_" + area} {
			t.Run(area+" as "+user, func(t *testing.T) {
				serveAs(t, area, user, "its-own")
				ms := &Microservice{InstanceId: "acme", FunctionalArea: area}
				err := ms.LoadInstanceConfigurationFrom(instanceDoc(t, storeDoc))
				if user != own {
					require.ErrorContains(t, err, own)
					assert.Nil(t, ms.InstanceConfiguration.Persistence.Rdb.Configuration)
					return
				}
				require.NoError(t, err)
				got, password := rdbCredential(ms)
				assert.Equal(t, []any{own, "its-own"}, []any{got, password})
			})
		}
	}
}

// The area is read from the environment AND the struct: either naming a login area makes the login
// mandatory, and the two disagreeing is refused rather than resolved toward the one needing nothing.
func TestTheAreaIsNotTakenFromWhicheverNeedsLess(t *testing.T) {
	t.Run("struct only", func(t *testing.T) {
		serveAs(t, "", "", "")
		ms := &Microservice{InstanceId: "acme", FunctionalArea: "automation"}
		require.Error(t, ms.LoadInstanceConfigurationFrom(instanceDoc(t, runtimeDoc(t))))
	})
	t.Run("disagreeing", func(t *testing.T) {
		serveAs(t, "device-state", "", "")
		ms := &Microservice{InstanceId: "acme", FunctionalArea: "automation"}
		err := ms.LoadInstanceConfigurationFrom(instanceDoc(t, runtimeDoc(t)))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "device-state")
	})
	t.Run("instance from the environment", func(t *testing.T) {
		serveAs(t, "automation", "acme_automation", "its-own")
		t.Setenv(ENV_INSTANCE_ID, "acme")
		ms := &Microservice{}
		require.NoError(t, ms.LoadInstanceConfigurationFrom(instanceDoc(t, runtimeDoc(t))))
		user, _ := rdbCredential(ms)
		assert.Equal(t, "acme_automation", user)
	})
}

func microserviceDir(t *testing.T, area, doc string) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, area), []byte(doc), 0o600))
	return dir
}

// migrateDoc is automation's MIGRATE document reduced from storeDoc, as dcctl and the chart write it
// for the area's migration Job: the relational store in full, owner credential included, and nothing
// else.
func migrateDoc(t *testing.T) string {
	t.Helper()
	doc, err := config.AreaDocument([]byte(storeDoc), "automation", config.PurposeMigrate)
	require.NoError(t, err)
	return string(doc)
}

// 🔴 THE MIGRATION JOB KEEPS THE INSTANCE'S LOGIN, which owns the schema, and loads the area's own
// configuration beside it. The control is the serving load of the same document in the same
// environment, which replaces it.
func TestTheMigrationJobKeepsTheInstancesLogin(t *testing.T) {
	t.Setenv(ENV_MS_FUNCTIONAL_AREA, "automation")
	t.Setenv(ENV_INSTANCE_ID, "acme")
	ms := &Microservice{InstanceId: "acme", FunctionalArea: "automation"}
	require.NoError(t, ms.PrepareMigrateFrom(instanceDoc(t, migrateDoc(t)), microserviceDir(t, "automation", `{"rdbConfiguration":{}}`)))
	user, password := rdbCredential(ms)
	assert.Equal(t, "acme", user)
	assert.Equal(t, "the-instance-one", password)
	assert.JSONEq(t, `{"rdbConfiguration":{}}`, string(ms.MicroserviceConfigurationRaw))
}

// The migration Job refuses what it must never be: given the area's runtime login (either half, even
// empty), run for an area whose pods migrate themselves, or run under an invalid instance id.
func TestTheMigrationJobRefusesWhatItMustNeverBe(t *testing.T) {
	msDir := func(t *testing.T) string { return microserviceDir(t, "automation", `{}`) }
	for _, env := range []string{config.EnvRdbUser, config.EnvRdbPassword} {
		t.Run("given "+env, func(t *testing.T) {
			t.Setenv(ENV_MS_FUNCTIONAL_AREA, "automation")
			t.Setenv(env, "")
			ms := &Microservice{InstanceId: "acme", FunctionalArea: "automation"}
			err := ms.PrepareMigrateFrom(instanceDoc(t, storeDoc), msDir(t))
			require.Error(t, err)
			assert.Contains(t, err.Error(), env)
			assert.Nil(t, ms.InstanceConfiguration.Persistence.Rdb.Configuration, "refused before the document is read")
		})
	}
	t.Run("an area that migrates itself", func(t *testing.T) {
		t.Setenv(ENV_MS_FUNCTIONAL_AREA, "device-state")
		ms := &Microservice{InstanceId: "acme", FunctionalArea: "device-state"}
		err := ms.PrepareMigrateFrom(instanceDoc(t, storeDoc), microserviceDir(t, "device-state", `{}`))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no migration Job")
	})
	t.Run("an invalid instance id", func(t *testing.T) {
		t.Setenv(ENV_MS_FUNCTIONAL_AREA, "automation")
		ms := &Microservice{InstanceId: "ac.me", FunctionalArea: "automation"}
		require.Error(t, ms.PrepareMigrateFrom(instanceDoc(t, storeDoc), msDir(t)))
	})
}

// The migration Job's load is the SAME load as a serving pod's, apart from the login: a key the
// strict decode refuses is refused for the Job too, so it is not a looser path into the document.
func TestTheMigrationJobLoadsTheDocumentAsStrictlyAsAServingPod(t *testing.T) {
	t.Setenv(ENV_MS_FUNCTIONAL_AREA, "automation")
	ms := &Microservice{InstanceId: "acme", FunctionalArea: "automation"}
	bad := strings.Replace(storeDoc, `"persistence"`, `"persistance"`, 1)
	err := ms.PrepareMigrateFrom(instanceDoc(t, bad), microserviceDir(t, "automation", `{}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "persistance")
}

// 🔴 AN AREA-BOUND AREA'S MIGRATION JOB LOADS ITS MIGRATE DOCUMENT, AND ONLY THAT. The reduced
// migrate document carries no endpoint, which the instance document's loader would refuse, so the
// Job's load goes through the area-bound loader for the migrate purpose. The controls: the instance
// document, which carries the shared credentials, and the serving pod's runtime document are both
// refused, naming what they carry and never a credential's value.
func TestAnAreaBoundMigrationJobLoadsItsMigrateDocumentOnly(t *testing.T) {
	t.Setenv(ENV_MS_FUNCTIONAL_AREA, "automation")
	ms := &Microservice{InstanceId: "acme", FunctionalArea: "automation"}
	require.NoError(t, ms.PrepareMigrateFrom(instanceDoc(t, migrateDoc(t)), microserviceDir(t, "automation", `{}`)))
	user, password := rdbCredential(ms)
	assert.Equal(t, "acme", user)
	assert.Equal(t, "the-instance-one", password)

	runtime, err := config.AreaDocument([]byte(storeDoc), "automation", config.PurposeRuntime)
	require.NoError(t, err)
	for name, doc := range map[string]string{"the instance document": storeDoc, "the runtime document": string(runtime)} {
		t.Run(name, func(t *testing.T) {
			ms := &Microservice{InstanceId: "acme", FunctionalArea: "automation"}
			err := ms.PrepareMigrateFrom(instanceDoc(t, doc), microserviceDir(t, "automation", `{}`))
			require.Error(t, err)
			assert.Contains(t, err.Error(), "infrastructure.")
			assert.NotContains(t, err.Error(), "the-instance-one")
			assert.Nil(t, ms.InstanceConfiguration.Persistence.Rdb.Configuration)
		})
	}
	t.Run("the environment names another area", func(t *testing.T) {
		t.Setenv(ENV_MS_FUNCTIONAL_AREA, "device-state")
		ms := &Microservice{InstanceId: "acme", FunctionalArea: "automation"}
		// Both areas' configurations are there, so the refusal is the disagreement and not a
		// missing file.
		dir := microserviceDir(t, "automation", `{}`)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "device-state"), []byte(`{}`), 0o600))
		err := ms.PrepareMigrateFrom(instanceDoc(t, migrateDoc(t)), dir)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "is not loaded for another area")
	})
}

// A migration Job whose document is not mounted (its Secret is missing, or has no `instance` key:
// the chart mounts the volume optionally, so either leaves the file absent) stops at once, naming
// the Secret it needed and how it is written, instead of an opaque file error. The control is the
// same Job with the document there.
func TestAMigrationJobWithoutItsDocumentNamesTheSecret(t *testing.T) {
	t.Setenv(ENV_MS_FUNCTIONAL_AREA, "automation")
	ms := &Microservice{InstanceId: "acme", FunctionalArea: "automation"}
	missing := filepath.Join(t.TempDir(), "instance")
	err := ms.PrepareMigrateFrom(missing, microserviceDir(t, "automation", `{}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "dci-acme-config-automation-migrate")
	assert.Contains(t, err.Error(), "dcctl upgrade")

	require.NoError(t, (&Microservice{InstanceId: "acme", FunctionalArea: "automation"}).
		PrepareMigrateFrom(instanceDoc(t, migrateDoc(t)), microserviceDir(t, "automation", `{}`)))
}
