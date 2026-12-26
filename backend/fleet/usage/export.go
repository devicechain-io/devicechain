// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"context"
	"slices"
	"strconv"
	"time"

	"gorm.io/gorm"
)

// exportTimeout fits inside the provider's 30 second response deadline.
const exportTimeout = 25 * time.Second

var (
	exportKey    = []string{"clusterId", "instanceName", "tenant", "tenantEpoch"}
	exportMonth  = []string{"eventsIngested", "eventsMissingDays", "registeredDeviceDays", "registeredDevicesMissingDays", "commandsAccepted", "commandsMissingDays", "closedDays", "collectedAt"}
	exportDaily  = []string{"state", "eventsIngested", "registeredDevices", "commandsAccepted", "collectedAt"}
	exportStates = map[bool]string{true: "absent", false: "missing"}
)

func cell(n *int64) string {
	if n == nil {
		return ""
	}
	return strconv.FormatInt(*n, 10)
}

// Export writes a project's month from one snapshot, header first: a line per tenant, or per
// tenant and closed day if daily. An unknown figure is an empty cell. An instance without any
// tenant keeps its lines, with an empty tenant, so its missing days stay visible.
func (s *Store) Export(ctx context.Context, project, month string, daily bool, write func([]string) error) error {
	return s.read(ctx, month, exportTimeout, func(tx *gorm.DB, days []string, _ time.Time) error {
		reports, err := reported(tx, project, month)
		if err != nil {
			return err
		}
		var sources []Source
		if err := tx.Where("project_id = ?", project).Order("cluster_id, instance_name").Find(&sources).Error; err != nil {
			return err
		}
		header := slices.Concat([]string{"month"}, exportKey, exportMonth)
		if daily {
			header = slices.Concat([]string{"day"}, exportKey, exportDaily)
		}
		if err := write(header); err != nil {
			return err
		}
		for _, source := range sources {
			if err := exportSource(tx, source, month, days, reports[instanceKey{source.ClusterID, source.InstanceName}], daily, write); err != nil {
				return err
			}
		}
		return nil
	})
}

func exportSource(tx *gorm.DB, source Source, month string, days []string, reports map[string]bool, daily bool, write func([]string) error) error {
	collected := ""
	if source.CollectedAt != nil {
		collected = source.CollectedAt.UTC().Format(time.RFC3339)
	}
	emit := func(tenant, epoch string, held map[string]dayRow) error {
		key := []string{source.ClusterID, source.InstanceName, tenant, epoch}
		var totals Totals
		for _, day := range days {
			row, ok := held[day]
			state := exportStates[reports[day]]
			if ok {
				state = "reported"
			}
			if daily {
				line := append([]string{day}, key...)
				if err := write(append(line, state, cell(row.EventsIngested), cell(row.RegisteredDevices), cell(row.CommandsAccepted), collected)); err != nil {
					return err
				}
				continue
			}
			if state == "absent" {
				continue
			}
			totals.EventsIngested.day(row.EventsIngested)
			totals.RegisteredDeviceDays.day(row.RegisteredDevices)
			totals.CommandsAccepted.day(row.CommandsAccepted)
		}
		if daily {
			return nil
		}
		line := append([]string{month}, key...)
		for _, t := range []Total{totals.EventsIngested, totals.RegisteredDeviceDays, totals.CommandsAccepted} {
			line = append(line, cell(t.Total), strconv.Itoa(t.MissingDays))
		}
		return write(append(line, strconv.Itoa(len(days)), collected))
	}

	rows, err := inMonth(tx.Model(&dayRow{}), source.ProjectID, month).
		Where("cluster_id = ? AND instance_name = ?", source.ClusterID, source.InstanceName).
		Order("tenant, epoch, day").Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	var tenant, epoch string
	held := map[string]dayRow{}
	for rows.Next() {
		var row dayRow
		if err := tx.ScanRows(rows, &row); err != nil {
			return err
		}
		if len(held) > 0 && (row.Tenant != tenant || row.Epoch != epoch) {
			if err := emit(tenant, epoch, held); err != nil {
				return err
			}
			clear(held)
		}
		tenant, epoch = row.Tenant, row.Epoch
		held[row.Day] = row
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return emit(tenant, epoch, held)
}
