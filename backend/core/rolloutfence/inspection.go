// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rolloutfence

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"

	"gorm.io/gorm"
)

// Evidence is the ledger record for one exact application incarnation. Zero
// level and time mean no registered protocol and no heartbeat, respectively.
type Evidence struct {
	Area           string
	PodUID         string
	PodName        string
	Incarnation    string
	ImageDigest    string
	Level          int64
	LastSeenMillis int64
	Drained        bool
}

type Inspection struct {
	Status
	NextLevels map[string]int64
	Evidence   []Evidence
	// AsOfMillis is the database clock, in Unix milliseconds, sampled inside the inspection's
	// snapshot: the instant the evidence's heartbeat freshness is judged at. A caller that
	// judges Evidence itself (the replay preflight) must use this instant, never its own wall
	// clock, which may be skewed from the database's by any amount.
	AsOfMillis int64
}

// Inspect reports the committed floors, process evidence and blockers for the
// next level in each named area and each area with a committed floor. A floor
// at the maximum level has no next level. All database reads share a snapshot.
func (l *Ledger) Inspect(ctx context.Context, areas []string, observe Observe) (Inspection, error) {
	if l.db.Dialector.Name() != "postgres" || observe == nil || slices.Contains(areas, "") {
		return Inspection{}, errors.New("rollout fence: PostgreSQL, named areas and inventory required")
	}
	var report Inspection
	err := l.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Anchor freshness at the start of the database snapshot.
		asOf, err := databaseMillis(tx)
		if err != nil {
			return fmt.Errorf("rollout fence: read snapshot clock: %w", err)
		}
		report.AsOfMillis = asOf
		report.Floors, report.Pending, err = l.floorState(tx, nil)
		if err != nil {
			return err
		}
		for _, area := range areas {
			if _, exists := report.Floors[area]; !exists {
				report.Floors[area] = 0
			}
		}
		allAreas := slices.Sorted(maps.Keys(report.Floors))
		report.NextLevels = make(map[string]int64, len(allAreas))
		for area, floor := range report.Floors {
			if pending, ok := report.Pending[area]; ok {
				report.NextLevels[area] = pending.Target
			} else if floor < math.MaxInt64 {
				report.NextLevels[area] = floor + 1
			}
		}
		report.Evidence, err = l.readEvidence(tx, allAreas)
		if err != nil {
			return err
		}
		processes, err := observe(ctx, l.instance, allAreas, report.Evidence)
		if err != nil {
			return fmt.Errorf("rollout fence: observe processes: %w", err)
		}
		if len(report.NextLevels) != 0 {
			report.Blockers, err = l.evaluateProcesses(ctx, tx, report.NextLevels, processes, asOf)
			if err != nil {
				return err
			}
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return Inspection{}, err
	}
	return report, nil
}

func (l *Ledger) readEvidence(db *gorm.DB, areas []string) ([]Evidence, error) {
	scope, err := json.Marshal(areas)
	if err != nil {
		return nil, err
	}
	var evidence []Evidence
	if err := db.Raw("SELECT * FROM dc_rollout_fence.read_evidence(?, ?::jsonb)",
		l.instance, string(scope)).Scan(&evidence).Error; err != nil {
		return nil, fmt.Errorf("rollout fence: read process evidence: %w", err)
	}
	return evidence, nil
}
