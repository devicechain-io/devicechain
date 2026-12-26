// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package actiongate

import (
	"encoding/json"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// The GraphQL face of a proposal, once: an area's AgentProposal resolver embeds View and adds only
// the fields its own action has.

// View resolves the fields every area's AgentProposal type serves.
type View struct {
	record  *Record
	created time.Time
}

// ViewOf is the view of r, stored at created.
func ViewOf(r *Record, created time.Time) View { return View{record: r, created: created} }

func rfc3339(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func rfc3339Ptr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := rfc3339(*t)
	return &s
}

func (v View) Token() string   { return v.record.Token }
func (v View) Kind() string    { return v.record.Kind }
func (v View) State() string   { return v.record.State }
func (v View) Payload() string { return string(v.record.Payload) }
func (v View) Targets() []string {
	var out []string
	if err := json.Unmarshal(v.record.TargetSet, &out); err != nil || out == nil {
		return []string{}
	}
	return out
}
func (v View) Digest() string            { return v.record.Digest }
func (v View) Impact() string            { return v.record.Impact }
func (v View) TargetCount() int32        { return int32(v.record.TargetCount) }
func (v View) ProposerPrincipal() string { return v.record.ProposerSub }
func (v View) ProposerClient() string    { return v.record.ProposerClient }
func (v View) ClientAttested() bool      { return v.record.ClientAttested }
func (v View) Rationale() *string        { return v.record.Rationale }
func (v View) PolicyVersion() int32      { return int32(v.record.PolicyVersion) }
func (v View) RequiredApprovals() int32  { return int32(v.record.RequiredApprovals) }
func (v View) Approvals() []ApprovalView {
	approvals, err := ParseApprovals(v.record.Approvals)
	out := make([]ApprovalView, 0, len(approvals))
	if err != nil {
		return out
	}
	for _, a := range approvals {
		out = append(out, ApprovalView{a: a})
	}
	return out
}
func (v View) Reasons() []string  { return v.record.ReasonCodes() }
func (v View) CreatedAt() string  { return rfc3339(v.created) }
func (v View) ExpiresAt() string  { return rfc3339(v.record.ExpiresAt) }
func (v View) DecidedAt() *string { return rfc3339Ptr(v.record.DecidedAt) }
func (v View) DecidedBy() *string { return v.record.DecidedBy }
func (v View) Note() *string      { return v.record.Note }
func (v View) ResultRef() *string { return v.record.ResultRef }

// ApprovalView resolves AgentProposalApproval.
type ApprovalView struct{ a Approval }

func (v ApprovalView) Principal() string  { return v.a.Sub }
func (v ApprovalView) ApprovedAt() string { return rfc3339(v.a.At) }

// OutcomeView resolves the fields every area's proposal outcome serves, but the proposal itself.
type OutcomeView struct {
	status, verdict, digest string
	required, targets       int
	reasons                 []string
	expires                 *time.Time
}

// View is the outcome's GraphQL face.
func (o *Outcome[T]) View() OutcomeView {
	return OutcomeView{status: o.Status, verdict: string(o.Verdict), digest: o.Digest, required: o.RequiredApprovals,
		targets: o.TargetCount, reasons: o.Reasons, expires: o.ExpiresAt}
}

func (v OutcomeView) Status() string           { return v.status }
func (v OutcomeView) Verdict() string          { return v.verdict }
func (v OutcomeView) RequiredApprovals() int32 { return int32(v.required) }
func (v OutcomeView) Reasons() []string {
	if v.reasons == nil {
		return []string{}
	}
	return v.reasons
}
func (v OutcomeView) Digest() string     { return v.digest }
func (v OutcomeView) ExpiresAt() *string { return rfc3339Ptr(v.expires) }
func (v OutcomeView) TargetCount() int32 { return int32(v.targets) }

// Search narrows a page of an area's ledger. Kinds are those the reader may see; none sees none.
type Search struct {
	State *string
	Kind  *string
	Kinds []string
}

// Filter is s as a query over agent_proposals. viewer, when non-nil, restricts it to that agent's
// own proposals.
func (s Search) Filter(viewer *Proposer) (func(*gorm.DB) *gorm.DB, error) {
	if s.State != nil && !State(*s.State).Valid() {
		return nil, fmt.Errorf("unknown proposal state %q", *s.State)
	}
	return func(q *gorm.DB) *gorm.DB {
		q = q.Where("agent_proposals.kind IN ?", s.Kinds)
		if viewer != nil {
			q = q.Where("agent_proposals.proposer_client = ? AND agent_proposals.proposer_sub = ?", viewer.Client, viewer.Principal)
		}
		if s.State != nil {
			q = q.Where("agent_proposals.state = ?", *s.State)
		}
		if s.Kind != nil {
			q = q.Where("agent_proposals.kind = ?", *s.Kind)
		}
		return q
	}, nil
}
