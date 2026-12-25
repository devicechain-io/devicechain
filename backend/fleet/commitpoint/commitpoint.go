// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package commitpoint is where an approved provider-console executor step is let run: the last
// check that its approvers still stand, made when the approvals are consumed, and the one
// dispatch record the requester sends to the instance.
//
// Standing comes from user-management through the Standing interface, asked before any
// database lock is taken. An error, an answer that comes too late, or an answer that does not
// name exactly the sessions asked about refuses the step; none of them is treated as a reason to
// wait. An answer is acted on for at most answerLife after it was asked, and the decision's
// deadline is checked again once the dispatch is written: a revocation user-management records
// after it answered can still miss a commit inside that window, which is the same bound the
// console's tokens already put on a revocation. Grants are read, and share-locked, from the
// fleet's own tables inside the commit transaction, so a grant revoked there is never missed. The
// decision itself is stepapproval's; what is consumed and recorded is what it counted.
//
// One step is dispatched at most once: the commit locks the instance and the operation in the
// journal's lock order, and the dispatch record's primary key is the operation, so two replicas
// committing the same step admit exactly one. Inside the commit the lock order is: instance,
// operation, the operation's approvals (FOR UPDATE, in primary-key order), the project's grants of
// the authority (FOR SHARE), then the dispatch record and the journal's appends.
//
// A Committer serves one identity issuer, the provider's own: an approval or a request made under
// another issuer is refused, so every approval it decides on is known by subject and session
// within that one issuer.
//
// The terms are the caller's, checked against the journalled operation and the step rule. A
// refusal the terms cause ends the operation only when an approver approved those exact terms, so
// terms that nobody approved cannot end a request that is still waiting for approval.
//
// The provider's approval route calls this.
package commitpoint

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/approval"
	"github.com/devicechain-io/dc-microservice/ledger"

	"github.com/devicechain-io/dc-fleet/opjournal"
	"github.com/devicechain-io/dc-fleet/settings"
	"github.com/devicechain-io/dc-fleet/stepapproval"
)

// Session is one sign-in: the identity token's issuer and subject, the identity's incarnation and
// the session id.
type Session = opjournal.Actor

// SessionStanding is user-management's answer for one session.
type SessionStanding struct {
	Session Session
	// Standing is true only when the identity is enabled at the same incarnation and the session
	// is open.
	Standing bool
}

// Standing answers, for each session, whether it still stands. It is not asked about
// authorities: what a provider identity may do is the fleet's own grant, which the commit reads
// and share-locks itself.
type Standing interface {
	SessionStanding(ctx context.Context, sessions []Session) ([]SessionStanding, error)
}

// Committer approves and commits executor steps.
type Committer struct {
	journal  *opjournal.Store
	issuer   string
	standing Standing
	now      func() time.Time
	// answerTimeout bounds each standing call; answerLife is how long after it is asked an
	// answer may still be acted on.
	answerTimeout, answerLife time.Duration
	// written, when set, runs once a dispatch is written and before its deadline is checked
	// again; asked, when set, runs once standing is answered and before the commit's transaction
	// begins. Only tests set them.
	written, asked func()
}

// New returns a Committer over db, the fleet area's connection, for the identity issuer the
// provider admits (the configured one provider.ActorFromIdentity checks). A Committer with no
// issuer or no standing client refuses every approval and commit rather than guess.
func New(db *gorm.DB, issuer string, standing Standing) *Committer {
	c := &Committer{issuer: issuer, standing: standing, now: time.Now, answerTimeout: 5 * time.Second,
		answerLife: 30 * time.Second}
	// The journal stamps from the committer's clock, so a commit's events and record agree.
	c.journal = opjournal.New(db).WithClock(func() time.Time { return c.now() })
	return c
}

// WithScope makes every transaction of the committer run scope first, as opjournal.Store does.
func (c *Committer) WithScope(scope opjournal.Scope) *Committer {
	c.journal = c.journal.WithScope(scope)
	return c
}

// ErrInvalid is returned for an approval or commit request that is not well formed.
var ErrInvalid = errors.New("commitpoint: invalid input")

// ErrAlreadyApproved is returned for a second approval of the same terms by the same sign-in that
// differs from the first: the first is what stands, and a fresh approval needs a fresh sign-in.
var ErrAlreadyApproved = errors.New("commitpoint: this sign-in already approved these terms")

var digestShape = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// Approval is one approver's approval of exact terms.
type Approval struct {
	Approver     Session
	TermsDigest  string
	StepUpAt     *time.Time
	SelfApproved bool
	Confirmation string
}

// Approve records an approval of the operation's terms while the operation waits for approval.
// It is idempotent per approver session and terms: the same approval again is a no-op, and a
// different one (another second factor, self-approval or confirmation) is refused with
// ErrAlreadyApproved rather than dropped, since the first is the one that stands.
func (c *Committer) Approve(ctx context.Context, project, operation string, a Approval) error {
	if project == "" || operation == "" || !person(a.Approver) || !digestShape.MatchString(a.TermsDigest) {
		return fmt.Errorf("%w: an approval needs a project, an operation, a whole approver and a terms digest", ErrInvalid)
	}
	if c.issuer == "" || a.Approver.Issuer != c.issuer {
		return fmt.Errorf("%w: the approver is not signed in with the provider's issuer", ErrInvalid)
	}
	if c.standing == nil {
		return fmt.Errorf("%w: no standing client is configured, so no approval is taken", ErrInvalid)
	}
	return c.journal.Within(ctx, project, func(tx *gorm.DB) error {
		op, err := c.journal.LockIn(tx, project, operation)
		if err != nil {
			return err
		}
		if op.State != opjournal.StateRequested {
			return fmt.Errorf("%w: %s, not %s", opjournal.ErrStale, op.State, opjournal.StateRequested)
		}
		// Stamped under the operation's lock, so it is never earlier than the state it was given in.
		at := c.stamp()
		r := a.Approver
		res := tx.Exec(`INSERT INTO provider_instance_operation_approvals (operation_id, terms_digest, approver_issuer,
			approver_subject, approver_incarnation, approver_sid, step_up_at, at, self_approved, confirmation)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
			operation, a.TermsDigest, r.Issuer, r.Subject, r.Incarnation, r.Sid, utc(a.StepUpAt), at, a.SelfApproved,
			a.Confirmation)
		if res.Error != nil || res.RowsAffected == 1 {
			return res.Error
		}
		var prior []approvalRow
		if err := tx.Raw(`SELECT step_up_at, self_approved, confirmation FROM provider_instance_operation_approvals
			WHERE operation_id = ? AND terms_digest = ? AND approver_issuer = ? AND approver_subject = ?
			AND approver_incarnation = ? AND approver_sid = ?`, operation, a.TermsDigest, r.Issuer, r.Subject, r.Incarnation,
			r.Sid).Scan(&prior).Error; err != nil {
			return err
		}
		if len(prior) != 1 {
			return fmt.Errorf("commitpoint: an approval conflicted but %d were found", len(prior))
		}
		p := prior[0]
		if !sameInstant(p.StepUpAt, utc(a.StepUpAt)) || p.SelfApproved != a.SelfApproved || p.Confirmation != a.Confirmation {
			return ErrAlreadyApproved
		}
		return nil
	})
}

// Result is a commit's outcome. Dispatch is set only when the decision admits.
type Result struct {
	Decision approval.Decision
	Dispatch *Dispatch
}

// Dispatch is the one record the requester sends for a committed step. Record is canonical JSON,
// the same bytes for the same step, approvals and time; RecordDigest is its ledger digest.
type Dispatch struct {
	Operation    string
	Record       json.RawMessage
	RecordDigest string
	DispatchedAt time.Time
}

// Commit decides whether the operation's step runs now under terms, the envelope terms its
// approvers approved, and the effective settings. On admission it writes the dispatch record,
// consumes the approvals the decision counted and moves the operation to DISPATCHED, all in one transaction.
//
// A refusal that the terms themselves cause (outside the envelope, an invalid envelope, below a
// floor) ends the operation as REFUSED; an expired envelope ends it as EXPIRED. Every other
// refusal, and every hold, leaves the operation as it was: nothing is dispatched.
func (c *Committer) Commit(ctx context.Context, project, operation string, terms approval.Terms, eff settings.Effective) (Result, error) {
	digest, err := approval.Digest(terms)
	if err != nil {
		code := approval.CodeOf(err)
		if code == "" {
			code = approval.CodeInvalidEnvelope
		}
		return refused(code, "the terms do not digest: %v", err), nil
	}
	op, err := c.journal.Get(ctx, project, operation)
	if err != nil {
		return Result{}, err
	}
	if c.issuer == "" || op.Requester.Issuer != c.issuer {
		return refused(approval.CodeAuthorityUnavailable, "the request was not made under the provider's issuer"), nil
	}
	if detail := bound(op, terms); detail != "" {
		return refused(approval.CodeInvalidEnvelope, "%s", detail), nil
	}
	if op.State != opjournal.StateRequested {
		return notWaiting(op.State), nil
	}
	var approvals []approvalRow
	if err := c.journal.Within(ctx, project, func(tx *gorm.DB) (err error) {
		approvals, err = readApprovals(tx, operation, digest, c.issuer, false)
		return err
	}); err != nil {
		return Result{}, err
	}

	// Standing is asked before any lock is taken, unless the request's own wait has already
	// ended: an operation past its deadline is ended inside the transaction without an answer,
	// so a standing outage never keeps it occupying its instance.
	asked := c.now()
	approverStanding, requesterStanding, lease := map[Session]bool{}, map[Session]bool{}, asked
	if !overdue(op, asked) {
		var detail string
		approverStanding, detail = c.ask(ctx, latestSessions(approvals))
		if detail != "" {
			return refused(approval.CodeAuthorityUnavailable, "%s", detail), nil
		}
		requesterStanding, detail = c.ask(ctx, []Session{op.Requester})
		if detail != "" {
			return refused(approval.CodeAuthorityUnavailable, "%s", detail), nil
		}
		lease = asked.Add(c.answerLife)
	}
	if c.asked != nil {
		c.asked()
	}

	var result Result
	err = c.journal.Within(ctx, project, func(tx *gorm.DB) error {
		result = Result{}
		locked, err := c.journal.LockIn(tx, project, operation)
		if err != nil {
			return err
		}
		if locked.State != opjournal.StateRequested {
			result = notWaiting(locked.State)
			return nil
		}
		approvals, err := readApprovals(tx, operation, digest, c.issuer, true)
		if err != nil {
			return err
		}
		grants, err := readGrants(tx, project, c.issuer, terms.Approvers.Authorities[0])
		if err != nil {
			return err
		}
		now := c.now()
		if overdue(locked, now) {
			d := approval.Decision{Outcome: approval.Refuse, Code: approval.CodeEnvelopeExpired,
				Detail: "the request's wait for approval ended"}
			result.Decision = d
			return c.end(tx, locked, opjournal.StateExpired, d)
		}
		if !now.Before(lease) {
			result = refused(approval.CodeAuthorityUnavailable, "the standing answers are stale")
			return nil
		}
		eligible := len(grants)
		ans := approval.Answers{Approvers: map[approval.ApproverKey]approval.Truth{}, EligibleApprovers: &eligible,
			Grantee: truth(requesterStanding[op.Requester]), LeaseDeadline: lease}
		env := approval.Envelope{Terms: terms, State: approval.StateApproved}
		rows := map[approval.ApproverKey]approvalRow{}
		// Terms the caller supplies end the operation only when an approver who stands and holds
		// the authority approved them: terms nobody eligible approved never end a request.
		approvedTerms := false
		for _, a := range approvals {
			s := a.session()
			stands, asked := approverStanding[s]
			if !asked {
				// An earlier sign-in of an approver who approved again, or given after
				// user-management was asked: it neither counts nor holds this commit.
				continue
			}
			key := approval.ApproverKey{Principal: s.Subject, Sid: s.Sid}
			if prev, dup := rows[key]; dup {
				// The decision knows an approver by subject and session; two sign-ins that share
				// both cannot be told apart, so neither may lend the other its standing.
				result = refused(approval.CodeAuthorityUnavailable,
					"two approvals name subject %q and session %q, by %s and %s", s.Subject, s.Sid, prev.ApproverIssuer,
					a.ApproverIssuer)
				return nil
			}
			rows[key] = a
			holds := stands && grants[identity{s.Issuer, s.Subject, s.Incarnation}]
			approvedTerms = approvedTerms || holds
			ans.Approvers[key] = truth(holds)
			env.Approvals = append(env.Approvals, a.approval())
		}
		d := stepapproval.Evaluate(env, locked.Instance, ans, eff, now)
		result.Decision = d
		switch {
		case d.Outcome == approval.Admit:
			var counted []approvalRow
			for _, a := range stepapproval.Counted(env, ans, eff, now) {
				counted = append(counted, rows[approval.ApproverKey{Principal: a.Principal, Sid: a.Sid}])
			}
			dispatch, err := c.dispatch(tx, locked, digest, counted, now)
			if err != nil {
				return err
			}
			if c.written != nil {
				c.written()
			}
			// Checked again once written, on a fresh clock: a decision whose deadline passed while
			// it was written is not committed.
			if later := c.now(); !later.Before(d.Deadline) || overdue(locked, later) {
				return errLapsed
			}
			result.Dispatch = dispatch
			return nil
		case !approvedTerms:
			// Refused or held, but on terms no approver approved: the operation waits on.
		case d.Outcome == approval.Refuse && d.Code == approval.CodeEnvelopeExpired:
			return c.end(tx, locked, opjournal.StateExpired, d)
		case d.Outcome == approval.Refuse && terminal[d.Code]:
			return c.end(tx, locked, opjournal.StateRefused, d)
		}
		return nil
	})
	if errors.Is(err, errLapsed) {
		return refused(approval.CodeAuthorityUnavailable, "the decision's deadline passed while it was written"), nil
	}
	if err != nil {
		return Result{}, err
	}
	return result, nil
}

// errLapsed rolls back a dispatch whose decision lapsed before its transaction could commit.
var errLapsed = errors.New("commitpoint: the decision lapsed")

// Dispatched returns the dispatch record of an operation of project, so a requester that lost a
// commit's answer sends the same record. It returns opjournal.ErrNotFound when nothing was
// dispatched.
func (c *Committer) Dispatched(ctx context.Context, project, operation string) (Dispatch, error) {
	if project == "" || operation == "" {
		return Dispatch{}, fmt.Errorf("%w: a dispatch is read by project and operation", ErrInvalid)
	}
	var rows []struct {
		Record, RecordDigest string
		DispatchedAt         time.Time
	}
	if err := c.journal.Within(ctx, project, func(tx *gorm.DB) error {
		return tx.Raw(`SELECT d.record, d.record_digest, d.dispatched_at
			FROM provider_instance_operation_dispatches d JOIN provider_instance_operations o ON o.id = d.operation_id
			WHERE o.project_id = ? AND d.operation_id = ?`, project, operation).Scan(&rows).Error
	}); err != nil {
		return Dispatch{}, err
	}
	if len(rows) != 1 {
		return Dispatch{}, opjournal.ErrNotFound
	}
	r := rows[0]
	return Dispatch{Operation: operation, Record: json.RawMessage(r.Record), RecordDigest: r.RecordDigest,
		DispatchedAt: r.DispatchedAt.UTC()}, nil
}

// terminal lists the refusals the terms themselves cause: no later answer can change them.
var terminal = map[approval.Code]bool{
	approval.CodeOutsideEnvelope: true,
	approval.CodeInvalidEnvelope: true,
	approval.CodeBelowFloor:      true,
}

// bound reports how terms fail to describe this operation, or "" when they do.
func bound(op opjournal.Operation, t approval.Terms) string {
	authority, ok := stepapproval.Action(op.Action).RequiredAuthority()
	switch {
	case t.Token != op.ID || t.Tenant != op.Project:
		return "the terms belong to another operation"
	case t.Subject.Digest != op.RequestDigest:
		return "the terms approve another request"
	case t.Scope.Target.Ref != op.Instance:
		return "the terms approve another instance"
	case len(t.Bounds.Kinds) != 1 || t.Bounds.Kinds[0] != "instance."+op.Action:
		return "the terms approve another action"
	case t.Proposer.Principal != op.Requester.Subject:
		return "the terms name another requester"
	case len(t.Approvers.Authorities) != 1:
		return "a step's terms name exactly one authority"
	case !ok || t.Approvers.Authorities[0] != authority:
		return "the terms do not name the action's required authority"
	case !t.Expiry.RequestedAt.Equal(op.CreatedAt):
		// The cooling-off and the approval window both run from the request's journalled time.
		return "the terms date the request at another time"
	case !strings.HasPrefix(t.Subject.Ref, op.ID+"/"):
		return "the terms approve a step of another operation"
	case !digestShape.MatchString(t.Evidence.ShownDigest):
		return "the terms do not name what their approvers were shown"
	}
	return ""
}

// MaxSessions is how many sign-ins one standing question may name. More are asked in several,
// which share one deadline.
const MaxSessions = 16

// ask asks user-management about sessions and returns its answer per session, or a reason to
// refuse: an error, an answer later than the timeout, or rows that are not exactly the sessions
// asked about.
func (c *Committer) ask(ctx context.Context, sessions []Session) (map[Session]bool, string) {
	out := map[Session]bool{}
	if len(sessions) == 0 {
		return out, ""
	}
	if c.standing == nil {
		return nil, "no standing client is configured"
	}
	callCtx, cancel := context.WithTimeout(ctx, c.answerTimeout)
	defer cancel()
	var rows []SessionStanding
	for group := range slices.Chunk(sessions, MaxSessions) {
		answer, err := c.standing.SessionStanding(callCtx, group)
		if err != nil {
			return nil, fmt.Sprintf("user-management did not answer: %v", err)
		}
		rows = append(rows, answer...)
	}
	// An answer that arrives after the call's deadline is not used, even if it arrived whole.
	if callCtx.Err() != nil {
		return nil, "user-management answered too late"
	}
	want := map[Session]bool{}
	for _, s := range sessions {
		want[s] = true
	}
	for _, r := range rows {
		if !want[r.Session] {
			return nil, "user-management answered about a session not asked about"
		}
		if _, dup := out[r.Session]; dup {
			return nil, "user-management answered twice about one session"
		}
		out[r.Session] = r.Standing
	}
	if len(out) != len(want) {
		return nil, "user-management did not answer about every session"
	}
	return out, ""
}

func (c *Committer) dispatch(tx *gorm.DB, op opjournal.Operation, digest string, counted []approvalRow, now time.Time) (*Dispatch, error) {
	at := now.UTC().Truncate(time.Microsecond)
	type approver struct {
		Issuer      string `json:"issuer"`
		Subject     string `json:"subject"`
		Incarnation string `json:"incarnation"`
		Sid         string `json:"sid"`
		At          string `json:"at"`
	}
	// counted is in primary-key order (issuer, subject, incarnation, sid), which is the record's.
	approvers := make([]approver, 0, len(counted))
	for _, a := range counted {
		approvers = append(approvers, approver{a.ApproverIssuer, a.ApproverSubject, a.ApproverIncarnation, a.ApproverSid,
			a.At.UTC().Format(time.RFC3339Nano)})
	}
	record := map[string]any{
		"operation":     op.ID,
		"project":       op.Project,
		"cluster":       op.Cluster,
		"instance":      op.Instance,
		"action":        op.Action,
		"requestDigest": op.RequestDigest,
		"termsDigest":   digest,
		"approvers":     approvers,
		"dispatchedAt":  at.Format(time.RFC3339Nano),
	}
	canonical, err := ledger.Canonical(record)
	if err != nil {
		return nil, err
	}
	recordDigest, err := ledger.Digest(record)
	if err != nil {
		return nil, err
	}
	system := opjournal.Actor{}
	if _, err := c.journal.TransitionIn(tx, opjournal.Change{Project: op.Project, Operation: op.ID,
		From: opjournal.StateRequested, To: opjournal.StateApproved, Actor: system}); err != nil {
		return nil, err
	}
	if err := tx.Exec(`INSERT INTO provider_instance_operation_dispatches (operation_id, terms_digest, record, record_digest,
		dispatched_at) VALUES (?, ?, ?, ?, ?)`, op.ID, digest, string(canonical), recordDigest, at).Error; err != nil {
		return nil, err
	}
	for _, a := range counted {
		res := tx.Exec(`UPDATE provider_instance_operation_approvals SET consumed_at = ?
			WHERE operation_id = ? AND terms_digest = ? AND approver_issuer = ? AND approver_subject = ?
			AND approver_incarnation = ? AND approver_sid = ? AND consumed_at IS NULL`, at, op.ID, digest, a.ApproverIssuer,
			a.ApproverSubject, a.ApproverIncarnation, a.ApproverSid)
		if res.Error != nil {
			return nil, res.Error
		}
		if res.RowsAffected != 1 {
			return nil, fmt.Errorf("commitpoint: consuming the approval by %s/%s touched %d rows", a.ApproverSubject,
				a.ApproverSid, res.RowsAffected)
		}
	}
	detail, err := json.Marshal(map[string]string{"recordDigest": recordDigest, "termsDigest": digest})
	if err != nil {
		return nil, err
	}
	if _, err := c.journal.TransitionIn(tx, opjournal.Change{Project: op.Project, Operation: op.ID,
		From: opjournal.StateApproved, To: opjournal.StateDispatched, Actor: system, Detail: detail}); err != nil {
		return nil, err
	}
	return &Dispatch{Operation: op.ID, Record: canonical, RecordDigest: recordDigest, DispatchedAt: at}, nil
}

func (c *Committer) end(tx *gorm.DB, op opjournal.Operation, to opjournal.State, d approval.Decision) error {
	detail, err := json.Marshal(map[string]string{"code": string(d.Code), "detail": d.Detail})
	if err != nil {
		return err
	}
	_, err = c.journal.TransitionIn(tx, opjournal.Change{Project: op.Project, Operation: op.ID, From: op.State, To: to,
		Reason: string(d.Code), Detail: detail})
	return err
}

type approvalRow struct {
	ApproverIssuer, ApproverSubject, ApproverIncarnation, ApproverSid string
	TermsDigest, Confirmation                                         string
	StepUpAt                                                          *time.Time
	At                                                                time.Time
	SelfApproved                                                      bool
}

func (a approvalRow) session() Session {
	return Session{Issuer: a.ApproverIssuer, Subject: a.ApproverSubject, Incarnation: a.ApproverIncarnation, Sid: a.ApproverSid}
}

func (a approvalRow) approval() approval.Approval {
	return approval.Approval{Principal: a.ApproverSubject, Class: approval.ProposerPerson, Sid: a.ApproverSid,
		TermsDigest: a.TermsDigest, Incarnation: a.ApproverIncarnation, StepUpAt: utc(a.StepUpAt), At: a.At.UTC(),
		SelfApproved: a.SelfApproved, Confirmation: a.Confirmation}
}

// readApprovals reads the operation's unconsumed approvals of digest given under issuer, in
// primary-key order, locking them when lock is set.
func readApprovals(tx *gorm.DB, operation, digest, issuer string, lock bool) ([]approvalRow, error) {
	query := `SELECT approver_issuer, approver_subject, approver_incarnation, approver_sid, terms_digest, confirmation,
		step_up_at, at, self_approved FROM provider_instance_operation_approvals
		WHERE operation_id = ? AND terms_digest = ? AND approver_issuer = ? AND consumed_at IS NULL
		ORDER BY operation_id, terms_digest, approver_issuer, approver_subject, approver_incarnation, approver_sid`
	if lock {
		query += ` FOR UPDATE`
	}
	var rows []approvalRow
	err := tx.Raw(query, operation, digest, issuer).Scan(&rows).Error
	return rows, err
}

// latestSessions returns each approver's latest sign-in among approvals, which are in approver
// order. A person approves once, however many times they sign in: asking about every sign-in would
// let one of them make the standing question too large to answer, and so block everyone's approval.
func latestSessions(approvals []approvalRow) []Session {
	var latest []approvalRow
	for _, a := range approvals {
		n := len(latest)
		if n == 0 || latest[n-1].ApproverIssuer != a.ApproverIssuer || latest[n-1].ApproverSubject != a.ApproverSubject ||
			latest[n-1].ApproverIncarnation != a.ApproverIncarnation {
			latest = append(latest, a)
		} else if a.At.After(latest[n-1].At) {
			latest[n-1] = a
		}
	}
	sessions := make([]Session, len(latest))
	for i, a := range latest {
		sessions[i] = a.session()
	}
	return sessions
}

type identity struct{ Issuer, Subject, Incarnation string }

// readGrants returns the identities of the project holding authority, sharing their grant rows
// until the commit ends.
func readGrants(tx *gorm.DB, project, issuer, authority string) (map[identity]bool, error) {
	// The rows counted are the rows locked: a revocation either commits before the lock is
	// granted, and its row is not returned, or waits for this commit to end.
	var rows []identity
	err := tx.Raw(`SELECT issuer, subject, incarnation FROM provider_project_grants
		WHERE project_id = ? AND issuer = ? AND permission = ? FOR SHARE`, project, issuer, authority).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	held := make(map[identity]bool, len(rows))
	for _, r := range rows {
		held[r] = true
	}
	return held, nil
}

func person(s Session) bool {
	return s.Issuer != "" && s.Subject != "" && s.Incarnation != "" && s.Sid != ""
}

func truth(b bool) approval.Truth {
	if b {
		return approval.Yes
	}
	return approval.No
}

// overdue reports whether op's journalled wait in its state has ended at now.
func overdue(op opjournal.Operation, now time.Time) bool {
	return op.ExpiresAt != nil && !now.Before(*op.ExpiresAt)
}

// notWaiting is the refusal for an operation no longer waiting for approval, by why it is not.
func notWaiting(state opjournal.State) Result {
	switch state {
	case opjournal.StateExpired:
		return refused(approval.CodeEnvelopeExpired, "the operation is %s", state)
	case opjournal.StateCancelled:
		return refused(approval.CodeEnvelopeRevoked, "the operation is %s", state)
	}
	return refused(approval.CodeAlreadyConsumed, "the operation is %s", state)
}

// sameInstant reports whether two optional times are both absent or the same instant.
func sameInstant(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

func refused(code approval.Code, format string, args ...any) Result {
	return Result{Decision: approval.Decision{Outcome: approval.Refuse, Code: code, Detail: fmt.Sprintf(format, args...)}}
}

func (c *Committer) stamp() time.Time { return c.now().UTC().Truncate(time.Microsecond) }

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC().Truncate(time.Microsecond)
	return &u
}
