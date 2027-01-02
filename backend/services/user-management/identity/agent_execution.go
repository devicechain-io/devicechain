// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-user-management/agentpolicy"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// The PROPOSAL-BOUND decisions (agentic actions, S3): what an owning area asks when an agent's
// proposal is stored, and again when a person approves it.
//
// 🔴 THE APPROVAL-TIME QUESTION IS NOT THE PROPOSAL-TIME QUESTION ASKED AGAIN. Under the approving
// person's console token the client id is empty, so re-running agentActuationDecision would check
// nobody's client. agentExecutionDecision is told, by the area, the ORIGINAL client and proposer
// recorded on the proposal and the approvers counted so far, and answers from this service's own
// records, read from ONE read snapshot of this service's database. Two facts are outside it:
// the proposer and approvers' sign-in records (NATS KV, each read once before the snapshot) and the
// instance switch (process configuration). The decision combines these facts:
//
//   - the tenant itself: enabled and not being purged;
//   - the three switches and the policy, with the original client's allowlisting (K1/K2/K3);
//   - the proposer's standing: their sign-in still open, still a member holding the write the
//     proposal was derived from, and the original client still one the tenant admits for them
//     (for an agent service account: the account still enabled, still an agent, still holding
//     the write). A proposer who has lost any of that has a dead proposal;
//   - EVERY counted approver's standing, not only the caller's: still an enabled, unscoped member
//     with an active second factor, in an approver role, holding the write. A first approval by
//     someone who has since lost the role no longer counts. Their named sign-in must remain open
//     under the identity's current epoch;
//   - how many approvals the CURRENT policy requires, and the step-up it requires.

// Reasons of the proposal-bound decision, beside agentpolicy's.
const (
	// ReasonProposerStanding is the coarse form of the PROPOSER_* reasons below, answered to a
	// caller who is neither the proposer nor an agent administrator.
	ReasonProposerStanding      = "PROPOSER_NOT_IN_STANDING"
	ReasonProposerSessionEnded  = "PROPOSER_SESSION_ENDED"
	ReasonProposerNotMember     = "PROPOSER_NOT_A_MEMBER"
	ReasonProposerScoped        = "PROPOSER_SCOPED"
	ReasonProposerLostAuthority = "PROPOSER_LOST_AUTHORITY"
	ReasonProposerClientRefused = "PROPOSER_CLIENT_REFUSED"
)

// MaxExecutionApprovers bounds the approvers one execution decision is asked about.
const MaxExecutionApprovers = 10

// maxApproverPrincipalLen is the identity email column's size (iam.Identity.Email size:256),
// shared by proposers. It counts CHARACTERS, as varchar(256) does: a canonical email may
// carry a non-ASCII local part, so a byte cap would refuse a principal the store accepts.
// Service-account subjects are at most 144 characters (16-character prefix + 128-character
// account token), so no real principal is longer.
const maxApproverPrincipalLen = 256

// kindActScope is the act:* scope a proposal of each kind is derived through.
var kindActScope = map[agentpolicy.Kind]string{
	agentpolicy.KindAlarmAck:      auth.ScopeActAlarms,
	agentpolicy.KindAlarmClear:    auth.ScopeActAlarms,
	agentpolicy.KindCommandSend:   auth.ScopeActCommands,
	agentpolicy.KindCommandBatch:  auth.ScopeActCommands,
	agentpolicy.KindRuleChangeset: auth.ScopeActRules,
	agentpolicy.KindRolloutCreate: auth.ScopeActUpdates,
	agentpolicy.KindAnnotation:    auth.ScopeActAnnotate,
	agentpolicy.KindBulkChange:    auth.ScopeActBulkChanges,
	agentpolicy.KindIntentPublish: auth.ScopeActIntents,
}

// KindWriteAuthorities is what an action of kind needs: the authorities its approvers must hold,
// and the only ones under which its execution decision may be asked.
func KindWriteAuthorities(kind agentpolicy.Kind) ([]auth.Authority, bool) {
	need, ok := kindSource[kind]
	return need, ok
}

// ActuationDetail are the figures a gate needs beside the actuation verdict.
type ActuationDetail struct {
	Expiry         time.Duration
	ActionsPerHour int
	ClientAttested bool
}

// AgentActuationDetail answers the figures beside agentActuationDecision's verdict for the
// caller's own client, read under the same rules (an agent's token only). policyVersion is the
// version the verdict was made under: a policy published in between is an error, so the figures
// never come from a different policy than the verdict.
func (m *Manager) AgentActuationDetail(ctx context.Context, claims *auth.Claims, kind agentpolicy.Kind, policyVersion int) (ActuationDetail, error) {
	if !holdsProposalAuthority(claims) {
		return ActuationDetail{}, fmt.Errorf("%w: agentActuationDecision answers only an agent's token", auth.ErrForbidden)
	}
	var result ActuationDetail
	err := m.iam.ReadSnapshot(ctx, func(ctx context.Context) error {
		suspended, off, doc, version, err := m.publishedPolicy(ctx, claims.Tenant)
		if err != nil {
			return err
		}
		live, err := m.tenantLive(ctx, claims.Tenant)
		if err != nil {
			return err
		}
		// The instance switch is process configuration, outside the database snapshot.
		if !m.agentActuation || suspended || !live || off || !doc.ActuationOn() {
			return errors.New(errActRefused)
		}
		if version != policyVersion {
			return errors.New("the agent policy changed while it was being read; ask again")
		}
		attested, err := m.clientAttested(ctx, claims.ClientId)
		if err != nil {
			return err
		}
		result = ActuationDetail{
			Expiry: doc.ExpiryFor(kind), ActionsPerHour: doc.ActionsPerHourFor(kind), ClientAttested: attested,
		}
		return nil
	})
	return result, err
}

// ApproverSession names the sign-in that gave a principal's approval.
type ApproverSession struct{ Principal, Sid string }

// ExecutionRequest is what the owning area recorded on a proposal, and who has approved it.
type ExecutionRequest struct {
	ApproverSessions  []ApproverSession
	Kind              agentpolicy.Kind
	Impact            agentpolicy.Impact
	TargetCount       int
	GroupTokens       []string
	Command           string
	ProposerPrincipal string
	ProposerClient    string
	ProposerSid       string
	Approvers         []string
}

// ExecutionDecision is the proposal-bound verdict.
type ExecutionDecision struct {
	ActuationGeneration int
	agentpolicy.Decision
	// ValidApprovers are current approvers whose named sign-ins remain open under the current epoch.
	ValidApprovers []string
	// StepUp is the second-factor freshness an approval needs under the current policy.
	StepUp auth.StepUp
	// AllowSelfConfirm is whether the proposer may be the single approver: only when the policy
	// allows it, the verdict needs one approval, and the impact is NORMAL.
	AllowSelfConfirm bool
}

// AgentExecutionDecision answers agentExecutionDecision. The caller must be a PERSON (never an
// agent-origin token) holding the raw write authority of the kind; the resolver enforces that
// before this is reached. It reads everything now, with no cache, and a store error is returned
// rather than answered: an error is a refusal.
func (m *Manager) AgentExecutionDecision(ctx context.Context, claims *auth.Claims, req ExecutionRequest) (ExecutionDecision, error) {
	if claims == nil || auth.IsAgentOrigin(claims) {
		return ExecutionDecision{}, fmt.Errorf("%w: agentExecutionDecision answers only a person's own session", auth.ErrForbidden)
	}
	need, ok := kindSource[req.Kind]
	if !ok {
		return ExecutionDecision{Decision: agentpolicy.Decision{Verdict: agentpolicy.VerdictRefuse, Reasons: []string{agentpolicy.ReasonUnknownKind}}}, nil
	}
	for _, w := range need {
		if !claims.HasAuthority(w) {
			return ExecutionDecision{}, auth.ErrForbidden
		}
	}
	if req.ProposerPrincipal == "" || req.ProposerClient == "" {
		return ExecutionDecision{}, errors.New("the proposer's principal and client are required")
	}
	if utf8.RuneCountInString(req.ProposerPrincipal) > maxApproverPrincipalLen {
		return ExecutionDecision{}, fmt.Errorf("proposer session principal is malformed: maximum principal length is %d characters", maxApproverPrincipalLen)
	}
	// Service-account proposers need no sid. Any supplied sid must have the same canonical
	// form as an approver's, even when the proposer's standing will not read its session.
	if req.ProposerSid != "" {
		if _, err := uuid.Parse(req.ProposerSid); len(req.ProposerSid) != 36 || err != nil {
			return ExecutionDecision{}, errors.New("proposer session sid is malformed: must be empty or a canonical 36-character UUID")
		}
	}
	if len(req.Approvers) > MaxExecutionApprovers {
		return ExecutionDecision{}, fmt.Errorf("at most %d approvers may be named", MaxExecutionApprovers)
	}
	if len(req.ApproverSessions) > MaxExecutionApprovers {
		return ExecutionDecision{}, fmt.Errorf("at most %d approver sessions may be named", MaxExecutionApprovers)
	}
	named := map[string]bool{}
	for _, s := range req.ApproverSessions {
		if s.Principal == "" || s.Sid == "" || named[s.Principal] || !slices.Contains(req.Approvers, s.Principal) {
			return ExecutionDecision{}, errors.New("approver sessions require distinct named approvers and non-empty principal and sid")
		}
		// A sid is minted by uuid.NewString, so only the canonical 36-character form is one; the
		// length test also refuses the urn:, braced and undashed forms uuid.Parse accepts.
		if _, err := uuid.Parse(s.Sid); utf8.RuneCountInString(s.Principal) > maxApproverPrincipalLen || len(s.Sid) != 36 || err != nil {
			return ExecutionDecision{}, errors.New("approver session principal or sid is malformed")
		}
		named[s.Principal] = true
	}
	// KV is outside the database snapshot. Carry errors into the standing checks so
	// earlier policy refusals keep precedence.
	var rec *sessionRecord
	var recErr error
	if !strings.HasPrefix(req.ProposerPrincipal, auth.ServiceAccountSubjectPrefix) && req.ProposerSid != "" {
		if err := ctx.Err(); err != nil {
			return ExecutionDecision{}, err
		}
		rec, recErr = m.loadSession(auth.SessionID(req.ProposerSid), req.ProposerPrincipal)
	}
	records := map[string]*sessionRecord{}
	recordErrors := map[string]error{}
	for _, s := range req.ApproverSessions {
		if s.Principal == req.ProposerPrincipal && auth.SameSession(auth.SessionID(s.Sid), auth.SessionID(req.ProposerSid)) &&
			!strings.HasPrefix(s.Principal, auth.ServiceAccountSubjectPrefix) {
			// Self-confirmation can name the proposer's same sign-in; read it only once.
			records[s.Principal], recordErrors[s.Principal] = rec, recErr
		} else {
			if err := ctx.Err(); err != nil {
				return ExecutionDecision{}, err
			}
			records[s.Principal], recordErrors[s.Principal] = m.loadSession(auth.SessionID(s.Sid), s.Principal)
		}
	}
	var result ExecutionDecision
	err := m.iam.ReadSnapshot(ctx, func(ctx context.Context) error {
		tenant := claims.Tenant
		suspended, off, doc, version, generation, err := m.publishedPolicyState(ctx, tenant)
		if err != nil {
			return err
		}
		live, err := m.tenantLive(ctx, tenant)
		if err != nil {
			return err
		}
		// The instance switch is process configuration, outside the database snapshot.
		st := agentpolicy.State{InstanceEnabled: m.agentActuation, OperatorSuspended: suspended || !live, TenantActuationOff: off, Policy: doc, Version: version}
		preq := agentpolicy.Request{
			Kind: req.Kind, Impact: req.Impact, TargetCount: req.TargetCount, GroupTokens: req.GroupTokens,
			Command: req.Command, Client: req.ProposerClient,
		}
		out := ExecutionDecision{ActuationGeneration: generation, ValidApprovers: []string{}}
		// The cheap checks first, as though approvers were plentiful.
		st.EligibleApprovers = 2
		if pre := agentpolicy.Decide(st, preq); pre.Verdict == agentpolicy.VerdictRefuse {
			out.Decision = pre
			result = out
			return nil
		}
		if reason, err := m.proposerStanding(ctx, tenant, req, rec, recErr); err != nil {
			return err
		} else if reason != "" {
			// Why another principal lost standing is theirs (and an agent administrator's) to read;
			// an approver who only needs the yes/no is told the coarse reason.
			if claims.Username != req.ProposerPrincipal && !claims.HasAuthority(auth.AgentAdmin) {
				reason = ReasonProposerStanding
			}
			out.Decision = agentpolicy.Decision{Verdict: agentpolicy.VerdictRefuse, Reasons: []string{reason}, PolicyVersion: version}
			result = out
			return nil
		}
		if preq.Attested, err = m.clientAttested(ctx, req.ProposerClient); err != nil {
			return err
		}
		roles := doc.ApproverRoles()
		exclude, err := m.excludedApprover(ctx, req.ProposerClient, req.ProposerPrincipal)
		if err != nil {
			return err
		}
		if st.EligibleApprovers, err = m.eligibleApprovers(ctx, tenant, roles, need, exclude); err != nil {
			return err
		}
		out.Decision = agentpolicy.Decide(st, preq)
		if out.Verdict == agentpolicy.VerdictRefuse {
			result = out
			return nil
		}
		seen := map[string]bool{}
		for _, p := range req.Approvers {
			if p == "" || seen[p] {
				continue
			}
			seen[p] = true
			ok, err := m.approverStanding(ctx, tenant, p, roles, need)
			if err == nil && ok {
				ok, err = m.approverSessionLive(ctx, tenant, p, records[p], recordErrors[p], exclude)
			}
			if err != nil {
				return err
			}
			if ok {
				out.ValidApprovers = append(out.ValidApprovers, p)
			}
		}
		impact := req.Impact
		if impact == "" {
			impact = agentpolicy.ImpactNormal
		}
		out.StepUp = auth.StepUp{MaxAge: doc.StepUpMaxAge(), AcceptRecoveryCodes: doc.AcceptRecoveryCodes()}
		out.AllowSelfConfirm = exclude == nil && doc.SelfConfirmAllowed() && out.RequiredApprovals == 1 && impact == agentpolicy.ImpactNormal
		result = out
		return nil
	})
	return result, err
}

// tenantLive answers whether tenant is live NOW: its row present, enabled and not being purged.
// A tenant that is not is suspended for a proposer of every kind and for every approver. The
// token endpoint refuses such a tenant, but a token minted earlier lives on, so the decision reads
// the row itself. It is reported as the operator's suspension because disabling and purging a
// tenant are operator actions.
func (m *Manager) tenantLive(ctx context.Context, tenant string) (bool, error) {
	t, err := m.iam.TenantByToken(ctx, tenant)
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return false, nil
	case err != nil:
		return false, err
	default:
		return t.Enabled && !t.PurgeState.Deleted(), nil
	}
}

// proposalOf is the proposal authority a proposal of kind is derived as.
func proposalOf(kind agentpolicy.Kind) (string, bool) {
	scope, ok := kindActScope[kind]
	if !ok {
		return "", false
	}
	c, ok := auth.ActScopeCeiling(scope)
	if !ok || len(c) != 1 {
		return "", false
	}
	return c[0], true
}

// proposerStanding answers whether the proposer of req could still make the proposal now, with
// the reason it could not ("" when it could). A store error is returned.
func (m *Manager) proposerStanding(ctx context.Context, tenant string, req ExecutionRequest, rec *sessionRecord, recErr error) (string, error) {
	scope := kindActScope[req.Kind]
	proposal, ok := proposalOf(req.Kind)
	if !ok {
		return agentpolicy.ReasonUnknownKind, nil
	}
	if strings.HasPrefix(req.ProposerPrincipal, auth.ServiceAccountSubjectPrefix) {
		return m.serviceAccountProposerStanding(ctx, tenant, req, scope, proposal)
	}
	sid := auth.SessionID(req.ProposerSid)
	if sid == "" {
		// A person's agent token always names its grant session; a proposal without one cannot be
		// tied to a sign-in that is still open.
		return ReasonProposerSessionEnded, nil
	}
	if recErr != nil {
		if errors.Is(recErr, errSessionEnded) {
			return ReasonProposerSessionEnded, nil
		}
		return "", recErr
	}
	id, err := m.iam.IdentityByEmail(ctx, req.ProposerPrincipal)
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return ReasonProposerSessionEnded, nil
	case err != nil:
		return "", err
	case !id.Enabled:
		return ReasonProposerSessionEnded, nil
	}
	// 🔴 THE RECORD EXISTING IS NOT ENOUGH. A rotation of the identity's epoch (a password or MFA
	// reset, an enrolment, a disable) ends every credential minted before it, but deleting the
	// sign-in's record is best-effort, so the sign-in is live only while it was started under the
	// epoch the identity holds NOW. A record from a build before the field existed has none and
	// is refused: fail closed, and the person signs in again and the agent proposes again.
	if rec.Epoch == "" || id.SessionEpoch == "" || rec.Epoch != id.SessionEpoch {
		return ReasonProposerSessionEnded, nil
	}
	if isSuperuser(id) {
		// A superuser's grant is refused every act:* scope; an operator acts in a tenant through a
		// membership like anyone else.
		return ReasonProposerNotMember, nil
	}
	mem := findMembership(id.Memberships, tenant)
	if mem == nil || !mem.Enabled {
		return ReasonProposerNotMember, nil
	}
	_, authorities, anchors, signIn, err := m.resolveTenantGrantRecord(ctx, rec, id, tenant, mem, false)
	if err != nil {
		if errors.Is(err, errTenantAccessDenied) || errors.Is(err, errSessionEnded) {
			return ReasonProposerNotMember, nil
		}
		return "", err
	}
	if anchors.IsScoped() {
		return ReasonProposerScoped, nil
	}
	if oerr := m.admitActScopes(ctx, tenant, req.ProposerClient, scope, false, false); oerr != nil {
		if oerr.Code == "server_error" {
			return "", errors.New(oerr.Desc)
		}
		return ReasonProposerClientRefused, nil
	}
	if oerr := m.checkActSessionCap(ctx, tenant, signIn); oerr != nil {
		if oerr.Code == "server_error" {
			return "", errors.New(oerr.Desc)
		}
		return ReasonProposerSessionEnded, nil
	}
	ceiling, _ := auth.ActScopeCeiling(scope)
	derived := auth.DeriveProposalAuthorities(effectiveAuthorities(authorities, false), ceiling, false)
	if !slices.Contains(derived, proposal) ||
		(req.ProposerClient == auth.ConsoleAssistantClientID && !holdsAll(authorities, []auth.Authority{auth.AIAssistant})) {
		return ReasonProposerLostAuthority, nil
	}
	return "", nil
}

// serviceAccountProposerStanding is proposerStanding for an agent service account.
func (m *Manager) serviceAccountProposerStanding(ctx context.Context, tenant string, req ExecutionRequest, scope, proposal string) (string, error) {
	acct, err := m.iam.ServiceAccountByClientId(ctx, req.ProposerClient)
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return ReasonProposerNotMember, nil
	case err != nil:
		return "", err
	}
	if acct.TenantId != tenant || !acct.Enabled || !acct.Agent ||
		auth.ServiceAccountSubject(acct.Token) != req.ProposerPrincipal {
		return ReasonProposerNotMember, nil
	}
	if acct.IsScoped() {
		return ReasonProposerScoped, nil
	}
	derived, oerr := m.serviceAccountAuthorities(ctx, acct, false, []string{}, []string{scope})
	if oerr != nil {
		if oerr.Code == "server_error" {
			return "", errors.New(oerr.Desc)
		}
		return ReasonProposerClientRefused, nil
	}
	if !slices.Contains(derived, proposal) {
		return ReasonProposerLostAuthority, nil
	}
	return "", nil
}

// approverStanding answers whether principal is an approver of tenant NOW: an enabled identity
// with an active second factor, an enabled and unscoped membership in one of roles, holding
// every raw authority in need (directly or through "*"). A superuser counts only through such a membership.
// It says nothing about the sign-in an approval was given from: a decision that counts an
// approval asks approverSessionLive as well.
func (m *Manager) approverStanding(ctx context.Context, tenant, principal string, roles []string, need []auth.Authority) (bool, error) {
	if len(roles) == 0 {
		return false, nil
	}
	id, err := m.iam.IdentityByEmail(ctx, principal)
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return false, nil
	case err != nil:
		return false, err
	case !id.Enabled:
		return false, nil
	}
	mem := findMembership(id.Memberships, tenant)
	if mem == nil || !mem.Enabled || mem.IsScoped() {
		return false, nil
	}
	inRole := false
	for _, r := range mem.TenantRoles {
		if slices.Contains(roles, r.Token) {
			inRole = true
			break
		}
	}
	if !inRole {
		return false, nil
	}
	if !holdsAll(mem.TenantAuthorities(), need) {
		return false, nil
	}
	ok, err := m.iam.ApproverCandidates(ctx, []uint{id.ID})
	if err != nil {
		return false, err
	}
	return ok[id.ID], nil
}

// approverSessionLive answers whether the sign-in an approval was given from (rec, loaded from
// KV before the snapshot opened, or recErr) still stands for principal in tenant NOW: the record
// open, started under the identity's CURRENT session epoch, and still admitted to tenant. It is the
// proposer's rule (proposerStanding) applied to an approver.
//
// 🔴 A STORED APPROVAL BELONGS TO ONE SIGN-IN. Signing out, a password or second-factor reset,
// an enrolment or disabling the identity ends it, and a later sign-in cannot revive it: the person
// approves again. An approver named with no sign-in (an approval recorded before approvals were
// bound) never counts. What this cannot see is a role removed and granted back while one sign-in
// stays open; only a per-principal authorization generation would, and none was built.
func (m *Manager) approverSessionLive(ctx context.Context, tenant, principal string, rec *sessionRecord, recErr error, exclude *iam.Identity) (bool, error) {
	id, err := m.iam.IdentityByEmail(ctx, principal)
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return false, nil
	case err != nil:
		return false, err
	case !id.Enabled || (exclude != nil && id.ID == exclude.ID):
		return false, nil
	}
	if recErr != nil {
		if errors.Is(recErr, errSessionEnded) {
			return false, nil
		}
		return false, recErr
	}
	if rec == nil || rec.Epoch == "" || id.SessionEpoch == "" || rec.Epoch != id.SessionEpoch {
		return false, nil
	}
	if _, err := m.admitTenantRecord(ctx, rec, id, tenant, false); err != nil {
		if errors.Is(err, errTenantAccessDenied) || errors.Is(err, errSessionEnded) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}
