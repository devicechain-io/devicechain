// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/handoff"
	handoffidentity "github.com/devicechain-io/dc-microservice/handoff/identity"
	"github.com/devicechain-io/dc-microservice/handoff/identity/workload"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	holdPending = "PENDING"
	holdPlace   = "PLACE"
	holdExtend  = "EXTEND"
	holdLoss    = "HOLDER_LOSS"
	holdJoin    = "MEMBERSHIP"
	holdPurge   = "PURGE"
	holdRepair  = "REPAIR"
)

var (
	// ErrHoldProofExpired lets a verifier report a stricter validity window.
	ErrHoldProofExpired = errors.New("control hold drain expired")
	errHoldChanged      = errors.New("control hold changed during preparation")
	errHoldCancelled    = errors.New("control hold cancelled, retry with a new request ID")
)

type holdIntent struct {
	TenantId                       string `gorm:"primaryKey"`
	RequestID                      string `gorm:"primaryKey"`
	Phase                          string
	StartedAt                      time.Time
	Request, Seal, Drain, Decision []byte
	Blockers                       *int64
	Reopened                       bool
}

func (holdIntent) TableName() string { return "control_hold_intents" }
func (holdIntent) AuditExempt() bool { return true }

// The canonical, tenant-private input. The seal separately binds the original
// principal and token scope. Never persist a bearer credential for a retry.
type holdRequest struct {
	Operation, Token, ScopeKind, ScopeRef, Reason string
	Target                                        ControlScope
	Path                                          string
	Line                                          uint
	Points                                        []byte
	Lease, Previous                               time.Time
	Anchors                                       rdb.Anchors
	Actor                                         string
	Scoped                                        bool
	Scope                                         []string
}

type holdSeal = handoff.Envelope[handoff.Intent]
type holdProof = handoff.Envelope[handoff.Drained]
type holdAnswer = handoff.Envelope[handoff.Decision]

type holdCoordinates struct {
	Sequence, Erasure int64
	peer              *handoff.Binding
}

// ControlHoldRequest is the local request whose standing and scope must be
// rechecked before signing a seal and again before committing the hold.
type ControlHoldRequest = holdRequest

// ControlHoldEvidence supplies the trusted CD gate view and the credentials
// already obtained from workload registration. Only ReadGate and Prepare may
// perform I/O. Both leave a credential for a seal and a decision behind.
// It must authenticate a fresh primary observation for this tenant in any
// gate state, with an empty RequestID. Authorize rechecks live standing, scope
// and lifecycle, including evidence for holder loss or purge. DrainIssuer
// supplies the trusted issuer and key for a drain's certificate. Any CD pod may
// have signed it, so the producer is the certificate's own, once its workload is
// CD. Those methods and SigningKey use local evidence and refuse missing or
// expired data.
type ControlHoldEvidence interface {
	ReadGate(context.Context) (handoff.Binding, error)
	Prepare(context.Context, handoff.Binding) error
	Authorize(context.Context, ControlHoldRequest, handoff.Binding, time.Time) (bool, error)
	SigningKey(handoff.Binding, handoff.Operation, time.Time) (handoff.Certification, crypto.Signer, error)
	DrainIssuer(handoff.Certification) (string, *rsa.PublicKey, error)
}

type signedHoldAuthority struct{ evidence ControlHoldEvidence }

// ConfigureControlHoldCoordination installs the CD client and its evidence
// provider before serving requests. Ordinary installs leave the feature off.
func (api *Api) ConfigureControlHoldCoordination(gate handoff.Gate, evidence ControlHoldEvidence) {
	if attributeClaimsEnabled && gate != nil && evidence != nil {
		api.holds = holdCoordinator{gate: gate, authority: signedHoldAuthority{evidence}}
	}
}

func (a signedHoldAuthority) Coordinates(ctx context.Context) (holdCoordinates, error) {
	b, err := a.evidence.ReadGate(ctx)
	if err != nil {
		return holdCoordinates{}, err
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || core.IsSystemContext(ctx) || b.Activation.Tenant != tenant || b.RequestID != "" {
		return holdCoordinates{}, errControlDeferred
	}
	return holdCoordinates{Sequence: b.GateSequence, Erasure: b.CDErasureEpoch, peer: &b}, nil
}

func (a signedHoldAuthority) Prepare(ctx context.Context, b handoff.Binding) error {
	return a.evidence.Prepare(ctx, b)
}

func (a signedHoldAuthority) Current(ctx context.Context, req holdRequest, c holdCoordinates, now time.Time) (bool, error) {
	return a.evidence.Authorize(ctx, req, *c.peer, now)
}

func signControlHold[T handoff.Intent | handoff.Decision](source ControlHoldEvidence, b handoff.Binding, op handoff.Operation, body T, now time.Time) (handoff.Envelope[T], error) {
	cert, key, err := source.SigningKey(b, op, now)
	if err != nil {
		return handoff.Envelope[T]{}, err
	}
	return handoffidentity.Sign(key, cert, body, now, cert.ValidUntil)
}

func (a signedHoldAuthority) SignSeal(body handoff.Intent, now time.Time) (holdSeal, error) {
	return signControlHold(a.evidence, body.Binding, handoff.OpSeal, body, now)
}

func (a signedHoldAuthority) SignDecision(body handoff.Decision, now time.Time) (holdAnswer, error) {
	return signControlHold(a.evidence, body.Intent.Binding, handoff.OpDecision, body, now)
}

func (a signedHoldAuthority) Verify(ctx context.Context, proof holdProof, intent handoff.Intent, sealHash handoff.Digest, now time.Time) error {
	if proof.Certificate.Operation != handoff.OpDrained || proof.Certificate.Producer.Workload != controljournal.CommandDelivery {
		return errControlDeferred
	}
	issuer, key, err := a.evidence.DrainIssuer(proof.Certificate)
	if err != nil {
		return err
	}
	_, err = handoffidentity.Verify(ctx, proof, handoffidentity.Expected{
		Issuer: issuer, Key: key, Producer: proof.Certificate.Producer, Audience: controljournal.DeviceManagement,
		Binding: intent.Binding, Intent: intent, SealHash: sealHash,
	}, now, nil)
	return err
}

// Coordinates and Prepare are the ONLY methods allowed to perform I/O. They run
// outside all transactions: Coordinates both before sealing and after drain,
// Prepare before a decision with no Coordinates just before it. Under a lock there
// must be no I/O (including RPC, key refresh or certificate acquisition).
// Current must locally revalidate the supplied coordinates, standing, scope,
// lifecycle and verified holder loss at the locked clock. Missing evidence
// defers. Verify authenticates both signatures, expected workload, audience,
// binding and window. Return ErrHoldProofExpired on expiry.
type holdAuthority interface {
	Coordinates(context.Context) (holdCoordinates, error)
	Prepare(context.Context, handoff.Binding) error
	Current(context.Context, holdRequest, holdCoordinates, time.Time) (bool, error)
	SignSeal(handoff.Intent, time.Time) (holdSeal, error)
	Verify(context.Context, holdProof, handoff.Intent, handoff.Digest, time.Time) error
	SignDecision(handoff.Decision, time.Time) (holdAnswer, error)
}

type holdCoordinator struct {
	gate      handoff.Gate
	authority holdAuthority
}

type holdRound struct {
	coordinates    *holdCoordinates
	attribute      *attributeTxState
	write          func(*gorm.DB) error
	api            *Api
	group          bool
	id             string
	mutate         func(*gorm.DB, time.Time, *holdRound) error
	row            holdIntent
	seal           holdSeal
	final, checked bool
	refusal        error
	token          string
}

var _ handoff.Finalizer = (*holdRound)(nil)

func outstandingHold(db *gorm.DB) (holdIntent, error) {
	var row holdIntent
	err := db.Where("reopened = ?", false).Limit(1).Find(&row).Error
	return row, err
}

func (row *holdIntent) decode() (holdSeal, error) {
	var s holdSeal
	if json.Unmarshal(row.Seal, &s) != nil || s.Signature == "" || s.Body.Binding.RequestID != row.RequestID ||
		s.Body.Binding.Activation.Tenant != row.TenantId || sha256.Sum256(row.Request) != s.Body.RequestHash {
		return holdSeal{}, errControlDeferred
	}
	canonical, err := workload.Canonical(s)
	if err != nil || !bytes.Equal(canonical, row.Seal) {
		return holdSeal{}, errControlDeferred
	}
	return s, nil
}

// Match caller input before rechecking conditions that the commit itself
// can change (capacity, previous lease, holder, torn membership).
func (r *holdRound) resume(tx *gorm.DB, input holdRequest) (bool, error) {
	if r.final || !attributeClaimsEnabled {
		return false, nil
	}
	ctx := tx.Statement.Context
	active, err := r.api.claimActivation(tx)
	if err != nil || active.Mode != control.ModeEnforce {
		return false, err
	}
	db := tx.WithContext(controlFactContext(ctx))
	var row holdIntent
	if r.id != "" {
		err = db.Where("request_id = ?", r.id).Limit(1).Find(&row).Error
	} else {
		row, err = outstandingHold(db)
	}
	if err != nil || row.RequestID == "" {
		return false, err
	}
	var req holdRequest
	if json.Unmarshal(row.Request, &req) != nil {
		return false, errControlDeferred
	}
	if input.Operation == holdExtend || input.Operation == holdPlace {
		stamp, _, err := controlHoldActor(ctx)
		if err != nil {
			return false, err
		}
		input.Actor = stamp.Writer
	}
	if req.Operation != input.Operation || req.Token != input.Token || req.Actor != input.Actor ||
		req.Target != input.Target || !req.visible(ctx) || !req.sameScope(ctx) ||
		input.Operation == holdPlace && (!bytes.Equal(req.Points, input.Points) || req.Reason != input.Reason) ||
		(input.Operation == holdPlace || input.Operation == holdExtend) && !req.Lease.Equal(input.Lease) {
		if r.id != "" {
			return false, ErrControlClaimsBusy
		}
		return false, nil
	}
	r.row = row
	r.seal, err = row.decode()
	return row.Phase != holdPending, err
}

func (req holdRequest) sameScope(ctx context.Context) bool {
	scope, _ := auth.ScopeFromContext(ctx)
	anchors := scope.Anchors()
	slices.Sort(anchors)
	return req.Scoped == scope.IsScoped() && slices.Equal(req.Scope, anchors)
}

var errNeedCoordinates = errors.New("read CD coordinates outside transaction")

func (r *holdRound) readCoordinates(ctx context.Context) error {
	if r.api.holds.authority == nil {
		return errControlDeferred
	}
	c, err := r.api.holds.authority.Coordinates(controlFactContext(ctx))
	if err == nil {
		r.coordinates = &c
	}
	return err
}

// A SHADOW mutation never consults CD. Discover the need under the
// activation lock, then release it and repeat all checks with fresh input.
func (r *holdRound) prepare(ctx context.Context, fn func(*gorm.DB, time.Time) error) error {
	err := r.api.runControlClaimTx(ctx, r.group, fn)
	if !errors.Is(err, errNeedCoordinates) {
		return err
	}
	if err := r.readCoordinates(ctx); err != nil {
		return err
	}
	return r.api.runControlClaimTx(ctx, r.group, fn)
}

// holdRetry marks an attempt that lost to a concurrent change as one the caller may retry.
// Only the outermost caller sees the mark: inside a round the cause decides whether the
// pending request is kept or cancelled.
func holdRetry(err error, causes ...error) error {
	for _, cause := range causes {
		if errors.Is(err, cause) && !errors.Is(err, errControlDeferred) {
			return fmt.Errorf("%w: %w", errControlDeferred, err)
		}
	}
	return err
}

func (api *Api) runHold(ctx context.Context, group bool, id string, mutate func(*gorm.DB, time.Time, *holdRound) error) (*holdRound, error) {
	r, err := api.runHoldRound(ctx, group, id, mutate)
	return r, holdRetry(err, errHoldChanged)
}

func (api *Api) runHoldRound(ctx context.Context, group bool, id string, mutate func(*gorm.DB, time.Time, *holdRound) error) (*holdRound, error) {
	r := &holdRound{api: api, group: group, id: id, mutate: mutate}
	if attributeClaimsEnabled {
		if _, nested := api.passDB(ctx).Statement.ConnPool.(gorm.TxCommitter); nested {
			return nil, errControlDeferred
		}
	}
	err := r.prepare(ctx, func(tx *gorm.DB, now time.Time) error {
		return mutate(tx, now, r)
	})
	if err != nil && r.row.Phase == holdPending && r.coordinates == nil && !retryHoldWrite(err) {
		return nil, api.cancelRefusedHold(ctx, r.row, err)
	}
	if err != nil || r.row.RequestID == "" {
		return r, err
	}
	if r.row.Phase != holdPending {
		if err := api.deliverHold(ctx, r.row); err != nil {
			return nil, err
		}
		if r.row.Phase != string(handoff.Committed) {
			return nil, errHoldCancelled
		}
		var answer holdAnswer
		if json.Unmarshal(r.row.Decision, &answer) != nil {
			return nil, errControlDeferred
		}
		r.token = answer.Body.ClaimToken
		return r, nil
	}
	if api.holds.gate == nil {
		return nil, errControlDeferred
	}
	proof, err := r.drain(ctx)
	if err != nil {
		return nil, r.wait(ctx, err)
	}
	answer, err := r.FinalizeHold(ctx, proof)
	if err != nil {
		return nil, err
	}
	// A failed delivery leaves the slot occupied. A retry sends this exact
	// decision, without executing the mutation again.
	if err := api.deliverHold(ctx, r.row); err != nil {
		return r, err
	}
	if answer.Body.Kind != handoff.Committed {
		if r.refusal != nil && !errors.Is(r.refusal, errHoldChanged) {
			return nil, r.refusal
		}
		return nil, errHoldCancelled
	}
	return r, nil
}

// admit is called immediately before the first mutation on BOTH passes.
// Only the second pass, under the original locks, may use the drain.
func (r *holdRound) admit(tx *gorm.DB, now time.Time, req holdRequest) (bool, error) {
	ctx := tx.Statement.Context
	api := r.api
	active, err := api.claimActivation(tx)
	if err != nil {
		return false, err
	}
	db := tx.WithContext(controlFactContext(ctx))
	if active.Mode != control.ModeEnforce && req.Operation == holdPurge && attributeClaimsEnabled {
		// attributeActivation validated this released SHADOW projection.
		// Only a pristine tenant has never provisioned a gate.
		tenant, _ := core.TenantFromContext(ctx)
		owner, _, err := readControlOwner(db, tenant)
		if err != nil {
			return false, err
		}
		if owner.Incarnation != 0 {
			active = control.Activation{Mode: control.ModeShadow, Verified: true,
				PolicyStamp: control.PolicyStamp{Tenant: tenant, Epoch: owner.Epoch, Revision: owner.Revision}}
		}
	}
	if active.Mode != control.ModeEnforce && !(req.Operation == holdPurge && active.Verified) {
		if r.final {
			return false, errControlDeferred
		}
		return true, nil
	}
	if !active.Verified || api.holds.gate == nil || api.holds.authority == nil {
		return false, errControlDeferred
	}
	if req.Operation == holdPlace || req.Operation == holdExtend {
		stamp, _, err := controlHoldActor(ctx)
		if err != nil {
			return false, err
		}
		req.Actor = stamp.Writer
	}
	scope, _ := auth.ScopeFromContext(ctx)
	req.Scoped, req.Scope = scope.IsScoped(), scope.Anchors()
	slices.Sort(req.Scope)
	if !req.visible(ctx) {
		return false, errHoldChanged
	}
	data, err := json.Marshal(req)
	if err != nil {
		return false, err
	}
	if !r.final {
		var existing holdIntent
		if r.id != "" {
			if err := db.Where("request_id = ?", r.id).Limit(1).Find(&existing).Error; err != nil {
				return false, err
			}
		}
		if existing.RequestID == "" {
			existing, err = outstandingHold(db)
			if err != nil {
				return false, err
			}
		}
		if existing.RequestID != "" {
			if r.row.Phase == holdPending && r.row.RequestID == existing.RequestID && !bytes.Equal(existing.Request, data) {
				return false, errHoldChanged
			}
			if (r.id != "" && existing.RequestID != r.id) || !bytes.Equal(existing.Request, data) {
				return false, ErrControlClaimsBusy
			}
			r.id = existing.RequestID
			r.row = existing
			r.seal, err = existing.decode()
			return false, err
		}
		if r.coordinates == nil {
			return false, errNeedCoordinates
		}
		if r.id == "" {
			r.id = uuid.NewString()
		}
	}
	owner, _, err := readControlOwner(db, active.Tenant)
	if err != nil {
		return false, err
	}
	if r.coordinates == nil {
		return false, errControlDeferred
	}
	seq, epoch := r.coordinates.Sequence, r.coordinates.Erasure
	if seq <= 0 || epoch < 0 || owner.Incarnation == 0 {
		return false, errControlDeferred
	}
	binding := handoff.Binding{Activation: active.PolicyStamp, Incarnation: owner.Incarnation, PlacementGroup: owner.PlacementGroup,
		PlacementEpoch: owner.PlacementEpoch, DMErasureEpoch: owner.ErasureEpoch, CDErasureEpoch: epoch, GateSequence: seq, RequestID: r.id}
	if peer := r.coordinates.peer; peer != nil {
		expected := binding
		expected.RequestID = ""
		if *peer != expected {
			return false, errHoldChanged
		}
	}
	allowed, err := api.holds.authority.Current(ctx, req, *r.coordinates, now)
	if err != nil {
		return false, err
	}
	if !allowed {
		return false, errHoldChanged
	}
	scopeBytes, err := json.Marshal([]any{req.Scoped, req.Scope, req.Anchors})
	if err != nil {
		return false, err
	}
	intent := handoff.Intent{Binding: binding, OperationSequence: seq, RequestHash: sha256.Sum256(data),
		ActorHash: sha256.Sum256([]byte(req.Actor)), ScopeHash: sha256.Sum256(scopeBytes), LeaseUntil: req.Lease}
	if r.final {
		if !bytes.Equal(data, r.row.Request) || intent != r.seal.Body {
			return false, errHoldChanged
		}
		r.checked = true
		controlClaimTxStateOf(tx).drained = true
		return true, nil
	}
	seal, err := api.holds.authority.SignSeal(intent, now)
	if err != nil {
		return false, err
	}
	if seal.Body != intent || seal.Signature == "" || !validHoldWindow(seal.Certificate, seal.IssuedAt, seal.ValidUntil, now, binding, handoff.OpSeal) {
		return false, errControlDeferred
	}
	raw, err := workload.Canonical(seal)
	if err != nil {
		return false, err
	}
	r.row = holdIntent{TenantId: active.Tenant, RequestID: r.id, Phase: holdPending, Request: data, Seal: raw, StartedAt: now}
	r.seal = seal
	// Left out, the columns are NULL. A nil slice would reach some drivers as empty bytes.
	return false, db.Omit("Drain", "Decision").Create(&r.row).Error
}

func (r *holdRound) verify(ctx context.Context, proof holdProof, now time.Time) error {
	hash := sha256.Sum256(r.row.Seal)
	b := proof.Body
	if b.Intent != r.seal.Body || b.SealHash != hash || b.State != handoff.CommitRequires || b.Outstanding != handoff.DrainOutstanding {
		return errControlDeferred
	}
	if !now.Before(proof.ValidUntil) || !now.Before(proof.Certificate.ValidUntil) ||
		!now.Before(r.seal.ValidUntil) || !now.Before(r.seal.Certificate.ValidUntil) {
		return errHoldChanged
	}
	binding := r.seal.Body.Binding
	if proof.Signature == "" || !validHoldWindow(proof.Certificate, proof.IssuedAt, proof.ValidUntil, now, binding, handoff.OpDrained) ||
		!validHoldWindow(r.seal.Certificate, r.seal.IssuedAt, r.seal.ValidUntil, now, binding, handoff.OpSeal) {
		return errControlDeferred
	}
	err := r.api.holds.authority.Verify(controlFactContext(ctx), proof, r.seal.Body, hash, now)
	if errors.Is(err, ErrHoldProofExpired) {
		return errHoldChanged
	}
	return err
}

func (r *holdRound) checkPending(tx *gorm.DB, proof holdProof, now time.Time) error {
	ctx := controlFactContext(tx.Statement.Context)
	row, err := outstandingHold(tx.WithContext(ctx))
	if err != nil {
		return err
	}
	if row.Phase != holdPending || row.RequestID != r.row.RequestID || !bytes.Equal(row.Seal, r.row.Seal) || !bytes.Equal(row.Request, r.row.Request) {
		return errControlDeferred
	}
	return r.verify(ctx, proof, now)
}

func (r *holdRound) FinalizeHold(ctx context.Context, proof holdProof) (holdAnswer, error) {
	var answer holdAnswer
	r.final = true
	if err := r.readCoordinates(ctx); err != nil {
		return answer, err
	}
	err := r.finalTransaction(ctx, proof, func(tx *gorm.DB, now time.Time) error {
		db := tx.WithContext(controlFactContext(tx.Statement.Context))
		if err := r.checkPending(tx, proof, now); err != nil {
			return err
		}
		row := r.row
		r.checked = false
		if err := r.mutate(tx, now, r); err != nil {
			return r.writeError(err)
		}
		if !r.checked {
			return errHoldChanged
		}
		var head ControlClaimHead
		if err := db.Take(&head).Error; err != nil {
			return err
		}
		raw, err := workload.Canonical(proof)
		if err != nil {
			return err
		}
		d := handoff.Decision{Kind: handoff.Committed, Intent: r.seal.Body, SealHash: sha256.Sum256(row.Seal),
			DrainedHash: sha256.Sum256(raw), Generation: head.Generation, CoverageEpoch: head.CoverageEpoch, ClaimToken: r.token}
		var req holdRequest
		if json.Unmarshal(row.Request, &req) != nil || (req.Operation == holdPlace) != (d.ClaimToken != "") || !d.Advances(0, 0) {
			return errControlDeferred
		}
		answer, err = r.decide(db, now, d, raw)
		if err == nil && controlClaimTxStateOf(tx).outbox != nil {
			err = controlClaimTxStateOf(tx).outbox()
		}
		return err
	})
	if errors.Is(err, errHoldChanged) || r.refusal != nil {
		return r.cancel(ctx)
	}
	if err != nil {
		return holdAnswer{}, err
	}
	return answer, nil
}

// Only classify errors returned by the inner write. A failed transaction
// commit or an unavailable verifier leaves the durable outcome uncertain.
func retryHoldWrite(err error) bool {
	_, retry := fleetRetryableCode(err)
	return retry || errors.Is(err, context.Canceled) || errors.Is(err, errAttributeRowBusy) || errors.Is(err, ErrControlClaimsBusy)
}

func (r *holdRound) writeError(err error) error {
	if !retryHoldWrite(err) {
		r.refusal = err
	}
	return err
}

func (api *Api) cancelRefusedHold(ctx context.Context, row holdIntent, cause error) error {
	seal, err := row.decode()
	if err != nil {
		return err
	}
	r := holdRound{api: api, row: row, seal: seal}
	if _, err = r.cancel(ctx); err != nil {
		return err
	}
	if err := api.deliverHold(ctx, r.row); err != nil {
		return errors.Join(cause, err)
	}
	return cause
}

func (r *holdRound) decide(db *gorm.DB, now time.Time, d handoff.Decision, drain []byte) (holdAnswer, error) {
	answer, err := r.api.holds.authority.SignDecision(d, now)
	if err != nil {
		return holdAnswer{}, err
	}
	if answer.Signature == "" || answer.Body != d || !validHoldWindow(answer.Certificate, answer.IssuedAt, answer.ValidUntil, now, d.Intent.Binding, handoff.OpDecision) {
		return holdAnswer{}, errControlDeferred
	}
	raw, err := workload.Canonical(answer)
	if err != nil {
		return holdAnswer{}, err
	}
	updates := map[string]any{"phase": string(d.Kind), "decision": raw}
	if drain != nil {
		updates["drain"] = drain
	}
	res := db.Model(&holdIntent{}).Where("request_id = ? AND phase = ? AND seal = ? AND drain IS NULL", r.row.RequestID, holdPending, r.row.Seal).
		Updates(updates)
	if res.Error != nil {
		return holdAnswer{}, res.Error
	}
	if res.RowsAffected != 1 {
		return holdAnswer{}, errControlDeferred
	}
	r.row.Phase, r.row.Decision = string(d.Kind), raw
	return answer, nil
}

func (r *holdRound) cancel(ctx context.Context) (holdAnswer, error) {
	var answer holdAnswer
	if err := r.api.holds.authority.Prepare(controlFactContext(ctx), r.seal.Body.Binding); err != nil {
		return answer, err
	}
	err := r.api.runControlClaimTx(controlFactContext(ctx), false, func(tx *gorm.DB, now time.Time) error {
		var err error
		answer, err = r.decide(tx, now, handoff.Decision{Kind: handoff.Cancelled, Intent: r.seal.Body, SealHash: sha256.Sum256(r.row.Seal)}, nil)
		return err
	})
	if err != nil {
		return holdAnswer{}, err
	}
	return answer, nil
}

func validHoldWindow(cert handoff.Certification, issued, until, now time.Time, binding handoff.Binding, operation handoff.Operation) bool {
	return cert.Tenant == binding.Activation.Tenant && cert.Incarnation == binding.Incarnation && cert.Operation == operation &&
		!cert.IssuedAt.IsZero() && !issued.Before(cert.IssuedAt) && !issued.After(now) &&
		now.Before(until) && !until.After(cert.ValidUntil) && now.Before(cert.ValidUntil)
}

func (api *Api) deliverHold(ctx context.Context, row holdIntent) error {
	if row.Reopened {
		return nil
	}
	var d holdAnswer
	if json.Unmarshal(row.Decision, &d) != nil || d.Body.SealHash != sha256.Sum256(row.Seal) || d.Body.Intent.Binding.RequestID != row.RequestID {
		return errControlDeferred
	}
	ctx = controlFactContext(ctx)
	seal, err := row.decode()
	if err != nil || d.Body.Intent != seal.Body || string(d.Body.Kind) != row.Phase || api.holds.gate == nil || api.holds.authority == nil {
		return errControlDeferred
	}
	now, err := controlClaimNow(api.passDB(ctx))
	if err != nil {
		return err
	}
	// CD deduplicates terminal answers by canonical body. Never replace
	// the durable answer (also the compare-and-set key below).
	if !now.Before(d.ValidUntil) || !now.Before(d.Certificate.ValidUntil) {
		body := d.Body
		if err := api.holds.authority.Prepare(ctx, seal.Body.Binding); err != nil {
			return err
		}
		if now, err = controlClaimNow(api.passDB(ctx)); err != nil {
			return err
		}
		d, err = api.holds.authority.SignDecision(body, now)
		if err != nil {
			return err
		}
		if d.Body != body {
			return errControlDeferred
		}
	}
	if d.Signature == "" || !validHoldWindow(d.Certificate, d.IssuedAt, d.ValidUntil, now, seal.Body.Binding, handoff.OpDecision) {
		return errControlDeferred
	}
	if err := api.holds.gate.Reopen(ctx, d); err != nil {
		return fmt.Errorf("hold %s decision pending delivery: %w", row.RequestID, err)
	}
	return api.passDB(ctx).Model(&holdIntent{}).Where("request_id = ? AND decision = ?", row.RequestID, row.Decision).Update("reopened", true).Error
}

// CD owns the outstanding attempt count and returns the receipt only once its
// gate is drained. Hold preparation and purge use the same tenant-only call.
func (r *holdRound) drain(ctx context.Context) (holdProof, error) {
	return r.api.holds.gate.Seal(controlFactContext(ctx), r.seal)
}

// A Seal error carries no authority. An optional count is display-only.
// Expiration cancels the request, never an outstanding CD attempt.
func (r *holdRound) wait(ctx context.Context, cause error) error {
	db := r.api.passDB(controlFactContext(ctx))
	now, err := controlClaimNow(db)
	if err == nil && (!now.Before(r.seal.ValidUntil) || !now.Before(r.seal.Certificate.ValidUntil)) {
		if _, err := r.cancel(ctx); err != nil {
			return err
		}
		if err := r.api.deliverHold(ctx, r.row); err != nil {
			return err
		}
		return errHoldCancelled
	}
	var status interface{ BlockerCount() int64 }
	if errors.As(cause, &status) && status.BlockerCount() >= 0 {
		if err := db.Model(&holdIntent{}).Where("request_id = ? AND phase = ?", r.row.RequestID, holdPending).Update("blockers", status.BlockerCount()).Error; err != nil {
			return err
		}
	}
	return fmt.Errorf("control hold pending %s: %w", r.row.RequestID, errControlDeferred)
}

func (req holdRequest) userIntent() bool {
	return req.Operation == holdPlace || req.Operation == holdExtend || req.Operation == holdJoin
}

func (req holdRequest) visible(ctx context.Context) bool {
	scope, limited := auth.ScopeFromContext(ctx)
	if !limited {
		return true
	}
	for _, a := range scope.Anchors() {
		if slices.Contains(req.Anchors, a) {
			return true
		}
	}
	return false
}

// PendingControlHold never carries cross-scope identifiers or timestamps.
type PendingControlHold struct {
	Reference, NextAction *string
	AgeSeconds            *float64
	BlockerCount          *int64
}

func (api *Api) PendingControlHold(ctx context.Context) (*PendingControlHold, error) {
	if !attributeClaimsEnabled {
		return nil, nil
	}
	db := api.RDB.DB(controlFactContext(ctx))
	row, err := outstandingHold(db)
	if err != nil || row.Phase != holdPending {
		return nil, err
	}
	var req holdRequest
	if json.Unmarshal(row.Request, &req) != nil {
		return nil, errControlDeferred
	}
	if !req.userIntent() {
		return nil, nil
	}
	out := &PendingControlHold{BlockerCount: row.Blockers}
	if req.visible(ctx) {
		now, err := controlClaimNow(db)
		if err != nil {
			return nil, err
		}
		age := max(0, now.Sub(row.StartedAt).Seconds())
		action := "RETRY_OR_CANCEL"
		out.Reference, out.AgeSeconds, out.NextAction = &row.RequestID, &age, &action
	}
	return out, nil
}
