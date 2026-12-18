// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package handoffqual

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

type Binding struct {
	Tenant, Incarnation        string
	Placement, Epoch, Revision uint64
}

func (b Binding) valid() bool {
	return b.Tenant != "" && b.Incarnation != "" && b.Placement > 0 && b.Epoch > 0 && b.Revision > 0
}

type Gate struct {
	Binding  `gorm:"embedded"`
	Sequence uint64
	State    string
	Intent   string
	Decision string
	Floor    uint64
	Coverage uint64
}

type Intent struct {
	Binding                   `gorm:"embedded"`
	ID, State, Decision       string
	Sequence, Floor, Coverage uint64
}

type Reservation struct {
	Binding                           `gorm:"embedded"`
	ID, Command, Nonce, Writer, State string
	Site                              Site
	Sequence                          uint64
}

type Receipt struct {
	Binding                    `gorm:"embedded"`
	Ref, Producer, Phase, Hash string
	Sequence                   uint64
}

// Command is the durable claim image of a test command, including changes
// made through a resurrected writer that bypasses the reservation table.
type Command struct {
	Tenant, ID, State, Nonce string
	Attempt                  uint64
}

type Snapshot struct {
	Tenant       string
	Gates        []Gate
	Intents      []Intent
	Reservations []Reservation
	CDReceipts   []Receipt
	DMReceipts   []Receipt
	Commands     []Command
}

// Queries are rig-owned SQL projections of the owner tables with aliases
// matching the evidence structs. Bind @tenant in every query, including for
// empty results, and order each projection by its durable key. Separate
// projections allow the observer to land before the DDL on the other lanes.
type Queries struct {
	Gates, Reservations, CDReceipts, Commands string
	Intents, DMReceipts                       string
}

// Stores uses independent read-only credentials to the primary databases.
// Freeze the appropriate transition while sampling: each owner's rows come
// from one snapshot, and the two owners have no shared database clock or
// cross-database transaction.
type Stores struct {
	CD, DM  *gorm.DB
	Queries Queries
}

func (s Stores) Read(ctx context.Context, tenant string) (Snapshot, error) {
	if tenant == "" || s.CD == nil || s.DM == nil || s.CD == s.DM {
		return Snapshot{}, errors.New("owner observer requires a tenant and two independent owner pools")
	}
	out := Snapshot{}
	q := s.Queries
	if err := rdb.ReadSnapshotDB(ctx, s.CD, rdb.SnapshotOptions{}, func(tx *gorm.DB) error {
		if err := readProjection(tx, q.Gates, tenant, &out.Gates); err != nil {
			return err
		}
		if err := readProjection(tx, q.Reservations, tenant, &out.Reservations); err != nil {
			return err
		}
		if err := readProjection(tx, q.CDReceipts, tenant, &out.CDReceipts); err != nil {
			return err
		}
		return readProjection(tx, q.Commands, tenant, &out.Commands)
	}); err != nil {
		return Snapshot{}, fmt.Errorf("read CD decisions: %w", err)
	}
	if err := rdb.ReadSnapshotDB(ctx, s.DM, rdb.SnapshotOptions{}, func(tx *gorm.DB) error {
		if err := readProjection(tx, q.Intents, tenant, &out.Intents); err != nil {
			return err
		}
		return readProjection(tx, q.DMReceipts, tenant, &out.DMReceipts)
	}); err != nil {
		return Snapshot{}, fmt.Errorf("read DM decisions: %w", err)
	}
	out.Tenant = tenant
	if !out.scoped(tenant) {
		return Snapshot{}, errors.New("owner projection returned a different tenant")
	}
	return out, nil
}

func readProjection[T any](tx *gorm.DB, query, tenant string, dest *[]T) error {
	if !strings.Contains(query, "@tenant") {
		return errors.New("missing @tenant predicate in observer projection")
	}
	rows, err := tx.Raw(query, sql.Named("tenant", tenant)).Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return err
	}
	var row T
	stmt := &gorm.Statement{DB: tx}
	if err := stmt.Parse(&row); err != nil {
		return err
	}
	for _, column := range stmt.Schema.DBNames {
		if !slices.Contains(columns, column) {
			return fmt.Errorf("%s projection omitted column %q", stmt.Schema.Name, column)
		}
	}
	for rows.Next() {
		var row T
		if err := tx.ScanRows(rows, &row); err != nil {
			return err
		}
		*dest = append(*dest, row)
	}
	return rows.Err()
}

func (s Snapshot) scoped(tenant string) bool {
	if tenant == "" || s.Tenant != tenant {
		return false
	}
	for _, row := range s.Gates {
		if row.Tenant != tenant {
			return false
		}
	}
	for _, row := range s.Intents {
		if row.Tenant != tenant {
			return false
		}
	}
	for _, row := range s.Reservations {
		if row.Tenant != tenant {
			return false
		}
	}
	for _, rows := range [][]Receipt{s.CDReceipts, s.DMReceipts} {
		for _, row := range rows {
			if row.Tenant != tenant {
				return false
			}
		}
	}
	for _, row := range s.Commands {
		if row.Tenant != tenant {
			return false
		}
	}
	return true
}
