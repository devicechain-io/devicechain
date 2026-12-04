// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/devicechain-io/dc-device-state/affinity"
	"github.com/devicechain-io/dc-device-state/affinity/affinitytest"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

// bootstrapJob is the Job as the chart runs it, against the fixture's instance: the instance
// document (the instance login's credential), the area's `on` configuration, and the environment
// with the login given.
func bootstrapJob(t *testing.T, f *affinitytest.Fixture, user, password string) (*bootstrapPlan, error) {
	t.Helper()
	dir := t.TempDir()
	instancePath := filepath.Join(dir, "instance")
	doc := fmt.Sprintf(`{
  "infrastructure": {
    "nats": {"hostname": "dc-nats", "port": 4222},
    "userManagement": {"hostname": "user-management", "port": 8080}
  },
  "persistence": {"rdb": {"type": "postgres", "configuration": {"hostname": %q, "port": %d,
    "username": %q, "password": %q, "sslMode": "disable"}}}
}`, f.Host, f.Port, f.Legacy, affinitytest.LegacyPassword)
	require.NoError(t, os.WriteFile(instancePath, []byte(doc), 0o600))
	msDir := filepath.Join(dir, "dct-config")
	require.NoError(t, os.MkdirAll(msDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(msDir, affinity.Schema), []byte(`{"projection":{"deviceAffinity":"on"}}`), 0o600))
	return planBootstrap(envMap(map[string]string{
		core.ENV_MS_FUNCTIONAL_AREA: affinity.Schema,
		core.ENV_INSTANCE_ID:        f.Instance,
		mscfg.EnvRdbUser:            user,
		mscfg.EnvRdbPassword:        password,
	}), instancePath, msDir)
}

// The Job, end to end, on a freshly provisioned instance: the schema is created and owned by the
// owner login, the marker is written, an `on` pod's gate then passes as the runtime login, and a
// second run (the next upgrade's hook) changes nothing and succeeds.
func TestTheBootstrapJobProvisionsAnAffinityInstance(t *testing.T) {
	ctx := context.Background()
	f := affinitytest.New(t)
	plan, err := bootstrapJob(t, f, f.Owner, affinitytest.OwnerPassword)
	require.NoError(t, err)
	require.NoError(t, plan.run(ctx))

	var owner string
	require.NoError(t, f.Super(f.Instance).Raw(`SELECT pg_get_userbyid(nspowner) FROM pg_namespace WHERE nspname = ?`,
		affinity.Schema).Scan(&owner).Error)
	require.Equal(t, f.Owner, owner)

	gate, m := gateManager(t, f)
	require.NoError(t, m.ExecuteInitialize(ctx), "the runtime login holds exactly its grants")
	require.NoError(t, gate.afterRdb(ctx, m), "the marker and the exclusion")
	require.ErrorIs(t, gate.components(nil), errAffinityWriterNotBuilt)

	require.NoError(t, plan.run(ctx), "the hook runs again on every upgrade")
	var markers int64
	require.NoError(t, f.Super(f.Instance).Raw(`SELECT count(*) FROM "device-state".projection_affinity_bootstrap`).Scan(&markers).Error)
	require.EqualValues(t, 1, markers)
}

// The negative control: the same Job, on an instance whose instance login can act as the owner,
// fails — the job proves the exclusion before it exits, so a mis-provisioned instance fails at its
// hook, not at its first pod.
func TestTheBootstrapJobFailsWhileTheInstanceLoginCanActAsTheOwner(t *testing.T) {
	ctx := context.Background()
	f := affinitytest.New(t)
	f.Exec(f.Super("postgres"), fmt.Sprintf(`GRANT %s TO %s`, rdb.QuoteIdentifier(f.Owner), rdb.QuoteIdentifier(f.Legacy)))
	plan, err := bootstrapJob(t, f, f.Owner, affinitytest.OwnerPassword)
	require.NoError(t, err)
	err = plan.run(ctx)
	require.ErrorIs(t, err, affinity.ErrLegacyCanWrite)
	require.ErrorContains(t, err, "affinity bootstrap:")
}

// The Job given the runtime login or the instance login is refused before it connects: nothing is
// created, so the schema does not exist afterwards.
func TestTheBootstrapJobRefusesAnyLoginButTheOwners(t *testing.T) {
	f := affinitytest.New(t)
	for _, login := range [][2]string{{f.Runtime, affinitytest.RuntimePassword}, {f.Legacy, affinitytest.LegacyPassword}} {
		_, err := bootstrapJob(t, f, login[0], login[1])
		require.ErrorContains(t, err, "not the owner's", login[0])
	}
	var n int64
	require.NoError(t, f.Super(f.Instance).Raw(`SELECT count(*) FROM pg_namespace WHERE nspname = ?`, affinity.Schema).Scan(&n).Error)
	require.Zero(t, n)
}
