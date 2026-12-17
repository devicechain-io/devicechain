// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package launchjournal records a provider cluster create, before there is an
// instance for opjournal. It grants no authority, admits no writer and has no
// shipped caller. A successful create operation says nothing about enrollment,
// readiness, or whether the writer slot can be released.
package launchjournal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/devicechain-io/dc-fleet/opjournal"
	"github.com/devicechain-io/dc-fleet/writerslot"
)

type State string

const (
	Requested State = "REQUESTED"
	Unknown   State = "UNKNOWN"
	Succeeded State = "SUCCEEDED"
	Failed    State = "FAILED"
)

var (
	// ErrActive means another launch holds the cluster UID or the cloud name: one whose
	// outcome is open, or one that already succeeded.
	ErrActive  = errors.New("launchjournal: another launch holds the target")
	ErrUnknown = errors.New("launchjournal: outcome unknown, reconcile before proceeding")
)

func legal(from, to State) bool {
	switch from {
	case Requested:
		return to == Unknown
	case Unknown:
		return to == Succeeded || to == Failed
	default:
		return false
	}
}

// Request names a preallocated managed GKE identity. Catalog choices are
// references only. No provider configuration or credentials enter the journal.
type Request struct {
	Project      string          `json:"project"`
	RequestID    string          `json:"-"`
	Requester    opjournal.Actor `json:"-"`
	ClusterUID   string          `json:"clusterUID"`
	CloudProject string          `json:"cloudProject"`
	Location     string          `json:"location"`
	CloudName    string          `json:"cloudName"`
	Instance     string          `json:"instance"`
	Shape        string          `json:"shape"`
	Profile      string          `json:"profile"`
	Release      string          `json:"release"`
}

func (r Request) canonical() (json.RawMessage, string, error) {
	a := r.Requester
	for _, value := range []string{r.Project, r.RequestID, r.ClusterUID, r.Instance, r.Shape, r.Profile, r.Release,
		r.CloudProject, r.Location, r.CloudName, a.Issuer, a.Subject, a.Incarnation, a.Sid} {
		if strings.TrimSpace(value) == "" {
			return nil, "", opjournal.ErrInvalid
		}
	}
	body, err := json.Marshal(r)
	if err != nil {
		return nil, "", err
	}
	return opjournal.CanonicalRequest(body)
}

type Launch struct {
	ID, ProjectID, ClusterUID, RequestID string
	Request, RequestDigest               string
	Requester                            opjournal.Actor `gorm:"embedded;embeddedPrefix:requester_"`
	State                                State
	// OperationName is the provider operation this launch is bound to, once the submission
	// answered or reconciliation attributed one. OperationID is set with the outcome.
	OperationName *string
	OperationID   *int64
}

type Store struct{ db *gorm.DB }

func New(db *gorm.DB) *Store { return &Store{db} }

const columns = `id, project_id, cluster_uid, request_id, request, request_digest,
	requester_issuer, requester_subject, requester_incarnation, requester_sid, state, operation_name, operation_id`

// Request lets the unique indexes arbitrate concurrent requests. Read the
// winner in a second statement so it is visible even after a conflict wait.
func (s *Store) Request(ctx context.Context, in Request) (Launch, error) {
	body, digest, err := in.canonical()
	if err != nil {
		return Launch{}, err
	}
	var row Launch
	a := in.Requester
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Raw(`INSERT INTO provider_cluster_launches
			(id, project_id, cluster_uid, cloud, cloud_project, location, cloud_name, request_id, request, request_digest, requester_issuer,
			requester_subject, requester_incarnation, requester_sid, state, last_progress_at)
			SELECT gen_random_uuid(), ?, cluster_uid, cloud, project_id, location, cloud_name, ?, ?, ?, ?, ?, ?, ?, 'REQUESTED', clock_timestamp()
			FROM cloud_identities WHERE cluster_uid = ? AND management_mode = 'managed'
				AND cloud = 'gke' AND state_backend = 'pg' AND lifecycle = 'INTENT' AND tombstoned_at IS NULL
				AND project_id = ? AND location = ? AND cloud_name = ?
			ON CONFLICT DO NOTHING RETURNING `+columns,
			in.Project, in.RequestID, string(body), digest, a.Issuer, a.Subject, a.Incarnation, a.Sid,
			in.ClusterUID, in.CloudProject, in.Location, in.CloudName).Scan(&row)
		if result.Error != nil || result.RowsAffected == 1 {
			return result.Error
		}
		prior := tx.Raw("SELECT "+columns+" FROM provider_cluster_launches WHERE project_id = ? AND request_id = ?",
			in.Project, in.RequestID).Scan(&row)
		if prior.Error != nil {
			return prior.Error
		}
		if prior.RowsAffected == 0 {
			var active bool
			if err := tx.Raw(`SELECT EXISTS (SELECT FROM provider_cluster_launches
				WHERE state IN ('REQUESTED','UNKNOWN','SUCCEEDED') AND (cluster_uid = ?
					OR (cloud = 'gke' AND cloud_project = ? AND location = ? AND cloud_name = ?)))`,
				in.ClusterUID, in.CloudProject, in.Location, in.CloudName).Scan(&active).Error; err != nil {
				return err
			}
			if active {
				return ErrActive
			}
			return opjournal.ErrNotFound
		}
		if row.RequestDigest != digest || row.Requester != a {
			return opjournal.ErrRequestReused
		}
		return nil
	})
	if err != nil {
		return Launch{}, err
	}
	return row, nil
}

func (s *Store) Get(ctx context.Context, project, id string) (Launch, error) {
	var row Launch
	result := s.db.WithContext(ctx).Raw("SELECT "+columns+" FROM provider_cluster_launches WHERE project_id = ? AND id = ?",
		project, id).Scan(&row)
	if result.Error != nil {
		return Launch{}, result.Error
	}
	if result.RowsAffected != 1 {
		return Launch{}, opjournal.ErrNotFound
	}
	return row, nil
}

// Dispatch is dormant. Only the winner of the committed REQUESTED -> UNKNOWN
// transition may submit. A savepoint inside a caller's transaction is not a
// commit. Even a successful submission supplies only an operation name.
func (s *Store) Dispatch(ctx context.Context, project, id string, submit func(context.Context) (string, error)) error {
	if _, nested := s.db.Statement.ConnPool.(gorm.TxCommitter); nested || submit == nil {
		return opjournal.ErrInvalid
	}
	name, err := dispatch(ctx, func() error { return s.begin(ctx, project, id) }, submit)
	if err != nil {
		return err
	}
	// The submission happened, so record what it answered even if the caller has gone.
	bindCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), bindTimeout)
	defer cancel()
	if err := s.bind(bindCtx, project, id, name); err != nil {
		return errors.Join(ErrUnknown, err)
	}
	return s.Reconcile(ctx, project, id)
}

const bindTimeout = 10 * time.Second

func dispatch(ctx context.Context, commit func() error, submit func(context.Context) (string, error)) (string, error) {
	if err := commit(); err != nil {
		return "", err
	}
	name, err := submit(ctx)
	if err != nil {
		return "", errors.Join(ErrUnknown, err)
	}
	if name == "" {
		return "", ErrUnknown
	}
	return name, nil
}

// begin commits REQUESTED -> UNKNOWN, the only permission to submit.
func (s *Store) begin(ctx context.Context, project, id string) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := lock(tx, project, id, Unknown); err != nil {
			return err
		}
		// The identity can change or be tombstoned after the request. Refuse a target
		// that is no longer the one recorded before making the intent durable.
		var matches bool
		if err := tx.Raw(`SELECT EXISTS (SELECT FROM provider_cluster_launches l
			JOIN cloud_identities c ON c.cluster_uid = l.cluster_uid
			WHERE l.project_id = ? AND l.id = ? AND c.lifecycle = 'INTENT' AND c.tombstoned_at IS NULL
			AND c.state_backend = 'pg' AND c.cloud = l.cloud AND c.project_id = l.cloud_project
			AND c.location = l.location AND c.cloud_name = l.cloud_name FOR SHARE OF c)`, project, id).Scan(&matches).Error; err != nil {
			return err
		}
		if !matches {
			return opjournal.ErrStale
		}
		return update(tx, project, id, "state = ?", Unknown)
	})
}

// bind records the operation the submission returned. It never replaces one: a
// reconciliation that ran meanwhile may have attributed an operation already, and if the
// two disagree the outcome stays unknown.
func (s *Store) bind(ctx context.Context, project, id, name string) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var bound *string
		current := tx.Raw("SELECT operation_name FROM provider_cluster_launches WHERE project_id = ? AND id = ? FOR UPDATE",
			project, id).Scan(&bound)
		if current.Error != nil {
			return current.Error
		}
		if bound != nil {
			if *bound != name {
				return fmt.Errorf("%w: submitted as %q, attributed to %q", opjournal.ErrStale, name, *bound)
			}
			return nil
		}
		return update(tx, project, id, "operation_name = ?", name)
	})
}

type observation struct {
	ID                                    int64
	Name, Type                            string
	ObserverStatus, ErrorCode, Resolution string
	HasErrorMessage, Linked               bool
}

// outcome reads only what the Observer saw. A runner's report of DONE settles nothing,
// but an error from either of them is never a success.
func (o observation) outcome() State {
	if o.ObserverStatus != writerslot.OpDone {
		return Unknown
	}
	if o.ErrorCode == "" && !o.HasErrorMessage && o.Resolution == "" {
		return Succeeded
	}
	if o.ErrorCode != "" && o.Resolution == writerslot.ResolutionReconciled {
		return Failed
	}
	return Unknown
}

// attributed returns the one operation that can be this launch's create, or false. Every
// create of the cluster that no other launch has accounted for is a candidate, attributed
// or not: a second one may still be building the cluster after the first has failed.
func attributed(bound *string, candidates []observation) (observation, bool) {
	if len(candidates) != 1 {
		return observation{}, false
	}
	op := candidates[0]
	return op, op.Linked && op.Type == operationCreate && (bound == nil || *bound == op.Name)
}

const operationCreate = "CREATE_CLUSTER"

// Reconcile only reads the writer's durable observations. A CREATE run carries the launch
// UUID as its request_id, distinct from the caller's idempotency key. When the submission's
// answer was lost, it binds the launch to its operation together with the outcome.
func (s *Store) Reconcile(ctx context.Context, project, id string) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, err := lock(tx, project, id, Succeeded)
		if err != nil {
			return err
		}
		// Recording a new operation needs a key share of the identity, so this waits for
		// those in flight. The database guard repeats the whole check.
		if err := tx.Exec("SELECT FROM cloud_identities WHERE cluster_uid = ? FOR UPDATE", row.ClusterUID).Error; err != nil {
			return err
		}
		var candidates []observation
		if err := tx.Raw(`SELECT o.id, o.operation_name AS name, COALESCE(o.operation_type, '') AS type,
			COALESCE(o.observer_status, '') AS observer_status, COALESCE(o.error_code, '') AS error_code,
			COALESCE(o.resolution, '') AS resolution, o.error_message IS NOT NULL AS has_error_message, r.id IS NOT NULL AS linked
			FROM cloud_operations o
			LEFT JOIN runs r ON r.id = o.run_id AND r.cluster_uid = o.cluster_uid AND r.request_id = ? AND r.kind = 'CREATE'
			WHERE o.cluster_uid = ? AND COALESCE(o.operation_type, ?) = ?
			AND NOT EXISTS (SELECT FROM provider_cluster_launches l WHERE l.operation_id = o.id AND l.id <> ?)
			ORDER BY o.id LIMIT 2 FOR SHARE OF o`, id, row.ClusterUID, operationCreate, operationCreate, id).Scan(&candidates).Error; err != nil {
			return err
		}
		op, ok := attributed(row.OperationName, candidates)
		if !ok {
			return ErrUnknown
		}
		to := op.outcome()
		if to == Unknown {
			return ErrUnknown
		}
		return update(tx, project, id, "state = ?, operation_name = ?, operation_id = ?", to, op.Name, op.ID)
	})
}

type locked struct {
	State         State
	ClusterUID    string
	OperationName *string
}

// lock reads the launch under its row lock and refuses a move to a state it cannot reach.
func lock(tx *gorm.DB, project, id string, to State) (locked, error) {
	var row locked
	current := tx.Raw("SELECT state, cluster_uid, operation_name FROM provider_cluster_launches WHERE project_id = ? AND id = ? FOR UPDATE",
		project, id).Scan(&row)
	if current.Error != nil {
		return row, current.Error
	}
	if current.RowsAffected != 1 {
		return row, opjournal.ErrNotFound
	}
	if !legal(row.State, to) {
		return row, fmt.Errorf("%w: %s to %s", opjournal.ErrIllegalTransition, row.State, to)
	}
	return row, nil
}

func update(tx *gorm.DB, project, id, set string, args ...any) error {
	result := tx.Exec("UPDATE provider_cluster_launches SET "+set+", last_progress_at = clock_timestamp() WHERE project_id = ? AND id = ?",
		append(args, project, id)...)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return opjournal.ErrStale
	}
	return nil
}
