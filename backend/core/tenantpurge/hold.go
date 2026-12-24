// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package tenantpurge

import (
	"fmt"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

var issuerWorkTable = Table{"update-management", "control_issuer_work"}

// SweepHold vetoes the sweep and tells the caller to report waiting.
type SweepHold struct {
	Table  Table
	Reason string
}

func (h *SweepHold) Error() string { return h.Table.String() + ": " + h.Reason }

// downloadHold applies the sweep veto to OTA tickets. PlantFence conflicts
// with the issuer capture lock, so these tickets can only disappear.
func downloadHold(tx *gorm.DB, idx map[Table]Entry, tenant string, epoch time.Time) error {
	if _, ok := idx[issuerWorkTable]; !ok || tx.Dialector.Name() != "postgres" {
		return nil
	}
	fence := Table{issuerWorkTable.Schema, rdb.FenceTable}
	stmt := fmt.Sprintf(`SELECT EXISTS (SELECT 1 FROM %s WHERE tenant_id = ? AND work_id LIKE ?)
		AND NOT EXISTS (SELECT 1 FROM %s WHERE token = ? AND epoch = ? AND completed_at IS NULL
			AND planted_at <> ? AND planted_at <= ? - (? * interval '1 second'))`, issuerWorkTable.quoted(), fence.quoted())
	var waiting bool
	if err := tx.Raw(stmt, tenant, cj.DownloadWorkPrefix+"%", tenant, epoch.UTC().Truncate(time.Microsecond),
		time.Time{}, rdb.WallNowExpr(tx, time.Now), int64(cj.IssuerDownloadDrainWindow/time.Second)).Scan(&waiting).Error; err != nil {
		return err
	}
	if waiting {
		return &SweepHold{issuerWorkTable, "waiting for open firmware downloads"}
	}
	return nil
}
