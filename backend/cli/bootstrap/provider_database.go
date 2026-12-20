// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/devicechain-io/dc-fleet/provider"
	fleetschema "github.com/devicechain-io/dc-fleet/schema"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/providerdb"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type providerDatabase struct {
	Host, Database string
	Port           uint16
}

type providerConnection struct {
	providerDatabase
	area, owner, runtime, marker string
	ownerPass, runtimePass       string
	db, app                      *gorm.DB
}

var errProviderDB = errors.New("provider database preflight failed: check TLS, role isolation, database markers and grants")

func (d providerDatabase) valid() bool {
	return core.ValidateToken(d.Database) == nil && len(d.Database) <= 43 && fleetNamespaceRE.MatchString(d.Database) && d.Port != 0 && d.Host != "" && !strings.ContainsAny(d.Host, " ,:/\\@?#%\r\n\t")
}

func (d *providerConnection) dsn(runtime bool) string {
	login, password := d.owner, d.ownerPass
	if runtime {
		login, password = d.runtime, d.runtimePass
	}
	v := url.Values{"sslmode": {"verify-full"}, "search_path": {d.area}, "connect_timeout": {"5"}}
	return (&url.URL{Scheme: "postgres", Host: net.JoinHostPort(d.Host, strconv.Itoa(int(d.Port))), Path: "/" + d.Database, User: url.UserPassword(login, password), RawQuery: v.Encode()}).String()
}

func (d *providerConnection) open(ctx context.Context, runtime bool) (*gorm.DB, error) {
	cfg, err := pgx.ParseConfig(d.dsn(runtime))
	if err != nil || cfg.TLSConfig == nil || cfg.TLSConfig.InsecureSkipVerify || len(cfg.Fallbacks) != 0 {
		return nil, errProviderDB
	}
	cfg.DefaultQueryExecMode = pgx.QueryExecModeExec
	pool := stdlib.OpenDB(*cfg)
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		pool.Close()
		return nil, errProviderDB
	}
	return db.WithContext(ctx), nil
}

func (d *providerConnection) close() {
	for _, db := range []*gorm.DB{d.db, d.app} {
		if db != nil {
			if pool, err := db.DB(); err == nil {
				pool.Close()
			}
		}
	}
}
func (d *providerConnection) connect(ctx context.Context) error {
	var err error
	if d.db, err = d.open(ctx, false); err != nil {
		return err
	}
	if d.app, err = d.open(ctx, true); err != nil {
		return err
	}
	return nil
}

// The DBA designates both empty targets in advance. Neither an unmarked
// database nor a matching name in another cluster is evidence of ownership.
func (d *providerConnection) preflight(initial, resume bool) error {
	for _, pair := range []struct {
		db    *gorm.DB
		name  string
		owner bool
	}{{d.db, d.owner, true}, {d.app, d.runtime, false}} {
		var marker string
		var ok bool
		err := pair.db.Raw(`SELECT COALESCE(shobj_description(d.oid,'pg_database'),''),
current_database() = ? AND current_user = ? AND current_user = session_user
AND (d.datdba = r.oid) = ? AND NOT (r.rolsuper OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication OR r.rolbypassrls)
AND NOT EXISTS(SELECT 1 FROM pg_roles other WHERE other.oid<>r.oid AND other.rolname<>'pg_database_owner' AND pg_has_role(r.oid,other.oid,'MEMBER'))
AND (d.datdba=r.oid OR NOT has_database_privilege(d.oid,'CREATE,TEMP'))
FROM pg_database d JOIN pg_roles r ON r.rolname=current_user WHERE d.datname=current_database()`, d.Database, pair.name, pair.owner).Row().Scan(&marker, &ok)
		if err != nil || !ok || !d.accepts(marker, initial, resume) {
			return errProviderDB
		}
		if marker == "pending:"+d.marker {
			var empty bool
			if pair.db.Raw(`SELECT NOT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname NOT LIKE 'pg_%' AND nspname NOT IN ('public','information_schema'))
AND NOT EXISTS (SELECT 1 FROM pg_class WHERE relnamespace='public'::regnamespace)
AND NOT EXISTS (SELECT 1 FROM pg_proc WHERE pronamespace='public'::regnamespace)`).Row().Scan(&empty) != nil || !empty {
				return errProviderDB
			}
		}
	}
	return nil
}

func (d *providerConnection) accepts(marker string, initial, resume bool) bool {
	return initial && marker == "pending:"+d.marker || (!initial || resume) && marker == d.marker
}

func (d *providerConnection) migrate(ctx context.Context, issuer string, s providerSecrets) error {
	beforeWrite := s.beforeWrite
	// The comment cannot take a bind parameter. Quote the public marker
	// independently of the identifier, and read it back before RunMigrate.
	if err := d.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("COMMENT ON DATABASE " + rdb.QuoteIdentifier(d.Database) + " IS '" + strings.ReplaceAll(d.marker, "'", "''") + "'").Error; err != nil {
			return err
		}
		return beforeWrite(ctx)
	}); err != nil {
		return errProviderDB
	}
	if err := d.preflight(false, false); err != nil {
		return err
	}
	if err := beforeWrite(ctx); err != nil {
		return err
	}
	manager := d.migrationManager(s)
	if d.area == providerdb.Area {
		if err := providerdb.CheckMigrationTarget(ctx, manager.Microservice, issuer); err != nil {
			return err
		}
	}
	return manager.RunMigrate(ctx)
}

func (d *providerConnection) migrationManager(s providerSecrets) *rdb.RdbManager {
	ms := &core.Microservice{InstanceId: d.Database, FunctionalArea: d.area}
	cfg := config.DatastoreConfiguration{Type: "postgres", Configuration: map[string]any{"hostname": d.Host, "port": d.Port, "username": d.owner, "password": d.ownerPass, "sslMode": "verify-full"}}
	ms.InstanceConfiguration.Persistence.Rdb = cfg
	ms.InstanceConfiguration.ApplyDefaults()
	var manager *rdb.RdbManager
	if d.area == providerdb.Area {
		manager = providerdb.MigrationManager(ms)
	} else {
		manager = rdb.NewRdbManager(ms, core.NewNoOpLifecycleCallbacks(), fleetschema.Migrations, cfg, config.MicroserviceDatastoreConfiguration{})
		manager.RuntimeGrants = provider.RuntimeGrants()
	}
	manager.BeforeMigrationCommit = s.beforeWrite
	return manager
}

func (d *providerConnection) verify(ctx context.Context) error {
	grants := provider.RuntimeGrants()
	if d.area == providerdb.Area {
		grants = providerdb.Grants()
	}
	report, err := rdb.VerifyRuntimePrivileges(ctx, d.app, d.area, grants)
	if err != nil || !report.StampMatched || len(report.Extras) != 0 {
		return errProviderDB
	}
	return nil
}
