// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/devicechain-io/dc-device-state/affinity"
	dsconfig "github.com/devicechain-io/dc-device-state/config"
	"github.com/devicechain-io/dc-device-state/model"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// bootstrapSubcommand is the affinity bootstrap Job's command: `device-state bootstrap`. The chart
// renders the Job only when projection.deviceAffinity is on; a serving pod is given no arguments.
const bootstrapSubcommand = "bootstrap"

const affinityUpgradeEnv = "DC_DEVICE_AFFINITY_UPGRADE"

var errAffinityUpgradeRequiresExistingDeviceState = errors.New("DeviceAffinityUpgradeRequiresExistingDeviceState: " +
	"the pre-upgrade hook requires an existing affinity bootstrap marker. Keep projection.deviceAffinity=off " +
	"when adding device-state to an existing instance so its previous user-management pod can still purge tenants")

// runSubcommand runs the subcommand named by args (the process arguments, program name first), if
// there is one. handled is false for a plain start, which is every serving pod. Any other argument
// is refused: the chart passes none to a serving pod, so one that arrives is a mis-rendered pod, and
// starting it as a server would hide that.
func runSubcommand(args []string, bootstrap func(context.Context) error) (handled bool, code int) {
	if len(args) < 2 {
		return false, 0
	}
	if len(args) != 2 || args[1] != bootstrapSubcommand {
		fmt.Fprintf(os.Stderr, "device-state: unexpected arguments %q; the only subcommand is %q\n",
			args[1:], bootstrapSubcommand)
		return true, 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := bootstrap(ctx); err != nil {
		log.Error().Err(err).Msg("The device-state affinity bootstrap Job failed. It re-applies only what is " +
			"not applied yet and never rewrites a marker, so run the install or upgrade again once the cause is fixed.")
		return true, 1
	}
	log.Info().Msg("The device-state affinity bootstrap Job migrated the schema as its owner, granted the " +
		"runtime login, wrote the marker and proved the legacy login excluded.")
	return true, 0
}

// runBootstrapJob is the bootstrap Job in production: the mounted documents at the chart's paths,
// the process environment.
func runBootstrapJob(ctx context.Context) error {
	plan, err := planBootstrap(os.Getenv, core.InstanceConfigPath, core.MicroserviceConfigDir)
	if err != nil {
		return err
	}
	return plan.run(ctx)
}

// bootstrapPlan is everything the Job resolved before it opens a connection.
type bootstrapPlan struct {
	instance string
	// legacy is the instance login the document carries: the role the job proves excluded.
	legacy string
	// owner is the schema owner's login (affinity.OwnerRoleName), and store the relational store
	// signed in as it.
	owner   string
	store   mscfg.DatastoreConfiguration
	rdbCfg  mscfg.MicroserviceDatastoreConfiguration
	upgrade bool
	broker  mscfg.InstanceConfiguration
}

// planBootstrap reads the Job's environment and documents and refuses, before any connection:
//   - a Job deployed as another area, or for an invalid instance id;
//   - a configuration that does not say projection.deviceAffinity=on: the chart renders the Job
//     only then, so any other value is a mis-rendered Job, and bootstrapping an instance whose pods
//     will start `off` would bar them from their own projection;
//   - a login that is not the owner's (DC_RDB_USER must be <instance>_device-state-owner): the
//     runtime login and the instance login are both refused by name, by affinity.Bootstrap too.
//
// The Job uses the broker administrator's login to provision the projection
// feeds before writing the marker.
func planBootstrap(getenv func(string) string, instancePath, msDir string) (*bootstrapPlan, error) {
	upgrade := getenv(affinityUpgradeEnv)
	if upgrade != "" && upgrade != "true" && upgrade != "false" {
		return nil, fmt.Errorf("device-state bootstrap: %s must be true or false, got %q", affinityUpgradeEnv, upgrade)
	}
	if area := getenv(core.ENV_MS_FUNCTIONAL_AREA); area != affinity.Schema {
		return nil, fmt.Errorf("device-state bootstrap: deployed as functional area %q; this binary bootstraps "+
			"only %q", area, affinity.Schema)
	}
	instance := getenv(core.ENV_INSTANCE_ID)
	if err := core.ValidateToken(instance); err != nil {
		return nil, fmt.Errorf("device-state bootstrap: invalid instance id (%s): %w", core.ENV_INSTANCE_ID, err)
	}
	raw, err := os.ReadFile(filepath.Join(msDir, affinity.Schema))
	if err != nil {
		return nil, fmt.Errorf("device-state bootstrap: reading the area's configuration: %w", err)
	}
	cfg := &dsconfig.DeviceStateConfiguration{}
	if err := core.LoadConfiguration(raw, cfg); err != nil {
		return nil, fmt.Errorf("device-state bootstrap: the area's configuration is invalid: %w", err)
	}
	if cfg.Projection.DeviceAffinity != dsconfig.DeviceAffinityOn {
		return nil, fmt.Errorf("device-state bootstrap: projection.deviceAffinity is %q; the bootstrap runs only "+
			"for an instance whose device-state pods start with it on, since it bars the instance login, which "+
			"`off` pods sign in as, from the projection", cfg.Projection.DeviceAffinity)
	}
	doc, err := os.ReadFile(instancePath)
	if err != nil {
		return nil, fmt.Errorf("device-state bootstrap: reading the instance document: %w", err)
	}
	icfg := &mscfg.InstanceConfiguration{}
	if err := core.LoadConfiguration(doc, icfg); err != nil {
		return nil, fmt.Errorf("device-state bootstrap: instance configuration invalid: %w", err)
	}
	rdbDoc := icfg.Persistence.Rdb
	legacy := docLogin(rdbDoc)
	if legacy == "" {
		return nil, errors.New("device-state bootstrap: the instance document names no relational store login or contains ambiguous username keys, " +
			"so the legacy role whose exclusion the bootstrap proves is unknown")
	}
	store, owner, err := ownerLogin(instance, rdbDoc, getenv)
	if err != nil {
		return nil, err
	}
	if err := icfg.Infrastructure.Nats.Auth.ApplyAdminLogin(getenv); err != nil {
		return nil, fmt.Errorf("device-state bootstrap: %w", err)
	}
	return &bootstrapPlan{instance: instance, legacy: legacy, owner: owner, store: store,
		rdbCfg: cfg.RdbConfiguration, upgrade: upgrade == "true", broker: *icfg}, nil
}

// docLogin accepts the case-insensitive spelling used by the legacy decoder.
// Refuse multiple spellings so exclusion cannot inspect a different login.
func docLogin(doc mscfg.DatastoreConfiguration) string {
	var login string
	found := false
	for k, v := range doc.Configuration {
		if strings.EqualFold(k, "username") {
			if found {
				return ""
			}
			found = true
			login, _ = v.(string)
		}
	}
	return login
}

// ownerLogin is the document's relational store signed in as the schema owner, from DC_RDB_USER /
// DC_RDB_PASSWORD (the owner's Secret, which only this Job mounts). It refuses a missing half and
// any login but <instance>_device-state-owner, and replaces every spelling of the instance's
// credential, on a copy of the map: no spelling of it survives beside the owner's.
func ownerLogin(instance string, doc mscfg.DatastoreConfiguration, getenv func(string) string) (mscfg.DatastoreConfiguration, string, error) {
	want := affinity.OwnerRoleName(instance)
	user, password := getenv(mscfg.EnvRdbUser), getenv(mscfg.EnvRdbPassword)
	if user == "" || password == "" {
		return mscfg.DatastoreConfiguration{}, "", fmt.Errorf("device-state bootstrap: the Job signs in as the "+
			"schema owner %s, and %s or %s is empty. They are projected from the owner's Secret "+
			"(dci-%s-rdb-device-state-owner)", want, mscfg.EnvRdbUser, mscfg.EnvRdbPassword, instance)
	}
	if user != want {
		return mscfg.DatastoreConfiguration{}, "", fmt.Errorf("device-state bootstrap: the Job was given the "+
			"database login %q, and it signs in only as the schema owner %s: the Secret mounted here is not "+
			"the owner's", user, want)
	}
	if doc.Configuration == nil {
		return mscfg.DatastoreConfiguration{}, "", errors.New("device-state bootstrap: the instance document " +
			"names no relational store (persistence.rdb.configuration is empty)")
	}
	out := mscfg.DatastoreConfiguration{Type: doc.Type, Configuration: maps.Clone(doc.Configuration)}
	for k := range out.Configuration {
		if strings.EqualFold(k, "username") || strings.EqualFold(k, "password") {
			delete(out.Configuration, k)
		}
	}
	out.Configuration["username"] = user
	out.Configuration["password"] = password
	return out, user, nil
}

func (p *bootstrapPlan) provisionFeeds(ctx context.Context) (affinity.Marker, error) {
	ms := &core.Microservice{InstanceId: p.instance, InstanceConfiguration: p.broker}
	admin := messaging.NewBrokerAdmin(ms)
	if err := admin.ExecuteInitialize(ctx); err != nil {
		return affinity.Marker{}, err
	}
	defer admin.Close()
	js, err := admin.Conn().JetStream()
	if err != nil {
		return affinity.Marker{}, err
	}
	topology := affinity.NewRelayTopology(p.instance, p.broker.Infrastructure.Nats.ShardGroups)
	marker, err := topology.FreshMarker(ctx, p.instance, js)
	if err != nil {
		return affinity.Marker{}, err
	}
	if err := admin.ProvisionProjectionFeeds(ctx, topology.Sources, topology.Buckets); err != nil {
		return affinity.Marker{}, err
	}
	return marker, nil
}

// manager is device-state's relational manager signed in as the schema owner, in owner mode, with
// the runtime login's grants to apply. Built as core/service builds one, with no lifecycle.
func (p *bootstrapPlan) manager() *rdb.RdbManager {
	return &rdb.RdbManager{
		Microservice:       &core.Microservice{InstanceId: p.instance, FunctionalArea: affinity.Schema},
		Migrations:         model.Migrations,
		InstanceConfig:     p.store,
		MicroserviceConfig: p.rdbCfg,
		Mode:               rdb.ModeOwner,
		RuntimeGrants:      affinity.RuntimeGrants,
	}
}

// run is affinity.Bootstrap over the plan: the chain and grants as the owner, then the marker and
// the exclusion proof on a second owner connection.
func (p *bootstrapPlan) run(ctx context.Context) error {
	if p.upgrade {
		if err := p.checkUpgrade(ctx); err != nil {
			return err
		}
	}
	marker, err := p.provisionFeeds(ctx)
	if err != nil {
		return err
	}
	migrate := func(ctx context.Context) error { return p.manager().RunMigrate(ctx) }
	open := func(ctx context.Context) (*gorm.DB, func(), error) {
		m := p.manager()
		if err := m.ExecuteInitialize(ctx); err != nil {
			return nil, nil, err
		}
		return m.Database, func() {
			if sqldb, err := m.Database.DB(); err == nil {
				_ = sqldb.Close()
			}
		}, nil
	}
	return affinity.Bootstrap(ctx, migrate, open, marker, p.owner, p.legacy)
}

// The pre-upgrade hook runs while previous-release pods can still be purging.
// Use a connection that issues no DDL to prove the schema was already bootstrapped.
func (p *bootstrapPlan) checkUpgrade(ctx context.Context) error {
	m := p.manager()
	guest := rdb.NewGuest(m.Microservice, "device-state-bootstrap", m.InstanceConfig, m.MicroserviceConfig)
	if err := guest.Initialize(ctx); err != nil {
		return err
	}
	if err := guest.Connect(ctx); err != nil {
		return err
	}
	defer guest.Close()
	return requirePriorAffinityMarker(guest.DB(ctx), p.instance)
}

func requirePriorAffinityMarker(db *gorm.DB, instance string) error {
	var provisioned bool
	err := db.Raw(`SELECT count(*) = 1 FROM "device-state".projection_affinity_bootstrap WHERE instance_id = ?`,
		instance).Scan(&provisioned).Error
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && rdb.IsUndefinedTable(pgErr) {
			return errAffinityUpgradeRequiresExistingDeviceState
		}
		return fmt.Errorf("device-state bootstrap: checking for a prior affinity marker: %w", err)
	}
	if !provisioned {
		return errAffinityUpgradeRequiresExistingDeviceState
	}
	return nil
}
