// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// EvidencePlacement identifies the routing table and database of a capture.
type EvidencePlacement struct {
	Group      int
	Generation uint64
	Known      bool
}

// EvidencePlacementOf uses the same resolver as DB without taking a connection.
func (rdb *RdbManager) EvidencePlacementOf(ctx context.Context) EvidencePlacement {
	shards := rdb.shards.Load()
	if shards == nil {
		return EvidencePlacement{Known: true}
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return EvidencePlacement{Group: -1, Known: true}
	}
	var p EvidencePlacement
	var err error
	if resolver, ok := shards.resolver.(interface {
		ShardPlacement(string) (int, uint64, error)
	}); ok {
		p.Group, p.Generation, err = resolver.ShardPlacement(tenant)
	} else {
		p.Group, err = shards.resolver.ShardGroup(tenant)
	}
	if err != nil || (p.Group != 0 && shards.groups[p.Group] == nil) {
		return EvidencePlacement{Group: -1, Known: true}
	}
	p.Known = true
	return p
}

// EvidenceStores returns the databases available to the effect path. Callers
// opening auxiliary pools must keep tenant queries on their resolved group.
func (rdb *RdbManager) EvidenceStores() map[int]*gorm.DB {
	stores := map[int]*gorm.DB{0: rdb.Database}
	if shards := rdb.shards.Load(); shards != nil {
		for group, db := range shards.groups {
			stores[group] = db
		}
	}
	return stores
}

// OpenAuxiliaryPostgres opens a lazy, separately capped pool against the same
// PostgreSQL database and role. Auxiliary workers own its lifecycle.
func OpenAuxiliaryPostgres(base *gorm.DB, connections int) (*gorm.DB, *sql.DB, error) {
	dialect, ok := base.Dialector.(*postgres.Dialector)
	if !ok || dialect.DSN == "" || connections < 1 {
		return nil, nil, errors.New("auxiliary pool requires a PostgreSQL DSN and a positive connection limit")
	}
	aux, err := newPostgresDialector(postgres.Config{
		DSN:          dialect.DSN,
		OptionOpenDB: []stdlib.OptionOpenDB{stdlib.OptionBeforeConnect(evidenceSession)},
	})
	if err != nil {
		return nil, nil, err
	}
	pool := aux.(*postgres.Dialector).Conn.(*sql.DB)
	pool.SetMaxOpenConns(connections)
	pool.SetMaxIdleConns(connections)
	pool.SetConnMaxLifetime(time.Hour)
	db, err := gorm.Open(aux, &gorm.Config{DisableAutomaticPing: true,
		Logger: base.Logger, NamingStrategy: base.NamingStrategy})
	if err == nil {
		err = RegisterTenantScoping(db)
	}
	if err != nil {
		_ = pool.Close()
		return nil, nil, err
	}
	return db, pool, nil
}

// Each physical connection inherits its routed store's stamped DSN. pgx hands
// this hook a SHALLOW copy of the pool's config, so RuntimeParams is the map
// every concurrent dial shares: replace it, never write into it.
func evidenceSession(_ context.Context, cfg *pgx.ConnConfig) error {
	name := cfg.RuntimeParams["application_name"]
	if strings.HasPrefix(name, "dc1/") {
		params := maps.Clone(cfg.RuntimeParams)
		params["application_name"] = name[:strings.LastIndexByte(name, '/')+1] + "evidence"
		cfg.RuntimeParams = params
	}
	return nil
}
