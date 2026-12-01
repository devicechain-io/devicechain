// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An area's own broker login is applied where the instance document is LOADED, so every connection
// the process opens presents it. These go through LoadInstanceConfigurationFrom, the function a
// service calls at startup, because what has to be gated is the wiring: a test of the config
// method passes just as happily with this call missing from the load path.

const areaLoginsDoc = `{
  "infrastructure": {
    "nats": {"hostname": "dc-nats.dc-system", "port": 4222,
             "auth": {"user": "dc_service", "password": "the-shared-one", "areaLogins": true}},
    "userManagement": {"hostname": "user-management", "port": 8080}
  }
}`

func TestTheLoadedDocumentPresentsTheAreasOwnLogin(t *testing.T) {
	t.Setenv(ENV_MS_FUNCTIONAL_AREA, "device-state")
	t.Setenv(config.EnvNatsUser, "dc-device-state-g1")
	t.Setenv(config.EnvNatsPassword, "its-own")

	ms := &Microservice{}
	require.NoError(t, ms.LoadInstanceConfigurationFrom(instanceDoc(t, areaLoginsDoc)))
	auth := ms.InstanceConfiguration.Infrastructure.Nats.Auth
	assert.Equal(t, "dc-device-state-g1", auth.User)
	assert.Equal(t, "its-own", auth.Password)
}

// 🔴 THE FAIL-CLOSED HALF: an area that has no login of its own does not start as the shared one.
func TestAnAreaWithoutItsLoginDoesNotStartOnTheSharedOne(t *testing.T) {
	t.Setenv(ENV_MS_FUNCTIONAL_AREA, "device-state")
	t.Setenv(config.EnvNatsUser, "")
	t.Setenv(config.EnvNatsPassword, "")

	ms := &Microservice{}
	err := ms.LoadInstanceConfigurationFrom(instanceDoc(t, areaLoginsDoc))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "device-state")
	assert.Empty(t, ms.InstanceConfiguration.Infrastructure.Nats.Auth.Password,
		"a refused load must not leave a usable configuration behind")
}

// ...and the areas that never connect are not held to one: mcp, ai-inference and automation mount
// no Secret. (automation holds a DATABASE login of its own instead, which it is given here so that
// what is measured is the broker login alone; area_database_login_test.go covers that one.)
func TestAnAreaThatNeverConnectsNeedsNoLogin(t *testing.T) {
	for _, area := range []string{"mcp", "ai-inference", "automation"} {
		t.Run(area, func(t *testing.T) {
			t.Setenv(ENV_MS_FUNCTIONAL_AREA, area)
			t.Setenv(config.EnvNatsUser, "")
			t.Setenv(config.EnvNatsPassword, "")
			t.Setenv(config.EnvRdbUser, config.AreaDatabaseRoleName("acme", area))
			t.Setenv(config.EnvRdbPassword, "its-own-database-login")

			// An area-bound area (automation) is mounted the instance document reduced for it, and
			// refuses the instance document itself (area_bound_load_test.go).
			doc := areaLoginsWithStoreDoc
			if auth.IsAreaBoundCaller(area) {
				reduced, err := config.AreaDocument([]byte(doc), area, config.PurposeRuntime)
				require.NoError(t, err)
				doc = string(reduced)
			}
			ms := &Microservice{InstanceId: "acme"}
			require.NoError(t, ms.LoadInstanceConfigurationFrom(instanceDoc(t, doc)))
		})
	}
}

// areaLoginsDoc with a relational store, which an area holding a database login of its own needs.
const areaLoginsWithStoreDoc = `{
  "infrastructure": {
    "nats": {"hostname": "dc-nats.dc-system", "port": 4222,
             "auth": {"user": "dc_service", "password": "the-shared-one", "areaLogins": true}},
    "userManagement": {"hostname": "user-management", "port": 8080}
  },
  "persistence": {"rdb": {"type": "postgres", "configuration": {"hostname": "dc-postgresql", "port": 5432,
    "username": "acme", "password": "the-instance-one"}}}
}`

// Without the flag nothing changes: an instance built before the logins keeps the shared one, even
// if a stray login is in the environment.
func TestWithoutTheFlagTheSharedLoginStands(t *testing.T) {
	t.Setenv(ENV_MS_FUNCTIONAL_AREA, "device-state")
	t.Setenv(config.EnvNatsUser, "dc-device-state-g1")
	t.Setenv(config.EnvNatsPassword, "its-own")

	ms := &Microservice{}
	require.NoError(t, ms.LoadInstanceConfigurationFrom(instanceDoc(t, minimalInstanceDoc)))
	assert.Empty(t, ms.InstanceConfiguration.Infrastructure.Nats.Auth.User)
}
