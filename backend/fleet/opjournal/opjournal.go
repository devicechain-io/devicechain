// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package opjournal is the journal of operations against provider instances: one row per
// requested step, and an append-only, gap-free event list per instance. It sits on the provider
// inventory tables.
//
// The request is fixed when it is journalled: its action, target, canonical body, digest and
// requester never change, which the database enforces. An instance has at most one active
// operation. Every state change appends exactly one event in the same transaction; if the append
// fails, the change rolls back.
//
// Lock order, shared with every writer of the provider tables: cluster, then instance, then
// operation, then the append. Each write here locks the instance row FOR UPDATE first.
//
// Unserved: nothing here is part of a covered interface.
package opjournal

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rdb"
)

// State is an operation's state.
type State string

const (
	StateRequested  State = "REQUESTED"
	StateApproved   State = "APPROVED"
	StateDispatched State = "DISPATCHED"
	StateSucceeded  State = "SUCCEEDED"
	StateFailed     State = "FAILED"
	StateRefused    State = "REFUSED"
	StateExpired    State = "EXPIRED"
	StateCancelled  State = "CANCELLED"
)

// next lists the states each active state may move to. A state absent here is terminal. The
// active states, REQUESTED, APPROVED and DISPATCHED, are the ones the one-active index covers.
var next = map[State][]State{
	StateRequested:  {StateApproved, StateRefused, StateExpired, StateCancelled},
	StateApproved:   {StateDispatched, StateExpired, StateCancelled},
	StateDispatched: {StateSucceeded, StateFailed},
}

func legal(from, to State) bool {
	for _, s := range next[from] {
		if s == to {
			return true
		}
	}
	return false
}

// Journal actions match the database constraint. Only a subset translates to InstanceOperation.
var actions = map[string]bool{"Bootstrap": true, "Upgrade": true, "AreaChange": true, "Restore": true, "Teardown": true}

// Actor is a signed-in person: the issuer and subject of their identity token, the identity's
// incarnation (core/auth.IdentityIncarnation, from the token's signed sep claim) and the session.
// The zero Actor is the system.
type Actor struct {
	Issuer, Subject, Incarnation, Sid string
}

func (a Actor) person() bool {
	return a.Issuer != "" && a.Subject != "" && a.Incarnation != "" && a.Sid != ""
}

func (a Actor) valid() bool { return a.person() || a == Actor{} }

// Errors. Each is matched with errors.Is.
var (
	ErrInvalid           = errors.New("opjournal: invalid input")
	ErrNotFound          = errors.New("opjournal: not found")
	ErrInstanceDeleting  = errors.New("opjournal: the instance is being deleted")
	ErrActiveOperation   = errors.New("opjournal: the instance already has an active operation")
	ErrIllegalTransition = errors.New("opjournal: illegal transition")
	ErrStale             = errors.New("opjournal: the operation is not in the expected state")
	ErrRequestReused     = errors.New("opjournal: the request id already names another request")
)

// Operation is one journalled operation.
type Operation struct {
	ID, Project, Cluster, Instance, Action string
	// Request is the canonical request body; RequestDigest is its ledger digest.
	Request        json.RawMessage
	RequestDigest  string
	State          State
	StateReason    string
	Requester      Actor
	RequestID      string
	CreatedAt      time.Time
	LastProgressAt time.Time
	ExpiresAt      *time.Time
}

// Event is one entry of an instance's journal. Type is the state the operation entered.
type Event struct {
	Instance  string
	Seq       int64
	Operation string
	Type      State
	Detail    json.RawMessage
	Actor     Actor
	RequestID string
	At        time.Time
}

// Store journals operations in the fleet schema.
type Store struct {
	db    *gorm.DB
	now   func() time.Time
	newID func() (string, error)
	scope Scope
}

// Scope prepares a transaction for one project's rows before the first of them is read. The
// provider binds the project's row security key here, and may lock what allows the change.
type Scope func(tx *gorm.DB, project string) error

// WithScope returns a store over the same database that runs scope first in every transaction it
// opens. Where a caller passes its own transaction, the caller has prepared it.
func (s *Store) WithScope(scope Scope) *Store {
	c := *s
	c.scope = scope
	return &c
}

// Within runs f in one transaction prepared for project.
func (s *Store) Within(ctx context.Context, project string, f func(tx *gorm.DB) error) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if s.scope != nil {
			if err := s.scope(tx, project); err != nil {
				return err
			}
		}
		return f(tx)
	})
}

// New returns a Store over db, the fleet area's connection.
func New(db *gorm.DB) *Store {
	return &Store{db: db, now: time.Now, newID: randomID}
}

func randomID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// NewOperation is a request to journal.
type NewOperation struct {
	Project, Instance, Action string
	// Request is the request body, a JSON object. It is stored canonically and digested.
	Request   json.RawMessage
	Requester Actor
	RequestID string
	ExpiresAt *time.Time
	Detail    json.RawMessage
}

// Request journals a new operation in REQUESTED, with its first event. It refuses an unknown
// instance, one being deleted, and one that already has an active operation.
func (s *Store) Request(ctx context.Context, in NewOperation) (Operation, error) {
	if in.Project == "" || in.Instance == "" || !actions[in.Action] || !in.Requester.person() || in.RequestID == "" {
		return Operation{}, fmt.Errorf("%w: a request needs a project, an instance, a known action, a person and a request id", ErrInvalid)
	}
	canonical, digest, err := CanonicalRequest(in.Request)
	if err != nil {
		return Operation{}, err
	}
	detail, err := detailObject(in.Detail)
	if err != nil {
		return Operation{}, err
	}
	id, err := s.newID()
	if err != nil {
		return Operation{}, err
	}
	op := Operation{ID: id, Project: in.Project, Instance: in.Instance, Action: in.Action, Request: canonical,
		RequestDigest: digest, State: StateRequested, Requester: in.Requester, RequestID: in.RequestID,
		ExpiresAt: utc(in.ExpiresAt)}
	err = s.Within(ctx, in.Project, func(tx *gorm.DB) error {
		cluster, deleting, err := lockInstance(tx, in.Project, in.Instance)
		if err != nil {
			return err
		}
		// A request id names one request in its project. A retry of the same request returns the
		// operation it already journalled; the id reused for anything else is refused.
		var prior []operationRow
		if err := tx.Raw(`SELECT id FROM provider_instance_operations WHERE project_id = ? AND request_id = ?`,
			in.Project, in.RequestID).Scan(&prior).Error; err != nil {
			return err
		}
		if len(prior) == 1 {
			existing, err := get(tx, in.Project, prior[0].ID, false)
			if err != nil {
				return err
			}
			if existing.Instance != in.Instance || existing.Action != in.Action || existing.RequestDigest != digest ||
				existing.Requester != in.Requester {
				return ErrRequestReused
			}
			op = existing
			return nil
		}
		// Checked after the retry: a request journalled before the delete began is still answered.
		if deleting {
			return ErrInstanceDeleting
		}
		// Stamped under the instance lock, so the instance's events are in time order.
		at := s.stamp()
		op.Cluster, op.CreatedAt, op.LastProgressAt = cluster, at, at
		r := in.Requester
		if err := tx.Exec(`INSERT INTO provider_instance_operations (id, project_id, cluster_id, instance_id, action,
			request, request_digest, state, requester_issuer, requester_subject, requester_incarnation, requester_sid,
			request_id, created_at, last_progress_at, expires_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			op.ID, op.Project, op.Cluster, op.Instance, op.Action, string(canonical), digest, string(StateRequested),
			r.Issuer, r.Subject, r.Incarnation, r.Sid, op.RequestID, at, at, op.ExpiresAt).Error; err != nil {
			if isUniqueViolation(err, "uix_provider_instance_operations_one_active") {
				return ErrActiveOperation
			}
			if isUniqueViolation(err, "uix_provider_instance_operations_request_id") {
				return ErrRequestReused
			}
			return err
		}
		return appendEvent(tx, op.Instance, op.ID, StateRequested, detail, r, op.RequestID, at)
	})
	if err != nil {
		return Operation{}, err
	}
	return op, nil
}

// Change moves an operation from one state to the next.
type Change struct {
	Project, Operation string
	// From is the state the caller read; the change is refused if the operation has moved on.
	From, To State
	Reason   string
	// Actor is who made the change; the zero Actor is the system.
	Actor     Actor
	RequestID string
	Detail    json.RawMessage
	// ExpiresAt is the deadline of the state entered; nil clears it.
	ExpiresAt *time.Time
}

// Transition applies c and appends its event, in one transaction.
func (s *Store) Transition(ctx context.Context, c Change) (Operation, error) {
	detail, err := checkChange(c)
	if err != nil {
		return Operation{}, err
	}
	var op Operation
	err = s.Within(ctx, c.Project, func(tx *gorm.DB) error {
		op, err = s.transition(tx, c, detail)
		return err
	})
	if err != nil {
		return Operation{}, err
	}
	return op, nil
}

// TransitionIn applies c and appends its event inside tx, a transaction the caller owns and
// commits. The caller follows the lock order: if it holds any row of these tables, it took the
// instance first.
func (s *Store) TransitionIn(tx *gorm.DB, c Change) (Operation, error) {
	detail, err := checkChange(c)
	if err != nil {
		return Operation{}, err
	}
	return s.transition(tx, c, detail)
}

func checkChange(c Change) (string, error) {
	if !legal(c.From, c.To) {
		return "", fmt.Errorf("%w: %s to %s", ErrIllegalTransition, c.From, c.To)
	}
	if c.Project == "" || c.Operation == "" || !c.Actor.valid() {
		return "", fmt.Errorf("%w: a change needs a project, an operation and a whole actor", ErrInvalid)
	}
	return detailObject(c.Detail)
}

func (s *Store) transition(tx *gorm.DB, c Change, detail string) (Operation, error) {
	// The instance is read unlocked only to find the row to lock first.
	var instance string
	if err := tx.Raw(`SELECT instance_id FROM provider_instance_operations WHERE project_id = ? AND id = ?`,
		c.Project, c.Operation).Scan(&instance).Error; err != nil {
		return Operation{}, err
	}
	if instance == "" {
		return Operation{}, ErrNotFound
	}
	if _, _, err := lockInstance(tx, c.Project, instance); err != nil {
		return Operation{}, err
	}
	current, err := get(tx, c.Project, c.Operation, true)
	if err != nil {
		return Operation{}, err
	}
	if current.State != c.From {
		return Operation{}, fmt.Errorf("%w: %s, not %s", ErrStale, current.State, c.From)
	}
	at := s.stamp()
	expires := utc(c.ExpiresAt)
	update := tx.Exec(`UPDATE provider_instance_operations
		SET state = ?, state_reason = ?, last_progress_at = ?, expires_at = ? WHERE project_id = ? AND id = ?`,
		string(c.To), c.Reason, at, expires, c.Project, c.Operation)
	if update.Error != nil {
		return Operation{}, update.Error
	}
	if update.RowsAffected != 1 {
		return Operation{}, fmt.Errorf("opjournal: the change wrote %d rows, not 1", update.RowsAffected)
	}
	if err := appendEvent(tx, instance, c.Operation, c.To, detail, c.Actor, c.RequestID, at); err != nil {
		return Operation{}, err
	}
	current.State, current.StateReason, current.LastProgressAt, current.ExpiresAt = c.To, c.Reason, at, expires
	return current, nil
}

// Get returns one operation of the project.
func (s *Store) Get(ctx context.Context, project, id string) (Operation, error) {
	if project == "" || id == "" {
		return Operation{}, fmt.Errorf("%w: a lookup needs a project and an operation", ErrInvalid)
	}
	var op Operation
	err := s.Within(ctx, project, func(tx *gorm.DB) (err error) {
		op, err = get(tx, project, id, false)
		return err
	})
	return op, err
}

// List returns the instance's latest operations, newest first.
func (s *Store) List(ctx context.Context, project, instance string, limit int) ([]Operation, error) {
	if project == "" || instance == "" || limit < 1 || limit > 100 {
		return nil, fmt.Errorf("%w: a list needs a project, an instance and a limit of 1 to 100", ErrInvalid)
	}
	var rows []operationRow
	if err := s.Within(ctx, project, func(tx *gorm.DB) error {
		return tx.Raw(selectOperations+` WHERE project_id = ? AND instance_id = ?
			ORDER BY created_at DESC, id LIMIT ?`, project, instance, limit).Scan(&rows).Error
	}); err != nil {
		return nil, err
	}
	out := make([]Operation, len(rows))
	for i, r := range rows {
		out[i] = r.operation()
	}
	return out, nil
}

// LockIn takes, inside tx, the operation's instance row and then the operation row, in the lock
// order, and returns the operation as locked.
func (s *Store) LockIn(tx *gorm.DB, project, id string) (Operation, error) {
	var instance string
	if err := tx.Raw(`SELECT instance_id FROM provider_instance_operations WHERE project_id = ? AND id = ?`,
		project, id).Scan(&instance).Error; err != nil {
		return Operation{}, err
	}
	if instance == "" {
		return Operation{}, ErrNotFound
	}
	if _, _, err := lockInstance(tx, project, instance); err != nil {
		return Operation{}, err
	}
	return get(tx, project, id, true)
}

// OperationEvents returns every event of one operation, in order. It enters each state at most once.
func (s *Store) OperationEvents(ctx context.Context, project, operation string) ([]Event, error) {
	if project == "" || operation == "" {
		return nil, fmt.Errorf("%w: events need a project and an operation", ErrInvalid)
	}
	return s.events(ctx, project, `e.operation_id = ? ORDER BY e.seq`, operation)
}

// Events returns up to limit of the instance's events after seq after, in order.
func (s *Store) Events(ctx context.Context, project, instance string, after int64, limit int) ([]Event, error) {
	if project == "" || instance == "" || after < 0 || limit < 1 || limit > 1000 {
		return nil, fmt.Errorf("%w: events need a project, an instance, a cursor of at least 0 and a limit of 1 to 1000", ErrInvalid)
	}
	return s.events(ctx, project, `e.instance_id = ? AND e.seq > ? ORDER BY e.seq LIMIT ?`, instance, after, limit)
}

func (s *Store) events(ctx context.Context, project, where string, args ...any) ([]Event, error) {
	var rows []eventRow
	err := s.Within(ctx, project, func(tx *gorm.DB) error {
		return tx.Raw(`SELECT e.instance_id, e.seq, e.operation_id, e.type, e.detail, e.actor_issuer,
		e.actor_subject, e.actor_incarnation, e.actor_sid, e.request_id, e.at
		FROM provider_instance_operation_events e
		JOIN provider_instance_operations o ON o.id = e.operation_id
		WHERE o.project_id = ? AND `+where, append([]any{project}, args...)...).Scan(&rows).Error
	})
	if err != nil {
		return nil, err
	}
	events := make([]Event, len(rows))
	for i, r := range rows {
		events[i] = Event{Instance: r.InstanceID, Seq: r.Seq, Operation: r.OperationID, Type: State(r.Type),
			Detail: json.RawMessage(r.Detail), Actor: Actor{r.ActorIssuer, r.ActorSubject, r.ActorIncarnation, r.ActorSid},
			RequestID: r.RequestID, At: r.At.UTC()}
	}
	return events, nil
}

type eventRow struct {
	InstanceID, OperationID, Type, Detail                 string
	ActorIssuer, ActorSubject, ActorIncarnation, ActorSid string
	RequestID                                             string
	Seq                                                   int64
	At                                                    time.Time
}

type operationRow struct {
	ID, ProjectID, ClusterID, InstanceID, Action, Request, RequestDigest, State, StateReason string
	RequesterIssuer, RequesterSubject, RequesterIncarnation, RequesterSid, RequestID         string
	CreatedAt, LastProgressAt                                                                time.Time
	ExpiresAt                                                                                *time.Time
}

const selectOperations = `SELECT id, project_id, cluster_id, instance_id, action, request, request_digest, state,
	state_reason, requester_issuer, requester_subject, requester_incarnation, requester_sid, request_id, created_at,
	last_progress_at, expires_at FROM provider_instance_operations`

func get(tx *gorm.DB, project, id string, lock bool) (Operation, error) {
	query := selectOperations + ` WHERE project_id = ? AND id = ?`
	if lock {
		query += ` FOR UPDATE`
	}
	var rows []operationRow
	if err := tx.Raw(query, project, id).Scan(&rows).Error; err != nil {
		return Operation{}, err
	}
	if len(rows) != 1 {
		return Operation{}, ErrNotFound
	}
	return rows[0].operation(), nil
}

func (r operationRow) operation() Operation {
	return Operation{ID: r.ID, Project: r.ProjectID, Cluster: r.ClusterID, Instance: r.InstanceID, Action: r.Action,
		Request: json.RawMessage(r.Request), RequestDigest: r.RequestDigest, State: State(r.State), StateReason: r.StateReason,
		Requester: Actor{r.RequesterIssuer, r.RequesterSubject, r.RequesterIncarnation, r.RequesterSid},
		RequestID: r.RequestID, CreatedAt: r.CreatedAt.UTC(), LastProgressAt: r.LastProgressAt.UTC(), ExpiresAt: utc(r.ExpiresAt)}
}

// lockInstance takes the instance row FOR UPDATE and returns its cluster. A new request also
// refuses an instance being deleted; a change to an existing operation does not, so that it can
// still reach a terminal state.
func lockInstance(tx *gorm.DB, project, instance string) (cluster string, deleting bool, err error) {
	var rows []struct {
		ClusterID string
		Deleting  bool
	}
	if err := tx.Raw(`SELECT cluster_id, deleting FROM provider_instances WHERE project_id = ? AND id = ? FOR UPDATE`,
		project, instance).Scan(&rows).Error; err != nil {
		return "", false, err
	}
	if len(rows) != 1 {
		return "", false, ErrNotFound
	}
	return rows[0].ClusterID, rows[0].Deleting, nil
}

// appendEvent appends the instance's next event. The caller holds the instance row lock, so the
// head read here cannot move before the insert.
func appendEvent(tx *gorm.DB, instance, operation string, to State, detail string, actor Actor, requestID string, at time.Time) error {
	var head int64
	if err := tx.Raw(`SELECT coalesce(max(seq), 0) FROM provider_instance_operation_events WHERE instance_id = ?`,
		instance).Scan(&head).Error; err != nil {
		return err
	}
	return tx.Exec(`INSERT INTO provider_instance_operation_events (instance_id, seq, operation_id, type, detail,
		actor_issuer, actor_subject, actor_incarnation, actor_sid, request_id, at)
		VALUES (?, ?, ?, ?, ?::jsonb, ?, ?, ?, ?, ?, ?)`,
		instance, head+1, operation, string(to), detail, actor.Issuer, actor.Subject, actor.Incarnation, actor.Sid,
		requestID, at).Error
}

// CanonicalRequest returns the exact bytes and approval digest used by Store.Request.
func CanonicalRequest(raw json.RawMessage) (json.RawMessage, string, error) {
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil || body == nil {
		return nil, "", fmt.Errorf("%w: the request must be a JSON object", ErrInvalid)
	}
	// Canonical form collapses a repeated key to its last value, so a request approved from
	// the stored bytes would differ from the one a reader of the submitted bytes saw.
	if err := rejectDuplicateKeys(raw); err != nil {
		return nil, "", fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	canonical, err := ledger.Canonical(json.RawMessage(raw))
	if err != nil {
		return nil, "", fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if holdsNUL(canonical) {
		return nil, "", fmt.Errorf("%w: the request holds a NUL character, which the store cannot keep", ErrInvalid)
	}
	sum := sha256.Sum256(canonical)
	return canonical, "sha256:" + hex.EncodeToString(sum[:]), nil
}

// detailObject returns an event detail as text: a JSON object, or {} when absent.
func detailObject(raw json.RawMessage) (string, error) {
	if len(raw) == 0 {
		return "{}", nil
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil || body == nil {
		return "", fmt.Errorf("%w: an event detail must be a JSON object", ErrInvalid)
	}
	if holdsNUL(raw) {
		return "", fmt.Errorf("%w: an event detail holds a NUL character, which the store cannot keep", ErrInvalid)
	}
	return string(raw), nil
}

// holdsNUL reports whether any key or string in the JSON document raw, once decoded, holds a NUL
// character, which Postgres text cannot keep; an escaped backslash followed by u0000 is not one. A
// document that does not decode is reported as holding one, so it is refused either way.
func holdsNUL(raw []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // a number beyond float64 is still a number, not a decode failure
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return false
		}
		if err != nil {
			return true
		}
		if str, ok := tok.(string); ok && strings.ContainsRune(str, 0) {
			return true
		}
	}
}

// WithClock returns a store over the same database that stamps times from now.
func (s *Store) WithClock(now func() time.Time) *Store {
	c := *s
	c.now = now
	return &c
}

func (s *Store) stamp() time.Time { return s.now().UTC().Truncate(time.Microsecond) }

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC().Truncate(time.Microsecond)
	return &u
}

func isUniqueViolation(err error, constraint string) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && rdb.IsUniqueViolation(pg) && pg.ConstraintName == constraint
}

// rejectDuplicateKeys fails when any JSON object in raw repeats a key.
func rejectDuplicateKeys(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var walk func() error
	walk = func() error {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		switch tok {
		case json.Delim('{'):
			seen := map[string]bool{}
			for dec.More() {
				k, err := dec.Token()
				if err != nil {
					return err
				}
				key, _ := k.(string)
				if seen[key] {
					return fmt.Errorf("the request repeats the key %q", key)
				}
				seen[key] = true
				if err := walk(); err != nil {
					return err
				}
			}
			_, err = dec.Token()
			return err
		case json.Delim('['):
			for dec.More() {
				if err := walk(); err != nil {
					return err
				}
			}
			_, err = dec.Token()
			return err
		}
		return nil
	}
	return walk()
}
