// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rolloutfence

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"gorm.io/gorm"
)

type ProcessState uint8

const (
	Pending ProcessState = iota
	Running
	Terminating
	// Drained means the inventory accounted for the stopped process's sessions
	// and in-flight work. A recent advertisement still has to expire.
	Drained
)

// Process describes the running application container's identity as seen by
// an authoritative observer. Incarnation must change across container restarts.
// A Pending Pod with no application container has an empty incarnation.
type Process struct {
	Area        string
	PodUID      string
	Incarnation string
	ImageDigest string
	State       ProcessState
}

// Observe lists processes across all ReplicaSets and any other workloads
// holding the named areas' credentials. It includes Pending and terminating
// Pods and reports Drained for the exact process once its stop, sessions and
// work are accounted for. Every named area must have observable processes.
type Observe func(ctx context.Context, instance string, areas []string) ([]Process, error)

type Reason string

const (
	NoObservedProcess    Reason = "no observed process"
	ProcessNotRunning    Reason = "process is not running"
	MissingAdvertisement Reason = "missing advertisement"
	StaleAdvertisement   Reason = "stale advertisement"
	ChangedImage         Reason = "running image differs from advertisement"
	ProtocolTooLow       Reason = "protocol below required level"
	UnexpiredDeparture   Reason = "departed or unobserved process still has a recent advertisement"
	UnconfirmedDeparture Reason = "previously observed process has no recorded drain"
)

type Blocker struct {
	Area        string
	PodUID      string
	Incarnation string
	Reason      Reason
}

// BlockedError carries the evidence from the attempted raise.
type BlockedError struct {
	Blockers []Blocker
}

func (e *BlockedError) Error() string { return fmt.Sprintf("%v: %v", ErrBlocked, e.Blockers) }
func (e *BlockedError) Unwrap() error { return ErrBlocked }

type Status struct {
	Floors   map[string]int64
	Blockers []Blocker
}

// Status reports persisted floors and blockers. PostgreSQL uses a read-only snapshot.
func (l *Ledger) Status(ctx context.Context, required map[string]int64, observe Observe) (Status, error) {
	required = maps.Clone(required)
	if !validRequirements(required) || observe == nil {
		return Status{}, errors.New("rollout fence: named areas, positive levels and inventory required")
	}
	areas := slices.Sorted(maps.Keys(required))
	if l.db.Dialector.Name() == "postgres" {
		return l.statusPostgres(ctx, required, areas, observe)
	}
	var status Status
	err := l.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := l.lock(tx); err != nil {
			return fmt.Errorf("rollout fence: lock instance: %w", err)
		}
		var err error
		status.Floors, err = l.floors(tx, areas)
		if err != nil {
			return err
		}
		status.Blockers, err = l.blockers(ctx, tx, required, areas, observe)
		return err
	})
	if err != nil {
		return Status{}, err
	}
	return status, nil
}

type processKey struct {
	area, podUID, incarnation string
}

func (l *Ledger) blockers(ctx context.Context, db *gorm.DB, required map[string]int64, areas []string, observe Observe) ([]Blocker, error) {
	processes, err := observe(ctx, l.instance, slices.Clone(areas))
	if err != nil {
		return nil, fmt.Errorf("rollout fence: observe processes: %w", err)
	}
	now, err := databaseMillis(db)
	if err != nil {
		return nil, fmt.Errorf("rollout fence: read database clock: %w", err)
	}
	cutoff := now - l.lifetime.Milliseconds()
	var rows []advertisementRow
	if err := db.Where("instance = ? AND area IN ?", l.instance, areas).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("rollout fence: read advertisements: %w", err)
	}
	ads := make(map[processKey]advertisementRow, len(rows))
	for _, row := range rows {
		ads[processKey{row.Area, row.PodUID, row.Incarnation}] = row
	}

	var blockers []Blocker
	seen := make(map[processKey]bool, len(processes))
	active := make(map[string]bool, len(areas))
	for _, p := range processes {
		level, named := required[p.Area]
		if !named {
			continue
		}
		key := processKey{p.Area, p.PodUID, p.Incarnation}
		seen[key] = true
		if p.State != Drained {
			active[p.Area] = true
		}
		ad, exists := ads[key]
		// A Pending Pod without an incarnation has no observed container
		// to retain. It still blocks while it is in the inventory.
		if p.Incarnation != "" || p.State != Pending {
			ad, err = l.recordProcess(db, p, ad, exists)
			if err != nil {
				return nil, fmt.Errorf("rollout fence: record process evidence: %w", err)
			}
			ads[key] = ad
		}
		if reason := assess(p, ad, cutoff, now, level); reason != "" {
			blockers = append(blockers, Blocker{p.Area, p.PodUID, p.Incarnation, reason})
		}
	}
	for key, ad := range ads {
		if seen[key] {
			continue
		}
		if ad.recent(cutoff) {
			blockers = append(blockers, Blocker{key.area, key.podUID, key.incarnation, UnexpiredDeparture})
		} else if ad.ImageDigest != drainedDigest {
			blockers = append(blockers, Blocker{key.area, key.podUID, key.incarnation, UnconfirmedDeparture})
		}
	}
	for _, area := range areas {
		if !active[area] {
			blockers = append(blockers, Blocker{Area: area, Reason: NoObservedProcess})
		}
	}
	slices.SortFunc(blockers, func(a, b Blocker) int {
		return cmp.Or(cmp.Compare(a.Area, b.Area), cmp.Compare(a.PodUID, b.PodUID),
			cmp.Compare(a.Incarnation, b.Incarnation), cmp.Compare(a.Reason, b.Reason))
	})
	return blockers, nil
}

func (l *Ledger) recordProcess(db *gorm.DB, p Process, row advertisementRow, exists bool) (advertisementRow, error) {
	if !exists {
		row = advertisementRow{
			Instance: l.instance, Area: p.Area, PodUID: p.PodUID, Incarnation: p.Incarnation,
			ImageDigest: inventoryOnlyDigest, Level: 1, LastSeen: noHeartbeatMillis,
		}
		if p.State == Drained {
			row.ImageDigest = drainedDigest
		}
		return row, db.Create(&row).Error
	}
	if p.State == Drained && row.ImageDigest != drainedDigest {
		row.ImageDigest = drainedDigest
		return row, row.query(db).Update("image_digest", drainedDigest).Error
	}
	return row, nil
}

func (row advertisementRow) recent(cutoff int64) bool {
	return row.LastSeen != noHeartbeatMillis && row.LastSeen > cutoff
}

func assess(p Process, ad advertisementRow, cutoff, now, required int64) Reason {
	switch {
	case p.State == Drained && ad.recent(cutoff):
		return UnexpiredDeparture
	case p.State == Drained:
		return ""
	case p.State != Running:
		return ProcessNotRunning
	case ad.ImageDigest == inventoryOnlyDigest || ad.ImageDigest == drainedDigest:
		return MissingAdvertisement
	case ad.LastSeen <= cutoff || ad.LastSeen > now:
		return StaleAdvertisement
	case ad.ImageDigest != p.ImageDigest:
		return ChangedImage
	case ad.Level < required:
		return ProtocolTooLow
	default:
		return ""
	}
}
