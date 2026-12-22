// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intentseam

import (
	"database/sql"
	"time"

	"github.com/devicechain-io/dc-microservice/intent"
	"gorm.io/gorm"
)

// ExecutionRow extends the SHADOW projection without changing its digest format.
// The model interprets the origin through AttributeGeneration.Origin only.
type ExecutionRow struct {
	intent.Row                `gorm:"embedded"`
	Broken                    bool
	ProfileVersionID          int64
	Generation                int64
	UpdatedAt                 time.Time
	OriginClass, OriginWriter sql.NullString
	OriginGeneration          sql.NullInt64
	Revision                  int64
}

// ExecutionRows runs inside the caller's OpExecution snapshot. A generation can
// outlive an unset, and a revision can advance without changing this key.
func ExecutionRows(tx *gorm.DB, spec intent.Spec) ([]ExecutionRow, Rejection, error) {
	tenant, err := tenantOf(tx.Statement.Context, tx)
	if err != nil {
		return nil, Rejection{}, err
	}
	frozen, rej, err := resolveTarget(tx, tenant, Target{spec.Target.GroupToken, int32(spec.Target.GroupVersion)})
	if err != nil || rej.Rejected {
		return nil, rej, err
	}
	key := spec.Point.ConfigKey
	q, args := observationSQL(tenant, key, frozen, 0, int(spec.Ceiling.MaxDevices)+1, false, false)
	q += `SELECT r.id AS device_id, r.token, r.declared_value_type, r.broken, r.present, r.value_type, r.value_digest,
c.pv_id AS profile_version_id, g.generation, g.updated_at, g.origin_generation, g.origin_class, g.origin_writer,
(SELECT max(rev.revision) FROM device_configuration_revisions rev WHERE rev.tenant_id = ? AND rev.device_id = r.id) AS revision
FROM r
LEFT JOIN c ON c.id = r.id
LEFT JOIN entity_attribute_generations g ON g.tenant_id = ? AND g.device_id = r.id AND g.scope = ? AND g.attr_key = ?
ORDER BY r.id`
	var rows []ExecutionRow
	if err := tx.Raw(q, append(args, tenant, tenant, sharedScope, key)...).Scan(&rows).Error; err != nil {
		return nil, Rejection{}, err
	}
	if int64(len(rows)) > spec.Ceiling.MaxDevices {
		return nil, reject(CodeTargetTooLarge, "target exceeds the reviewed ceiling"), nil
	}
	for _, row := range rows {
		if err := tx.Statement.Context.Err(); err != nil {
			return nil, Rejection{}, err
		}
		if row.Broken {
			return nil, reject(CodeProfileVersionMissing, "device %d has a missing profile version", row.DeviceID), nil
		}
	}
	return rows, Rejection{}, nil
}
