// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-state/affinity"
	"github.com/devicechain-io/dc-device-state/affinity/affinitytest"
	"github.com/devicechain-io/dc-device-state/model"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/natsauth/permtest"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/service"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

// gateManager builds an `on` pod's gate from the instance document (the legacy login) and the
// area login's environment, and its relational manager exactly as core/service builds one from
// the gate's spec.
func gateManager(t *testing.T, f *affinitytest.Fixture) (*affinityGate, *rdb.RdbManager) {
	t.Helper()
	gate, err := newAffinityGate(f.Instance, f.Datastore(f.Legacy, affinitytest.LegacyPassword), envMap(map[string]string{
		mscfg.EnvRdbUser: f.Runtime, mscfg.EnvRdbPassword: affinitytest.RuntimePassword}))
	require.NoError(t, err)
	topology := affinity.NewRelayTopology(f.Instance, nil)
	gate.topology = &topology
	spec := gate.rdbSpec(&service.RdbSpec{Migrations: model.Migrations, Instance: f.Datastore(f.Legacy, affinitytest.LegacyPassword)})
	ms := &core.Microservice{InstanceId: f.Instance, FunctionalArea: affinity.Schema}
	m := rdb.NewRdbManager(ms, core.NewNoOpLifecycleCallbacks(), spec.Migrations, spec.Instance, spec.Config)
	m.Mode, m.RuntimeGrants, m.ChainWait = spec.Mode, spec.RuntimeGrants, 3*time.Second
	t.Cleanup(func() {
		if m.Database != nil {
			if sqldb, err := m.Database.DB(); err == nil {
				_ = sqldb.Close()
			}
		}
	})
	return gate, m
}

// The whole `on` startup on a bootstrapped instance: the verify-only manager signs in as the
// runtime login, the gate passes the marker and the exclusion, and the broker callback — which
// runs on every (re)connection — verifies again and stops at the writers this build lacks. Then a
// legacy write path appears, and the next (re)connection refuses on it instead.
func TestAffinityGateOnABootstrappedInstance(t *testing.T) {
	ctx := context.Background()
	f := affinitytest.New(t)
	b := permtest.Start(t, f.Instance, permtest.WithProjectionFeeds(nil), permtest.WithOpenUser())
	plan, err := bootstrapJob(t, f, f.Owner, affinitytest.OwnerPassword, false)
	require.NoError(t, err)
	plan.broker.Infrastructure.Nats = b.AdminNatsConfiguration()
	require.NoError(t, plan.run(ctx))
	gate, m := gateManager(t, f)
	require.NoError(t, m.ExecuteInitialize(ctx))
	require.NoError(t, gate.afterRdb(ctx, m))
	broker := affinityTestBrokerManager(t, f.Instance, b.NatsConfiguration("device-state"))
	require.ErrorIs(t, gate.components(broker), errAffinityWriterNotBuilt)

	js, err := b.ConnectOpen(t).JetStream()
	require.NoError(t, err)
	bucket := gate.topology.Buckets[0]
	require.NoError(t, js.DeleteStream(bucket.Stream))
	require.ErrorIs(t, gate.components(broker), nats.ErrStreamNotFound)
	require.NoError(t, plan.run(ctx))

	source := gate.topology.Sources[0]
	info, err := js.StreamInfo(source.Stream)
	require.NoError(t, err)
	require.NoError(t, js.DeleteStream(source.Stream))
	_, err = js.AddStream(&info.Config)
	require.NoError(t, err)
	_, err = plan.provisionFeeds(ctx)
	require.NoError(t, err)
	require.ErrorIs(t, gate.components(broker), affinity.ErrRelaySourceRecreated)
	require.ErrorIs(t, plan.run(ctx), affinity.ErrRelaySourceRecreated)

	admin := f.Super(f.Instance)
	f.Exec(admin, `GRANT INSERT ON "device-state".device_states TO `+rdb.QuoteIdentifier(f.Legacy))
	err = gate.components(broker)
	require.ErrorIs(t, err, affinity.ErrLegacyCanWrite, "the reconnection check")
	require.ErrorContains(t, err, `can INSERT "device-state".device_states`)
}

// The slice's negative control, end to end: legacy write access kept, `on` refuses at startup —
// after its own login verified clean, before the broker manager exists.
func TestAffinityGateRefusesWhileTheLegacyLoginCanWrite(t *testing.T) {
	ctx := context.Background()
	f := affinitytest.New(t)
	require.NoError(t, f.Bootstrap(ctx))
	owner := f.AsOwner()
	q := rdb.QuoteIdentifier(f.Legacy)
	f.Exec(owner, `GRANT USAGE ON SCHEMA "device-state" TO `+q,
		`GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA "device-state" TO `+q)
	gate, m := gateManager(t, f)
	require.NoError(t, m.ExecuteInitialize(ctx), "the runtime login's own checks do not see the legacy grants")
	err := gate.afterRdb(ctx, m)
	require.ErrorIs(t, err, affinity.ErrLegacyCanWrite)
	require.ErrorContains(t, err, `projection.deviceAffinity=on refused: legacy database role "`+f.Legacy+`" can DELETE`)
	// And the instance login really can write: the refusal is about a live path.
	require.NoError(t, f.AsLegacy().Exec(`DELETE FROM "device-state".device_states`).Error)
}

// A migrated instance with no marker is not an affinity instance: `on` refuses.
func TestAffinityGateRefusesWithoutTheMarker(t *testing.T) {
	ctx := context.Background()
	f := affinitytest.New(t)
	require.NoError(t, f.Migrate(ctx))
	gate, m := gateManager(t, f)
	require.NoError(t, m.ExecuteInitialize(ctx))
	require.ErrorIs(t, gate.afterRdb(ctx, m), affinity.ErrNotBootstrapped)
}
