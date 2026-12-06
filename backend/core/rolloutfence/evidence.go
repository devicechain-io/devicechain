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
	"time"

	"gorm.io/gorm"
)

type ProcessState uint8

const (
	Pending ProcessState = iota
	Running
	Terminating
	// State 3 was used for direct drain assertions in the original preview.
	// Keep it invalid as input to the ledger.
	_
	// Departed means a GET by Pod name found the Pod terminal, gone or replaced.
	Departed
	UnknownController
	ActiveJob
	// ContainerExited means the Pod reports this exact incarnation terminated.
	ContainerExited
)

func (s ProcessState) departed() bool { return s == Departed || s == ContainerExited }

// Process describes the running application container's identity as seen by
// an authoritative observer. Incarnation must change across container restarts.
// A Pending Pod with no application container has an empty incarnation.
type Process struct {
	Area        string
	PodUID      string
	PodName     string
	Incarnation string
	ImageDigest string
	State       ProcessState
}

// Observe inventories credential holders for the named areas and verifies
// departure for exact processes previously recorded in the ledger.
type Observe func(ctx context.Context, instance string, areas []string, recorded []Evidence) ([]Process, error)

type Reason string

const (
	NoObservedProcess    Reason = "NO_OBSERVED_PROCESS"
	ProcessNotRunning    Reason = "PROCESS_NOT_RUNNING"
	MissingAdvertisement Reason = "MISSING_ADVERTISEMENT"
	StaleAdvertisement   Reason = "STALE_ADVERTISEMENT"
	ChangedImage         Reason = "CHANGED_IMAGE"
	ProtocolTooLow       Reason = "PROTOCOL_TOO_LOW"
	UnexpiredDeparture   Reason = "UNEXPIRED_DEPARTURE"
	UnconfirmedDeparture Reason = "UNCONFIRMED_DEPARTURE"
	UnrecognizedOwner    Reason = "UNKNOWN_CONTROLLER"
	JobStillActive       Reason = "ACTIVE_JOB"
)

// Message gives the operator-facing explanation for a machine reason code.
func (r Reason) Message() string {
	switch r {
	case NoObservedProcess:
		return "no observed process"
	case ProcessNotRunning:
		return "process is not running"
	case MissingAdvertisement:
		return "missing advertisement"
	case StaleAdvertisement:
		return "stale advertisement"
	case ChangedImage:
		return "running image differs from advertisement"
	case ProtocolTooLow:
		return "protocol below required level"
	case UnexpiredDeparture:
		return "the last heartbeat or observation is within the departure grace period"
	case UnconfirmedDeparture:
		return "previously observed process has no recorded drain"
	case JobStillActive:
		return "Job Pod has not completed"
	case UnrecognizedOwner:
		return "Pod has an unknown controller"
	default:
		return "unknown rollout fence blocker"
	}
}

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
	Pending  map[string]PendingRaise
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
		status.Blockers, err = l.blockers(ctx, tx, required, areas, observe, false)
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

func (l *Ledger) blockers(ctx context.Context, db *gorm.DB, required map[string]int64, areas []string, observe Observe, record bool) ([]Blocker, error) {
	var rows []advertisementRow
	if err := db.Where("instance = ? AND area IN ?", l.instance, areas).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("rollout fence: read advertisements: %w", err)
	}
	ads := make(map[processKey]advertisementRow, len(rows))
	var evidence []Evidence
	for _, row := range rows {
		ads[processKey{row.Area, row.PodUID, row.Incarnation}] = row
		evidence = append(evidence, Evidence{
			Area: row.Area, PodUID: row.PodUID, PodName: row.PodName, Incarnation: row.Incarnation,
			Drained: row.ImageDigest == drainedDigest,
		})
	}
	processes, err := observe(ctx, l.instance, slices.Clone(areas), evidence)
	if err != nil {
		return nil, fmt.Errorf("rollout fence: observe processes: %w", err)
	}
	now, err := databaseMillis(db)
	if err != nil {
		return nil, fmt.Errorf("rollout fence: read database clock: %w", err)
	}
	cutoff := now - l.lifetime.Milliseconds()
	drainCutoff := now - 2*l.lifetime.Milliseconds()

	var blockers []Blocker
	seen := make(map[processKey]bool, len(processes))
	active := make(map[string]bool, len(areas))
	liveUIDs := make(map[string]bool)
	liveIncarnations := make(map[[2]string]bool)
	for _, p := range processes {
		if !p.State.departed() {
			liveUIDs[p.PodUID] = true
			liveIncarnations[[2]string{p.PodUID, p.Incarnation}] = true
		}
	}
	for _, p := range processes {
		level, named := required[p.Area]
		if !named {
			continue
		}
		if p.State != Pending && p.State != Running && p.State != Terminating && !p.State.departed() && p.State != UnknownController && p.State != ActiveJob {
			return nil, errors.New("rollout fence: inventory contains an invalid process state")
		}
		key := processKey{p.Area, p.PodUID, p.Incarnation}
		seen[key] = true
		if !p.State.departed() {
			active[p.Area] = true
		}
		ad, exists := ads[key]
		var reason Reason
		if p.State.departed() {
			conflict := liveIncarnations[[2]string{p.PodUID, p.Incarnation}] || liveIncarnations[[2]string{p.PodUID, ""}] ||
				(p.State == Departed && liveUIDs[p.PodUID])
			switch {
			case !exists || p.PodName == "" || p.PodName != ad.PodName || conflict:
				reason = UnconfirmedDeparture
			case ad.ImageDigest == drainedDigest:
			case ad.LastSeen >= drainCutoff:
				reason = UnexpiredDeparture
			case record:
				if err := ad.query(db).Update("image_digest", drainedDigest).Error; err != nil {
					return nil, fmt.Errorf("rollout fence: record drain: %w", err)
				}
			}
		} else {
			if record && p.Incarnation != "" && p.State != ActiveJob {
				if err := l.recordProcess(db, p, ad, exists, now); err != nil {
					return nil, fmt.Errorf("rollout fence: record process evidence: %w", err)
				}
			}
			reason = assess(p, ad, cutoff, now, level)
		}
		if reason != "" {
			blockers = append(blockers, Blocker{p.Area, p.PodUID, p.Incarnation, reason})
		}
	}
	for key, ad := range ads {
		if seen[key] || ad.ImageDigest == drainedDigest {
			continue
		}
		reason := UnconfirmedDeparture
		if ad.ImageDigest != inventoryOnlyDigest && ad.recent(cutoff) {
			reason = UnexpiredDeparture
		}
		blockers = append(blockers, Blocker{key.area, key.podUID, key.incarnation, reason})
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

func (l *Ledger) recordProcess(db *gorm.DB, p Process, row advertisementRow, exists bool, now int64) error {
	if !exists {
		return db.Create(&advertisementRow{
			Instance: l.instance, Area: p.Area, PodUID: p.PodUID, PodName: p.PodName,
			Incarnation: p.Incarnation, ImageDigest: inventoryOnlyDigest, Level: 1, LastSeen: now,
		}).Error
	}
	if row.ImageDigest == inventoryOnlyDigest {
		return row.query(db).Updates(map[string]any{"last_seen": now, "pod_name": p.PodName}).Error
	}
	if row.PodName == "" && p.PodName != "" {
		return row.query(db).Update("pod_name", p.PodName).Error
	}
	return nil
}

func (row advertisementRow) recent(cutoff int64) bool {
	return row.LastSeen > cutoff
}

func assess(p Process, ad advertisementRow, cutoff, now, required int64) Reason {
	switch {
	case p.State == ActiveJob:
		return JobStillActive
	case p.State == UnknownController:
		return UnrecognizedOwner
	case p.State != Running:
		return ProcessNotRunning
	case p.PodUID == "" || p.Incarnation == "" || ad.ImageDigest == inventoryOnlyDigest || ad.ImageDigest == drainedDigest:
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

// AssessEvidence applies the rule a raise applies to one observed process, for a caller that read
// the evidence through Inspect and judges it outside the ledger (dcctl's replay preflight). recorded
// is the ledger's evidence for the process's exact area, Pod UID and incarnation, or nil when there
// is none. asOfMillis is the database clock the evidence was read at, and lifetime the heartbeat
// lifetime every registrar of the instance uses.
func AssessEvidence(p Process, recorded *Evidence, asOfMillis int64, lifetime time.Duration, required int64) Reason {
	var ad advertisementRow
	if recorded != nil && recorded.Area == p.Area && recorded.PodUID == p.PodUID && recorded.Incarnation == p.Incarnation {
		ad = advertisementRow{
			Area: recorded.Area, PodUID: recorded.PodUID, PodName: recorded.PodName, Incarnation: recorded.Incarnation,
			ImageDigest: recorded.ImageDigest, Level: recorded.Level, LastSeen: recorded.LastSeenMillis,
		}
		if recorded.Drained {
			ad.ImageDigest = drainedDigest
		}
	}
	return assess(p, ad, asOfMillis-lifetime.Milliseconds(), asOfMillis, required)
}
