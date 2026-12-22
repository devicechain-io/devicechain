// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/require"
)

var brokerLogs *dctest.LogSink

func TestMain(m *testing.M) {
	brokerLogs = dctest.InstallLogSink()
	os.Exit(m.Run())
}

func TestClaimsV20CDBrokerDormantPostgres(t *testing.T) {
	require.False(t, control.Enforced)
	api := newPostgresApiOn(t, "dcbrokerdormant")
	ctx, cancel := context.WithTimeout(core.WithSystemContext(t.Context()), 4*time.Second)
	defer cancel()
	db := api.RDB.Database.WithContext(ctx)
	maintenance := db.Begin()
	defer maintenance.Rollback()
	require.NoError(t, maintenance.Exec("LOCK TABLE command_shadow_brokers IN ACCESS EXCLUSIVE MODE").Error)
	t.Setenv("DC_OWNER_POD_NAME", "")
	ms := &core.Microservice{StartTime: time.Now()}
	p := cj.NewOwner(ms, cj.CommandDelivery)
	var sql []string
	api.RDB.Database.Logger = sqlRecorder{captured: &sql}
	logs := brokerLogs.Capture(t)
	log.Warn().Msg("broker sink attached")
	before := logs.String()
	require.Contains(t, before, "broker sink attached")
	require.NoError(t, api.RegisterShadowBoot(ctx, ms, p))
	require.Equal(t, p.KeyID(), api.shadow.boot.BootID)
	require.NoError(t, api.StopShadowSends(ctx))
	require.Len(t, sql, 2)
	require.Contains(t, sql[0], `INSERT INTO "command_shadow_boots"`)
	require.Contains(t, sql[1], `DELETE FROM "command_shadow_boots"`)
	require.Equal(t, before, logs.String())
	// Projected SHADOW also keeps the publisher-only transaction.
	row := shadowBoot{ShadowBoot: cj.ShadowBoot{BootID: p.KeyID(), PodUID: "pod"}, NodeName: "node", ProcessKeyID: p.KeyID(), StartedAt: ms.StartTime}
	pin := cj.PublisherIdentity{NodeUID: "node", ContainerID: "cd", ContainerStartedAt: ms.StartTime, ProcessStartedAt: ms.StartTime}
	require.NoError(t, insertShadowBoot(api.RDB.Database.WithContext(ctx), row, pin))
	require.NoError(t, deleteShadowBoot(api.RDB.Database.WithContext(ctx), row.BootID))
	require.Len(t, sql, 5)
	require.Contains(t, sql[3], `INSERT INTO "command_shadow_publishers"`)
	require.Equal(t, before, logs.String())
}

func TestClaimsV20CDBrokerRegistrationPostgres(t *testing.T) {
	api := newPostgresApiOn(t, "dcbrokerpin")
	ctx := core.WithSystemContext(t.Context())
	db := api.RDB.Database.WithContext(ctx)
	at := time.Now().UTC().Truncate(time.Second)
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	id := cj.ActivationKeyID(pub)
	row := shadowBoot{ShadowBoot: cj.ShadowBoot{BootID: id, PodName: "cd", PodUID: "uid"}, NodeName: "node", ProcessKeyID: id, StartedAt: at}
	pin := cj.PublisherIdentity{NodeUID: "node", ContainerID: "cd", ContainerStartedAt: at, ProcessStartedAt: at}
	g := cj.BrokerGeneration{StatefulSetUID: "set", Generation: 2, Revision: "rev", Ordinals: []cj.BrokerOrdinal{
		{PodUID: "zero", ContainerID: "c0", ServerID: "s0", ContainerStartedAt: at},
		{PodUID: "one", ContainerID: "c1", ServerID: "s1", ContainerStartedAt: at},
	}}
	raw, err := json.Marshal(g)
	require.NoError(t, err)
	look := cj.ShadowLook{ShadowBoot: row.ShadowBoot, LookID: "review"}
	scan := cj.ShadowBrokerObservation{Direct: true, BootID: id, LookID: look.LookID, Servers: map[string]cj.ShadowServerObservation{
		"dc-nats-0": {PodUID: "zero", ID: "s0"}, "dc-nats-1": {PodUID: "one", ID: "s1"},
	}}
	for _, fault := range []string{"indirect", "boot", "stale", "partial", "wrong pod"} {
		bad := scan
		switch fault {
		case "indirect":
			bad.Direct = false
		case "boot":
			bad.BootID = "other"
		case "stale":
			bad.LookID = "earlier"
		case "partial":
			bad.Servers = nil
		case "wrong pod":
			bad.Servers = map[string]cj.ShadowServerObservation{"dc-nats-0": scan.Servers["dc-nats-1"], "dc-nats-1": scan.Servers["dc-nats-0"]}
		}
		_, err := bad.Pin(look, g)
		require.Error(t, err, fault)
	}
	g.Ordinals[0].ServerID, g.Ordinals[1].ServerID = "", ""
	pin.Brokers, err = scan.Pin(look, g)
	require.NoError(t, err)
	require.Equal(t, string(raw), string(pin.Brokers))
	c := cj.PublisherChallenge{Nonce: "nonce", Boot: cj.OwnerBoot{KeyID: id}, Brokers: pin.Brokers}
	statement, err := json.Marshal(c)
	require.NoError(t, err)
	proof, err := cj.SignActivationEvidence(cj.PurposePublisherStart, key, statement)
	require.NoError(t, err)
	require.True(t, c.Verify(pub, proof))
	scan.Servers["dc-nats-0"], scan.Servers["dc-nats-1"] = scan.Servers["dc-nats-1"], scan.Servers["dc-nats-0"]
	g.Ordinals[0], g.Ordinals[1] = g.Ordinals[1], g.Ordinals[0]
	c.Brokers, err = scan.Pin(look, g)
	require.NoError(t, err)
	require.False(t, c.Verify(pub, proof), "swapping ordinals must invalidate possession")
	for fault, change := range map[string]func(*cj.BrokerGeneration){
		"set":           func(x *cj.BrokerGeneration) { x.StatefulSetUID = "" },
		"generation":    func(x *cj.BrokerGeneration) { x.Generation = 0 },
		"revision":      func(x *cj.BrokerGeneration) { x.Revision = "" },
		"missing":       func(x *cj.BrokerGeneration) { x.Ordinals = nil },
		"pod":           func(x *cj.BrokerGeneration) { x.Ordinals[1].PodUID = x.Ordinals[0].PodUID },
		"runtime reuse": func(x *cj.BrokerGeneration) { x.Ordinals[1].ContainerID = x.Ordinals[0].ContainerID },
		"runtime":       func(x *cj.BrokerGeneration) { x.Ordinals[1].ContainerID = "" },
		"empty server":  func(x *cj.BrokerGeneration) { x.Ordinals[1].ServerID = "" },
		"empty pod":     func(x *cj.BrokerGeneration) { x.Ordinals[1].PodUID = "" },
		"start":         func(x *cj.BrokerGeneration) { x.Ordinals[1].ContainerStartedAt = time.Time{} },
		"server":        func(x *cj.BrokerGeneration) { x.Ordinals[1].ServerID = x.Ordinals[0].ServerID },
	} {
		var bad cj.BrokerGeneration
		require.NoError(t, json.Unmarshal(raw, &bad))
		change(&bad)
		data, err := json.Marshal(bad)
		require.NoError(t, err)
		p := pin
		p.Brokers = cj.BrokerPin(data)
		require.ErrorIs(t, insertShadowBoot(db, row, p), errControlDeferred, fault)
	}
	// A failed third insert must leave neither parent behind.
	require.NoError(t, db.Exec("ALTER TABLE command_shadow_brokers ADD CONSTRAINT fail_pin CHECK (false) NOT VALID").Error)
	err = insertShadowBoot(db, row, pin)
	require.NoError(t, db.Exec("ALTER TABLE command_shadow_brokers DROP CONSTRAINT fail_pin").Error)
	require.ErrorContains(t, err, "fail_pin")
	require.NoError(t, insertShadowBoot(db, row, pin))
	require.NoError(t, NewShadowBrokersSchema().Migrate(db))
	drift := db.Begin()
	defer drift.Rollback()
	require.NoError(t, drift.Exec("ALTER TABLE command_shadow_brokers DROP CONSTRAINT command_shadow_brokers_tenant_id_check").Error)
	require.ErrorContains(t, NewShadowBrokersSchema().Migrate(drift), "unexpected command recovery catalog")
	require.NoError(t, drift.Rollback().Error)
	require.ErrorContains(t, db.Exec("UPDATE command_shadow_brokers SET generation='new' WHERE boot_id=?", id).Error, "immutable broker")
	require.ErrorContains(t, db.Exec("DELETE FROM command_shadow_brokers WHERE boot_id=?", id).Error, "immutable broker")
	require.ErrorContains(t, db.Exec("TRUNCATE command_shadow_brokers").Error, "immutable broker")
	plan, err := tenantpurge.Classify(ctx, db)
	require.NoError(t, err)
	var exempt bool
	for _, e := range plan.OfClass(tenantpurge.ClassExempt) {
		if e.Table.Name == "command_shadow_brokers" && e.Table.Schema == "command-delivery" {
			exempt = true
		}
	}
	require.True(t, exempt)
	// v1.18 sees ClassDirect and issues this delete even with no tenant rows.
	require.NoError(t, db.Exec("DELETE FROM command_shadow_brokers WHERE tenant_id = 'other'").Error)
	_, err = tenantpurge.Sweep(ctx, db, plan, "other", at, nil)
	require.NoError(t, err)
	require.NoError(t, deleteShadowBoot(db, id))
	var got shadowBrokers
	require.NoError(t, db.Where("boot_id=?", id).Take(&got).Error)
	require.Equal(t, shadowBrokers{id, pin.Brokers}, got)

	row.BootID = rand.Text()
	row.ProcessKeyID = row.BootID
	pin.Brokers = ""
	require.NoError(t, insertShadowBoot(db, row, pin))
	require.ErrorContains(t, db.Create(&shadowBrokers{row.BootID, got.Generation}).Error, "requires fresh registration")
	require.NoError(t, deleteShadowBoot(db, row.BootID))
}
