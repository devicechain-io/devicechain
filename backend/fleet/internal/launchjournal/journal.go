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

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-fleet/opjournal"
)

type State string

const (
	Requested State = "REQUESTED"
	Unknown   State = "UNKNOWN"
	Succeeded State = "SUCCEEDED"
	Failed    State = "FAILED"
	Cancelled State = "CANCELLED"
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
		return to == Unknown || to == Cancelled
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
	if blank(r.Project, r.RequestID, r.ClusterUID, r.Instance, r.Shape, r.Profile, r.Release,
		r.CloudProject, r.Location, r.CloudName, a.Issuer, a.Subject, a.Incarnation, a.Sid) {
		return nil, "", opjournal.ErrInvalid
	}
	body, err := json.Marshal(r)
	if err != nil {
		return nil, "", err
	}
	return opjournal.CanonicalRequest(body)
}

func blank(values ...string) bool {
	for _, value := range values {
		if strings.TrimSpace(value) == "" {
			return true
		}
	}
	return false
}

type Launch struct {
	ID, ProjectID, ClusterUID, RequestID string
	Request, RequestDigest               string
	Requester                            opjournal.Actor `gorm:"embedded;embeddedPrefix:requester_"`
	State                                State
	// OperationName is the provider operation this launch is bound to, once the submission
	// answered or, when the answer was lost, reconciliation attributed one. OperationID is
	// set with the outcome.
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
	// The submission's own time starts before the stored deadline's, so it ends first.
	submitCtx, stop := context.WithTimeout(ctx, submitTimeout)
	defer stop()
	name, err := dispatch(submitCtx, func() error { return s.begin(submitCtx, project, id) }, submit)
	if err != nil {
		return err
	}
	// The submission happened, so record what it answered even if the caller has gone.
	bindCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), bindTimeout)
	defer cancel()
	if err := s.bind(bindCtx, project, id, name); err != nil {
		return errors.Join(ErrUnknown, err)
	}
	return s.settle(ctx, project, id)
}

// Cancel gives back the target of a request that was never dispatched, and records who did
// it and why. Anything dispatched may have created a cluster and cannot be cancelled.
func (s *Store) Cancel(ctx context.Context, project, id string, by opjournal.Actor, reason string) error {
	if blank(by.Issuer, by.Subject, by.Incarnation, by.Sid, reason) {
		return opjournal.ErrInvalid
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := lock(tx, project, id, Cancelled); err != nil {
			return err
		}
		return update(tx, project, id, `state = ?, cancelled_issuer = ?, cancelled_subject = ?,
			cancelled_incarnation = ?, cancelled_sid = ?, cancel_reason = ?`,
			Cancelled, by.Issuer, by.Subject, by.Incarnation, by.Sid, reason)
	})
}

// A submission has submitTimeout to answer, and bindTimeout more to record the answer. The
// stored deadline adds attributionDelay, so that a listing recorded after it was also taken
// after the submission ended: the Observer stamps a listing when it stores it.
const (
	submitTimeout    = time.Minute
	bindTimeout      = 10 * time.Second
	attributionDelay = 5 * time.Minute
)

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

// begin commits REQUESTED -> UNKNOWN, the only permission to submit. The identity can change
// or be tombstoned after the request: the database locks it and refuses a target that is no
// longer the one recorded.
func (s *Store) begin(ctx context.Context, project, id string) error {
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := lock(tx, project, id, Unknown); err != nil {
			return err
		}
		return update(tx, project, id, "state = ?, submission_deadline = clock_timestamp() + make_interval(secs => ?)",
			Unknown, (submitTimeout + bindTimeout + attributionDelay).Seconds())
	})
	if refusedBy(err, "launch_target") {
		return errors.Join(opjournal.ErrStale, err)
	}
	return err
}

// bind records the operation the submission returned. It never replaces one: if a
// reconciliation has attributed a different operation already, this reports the disagreement.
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
		return update(tx, project, id, "operation_name = ?, operation_source = 'ANSWERED'", name)
	})
}

// Reconcile settles a launch from the writer's durable evidence. A launch whose submission
// never answered is first bound to its operation, in a transaction of its own, and only once
// a complete listing follows the submission's deadline: before that the submission may still
// be running, and an operation already visible need not be its own.
//
// It returns ErrUnknown, and the launch keeps its target, whenever the evidence is missing,
// conflicting or not the Observer's. The database applies the same rules to every writer.
func (s *Store) Reconcile(ctx context.Context, project, id string) error {
	if err := s.attribute(ctx, project, id); err != nil {
		return err
	}
	return s.settle(ctx, project, id)
}

type evidence struct {
	OperationID   int64
	OperationName string
	Attributable  bool
	Outcome       State
}

// one returns the only operation that can be this launch's create. A second candidate may
// still be building the cluster after the first has failed, so two prove nothing.
func one(tx *gorm.DB, id string) (evidence, error) {
	var seen []evidence
	if err := tx.Raw(`SELECT operation_id, operation_name, attributable, outcome
		FROM provider_cluster_launch_evidence WHERE launch_id = ? ORDER BY operation_id LIMIT 2`, id).Scan(&seen).Error; err != nil {
		return evidence{}, err
	}
	if len(seen) != 1 || !seen[0].Attributable {
		return evidence{}, ErrUnknown
	}
	return seen[0], nil
}

// attribute binds a launch whose answer was lost. A CREATE run carries the launch UUID as
// its request_id, distinct from the caller's idempotency key.
func (s *Store) attribute(ctx context.Context, project, id string) error {
	return unproven(s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, err := lock(tx, project, id, Succeeded)
		if err != nil || row.OperationName != nil {
			return err
		}
		op, err := one(tx, id)
		if err != nil {
			return err
		}
		return update(tx, project, id, "operation_name = ?, operation_source = 'ATTRIBUTED'", op.OperationName)
	}))
}

// settle records the outcome of the operation the launch is already bound to.
func (s *Store) settle(ctx context.Context, project, id string) error {
	return unproven(s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, err := lock(tx, project, id, Succeeded)
		if err != nil {
			return err
		}
		op, err := one(tx, id)
		if err != nil {
			return err
		}
		if row.OperationName == nil || *row.OperationName != op.OperationName || op.Outcome == Unknown {
			return ErrUnknown
		}
		return update(tx, project, id, "state = ?, operation_id = ?", op.Outcome, op.OperationID)
	}))
}

// unproven reports the database's refusal of the evidence as the open outcome it is. The
// guard reads it again under locks, so it can see what the reads above could not.
func unproven(err error) error {
	if refusedBy(err, "launch_observation") {
		return errors.Join(ErrUnknown, err)
	}
	return err
}

func refusedBy(err error, constraint string) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.ConstraintName == constraint
}

type locked struct {
	State         State
	OperationName *string
}

// lock reads the launch under its row lock and refuses a move to a state it cannot reach.
func lock(tx *gorm.DB, project, id string, to State) (locked, error) {
	var row locked
	current := tx.Raw("SELECT state, operation_name FROM provider_cluster_launches WHERE project_id = ? AND id = ? FOR UPDATE",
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
