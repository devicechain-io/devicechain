// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package auditstream

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/schema"
	"gorm.io/gorm"
)

const preview = "DC_AUDIT_STREAM_PREVIEW"

// OpenWorker opens a lazy pool only on a prepared instance. The owner closes
// it after joining the periodic task. Slot reads bind to this pool as well.
func (m Manager) OpenWorker() (*Worker, *sql.DB, error) {
	if os.Getenv(preview) != "true" {
		return nil, nil, nil
	}
	db, pool, err := rdb.OpenAuxiliaryPostgres(m.DB, 2)
	if err != nil {
		return nil, nil, err
	}
	return &Worker{Manager: Manager{DB: db, Store: m.Store}}, pool, nil
}

// Prepare is called only by instance startup, after the ordinary migrations.
// The provider has a separate entry point. Capture requires an explicit Start.
func Prepare(ctx context.Context, manager *rdb.RdbManager) error {
	switch os.Getenv(preview) {
	case "", "false":
		return nil
	case "true":
		ctx, cancel := context.WithTimeout(core.WithSystemContext(ctx), 15*time.Second)
		defer cancel()
		return manager.SingletonPassSession(ctx, "user-management.audit-stream.prepare", func(db *gorm.DB) error {
			return schema.PrepareAuditDelivery(db)
		})
	default:
		return errors.New("DC_AUDIT_STREAM_PREVIEW must be true or false")
	}
}
