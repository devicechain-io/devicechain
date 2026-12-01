// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/rs/zerolog/log"
)

// This file is the admission EVIDENCE read behind the served controlAdmission query: what
// control admission WOULD say about one effect on each of a list of devices.
//
// 🔴 IT IS EVIDENCE. Nothing here refuses, delays or re-routes anything, and no caller may
// treat an answer as a refusal: control.Enforced is a constant false in this build.
//
// 🔴 IT IS A READ. It takes no lock, writes no row, moves no counter and repairs nothing. The
// generation, the clock and every entry come from ONE ControlCoverageOf observation; the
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
type ControlAdmissionUnavailableError struct{}

func (*ControlAdmissionUnavailableError) Error() string {
	return "control admission evidence is unavailable; nothing was refused and nothing was changed"
}

// Extensions gives the error its wire code.
func (*ControlAdmissionUnavailableError) Extensions() map[string]any {
	return map[string]any{"code": CodeControlAdmissionUnavailable}
}

func controlAdmissionUnavailable(what string, cause error) error {
	log.Warn().Err(cause).Str("read", what).Msg("control admission evidence is unavailable")
	return &ControlAdmissionUnavailableError{}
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
	Generation int64
	At         time.Time
	// Entries has one element per requested token, in request order.
	Entries []ControlAdmissionEvidenceEntry
}

// ControlAdmissionEvidenceEntry is the answer for one device. Outcome is empty unless State is
// EVALUATED; Code is set only with WOULD_REFUSE; ClaimToken names the deciding claim of a
// WOULD_REFUSE or MANUAL_OVER_HOLD, and is empty when the caller may not read that claim.
type ControlAdmissionEvidenceEntry struct {
	DeviceToken string
	State       ControlAdmissionState
	Outcome     control.Outcome
	Code        string
	ClaimToken  string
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

// controlClaimReadableBy answers which of the claims named by tokens the caller could read
// through the served claim reads. A deciding claim's token is told only to a caller for whom
// that holds, so a hidden claim is indistinguishable from none (the effect is still reported
// as one that would be refused):
//
//   - a platform service: every claim;
//   - a caller without control:hold: none;
//   - a member holding control:hold whose access is limited to part of the tenant: the claims
//     the scope rule shows it, asked of the store under its own context;
//   - any other holder of control:hold: every claim.
func (api *Api) controlClaimReadableBy(ctx context.Context, tokens []string) (func(token string) bool, error) {
	all := func(string) bool { return true }
	none := func(string) bool { return false }
	if claims, ok := auth.ClaimsFromContext(ctx); ok && claims.TokenType == auth.TokenTypeService {
		return all, nil
	}
	scope, err := auth.AuthorizeScoped(ctx, auth.ControlHold)
	if err != nil {
		return none, nil
	}
	if !scope.IsScoped() {
		return all, nil
	}
	if len(tokens) == 0 {
		return none, nil
	}
	var visible []string
	if err := api.RDB.DB(ctx).Model(&ControlClaim{}).Where("token IN ?", tokens).Pluck("token", &visible).Error; err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(visible))
	for _, token := range visible {
		seen[token] = true
	}
	return func(token string) bool { return seen[token] }, nil
}

// ControlAdmissionEvidenceFor answers what control admission would say about the request's
// effect on each named device. The caller has already been authorized to read devices.
//
// Devices are resolved under the CALLER's context, so a device outside a limited member's part
// of the tenant is DEVICE_NOT_FOUND exactly as a missing one. That resolution happens before
// the observation and is not part of its snapshot: a device deleted in between is simply
// covered by nothing.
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

	var devices []Device
	if err := api.RDB.DB(ctx).Select("id", "token").Where("token IN ?", req.DeviceTokens).Find(&devices).Error; err != nil {
		return nil, controlAdmissionUnavailable("devices", err)
	}
	ids := make(map[string]uint, len(devices))
	deviceIDs := make([]uint, 0, len(devices))
	for _, d := range devices {
		ids[d.Token] = d.ID
		deviceIDs = append(deviceIDs, d.ID)
	}
	coverage, err := api.ControlCoverageOf(ctx, deviceIDs)
	if err != nil {
		return nil, controlAdmissionUnavailable("coverage", err)
	}

	out := &ControlAdmissionEvidence{Generation: coverage.Generation, At: coverage.At,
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
			admission, err := covered.Admit(effect, req.PointKey, coverage.At)
			switch {
			case err != nil:
				entry.State = ControlAdmissionEntryUnavailable
			case admission.Undecided:
				entry.State = ControlAdmissionUnresolvedScope
			default:
				entry.State = ControlAdmissionEvaluated
				entry.Outcome = admission.Verdict.Outcome
				entry.Code = admission.Verdict.Code
				if entry.Outcome != control.OutcomeAdmitted {
					entry.ClaimToken = admission.Verdict.Claim.Token
					deciding = append(deciding, entry.ClaimToken)
				}
			}
		}
		out.Entries = append(out.Entries, entry)
	}
	readable, err := api.controlClaimReadableBy(ctx, deciding)
	if err != nil {
		return nil, controlAdmissionUnavailable("claim visibility", err)
	}
	for i := range out.Entries {
		if token := out.Entries[i].ClaimToken; token != "" && !readable(token) {
			out.Entries[i].ClaimToken = ""
		}
	}
	return out, nil
}
