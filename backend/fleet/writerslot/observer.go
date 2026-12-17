// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package writerslot

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// Observation is what the Observer last saw of a cluster: the outcome of one listing. It is kept
// on its own row so that observation does not contend with the slot lock, and the Observer's
// writes take only the lease (step 1), the observation row (step 3) and the operations (step 7).
type Observation struct {
	// Complete is false on a partial list or a paging error. An incomplete listing never admits a
	// run: "could not list" is not "nothing running".
	Complete      bool
	Error         string
	ClusterStatus string
}

// RecordObservation publishes one listing: the observation row (step 3), stamped with the database
// clock, and the cloud operations that listing found (step 7), in ONE transaction. They are atomic
// because admission reads the observation row FOR SHARE: a complete listing that committed before its
// operations would let a run be admitted in the gap, over an operation nobody had recorded yet. The
// observation row is written first so that a concurrent admission waits for the whole listing.
func (m *Manager) RecordObservation(ctx context.Context, clusterUID string, o Observation, ops ...CloudOperation) error {
	for _, op := range ops {
		if err := validateOperation(op); err != nil {
			return err
		}
	}
	return m.do(ctx, func(tx *gorm.DB) error {
		if err := tx.Exec(`INSERT INTO cluster_observations (cluster_uid, observer_listed_at, observer_list_complete, observer_error, cluster_status, updated_at)
			VALUES (?, clock_timestamp(), ?, NULLIF(?, ''), NULLIF(?, ''), clock_timestamp())
			ON CONFLICT (cluster_uid) DO UPDATE SET observer_listed_at = EXCLUDED.observer_listed_at, observer_list_complete = EXCLUDED.observer_list_complete,
				observer_error = EXCLUDED.observer_error, cluster_status = EXCLUDED.cluster_status, updated_at = EXCLUDED.updated_at`,
			clusterUID, o.Complete, o.Error, o.ClusterStatus).Error; err != nil {
			return fmt.Errorf("writerslot: record observation: %w", err)
		}
		for _, op := range ops {
			if err := recordOperationTx(tx, clusterUID, op); err != nil {
				return err
			}
		}
		return nil
	})
}

// Operation statuses and sources.
const (
	OpPending  = "PENDING"
	OpRunning  = "RUNNING"
	OpDone     = "DONE"
	OpAborting = "ABORTING"
	OpUnknown  = "UNKNOWN"

	SourceRunnerLog    = "RUNNER_LOG"
	SourceObserverList = "OBSERVER_LIST"

	ResolutionReconciled  = "RECONCILED"
	ResolutionQuarantined = "QUARANTINED"
)

// CloudOperation is one cloud operation seen for a cluster.
type CloudOperation struct {
	Name         string
	Type         string
	TargetLink   string
	Status       string
	ErrorCode    string
	ErrorMessage string // confidential: never logged by this package
	StartTime    *time.Time
	EndTime      *time.Time
	Source       string
	RunUID       string // empty when the Observer found it unattributed
}

// RecordOperation upserts an operation by (cluster, operation name). A DONE operation carrying an
// error is NOT settled: it stays in the admission count until a resolution is recorded.
func (m *Manager) RecordOperation(ctx context.Context, clusterUID string, op CloudOperation) error {
	if err := validateOperation(op); err != nil {
		return err
	}
	return m.do(ctx, func(tx *gorm.DB) error { return recordOperationTx(tx, clusterUID, op) })
}

func validateOperation(op CloudOperation) error {
	if op.Name == "" {
		return errors.New("writerslot: an operation name is required")
	}
	if !in(op.Status, OpPending, OpRunning, OpDone, OpAborting, OpUnknown) {
		return unknown("cloud operation status", op.Status)
	}
	if !in(op.Source, SourceRunnerLog, SourceObserverList) {
		return unknown("cloud operation source", op.Source)
	}
	return nil
}

func recordOperationTx(tx *gorm.DB, clusterUID string, op CloudOperation) error {
	{
		var runID *uint
		if op.RunUID != "" {
			var ids []uint
			if err := tx.Raw(`SELECT id FROM runs WHERE run_uid = ? AND cluster_uid = ?`, op.RunUID, clusterUID).Scan(&ids).Error; err != nil {
				return fmt.Errorf("writerslot: find run: %w", err)
			}
			if len(ids) == 0 {
				return fmt.Errorf("writerslot: run %s is not a run of cluster %s", op.RunUID, clusterUID)
			}
			runID = &ids[0]
		}
		// An observer listing may omit the runner's error. Only ResolveOperation
		// can settle a failed operation, even when the listing says DONE.
		//
		// status and source are one fact, the latest report, and move together. What the
		// Observer itself saw is kept beside them, so a runner's report can neither
		// borrow the Observer's authority nor erase it. The shared type, target and run
		// keep the first report. A report that contradicts it changes nothing but marks the
		// operation, which then settles no launch. It is not refused: that would discard
		// the rest of the Observer's listing.
		var seen CloudOperation
		var seenRun *uint
		if op.Source == SourceObserverList {
			seen, seenRun = op, runID
		}
		return tx.Exec(`INSERT INTO cloud_operations (cluster_uid, run_id, operation_name, operation_type, target_link, status, error_code, error_message,
				cloud_start_time, cloud_end_time, source, observer_status, observer_type, observer_target, observer_run_id, first_seen_at, last_seen_at)
			VALUES (?, ?, ?, NULLIF(?, ''), NULLIF(?, ''), ?, NULLIF(?, ''), NULLIF(?, ''), ?, ?, ?, NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''), ?, clock_timestamp(), clock_timestamp())
			ON CONFLICT (cluster_uid, operation_name) DO UPDATE SET
				run_id = COALESCE(cloud_operations.run_id, EXCLUDED.run_id), status = EXCLUDED.status, source = EXCLUDED.source,
				operation_type = COALESCE(cloud_operations.operation_type, EXCLUDED.operation_type),
				target_link = COALESCE(cloud_operations.target_link, EXCLUDED.target_link),
				observer_status = COALESCE(EXCLUDED.observer_status, cloud_operations.observer_status),
				observer_type = COALESCE(cloud_operations.observer_type, EXCLUDED.observer_type),
				observer_target = COALESCE(cloud_operations.observer_target, EXCLUDED.observer_target),
				observer_run_id = COALESCE(cloud_operations.observer_run_id, EXCLUDED.observer_run_id),
				conflicted = cloud_operations.conflicted
					OR COALESCE(cloud_operations.operation_type <> EXCLUDED.operation_type, false)
					OR COALESCE(cloud_operations.target_link <> EXCLUDED.target_link, false)
					OR COALESCE(cloud_operations.run_id <> EXCLUDED.run_id, false),
				error_code = COALESCE(EXCLUDED.error_code, cloud_operations.error_code),
				error_message = COALESCE(EXCLUDED.error_message, cloud_operations.error_message), cloud_start_time = EXCLUDED.cloud_start_time, cloud_end_time = EXCLUDED.cloud_end_time,
				last_seen_at = EXCLUDED.last_seen_at`,
			clusterUID, runID, op.Name, op.Type, op.TargetLink, op.Status, op.ErrorCode, op.ErrorMessage, op.StartTime, op.EndTime, op.Source,
			seen.Status, seen.Type, seen.TargetLink, seenRun).Error
	}
}

// ResolveOperation records the resolution that settles a DONE operation carrying an error.
func (m *Manager) ResolveOperation(ctx context.Context, clusterUID, name, resolution string) error {
	if !in(resolution, ResolutionReconciled, ResolutionQuarantined) {
		return unknown("cloud operation resolution", resolution)
	}
	return m.do(ctx, func(tx *gorm.DB) error {
		res := tx.Exec(`UPDATE cloud_operations SET resolution = ? WHERE cluster_uid = ? AND operation_name = ? AND status = 'DONE'`, resolution, clusterUID, name)
		if res.Error != nil {
			return fmt.Errorf("writerslot: resolve operation: %w", res.Error)
		}
		if res.RowsAffected != 1 {
			return transitionRefused("no DONE operation %q for cluster %s to resolve", name, clusterUID)
		}
		return nil
	})
}
