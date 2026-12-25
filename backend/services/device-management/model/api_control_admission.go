// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// This file is the admission EVIDENCE read behind the served controlAdmission query: what
// control admission WOULD say about one effect on each of a list of devices.
//
// 🔴 IT IS EVIDENCE. Nothing here refuses, delays or re-routes anything, and no caller may
// treat an answer as a refusal: the write or the command itself is judged again when it is made.
//
// 🔴 IT IS A READ. It takes no lock, writes no row, moves no counter and repairs nothing. The
// generation, the clock and every entry come from one coverage snapshot; the
// generation is never read separately and paired with entries.

// MaxControlAdmissionDevices bounds the devices one evidence request names.
const MaxControlAdmissionDevices = 500

// CodeControlAdmissionUnavailable is the GraphQL extension code of a request whose evidence
// could not be read at all.
const CodeControlAdmissionUnavailable = "CONTROL_ADMISSION_UNAVAILABLE"

// ErrInvalidControlAdmission refuses an evidence request that cannot be judged as asked.
var ErrInvalidControlAdmission = integrity.NewRefusal(integrity.ClassInvalid, "invalid control admission request")

// ControlAdmissionUnavailableError is a whole evidence request that could not be answered: the
// read failed or timed out, or the tenant's claims need a newer admission protocol than this
// build speaks. It is an ERROR, never a response with a flag in it: a consumer that reads only
// the data it asked for must not be able to mistake "not known" for "nothing covers".
//
// The cause is logged and deliberately not part of the chain or the message: it is a database
// failure, and what the caller needs is the one code.
type ControlAdmissionUnavailableError struct{ Cause error }

func (e *ControlAdmissionUnavailableError) Unwrap() error { return e.Cause }

func (*ControlAdmissionUnavailableError) Error() string {
	return "control admission evidence is unavailable; nothing was refused and nothing was changed"
}

// Extensions gives the error its wire code.
func (*ControlAdmissionUnavailableError) Extensions() map[string]any {
	return map[string]any{"code": CodeControlAdmissionUnavailable}
}

func controlAdmissionUnavailable(what string, cause error) error {
	log.Warn().Err(cause).Str("read", what).Msg("control admission evidence is unavailable")
	return &ControlAdmissionUnavailableError{Cause: cause}
}

// ControlAdmissionState is what kind of answer one entry is. Stored nowhere, served as a string.
type ControlAdmissionState string

const (
	// ControlAdmissionEvaluated: the effect was judged; Outcome says how.
	ControlAdmissionEvaluated ControlAdmissionState = "EVALUATED"
	// ControlAdmissionDeviceNotFound: no device the caller can see has that token.
	ControlAdmissionDeviceNotFound ControlAdmissionState = "DEVICE_NOT_FOUND"
	// ControlAdmissionUnresolvedScope: a live claim that names the point could not be resolved
	// to devices, so whether it covers this one is not known. Never read as admitted.
	ControlAdmissionUnresolvedScope ControlAdmissionState = "UNRESOLVED_SCOPE"
	// ControlAdmissionEntryUnavailable: a stored claim covering this device could not be read.
	ControlAdmissionEntryUnavailable ControlAdmissionState = "UNAVAILABLE"
)

// ControlAdmissionRequest asks what admission would say about one effect on each device.
type ControlAdmissionRequest struct {
	IncludeCoverageEpoch     bool
	IncludeMembershipVersion bool
	// DeviceTokens: 1 to MaxControlAdmissionDevices distinct device tokens.
	DeviceTokens []string
	// PointKey is the attribute key or command key the effect acts on.
	PointKey string
	// OriginClass is the class the effect is stamped with. A spelling this build does not
	// know is judged as the lowest class, as control.Admit judges a stored one.
	OriginClass string
	// Kind is DIRECT or BULK.
	Kind control.Kind
	// Writer is the effect's writer reference, in control.Stamp.Writer's namespace. Nil when
	// the request names none.
	Writer *string
}

// ControlAdmissionEvidence is one coherent answer: every entry was judged against the claims
// as they stood at Generation, on the clock At.
type ControlAdmissionEvidence struct {
	CoverageEpoch int64
	// Generation is the tenant's claim generation at the observation. It is meaningful only
	// when GenerationTold is true.
	Generation int64
	// GenerationTold is false for a caller that is shown only part of the tenant's claims: the
	// generation counts every claim change in the tenant, hidden ones included, so it is
	// withheld whole rather than served as a number that moves when a hidden claim does.
	GenerationTold bool
	At             time.Time
	// Dispatch is set only for a dispatch read, from the snapshot Entries and At came from.
	Dispatch *DispatchFacts
	// Entries has one element per requested token, in request order.
	Entries []ControlAdmissionEvidenceEntry
}

// DispatchFacts are what command-delivery's dispatch gate needs beside the entries. A nil field
// is unknown, never a default: Clear is true only on an affirmative read.
type DispatchFacts struct {
	// Clear: this tenant has no hold that is pending or committed and not yet delivered.
	Clear *bool
	// Floor is the claim floor commandControlFloor serves, read at the snapshot's own instant.
	Floor *control.ClaimFloor
	// Activation is this service's own enforced activation stamp, nil when it has none.
	Activation *control.PolicyStamp
}

// readDispatchFacts runs inside the coverage transaction, after its last coverage statement.
// With claims off it reads nothing and leaves every fact unknown, so an evidence read costs the
// same with and without dispatch. A route refusal (a tenant still in SHADOW, or with no signed
// route yet) also leaves every fact unknown and keeps the entries; a database error fails the read.
func (api *Api) readDispatchFacts(ctx context.Context, tx *gorm.DB, at time.Time, out *DispatchFacts) error {
	if !attributeClaimsEnabled {
		return nil
	}
	tenant, _ := core.TenantFromContext(ctx)
	placement := api.RDB.EvidencePlacementOf(ctx)
	floor := control.ClaimFloor{Tenant: tenant, Group: placement.Group, Placement: placement.Generation}
	if err := api.floorReader(ctx, placement, false, tenant, &floor, at)(tx); err != nil {
		if errors.Is(err, controljournal.ErrOwnerProof) {
			return nil
		}
		return err
	}
	if floor.Valid() {
		out.Floor = &floor
	}
	hold, err := outstandingHold(tx)
	if err != nil {
		return err
	}
	clear := hold.RequestID == ""
	out.Clear = &clear
	var policy controlProjection
	if err := tx.Model(&controljournal.Policy{}).Select("tenant_id", "revision", "effective", "activation_epoch").Where("tenant_id = ?", tenant).Limit(1).Find(&policy).Error; err != nil {
		return err
	}
	if policy.Effective == control.ModeEnforce && policy.ActivationEpoch != nil {
		out.Activation = &control.PolicyStamp{Tenant: tenant, Epoch: *policy.ActivationEpoch, Revision: policy.Revision}
	}
	return nil
}

// ControlAdmissionEvidenceEntry is the answer for one device. Outcome is empty unless State is
// EVALUATED; Code is set only with WOULD_REFUSE; ClaimToken names the deciding claim of a
// WOULD_REFUSE or MANUAL_OVER_HOLD, and is empty when the caller may not read that claim.
type ControlAdmissionEvidenceEntry struct {
	CoverageEpoch     string
	MembershipVersion string
	ValidUntil        time.Time
	DeviceToken       string
	State             ControlAdmissionState
	Outcome           control.Outcome
	Code              string
	ClaimToken        string
}

// controlAdmissionEffect derives the effect to judge from the request and the caller.
//
// The EFFECT's origin is wanted, not the caller's: command-delivery asks under its own service
// token about an effect that belongs to a person, a rule or a campaign. So a platform SERVICE
// token is trusted to describe the effect it is about to make, class and writer both. Every
// other caller (a person, an agent, a service account) is confined to its own origin: its own
// writer and no class above its own. It may ask what would happen if IT did this, and can
// never ask as someone else. A request that tries is refused, not silently corrected.
func controlAdmissionEffect(ctx context.Context, req *ControlAdmissionRequest) (control.Effect, error) {
	if req.Kind != control.KindDirect && req.Kind != control.KindBulk {
		return control.Effect{}, fmt.Errorf("%w: effect kind %q is not DIRECT or BULK", ErrInvalidControlAdmission, req.Kind)
	}
	claims, _ := auth.ClaimsFromContext(ctx)
	class := control.Class(req.OriginClass)
	writer := ""
	if req.Writer != nil {
		writer = *req.Writer
	}
	if claims != nil && claims.TokenType == auth.TokenTypeService {
		if writer != "" {
			// The class does not matter to the shape of a writer: MANUAL only makes the stamp
			// validate so the writer's prefix and length are what is judged.
			if err := (control.Stamp{Class: control.ClassManual, Writer: writer}).Validate(); err != nil {
				return control.Effect{}, fmt.Errorf("%w: effect writer is not a writer reference", ErrInvalidControlAdmission)
			}
		}
		return control.Effect{Stamp: control.Stamp{Class: class, Writer: writer}, Kind: req.Kind}, nil
	}
	own := control.WriterFor(claims)
	if writer != "" && writer != own {
		return control.Effect{}, fmt.Errorf("%w: only a platform service may name an effect writer other than its own", ErrInvalidControlAdmission)
	}
	if class.Rank() > control.FromClaims(claims, false).Rank() {
		return control.Effect{}, fmt.Errorf("%w: only a platform service may name an origin class above its own", ErrInvalidControlAdmission)
	}
	return control.Effect{Stamp: control.Stamp{Class: class, Writer: own}, Kind: req.Kind}, nil
}

// controlAdmissionView is what of the tenant's claims one caller's answer may be made from.
//
//	caller                               judged over        generation   deciding claim's token
//	a platform service                   every claim        told         told
//	control:hold, whole tenant           every claim        told         told
//	control:hold, limited access         every claim        told         told for a claim in its scope
//	no control:hold, whole tenant        every claim        told         never
//	no control:hold, limited access      claims in scope    withheld     never
//
// The last row is the one that hides: for that caller a claim outside its part of the tenant
// must be indistinguishable from one that does not exist, so such a claim (resolved or not)
// takes no part in its entries, and the generation, which every claim change in the tenant
// moves, is not told at all. A caller holding control:hold is told what admission would say
// in full, and only the identity of a claim outside its scope is kept from it.
type controlAdmissionView struct {
	// everyClaim: every claim of the tenant takes part in the caller's entries.
	everyClaim bool
	// tellAll / tellNone decide a deciding claim's token without asking the store; with
	// neither, a token is told when the scope rule shows the caller that claim.
	tellAll, tellNone bool
}

func controlAdmissionViewOf(ctx context.Context) controlAdmissionView {
	if claims, ok := auth.ClaimsFromContext(ctx); ok && claims.TokenType == auth.TokenTypeService {
		return controlAdmissionView{everyClaim: true, tellAll: true}
	}
	limited, _ := auth.ScopeFromContext(ctx)
	if _, err := auth.AuthorizeScoped(ctx, auth.ControlHold); err != nil {
		return controlAdmissionView{everyClaim: !limited.IsScoped(), tellNone: true}
	}
	return controlAdmissionView{everyClaim: true, tellAll: !limited.IsScoped()}
}

// controlClaimsInScope answers which of the claims named by tokens the scope rule shows the
// caller, asked of the store under the caller's own context.
func (api *Api) controlClaimsInScope(ctx context.Context, tokens []string) (map[string]bool, error) {
	seen := make(map[string]bool, len(tokens))
	if len(tokens) == 0 {
		return seen, nil
	}
	var visible []string
	if err := api.RDB.DB(ctx).Model(&ControlClaim{}).Where("token IN ?", tokens).Pluck("token", &visible).Error; err != nil {
		return nil, err
	}
	for _, token := range visible {
		seen[token] = true
	}
	return seen, nil
}

// controlCoverageInScope drops from the coverage every claim the scope rule does not show the
// caller, covering and unresolved alike, so what is left is the coverage as it would be were
// the hidden claims never placed.
func (api *Api) controlCoverageInScope(ctx context.Context, coverage *ControlCoverage) error {
	var tokens []string
	listed := map[string]bool{}
	for _, d := range coverage.Devices {
		for _, list := range [][]*ControlClaim{d.Claims, d.Unresolved} {
			for _, c := range list {
				if !listed[c.Token] {
					listed[c.Token] = true
					tokens = append(tokens, c.Token)
				}
			}
		}
	}
	inScope, err := api.controlClaimsInScope(ctx, tokens)
	if err != nil {
		return err
	}
	keep := func(list []*ControlClaim) []*ControlClaim {
		var kept []*ControlClaim
		for _, c := range list {
			if inScope[c.Token] {
				kept = append(kept, c)
			}
		}
		return kept
	}
	for _, d := range coverage.Devices {
		d.Claims, d.Unresolved = keep(d.Claims), keep(d.Unresolved)
	}
	return nil
}

// ControlAdmissionEvidenceFor answers what control admission would say about the request's
// effect on each named device. The caller has already been authorized to read devices.
//
// What of the tenant's claims the answer is made from depends on the caller: see
// controlAdmissionView.
//
// Devices are resolved under the caller's scope. Preview resolves devices before taking the
// coverage snapshot. The command-delivery read gets both from the same snapshot.
//
// A request that cannot be judged as asked is ErrInvalidControlAdmission. A read that fails is
// *ControlAdmissionUnavailableError for the whole request. One device whose covering claim
// cannot be read is an UNAVAILABLE entry, and the other entries stand.
func (api *Api) ControlAdmissionEvidenceFor(ctx context.Context, req *ControlAdmissionRequest) (*ControlAdmissionEvidence, error) {
	if req == nil {
		return nil, fmt.Errorf("%w: no request", ErrInvalidControlAdmission)
	}
	if n := len(req.DeviceTokens); n < 1 || n > MaxControlAdmissionDevices {
		return nil, fmt.Errorf("%w: a request names between 1 and %d devices, got %d", ErrInvalidControlAdmission, MaxControlAdmissionDevices, n)
	}
	requested := make(map[string]bool, len(req.DeviceTokens))
	for _, token := range req.DeviceTokens {
		if token == "" {
			return nil, fmt.Errorf("%w: an empty device token", ErrInvalidControlAdmission)
		}
		if requested[token] {
			return nil, fmt.Errorf("%w: device %q is named twice", ErrInvalidControlAdmission, token)
		}
		requested[token] = true
	}
	// An empty key matches no point, so it would read as "nothing covers": refused instead.
	if req.PointKey == "" {
		return nil, fmt.Errorf("%w: a point key is required", ErrInvalidControlAdmission)
	}
	effect, err := controlAdmissionEffect(ctx, req)
	if err != nil {
		return nil, err
	}

	var facts *DispatchFacts
	if req.IncludeCoverageEpoch && req.IncludeMembershipVersion {
		facts = &DispatchFacts{}
	}
	ids, coverage, err := api.admissionCoverage(ctx, req, facts)
	if err != nil {
		return nil, err
	}

	view := controlAdmissionViewOf(ctx)
	if !view.everyClaim {
		if err := api.controlCoverageInScope(ctx, coverage); err != nil {
			return nil, controlAdmissionUnavailable("claims in scope", err)
		}
	}

	out := &ControlAdmissionEvidence{Generation: coverage.Generation, CoverageEpoch: coverage.CoverageEpoch, GenerationTold: view.everyClaim, At: coverage.At, Dispatch: facts,
		Entries: make([]ControlAdmissionEvidenceEntry, 0, len(req.DeviceTokens))}
	var deciding []string
	for _, token := range req.DeviceTokens {
		entry := ControlAdmissionEvidenceEntry{DeviceToken: token}
		id, found := ids[token]
		covered := coverage.Devices[id]
		switch {
		case !found:
			entry.State = ControlAdmissionDeviceNotFound
		case covered == nil:
			// The reader answers for every id it was asked about; an id it left out is not
			// "nothing covers".
			entry.State = ControlAdmissionEntryUnavailable
		default:
			if req.IncludeCoverageEpoch {
				entry.CoverageEpoch = controlCoverageEpoch(covered)
			}
			if req.IncludeMembershipVersion && covered.MembershipVersion != nil {
				entry.MembershipVersion = fmt.Sprintf("%d:%d", id, *covered.MembershipVersion)
			}
			admission, err := covered.Admit(effect, req.PointKey, coverage.At)
			switch {
			case err != nil:
				entry.State = ControlAdmissionEntryUnavailable
			case admission.Undecided:
				entry.State = ControlAdmissionUnresolvedScope
			default:
				entry.State = ControlAdmissionEvaluated
				entry.Outcome = admission.Verdict.Outcome
				entry.ValidUntil = admission.ValidUntil
				entry.Code = admission.Verdict.Code
				if entry.Outcome != control.OutcomeAdmitted {
					entry.ClaimToken = admission.Verdict.Claim.Token
					deciding = append(deciding, entry.ClaimToken)
				}
			}
		}
		out.Entries = append(out.Entries, entry)
	}
	if view.tellAll {
		return out, nil
	}
	told := map[string]bool{}
	if !view.tellNone {
		if told, err = api.controlClaimsInScope(ctx, deciding); err != nil {
			return nil, controlAdmissionUnavailable("claim visibility", err)
		}
	}
	for i := range out.Entries {
		if !told[out.Entries[i].ClaimToken] {
			out.Entries[i].ClaimToken = ""
		}
	}
	return out, nil
}

func (api *Api) admissionCoverage(ctx context.Context, req *ControlAdmissionRequest, facts *DispatchFacts) (map[string]uint, *ControlCoverage, error) {
	if req.IncludeCoverageEpoch {
		ids, coverage, err := api.commandControlCoverageWith(ctx, req.DeviceTokens, facts, req.IncludeMembershipVersion)
		if err != nil {
			return nil, nil, controlAdmissionUnavailable("command coverage", err)
		}
		return ids, coverage, nil
	}
	var devices []Device
	if err := api.RDB.DB(ctx).Select("id", "token").Where("token IN ?", req.DeviceTokens).Find(&devices).Error; err != nil {
		return nil, nil, controlAdmissionUnavailable("devices", err)
	}
	ids := make(map[string]uint, len(devices))
	deviceIDs := make([]uint, 0, len(devices))
	for _, d := range devices {
		ids[d.Token] = d.ID
		deviceIDs = append(deviceIDs, d.ID)
	}
	coverage, err := api.ControlCoverageOf(ctx, deviceIDs)
	if err != nil {
		return nil, nil, controlAdmissionUnavailable("coverage", err)
	}
	return ids, coverage, nil
}

func controlCoverageEpoch(coverage *ControlDeviceCoverage) string {
	// Claims are ordered by row ID in the coverage snapshot.
	h := sha256.New()
	for _, claim := range coverage.Claims {
		_, _ = fmt.Fprintf(h, "resolved:%q\n", claim.Token)
	}
	for _, claim := range coverage.Unresolved {
		_, _ = fmt.Fprintf(h, "unresolved:%q\n", claim.Token)
	}
	return hex.EncodeToString(h.Sum(nil))
}
