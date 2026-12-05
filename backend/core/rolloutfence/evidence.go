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
type Process struct {
	Area        string
	PodUID      string
	Incarnation string
	ImageDigest string
	State       ProcessState
}

// Observe lists processes across all ReplicaSets and any other workloads
// holding the named areas' credentials. It includes Pending and terminating
// Pods and retains departed processes until their sessions and work are
// accounted for. Every named area is required to have observable processes.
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
)

type Blocker struct {
	Area        string
	PodUID      string
	Incarnation string
	Reason      Reason
}

type Status struct {
	Floors   map[string]int64
	Blockers []Blocker
}

// Status reports persisted floors and current blockers for the named areas.
func (l *Ledger) Status(ctx context.Context, required map[string]int64, observe Observe) (Status, error) {
	required = maps.Clone(required)
	if !validRequirements(required) || observe == nil {
		return Status{}, errors.New("rollout fence: named areas, positive levels and inventory required")
	}
	areas := slices.Sorted(maps.Keys(required))
	db := l.db.WithContext(ctx)
	floors, err := l.floors(db, areas)
	if err != nil {
		return Status{}, err
	}
	blockers, err := l.blockers(ctx, db, required, areas, observe)
	if err != nil {
		return Status{}, err
	}
	return Status{Floors: floors, Blockers: blockers}, nil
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
		if reason := assess(p, ad, exists, cutoff, now, level); reason != "" {
			blockers = append(blockers, Blocker{p.Area, p.PodUID, p.Incarnation, reason})
		}
	}
	for key, ad := range ads {
		if !seen[key] && ad.LastSeen > cutoff {
			blockers = append(blockers, Blocker{key.area, key.podUID, key.incarnation, UnexpiredDeparture})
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

func assess(p Process, ad advertisementRow, exists bool, cutoff, now, required int64) Reason {
	switch {
	case p.State == Drained && exists && ad.LastSeen > cutoff:
		return UnexpiredDeparture
	case p.State == Drained:
		return ""
	case p.State != Running:
		return ProcessNotRunning
	case !exists:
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
