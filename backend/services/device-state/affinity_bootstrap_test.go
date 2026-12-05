// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/devicechain-io/dc-device-state/affinity"
	"github.com/devicechain-io/dc-device-state/config"
	"github.com/devicechain-io/dc-device-state/model"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-microservice/service"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The Job's subcommand is the one argument a device-state process takes: none starts a server, the
// subcommand runs the Job and exits by its outcome, and anything else is a mis-rendered pod.
func TestDeviceStateSubcommands(t *testing.T) {
	ran := 0
	ok := func(context.Context) error { ran++; return nil }
	fail := func(context.Context) error { ran++; return errors.New("boom") }

	handled, _ := runSubcommand([]string{"device-state"}, ok)
	require.False(t, handled, "a serving pod is given no arguments")
	require.Zero(t, ran)

	for _, args := range [][]string{{"device-state", "migrate"}, {"device-state", "bootstrap", "extra"}, {"device-state", ""}} {
		handled, code := runSubcommand(args, ok)
		require.True(t, handled, "%q", args)
		require.Equal(t, 2, code, "%q", args)
	}
	require.Zero(t, ran, "an unknown argument runs nothing")

	handled, code := runSubcommand([]string{"device-state", "bootstrap"}, ok)
	require.True(t, handled)
	require.Equal(t, 0, code)
	handled, code = runSubcommand([]string{"device-state", "bootstrap"}, fail)
	require.True(t, handled)
	require.Equal(t, 1, code, "a failed bootstrap fails the Job")
	require.Equal(t, 2, ran)
}

// jobDocs writes the documents the chart mounts into the Job: the instance document (the instance
// login's credential, under the spelling given) and the area's configuration.
func jobDocs(t *testing.T, usernameKey, areaConfig string) (instancePath, msDir string) {
	t.Helper()
	dir := t.TempDir()
	instancePath = filepath.Join(dir, "instance")
	doc := fmt.Sprintf(`{
  "infrastructure": {
    "nats": {"hostname": "dc-nats", "port": 4222},
    "userManagement": {"hostname": "user-management", "port": 8080}
  },
  "persistence": {"rdb": {"type": "postgres", "configuration": {"hostname": "dc-postgresql", "port": 5432,
    %q: "acme", "PASSWORD": "the-instance-one", "sslMode": "disable"}}}
}`, usernameKey)
	require.NoError(t, os.WriteFile(instancePath, []byte(doc), 0o600))
	msDir = filepath.Join(dir, "dct-config")
	require.NoError(t, os.MkdirAll(msDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(msDir, affinity.Schema), []byte(areaConfig), 0o600))
	return instancePath, msDir
}

func jobEnv(overrides map[string]string) func(string) string {
	env := map[string]string{
		core.ENV_MS_FUNCTIONAL_AREA: "device-state",
		core.ENV_INSTANCE_ID:        "acme",
		mscfg.EnvRdbUser:            "acme_device-state-owner",
		mscfg.EnvRdbPassword:        "the-owners",
	}
	for k, v := range overrides {
		env[k] = v
	}
	return envMap(env)
}

const onConfig = `{"projection":{"deviceAffinity":"on"},"rdbConfiguration":{"maxOpenConnections":9}}`

func TestBootstrapPlanRefusesUnknownUpgradeContext(t *testing.T) {
	instancePath, msDir := jobDocs(t, "Username", onConfig)
	_, err := planBootstrap(jobEnv(map[string]string{"DC_DEVICE_AFFINITY_UPGRADE": "unknown"}), instancePath, msDir)
	require.ErrorContains(t, err, "DC_DEVICE_AFFINITY_UPGRADE")
}

func TestUpgradeBootstrapNeedsAPriorAffinityMarker(t *testing.T) {
	db := sqlitetest.OpenMemory(t, &gorm.Config{})
	require.NoError(t, db.Exec(`ATTACH DATABASE ':memory:' AS "device-state"`).Error)
	require.NoError(t, db.Exec(`CREATE TABLE "device-state".projection_affinity_bootstrap (instance_id text)`).Error)
	require.ErrorIs(t, requirePriorAffinityMarker(db, "acme"), errAffinityUpgradeRequiresExistingDeviceState)
	require.NoError(t, db.Exec(`INSERT INTO "device-state".projection_affinity_bootstrap VALUES ('acme')`).Error)
	require.ErrorIs(t, requirePriorAffinityMarker(db, "other"), errAffinityUpgradeRequiresExistingDeviceState)
	require.NoError(t, requirePriorAffinityMarker(db, "acme"))
}

// The Job signs in as the schema owner and nothing else: every spelling of the instance's credential
// is replaced by the owner's, the instance login is kept as the legacy role it proves excluded, and
// the area's pool settings come from its own configuration.
func TestBootstrapPlanSignsInAsTheOwner(t *testing.T) {
	instancePath, msDir := jobDocs(t, "Username", onConfig)
	plan, err := planBootstrap(jobEnv(nil), instancePath, msDir)
	require.NoError(t, err)
	require.Equal(t, "acme", plan.instance)
	require.Equal(t, "acme", plan.legacy)
	require.Equal(t, "acme_device-state-owner", plan.owner)
	require.Equal(t, map[string]interface{}{"hostname": "dc-postgresql", "port": float64(5432), "sslMode": "disable",
		"username": "acme_device-state-owner", "password": "the-owners"}, plan.store.Configuration)
	require.Equal(t, 9, plan.rdbCfg.MaxOpenConnections)

	m := plan.manager()
	require.Equal(t, rdb.ModeOwner, m.Mode)
	require.Equal(t, affinity.RuntimeGrants, m.RuntimeGrants)
	require.Equal(t, plan.store, m.InstanceConfig)
	require.Equal(t, "device-state", m.Microservice.FunctionalArea)
	require.Equal(t, "acme", m.Microservice.InstanceId)
	require.Len(t, m.Migrations, len(model.Migrations))

	marker := bootstrapMarker("acme", nil)
	require.Equal(t, "acme", marker.Instance)
}

// Refused before any connection: the wrong area or instance, an area configuration that is not
// `on`, a login that is not the owner's (the runtime login and the instance login above all), and
// documents that name no store or no instance login.
func TestBootstrapPlanRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		env    map[string]string
		config string
		key    string
		want   string
	}{
		"another area":       {env: map[string]string{core.ENV_MS_FUNCTIONAL_AREA: "automation"}, want: "bootstraps only"},
		"invalid instance":   {env: map[string]string{core.ENV_INSTANCE_ID: ""}, want: "invalid instance id"},
		"affinity off":       {config: `{}`, want: `projection.deviceAffinity is "off"`},
		"affinity said off":  {config: `{"projection":{"deviceAffinity":"off"}}`, want: `projection.deviceAffinity is "off"`},
		"unknown key":        {config: `{"projection":{"deviceAffinity":"on","relay":true}}`, want: "configuration is invalid"},
		"no owner login":     {env: map[string]string{mscfg.EnvRdbUser: ""}, want: "is empty"},
		"no owner password":  {env: map[string]string{mscfg.EnvRdbPassword: ""}, want: "is empty"},
		"the runtime login":  {env: map[string]string{mscfg.EnvRdbUser: "acme_device-state"}, want: "not the owner's"},
		"the instance login": {env: map[string]string{mscfg.EnvRdbUser: "acme"}, want: "not the owner's"},
		"another instance's": {env: map[string]string{mscfg.EnvRdbUser: "other_device-state-owner"}, want: "not the owner's"},
		"no instance login":  {key: "user", want: "names no relational store login"},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, key := tc.config, tc.key
			if cfg == "" {
				cfg = onConfig
			}
			if key == "" {
				key = "username"
			}
			instancePath, msDir := jobDocs(t, key, cfg)
			_, err := planBootstrap(jobEnv(tc.env), instancePath, msDir)
			require.ErrorContains(t, err, tc.want)
		})
	}
	t.Run("no documents", func(t *testing.T) {
		instancePath, msDir := jobDocs(t, "username", onConfig)
		_, err := planBootstrap(jobEnv(nil), instancePath+".missing", msDir)
		require.ErrorContains(t, err, "reading the instance document")
		_, err = planBootstrap(jobEnv(nil), instancePath, msDir+".missing")
		require.ErrorContains(t, err, "reading the area's configuration")
	})
}

// The spec an `on` pod is started with: its relational manager is the runtime login, verify-only,
// and the AfterRdb core/service calls is the gated one, so a gate that fails builds no Api. The
// gate here has no database (its manager initialized nothing), which the gate refuses.
func TestTheOnSpecIsGated(t *testing.T) {
	savedMS, savedCfg, savedGate, savedRdb, savedApi := Microservice, Configuration, AffinityGate, RdbManager, Api
	t.Cleanup(func() {
		Microservice, Configuration, AffinityGate, RdbManager, Api = savedMS, savedCfg, savedGate, savedRdb, savedApi
	})
	Microservice = &core.Microservice{InstanceId: "acme", FunctionalArea: "device-state"}
	Microservice.InstanceConfiguration.Persistence.Rdb = instanceDoc()
	Configuration = config.NewDeviceStateConfiguration()
	gate, err := newAffinityGate("acme", instanceDoc(),
		envMap(map[string]string{mscfg.EnvRdbUser: "acme_device-state", mscfg.EnvRdbPassword: "its-own"}))
	require.NoError(t, err)
	AffinityGate, Api = gate, nil

	spec := serviceSpec(gate.components)
	require.Equal(t, rdb.ModeVerifyOnly, spec.Rdb.Mode)
	require.Equal(t, "acme_device-state", spec.Rdb.Instance.Configuration["username"])
	require.Equal(t, affinity.RuntimeGrants, spec.Rdb.RuntimeGrants)

	err = spec.AfterRdb(context.Background(), &service.Managers{Rdb: &rdb.RdbManager{}})
	require.ErrorContains(t, err, "relational store is not initialized")
	require.Nil(t, Api, "nothing is built past a failed gate")

	// Off: the instance's own login, owner mode, exactly the document's.
	AffinityGate = nil
	spec = serviceSpec(createNatsComponents)
	require.Equal(t, rdb.ModeOwner, spec.Rdb.Mode)
	require.Equal(t, instanceDoc(), spec.Rdb.Instance)
	require.Nil(t, spec.Rdb.RuntimeGrants)
}
