// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package actiongate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/conflict"

	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// THE CEREMONY, once. Every area that keeps a proposal ledger records what an agent asks in the same
// steps, after the policy's answer. The area adds only what its action IS and how it is built.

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

// Bounds of the text an agent sends.
const (
	MaxRequestId = 128
	MaxRationale = 2048
)

// Outcome statuses of a proposal request.
const (
	StatusDryRun   = "DRY_RUN"
	StatusPending  = "PENDING_APPROVAL"
	StatusRefused  = "REFUSED"
	StatusExisting = "EXISTING"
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
	if err := CheckExpectedDigest(ask.ExpectedDigest, ask.Digest); err != nil {
		return nil, err
	}
	if b.Decider == nil {
		return nil, ErrPolicyUnavailable
	}
	dec, err := b.Decider.Actuation(ctx, ActuationRequest{Kind: ask.Kind, Impact: ask.Impact, TargetCount: ask.TargetCount})
	if err != nil {
		return nil, DecisionError(err)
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
	if !DigestEqual(rec.Digest, ask.Digest) {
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

// DecisionError keeps a refusal of the caller's own standing and hides every other failure to decide.
func DecisionError(err error) error {
	if errors.Is(err, auth.ErrForbidden) {
		return err
	}
	return ErrPolicyUnavailable
}
