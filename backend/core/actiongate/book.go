// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package actiongate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/conflict"

	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// THE CEREMONY, once. Every area that keeps a proposal ledger runs the same steps: record what an
// agent asks after the policy's answer, and let people approve or reject exactly that. The area
// adds only what its action IS: how it is built, and how it is carried out (Execute).

// Row is an area's ledger row: a pointer to a model embedding Record.
type Row[T any] interface {
	*T
	Ledger() *Record
}

// Ledger gives a model that embeds Record its Row method.
func (r *Record) Ledger() *Record { return r }

// Book is one area's proposal ledger.
type Book[T any, P Row[T]] struct {
	// DB is the tenant-scoped handle for ctx.
	DB func(ctx context.Context) *gorm.DB
	// Decider asks the tenant's policy. Nil refuses every proposal and approval.
	Decider Decider
	// Scope separates this area's counters from another area's (LockCounters).
	Scope string
}

// Bounds of the text an agent or an approver sends.
const (
	MaxRequestId  = 128
	MaxRationale  = 2048
	MaxRejectNote = 512
)

// Outcome statuses of a proposal request.
const (
	StatusDryRun   = "DRY_RUN"
	StatusPending  = "PENDING_APPROVAL"
	StatusRefused  = "REFUSED"
	StatusExisting = "EXISTING"
)

// The refusals of a person's decision.
var (
	ErrExpired        = Refusal(CodeExpired, "the proposal has expired", false)
	ErrDigestMismatch = Refusal(CodeDigestMismatch,
		"the digest does not match the proposal: what you were shown is not what is stored; reload it and review it again", false)
	ErrNotAnApprover = Refusal(CodeNotAnApprover,
		"you are not an approver of this proposal: approvers hold an approver role in the agent policy, the write the action needs, and an active second factor", true)
	ErrSelfApproval = Refusal(CodeSelfApproval,
		"the person an agent acted for cannot approve its proposal here: it needs another person", true)
)

// Ask is an agent's request, already normalized by its area.
type Ask[T any] struct {
	Kind      Kind
	RequestId string
	Rationale *string
	DryRun    bool
	Impact    string
	// Payload, Targets and Dependencies are canonical (Canonical); Digest covers the first two.
	Payload, Targets, Dependencies []byte
	Digest                         string
	// ExpectedDigest is what the caller's dry run answered; nil asks for no comparison.
	ExpectedDigest *string
	TargetCount    int
	// Refusals are the area's own reasons to refuse what the policy would allow.
	Refusals []string
	// Prepare works out what the ask would do (its plan, its preview) and completes the fields above.
	// It runs only once the policy allows the ask, so a refused caller learns nothing it could find.
	Prepare func(ask *Ask[T]) error
	// Same reports whether an earlier proposal under this RequestId asked for the same thing. Nil
	// compares the digests; an area whose digest also binds what the platform computed supplies it.
	Same func(prior *T) bool
}

// Outcome is the answer to a proposal request.
type Outcome[T any] struct {
	Status            string
	Proposal          *T
	Verdict           Verdict
	RequiredApprovals int
	Reasons           []string
	Digest            string
	ExpiresAt         *time.Time
	TargetCount       int
}

func (o *Outcome[T]) refuse(reasons ...string) {
	o.Verdict, o.RequiredApprovals = VerdictRefuse, 0
	o.Reasons = append(o.Reasons, reasons...)
}

// CheckRequest validates the two fields every request carries.
func CheckRequest(requestId string, rationale *string) error {
	if n := len(requestId); n == 0 || n > MaxRequestId || !utf8.ValidString(requestId) ||
		strings.ContainsFunc(requestId, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return fmt.Errorf("requestId must be 1 to %d printable characters", MaxRequestId)
	}
	return checkText("rationale", rationale, MaxRationale)
}

func checkText(name string, s *string, limit int) error {
	if s != nil && (len(*s) > limit || !utf8.ValidString(*s) || strings.ContainsRune(*s, 0)) {
		return fmt.Errorf("%s must be valid text of at most %d bytes", name, limit)
	}
	return nil
}

// Propose records an agent's request after the gate: the tenant's decision (asked under the
// agent's own token), the area's refusals, and the counters under their locks. A dry run stores
// nothing. A RequestId this client and principal used before returns that proposal when it asks
// for the same thing, and is a CONFLICT otherwise.
//
// The tenant's policy gates proposals; a local kill fence guards execution only. A closed fence may
// await re-enable by the next execution, so checking it here would prevent that recovery.
func (b Book[T, P]) Propose(ctx context.Context, proposer Proposer, ask Ask[T]) (*Outcome[T], error) {
	if !ask.DryRun {
		if prior, err := b.byRequest(b.DB(ctx), proposer, ask.RequestId); err != nil {
			return nil, err
		} else if prior != nil {
			return existing[T, P](prior, ask)
		}
	}
	if ask.Prepare == nil {
		if err := CheckExpectedDigest(ask.ExpectedDigest, ask.Digest); err != nil {
			return nil, err
		}
	}
	if b.Decider == nil {
		return nil, ErrPolicyUnavailable
	}
	dec, err := b.Decider.Actuation(ctx, ActuationRequest{Kind: ask.Kind, Impact: ask.Impact, TargetCount: ask.TargetCount})
	if err != nil {
		return nil, DecisionError(err)
	}
	if ask.Prepare != nil && dec.Verdict == VerdictApprove {
		if err := ask.Prepare(&ask); err != nil {
			return nil, err
		}
		// Only now is the digest the one a dry run answered.
		if err := CheckExpectedDigest(ask.ExpectedDigest, ask.Digest); err != nil {
			return nil, err
		}
	}
	out := &Outcome[T]{Verdict: dec.Verdict, RequiredApprovals: dec.RequiredApprovals,
		Reasons: PersistedReasons(dec.Reasons), Digest: ask.Digest, TargetCount: ask.TargetCount}
	switch dec.Verdict {
	case VerdictApprove:
		if len(ask.Refusals) > 0 {
			out.refuse(ask.Refusals...)
		}
	case VerdictAuto:
		// No automatic path in this release: an AUTO verdict is a refusal here, whatever answered it.
		out.refuse(ReasonAutoNotAvailable)
	default:
		out.refuse()
	}
	now := time.Now().UTC()
	if ask.DryRun {
		out.Status = StatusDryRun
		if out.Verdict == VerdictApprove {
			exp := now.Add(dec.Expiry)
			out.ExpiresAt = &exp
		}
		return out, nil
	}
	row, err := newRow[T, P](proposer, ask, dec, out, now)
	if err != nil {
		return nil, err
	}
	var limited string
	var prior *T
	err = b.DB(ctx).Session(&gorm.Session{NowFunc: func() time.Time { return now }}).Transaction(func(tx *gorm.DB) error {
		if err := LockCounters(tx, b.Scope, proposer.Tenant, proposer.Client, proposer.Principal); err != nil {
			return err
		}
		// Two identical retries can both miss the lookup before the locks; the second must find
		// the first row under the client lock, not count against the limit the first just took.
		var err error
		if prior, err = b.byRequest(tx, proposer, ask.RequestId); err != nil || prior != nil {
			return err
		}
		counts, err := b.count(tx, proposer, now)
		if err != nil {
			return err
		}
		// Not stored: a flood held at the limit must not grow the ledger without bound.
		if limited = LimitsFor(dec.ActionsPerHour).Refusal(counts); limited != "" {
			return nil
		}
		return tx.Create(row).Error
	})
	if conflict.Is(err) {
		// A racing call with the same RequestId landed first.
		if found, ferr := b.byRequest(b.DB(ctx), proposer, ask.RequestId); ferr == nil && found != nil {
			prior, err = found, nil
		}
	}
	switch {
	case err != nil:
		return nil, err
	case prior != nil:
		return existing[T, P](prior, ask)
	case limited != "":
		out.Status = StatusRefused
		out.refuse(limited)
		return out, nil
	}
	out.Proposal, out.Status = row, StatusRefused
	if rec := P(row).Ledger(); rec.State == string(StateProposed) {
		out.Status, out.ExpiresAt = StatusPending, &rec.ExpiresAt
	}
	return out, nil
}

// newRow is the ledger row of a decided proposal: PROPOSED when it awaits approval, REFUSED
// (stored for the record, expired at once) otherwise.
func newRow[T any, P Row[T]](proposer Proposer, ask Ask[T], dec ActuationDecision, out *Outcome[T], now time.Time) (*T, error) {
	token, err := NewToken()
	if err != nil {
		return nil, err
	}
	effect, err := NewToken()
	if err != nil {
		return nil, err
	}
	reasons, err := json.Marshal(PersistedReasons(out.Reasons))
	if err != nil {
		return nil, err
	}
	row := new(T)
	rec := P(row).Ledger()
	*rec = Record{
		Token: token, RequestId: ask.RequestId, EffectToken: effect, Kind: string(ask.Kind),
		State: string(StateProposed), Payload: datatypes.JSON(ask.Payload), TargetSet: datatypes.JSON(ask.Targets),
		Dependencies: datatypes.JSON(ask.Dependencies), Digest: ask.Digest, Impact: ask.Impact, TargetCount: ask.TargetCount,
		ProposerSub: proposer.Principal, ProposerClient: proposer.Client, ClientAttested: dec.ClientAttested,
		Rationale: ask.Rationale, PolicyVersion: dec.PolicyVersion, RequiredApprovals: out.RequiredApprovals,
		Approvals: datatypes.JSON("[]"), Reasons: datatypes.JSON(reasons), ExpiresAt: now.Add(dec.Expiry),
	}
	if proposer.Sid != "" {
		sid := proposer.Sid
		rec.ProposerSid = &sid
	}
	if out.Verdict != VerdictApprove {
		rec.State, rec.ExpiresAt, rec.DecidedAt = string(StateRefused), now, &now
	}
	return row, nil
}

// existing answers a repeated RequestId, never the original row for a different request.
func existing[T any, P Row[T]](prior *T, ask Ask[T]) (*Outcome[T], error) {
	rec := P(prior).Ledger()
	same := DigestEqual(rec.Digest, ask.Digest)
	if ask.Same != nil {
		same = ask.Same(prior)
	}
	if !same {
		return nil, conflict.New("this requestId was already used for a different proposal")
	}
	out := &Outcome[T]{Status: StatusExisting, Proposal: prior, Digest: rec.Digest, TargetCount: rec.TargetCount,
		RequiredApprovals: rec.RequiredApprovals, Verdict: VerdictApprove, Reasons: rec.ReasonCodes()}
	switch rec.State {
	case string(StateRefused):
		out.refuse()
	case string(StateProposed):
		exp := rec.ExpiresAt
		out.ExpiresAt = &exp
	}
	return out, nil
}

// ReasonCodes are the reasons as they may be shown; rows stored before the coarsening
// (PersistedReasons) may still carry detail.
func (r *Record) ReasonCodes() []string {
	var out []string
	if err := json.Unmarshal(r.Reasons, &out); err != nil {
		return []string{}
	}
	return PersistedReasons(out)
}

func (b Book[T, P]) count(tx *gorm.DB, proposer Proposer, now time.Time) (Counts, error) {
	var c Counts
	since := now.Add(-CounterWindow)
	if err := tx.Model(new(T)).Where("proposer_client = ? AND created_at > ?", proposer.Client, since).Count(&c.ClientHour).Error; err != nil {
		return c, err
	}
	if err := tx.Model(new(T)).Where("proposer_sub = ? AND created_at > ?", proposer.Principal, since).Count(&c.PrincipalHour).Error; err != nil {
		return c, err
	}
	err := tx.Model(new(T)).Where("proposer_client = ? AND state = ? AND expires_at > ?",
		proposer.Client, string(StateProposed), now).Count(&c.ClientOpen).Error
	return c, err
}

func first[T any](q *gorm.DB) (*T, error) {
	var found []T
	if err := q.Limit(1).Find(&found).Error; err != nil || len(found) == 0 {
		return nil, err
	}
	return &found[0], nil
}

func (b Book[T, P]) byRequest(db *gorm.DB, proposer Proposer, requestId string) (*T, error) {
	return first[T](db.Where("proposer_client = ? AND proposer_sub = ? AND request_id = ?", proposer.Client, proposer.Principal, requestId))
}

// ByToken reads one proposal. viewer, when non-nil, restricts it to that agent's own proposals.
func (b Book[T, P]) ByToken(ctx context.Context, token string, viewer *Proposer) (*T, error) {
	q := b.DB(ctx).Where("token = ?", token)
	if viewer != nil {
		q = q.Where("proposer_client = ? AND proposer_sub = ?", viewer.Client, viewer.Principal)
	}
	found, err := first[T](q)
	if err == nil && found == nil {
		err = gorm.ErrRecordNotFound
	}
	return found, err
}

// Pending reads a proposal for a person's decision: still PROPOSED and inside its expiry.
func (b Book[T, P]) Pending(ctx context.Context, token string, now time.Time) (*T, error) {
	p, err := b.ByToken(ctx, token, nil)
	if err != nil {
		return nil, err
	}
	rec := P(p).Ledger()
	if rec.State != string(StateProposed) {
		return nil, ErrNotPending
	}
	if !rec.ExpiresAt.After(now) {
		return nil, ErrExpired
	}
	return p, nil
}

// ExecutionQuestion is what user-management is asked about r with these approvers.
func (r *Record) ExecutionQuestion(principals []string, sessions []ApproverSession) ExecutionRequest {
	req := ExecutionRequest{ProposalToken: r.Token, Kind: Kind(r.Kind), Impact: r.Impact, TargetCount: r.TargetCount,
		ProposerPrincipal: r.ProposerSub, ProposerClient: r.ProposerClient, Approvers: principals, ApproverSessions: sessions}
	if r.ProposerSid != nil {
		req.ProposerSid = *r.ProposerSid
	}
	return req
}

// RefusedByPolicy is a decision that ends the proposal, with the reasons to store.
type RefusedByPolicy struct{ Reasons []string }

func (e *RefusedByPolicy) Error() string { return "the agent policy refuses the proposal" }

func refusedByPolicy(dec ExecutionDecision) error {
	if dec.Verdict == VerdictApprove {
		return nil
	}
	reasons := PersistedReasons(dec.Reasons)
	if dec.Verdict == VerdictAuto {
		reasons = append(reasons, ReasonAutoNotAvailable)
	}
	return &RefusedByPolicy{Reasons: reasons}
}

func (r *Record) checkApprover(dec ExecutionDecision, approver Approver, now time.Time) error {
	if !slices.Contains(dec.ValidApprovers, approver.Principal) {
		return ErrNotAnApprover
	}
	if err := CheckStepUp(approver, dec.StepUp, now); err != nil {
		return err
	}
	// Enforce independent review from the stored client even if an older
	// user-management pod answers with the tenant's self-confirmation rule.
	if approver.Principal == r.ProposerSub &&
		(r.ProposerClient == auth.ConsoleAssistantClientID || !dec.AllowSelfConfirm || dec.RequiredApprovals > 1) {
		return ErrSelfApproval
	}
	return nil
}

// CheckFinal judges the decision asked again as the last act before the effect commits. It only
// reads memory, so it may follow a commit-point decision (CommitPoint). required is what the
// approvals were counted against; a policy that now asks for another number is a concurrent change.
func (r *Record) CheckFinal(dec ExecutionDecision, approver Approver, approvals []Approval, required int, now time.Time) error {
	if err := refusedByPolicy(dec); err != nil {
		return err
	}
	if err := r.checkApprover(dec, approver, now); err != nil {
		return err
	}
	if dec.RequiredApprovals < 1 || dec.RequiredApprovals != required ||
		Tally(approvals, dec.ValidApprovers, r.ProposerSub, dec.RequiredApprovals, dec.AllowSelfConfirm, dec.StepUp, now) < dec.RequiredApprovals {
		return ErrConcurrentApproval
	}
	if !r.ExpiresAt.After(now) {
		return ErrExpired
	}
	return nil
}

// FinalSet is CheckFinal and ExecutedSet for an effect whose decision was asked BEFORE its
// transaction: called with the proposal's row locked, so a second factor or an expiry that ran out
// while the transaction waited for its locks no longer counts.
func (r *Record) FinalSet(dec ExecutionDecision, approver Approver, approvals []Approval, required int, resultRef string, now time.Time) (map[string]any, error) {
	if err := r.CheckFinal(dec, approver, approvals, required, now); err != nil {
		return nil, err
	}
	return r.ExecutedSet(approver, approvals, required, resultRef, now)
}

// ExecutedSet is what the transition to EXECUTED writes, consuming the final approval.
func (r *Record) ExecutedSet(approver Approver, approvals []Approval, required int, resultRef string, now time.Time) (map[string]any, error) {
	raw, err := json.Marshal(approvals)
	if err != nil {
		return nil, err
	}
	return map[string]any{"decided_at": now, "decided_by": approver.Principal, "executed_at": now, "result_ref": resultRef,
		"approvals": datatypes.JSON(raw), "revision": r.Revision + 1, "required_approvals": required}, nil
}

// Execute carries out p under its final approval. It must ask the decision again (CheckFinal) and
// consume the proposal in the transaction that commits the effect. willRetry says the caller
// decides again on ErrNotPending, so that attempt did not end the proposal.
type Execute[T any] func(ctx context.Context, p *T, approvals []Approval, required int, willRetry bool) (*T, error)

// Approve records approver's approval of the proposal token, bound to digest.
//
// The order is the contract:
//
//  1. the proposal must still be PROPOSED, inside its expiry, and its stored digest must equal the
//     one the approver was shown;
//  2. collect previous approvers with their stored sign-ins and the caller with their current sign-in;
//  3. user-management is asked, under the APPROVER'S own token and with no cache, whether the
//     proposal may still go ahead: the original client, the proposer's standing and every counted
//     approver's standing, under the current policy. A refusal ends the proposal as REFUSED;
//  4. an approver whose fresh approval from the SAME sign-in is stored is answered unchanged;
//     otherwise their entry is replaced after the checks. The approver must be valid, with a second
//     factor fresh by the policy's measure, and may be the proposer only when the policy allows
//     self-confirmation of a single-approval proposal;
//  5. the final approval executes with the decision asked again; earlier approvals are recorded
//     with a compare-and-set on the row's revision.
func (b Book[T, P]) Approve(ctx context.Context, approver Approver, token, digest string, execute Execute[T]) (*T, error) {
	for attempt := 0; ; attempt++ {
		p, err := b.approveOnce(ctx, approver, token, digest, execute, attempt == 0)
		if !errors.Is(err, errLandedFirst) {
			return p, err
		}
		if attempt > 0 {
			return nil, ErrConcurrentApproval
		}
		// Another decision landed first: decide again on what is there now.
	}
}

var errLandedFirst = errors.New("another decision landed first")

func landedFirst(err error) error {
	if errors.Is(err, ErrNotPending) {
		return errLandedFirst
	}
	return err
}

func (b Book[T, P]) approveOnce(ctx context.Context, approver Approver, token, digest string, execute Execute[T], willRetry bool) (*T, error) {
	p, err := b.Pending(ctx, token, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	rec := P(p).Ledger()
	if !DigestEqual(rec.Digest, digest) {
		return nil, ErrDigestMismatch
	}
	approvals, err := ParseApprovals(rec.Approvals)
	if err != nil {
		return nil, err
	}
	sessions := slices.DeleteFunc(ApproverSessions(approvals), func(s ApproverSession) bool { return s.Principal == approver.Principal })
	if approver.Sid != "" {
		sessions = append(sessions, ApproverSession{Principal: approver.Principal, Sid: approver.Sid})
	}
	principals := Principals(approvals)
	if !slices.Contains(principals, approver.Principal) {
		principals = append(principals, approver.Principal)
	}
	if b.Decider == nil {
		return nil, ErrPolicyUnavailable
	}
	dec, err := b.Decider.Execution(ctx, rec.ExecutionQuestion(principals, sessions))
	// The decision is a remote call, so the window and step-up are judged when the approval is
	// written, not when the request arrived.
	now := time.Now().UTC()
	if !rec.ExpiresAt.After(now) {
		return nil, ErrExpired
	}
	if err != nil {
		return nil, DecisionError(err)
	}
	var refused *RefusedByPolicy
	if errors.As(refusedByPolicy(dec), &refused) {
		return b.End(ctx, rec.Token, StateRefused, approver.Principal, nil, refused.Reasons, now)
	}
	if !slices.Contains(dec.ValidApprovers, approver.Principal) {
		return nil, ErrNotAnApprover
	}
	for _, a := range approvals {
		if a.Sub == approver.Principal && auth.SameSession(auth.SessionID(a.Sid), auth.SessionID(approver.Sid)) && auth.StepUpFreshAt(a.Amr, a.MfaTime, dec.StepUp, now) {
			// Nothing to write; answer what is stored NOW, not the row read before the remote
			// decision, which a concurrent decision may have moved on.
			return b.ByToken(ctx, rec.Token, nil)
		}
	}
	if err := rec.checkApprover(dec, approver, now); err != nil {
		return nil, err
	}
	next := slices.DeleteFunc(slices.Clone(approvals), func(a Approval) bool { return a.Sub == approver.Principal })
	next = append(next, Approval{Sub: approver.Principal, Sid: approver.Sid, Amr: approver.Amr, MfaTime: approver.MfaTime, At: now})
	final := Tally(next, dec.ValidApprovers, rec.ProposerSub, dec.RequiredApprovals, dec.AllowSelfConfirm, dec.StepUp, now) >= dec.RequiredApprovals
	if !rec.shown(approver, len(approvals), dec.RequiredApprovals, final) {
		// Another approval landed, or the policy asks for another number, since this person was shown
		// the proposal: what they confirmed is not what their approval would now do.
		if dec.RequiredApprovals != rec.RequiredApprovals {
			// The stored number is what a reloaded page shows.
			if err := RecordApproval(b.DB(ctx), new(T), rec.Token, rec.Revision, approvals, dec.RequiredApprovals, now); err != nil {
				return nil, landedFirst(err)
			}
		}
		return nil, ErrConcurrentApproval
	}
	if final {
		done, err := execute(ctx, p, next, dec.RequiredApprovals, willRetry)
		return done, landedFirst(err)
	}
	if err := RecordApproval(b.DB(ctx), new(T), rec.Token, rec.Revision, next, dec.RequiredApprovals, now); err != nil {
		return nil, landedFirst(err)
	}
	return b.ByToken(ctx, rec.Token, nil)
}

// shown reports whether a's page showed what holds now. A caller that says how many approvals were
// needed is held to both numbers; one that does not, only when its approval is final (toldFinal).
func (r *Record) shown(a Approver, approvals, required int, final bool) bool {
	if a.RequiredSeen == nil {
		return !final || r.toldFinal(a.ApprovalsSeen)
	}
	return *a.RequiredSeen == required && a.ApprovalsSeen != nil && *a.ApprovalsSeen == approvals
}

// toldFinal reports whether a page that showed seen approvals told the person that the next one
// carries the proposal out. A caller that does not say what it showed is trusted for the kinds an
// earlier release approved without it.
func (r *Record) toldFinal(seen *int) bool {
	shown := 0
	switch {
	case seen != nil:
		shown = *seen
	case r.Kind != string(KindBulkChange) && r.Kind != string(KindIntentPublish):
		return true
	}
	return shown+1 >= r.RequiredApprovals
}

// DecisionError keeps a refusal of the caller's own standing and hides every other failure to decide.
func DecisionError(err error) error {
	if errors.Is(err, auth.ErrForbidden) {
		return err
	}
	return ErrPolicyUnavailable
}

// Reject ends the proposal token as REJECTED by person, with an optional note. A rejection only
// stops something, so it needs no step-up and no policy read.
func (b Book[T, P]) Reject(ctx context.Context, person Approver, token string, note *string) (*T, error) {
	if err := checkText("note", note, MaxRejectNote); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	p, err := b.Pending(ctx, token, now)
	if err != nil {
		return nil, err
	}
	return b.End(ctx, P(p).Ledger().Token, StateRejected, person.Principal, note, nil, now)
}

// End moves a PROPOSED proposal to a terminal state through the one conditional transition, and
// returns it.
func (b Book[T, P]) End(ctx context.Context, token string, to State, by string, note *string, reasons []string, now time.Time) (*T, error) {
	set := map[string]any{"decided_at": now, "decided_by": by}
	if note != nil {
		set["note"] = *note
	}
	if reasons != nil {
		raw, err := json.Marshal(PersistedReasons(reasons))
		if err != nil {
			return nil, err
		}
		set["reasons"] = datatypes.JSON(raw)
	}
	if err := Transition(b.DB(ctx), new(T), token, StateProposed, to, now, set); err != nil {
		return nil, err
	}
	return b.ByToken(ctx, token, nil)
}
