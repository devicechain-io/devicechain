// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/devicechain-io/dc-device-state/affinity"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/service"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/nats-io/nats.go"
	"gorm.io/gorm"
)

// errAffinityWriterNotBuilt is what a gate with no activation bound returns once every check has
// passed. Production binds activateAffinity (newAffinityProjection); a gate built without it, as
// the gate's own tests build one, stops at the boundary.
var errAffinityWriterNotBuilt = errors.New("projection.deviceAffinity=on refused: the database boundary verified, " +
	"but no projection activation is bound to this gate")

// affinityGate is what an `on` pod carries from its configuration into its managers: the legacy
// role it must prove excluded, and the runtime login it serves as.
//
// 🔴 THE CHECKS RUN BEFORE THE DATA PLANE AND AGAIN ON EVERY RECONNECTION. The relational manager
// verifies the runtime login's own privileges (verify-only); verify then checks the marker and
// the legacy role's exclusion before the broker manager is built; and the broker's oncreate
// callback, which runs on every (re)start of the broker connection and before any reader is
// bound, checks both again.
type affinityGate struct {
	instance string
	legacy   string
	runtime  mscfg.DatastoreConfiguration
	topology *affinity.RelayTopology
	// db is the runtime login's database, set once the relational manager is initialized.
	db *gorm.DB
	// activate builds the data plane once every check below has passed on this connection.
	activate func(context.Context, *affinityGate, *messaging.NatsManager, nats.JetStreamContext) error
}

// newAffinityGate resolves an `on` pod's two logins before any manager is built. The legacy role
// is the login the instance document carries — the one v1.12 and `off` pods sign in as — and the
// runtime login is the area's own (DC_RDB_USER / DC_RDB_PASSWORD), which must be
// `<instance>_device-state`. The document's map is copied, never rewritten: the instance login
// stays what the rest of the process reads.
func newAffinityGate(instance string, doc mscfg.DatastoreConfiguration, getenv func(string) string) (*affinityGate, error) {
	legacy := docLogin(doc)
	if legacy == "" {
		return nil, errors.New("projection.deviceAffinity=on refused: the instance document names no relational " +
			"store login or contains ambiguous username keys, so the legacy role whose exclusion affinity proves is unknown")
	}
	runtime := mscfg.DatastoreConfiguration{Type: doc.Type, Configuration: maps.Clone(doc.Configuration)}
	if err := runtime.ApplyOwnDatabaseLogin(instance, affinity.Schema, getenv); err != nil {
		return nil, fmt.Errorf("projection.deviceAffinity=on refused: %w", err)
	}
	return &affinityGate{instance: instance, legacy: legacy, runtime: runtime}, nil
}

// rdbSpec turns the area's owner-mode spec into the `on` pod's: the runtime login, verify-only,
// against RuntimeGrants. An `on` pod issues no DDL; the bootstrap job migrated as the owner.
func (g *affinityGate) rdbSpec(spec *service.RdbSpec) *service.RdbSpec {
	out := *spec
	out.Instance = g.runtime
	out.Mode = rdb.ModeVerifyOnly
	out.RuntimeGrants = affinity.RuntimeGrants
	return &out
}

// verify checks the marker and the legacy role's exclusion on the runtime login's database.
func (g *affinityGate) verify(ctx context.Context) error {
	if g.db == nil {
		return errors.New("projection.deviceAffinity=on refused: the relational store is not initialized")
	}
	return affinity.VerifyStartup(ctx, g.db, g.instance, g.legacy)
}

// afterRdb records the runtime login's database and verifies it, before the broker manager exists.
func (g *affinityGate) afterRdb(ctx context.Context, m *rdb.RdbManager) error {
	g.db = m.Database
	return g.verify(ctx)
}

// components is the `on` pod's broker oncreate callback: it verifies again — this runs on every
// broker (re)start — and only then activates the fenced writers and the relay.
func (g *affinityGate) components(broker *messaging.NatsManager) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := g.verify(ctx); err != nil {
		return err
	}
	if err := g.verifyBrokerFeeds(ctx, broker); err != nil {
		return fmt.Errorf("projection.deviceAffinity=on refused: %w", err)
	}
	js, err := broker.Conn().JetStream()
	if err != nil {
		return err
	}
	marker, err := g.topology.FreshMarker(ctx, g.instance, js)
	if err != nil {
		return err
	}
	if err := affinity.VerifyRelayMarker(ctx, g.db, marker); err != nil {
		return err
	}
	if g.activate == nil {
		return errAffinityWriterNotBuilt
	}
	return g.activate(ctx, g, broker, js)
}

func (g *affinityGate) verifyBrokerFeeds(ctx context.Context, broker *messaging.NatsManager) error {
	if broker == nil || g.topology == nil {
		return errors.New("the projection broker or topology is not initialized")
	}
	return broker.VerifyProjectionFeeds(ctx, g.topology.Sources, g.topology.Buckets)
}

// explainOffRefusal adds, to an `off` pod's failed start, what the two refusals an affinity
// instance gives the instance login most likely mean: insufficient_privilege (42501), and
// duplicate_schema (42P06) — the owner-mode start looks for its schema in
// information_schema.schemata, which lists only schemas the login has a privilege on, so it does
// not see device-state's and tries to create it. It adds nothing else and issues no SQL: the `off`
// path's statements stay exactly the legacy ones.
func explainOffRefusal(err error) error {
	var pgErr *pgconn.PgError
	if err == nil || !errors.As(err, &pgErr) || (pgErr.Code != "42501" && pgErr.Code != "42P06") {
		return err
	}
	return fmt.Errorf("%w (device-state: the database refused the instance login. On an instance bootstrapped "+
		"for projection.deviceAffinity=on that login holds no access to schema %q by design: v1.12 and off "+
		"pods are barred from the projection there)", err, affinity.Schema)
}
