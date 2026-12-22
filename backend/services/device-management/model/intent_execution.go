// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// IntentExecutionRequest describes a hypothetical wave. The caller supplies
// reviewed identities, never a list of lines to execute or a grant of authority.
type IntentExecutionRequest struct {
	IntentID, Version, Epoch int64
	CompilerBuild            string
	Spec                     intent.Spec
	Reviewed                 []ExecutionIdentity
}

type ExecutionIdentity struct {
	DeviceID int64
	Token    string
}

type ExecutionMember struct {
	intent.Row
	ProfileVersionID, Generation, Revision int64
	Origin                                 control.Stamp // digest only, never serve the writer reference
	WrittenAt                              time.Time
	Claim, Code                            string
}

// IntentExecutionPreview is evidence only. Wave contains the candidate lines
// in posting order before the release gates. No posting can consume this type.
type IntentExecutionPreview struct {
	Code                                             string
	DigestVersion                                    int32
	Digest                                           string
	MaxDevicesPerWave, MaxWavesPerHour, MaxOpenWaves int32
	Safety                                           ledger.Safety
	ClaimGeneration                                  int64
	ClaimsEnforced                                   bool
	Interlock                                        string
	Members, Wave                                    []ExecutionMember
}

func (r IntentExecutionRequest) validate() error {
	if r.IntentID < 1 || r.Version < 1 || r.Epoch < 1 || r.CompilerBuild != intent.CompilerBuild {
		return errors.New("invalid intent identity, epoch, version or compiler build")
	}
	s := r.Spec
	if err := s.Validate(); err != nil {
		return err
	}
	if s.Class != intent.ClassOptimization || s.Value.Unset || s.Ceiling.MaxDevices > intent.MaxDevicesPerIntent {
		return errors.New("execution preview requires a bounded OPTIMIZATION config.set with a value")
	}
	if len(r.Reviewed) == 0 || int64(len(r.Reviewed)) > s.Ceiling.MaxDevices {
		return errors.New("reviewed membership must be nonempty and within the spec ceiling")
	}
	tokens := make(map[string]bool, len(r.Reviewed))
	var last int64
	for _, member := range r.Reviewed {
		if member.DeviceID <= last || tokens[member.Token] || core.ValidateToken(member.Token) != nil {
			return errors.New("reviewed identities require increasing positive ids and unique device tokens")
		}
		tokens[member.Token] = true
		last = member.DeviceID
	}
	return nil
}

// PreviewIntentExecution reads the complete frozen target, desired heads and
// claims under one limited, read-only REPEATABLE READ snapshot. A caller may
// compare an earlier digest, but cannot supply any of the current facts.
func (api *Api) PreviewIntentExecution(ctx context.Context, r IntentExecutionRequest, expected string) (*IntentExecutionPreview, error) {
	if err := r.validate(); err != nil {
		return nil, err
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return nil, core.ErrNoTenant
	}
	db := api.RDB.DB(ctx)
	if db.Dialector.Name() != "postgres" {
		return nil, intentseam.ErrPostgresOnly
	}
	var out *IntentExecutionPreview
	err := api.IntentSeam.Run(ctx, db, intentseam.OpExecution, func(tx *gorm.DB) (bool, error) {
		version, head, err := readAttributeControlVersion(tx, tenant)
		if err != nil {
			return false, err
		}
		rows, rej, err := intentseam.ExecutionRows(tx, r.Spec)
		if err != nil || rej.Rejected {
			out = &IntentExecutionPreview{Code: rej.Code}
			return rej.Rejected, err
		}
		ids := make([]uint, len(rows))
		for i, row := range rows {
			ids[i] = uint(row.DeviceID)
		}
		coverage := make(map[uint]*ControlDeviceCoverage, len(ids))
		checkedScopes := false
		err = rdb.ForEachKeyBatch(ids, func(batch []uint) error {
			c, err := controlCoverageForHead(tx, batch, version.at, head)
			if err != nil {
				return err
			}
			// Every batch sees the same group claims. A partial reverse
			// index from an old writer cannot prove nonmembership.
			if !checkedScopes && len(c.groupScopes) > 0 {
				if err := version.readScopes(tx, batch[0], c.groupScopes); err != nil {
					return err
				}
				for _, scope := range c.groupScopes {
					complete, err := version.scopeComplete(tx, api, scope)
					if err != nil {
						return err
					}
					if !complete {
						return errors.New("cannot verify group claim coverage")
					}
				}
				checkedScopes = true
			}
			for id, device := range c.Devices {
				coverage[id] = device
			}
			return nil
		})
		if err != nil {
			return false, err
		}
		out, err = executionPreview(tenant, r, rows, version, coverage, expected)
		return out != nil && out.Code != "", err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func executionPreview(tenant string, r IntentExecutionRequest, rows []intentseam.ExecutionRow, version attributeControlVersion,
	coverage map[uint]*ControlDeviceCoverage, expected string) (*IntentExecutionPreview, error) {
	s := r.Spec
	out := &IntentExecutionPreview{DigestVersion: 1, ClaimGeneration: version.generation, ClaimsEnforced: control.Enforced,
		MaxDevicesPerWave: int32(min(50, int64(len(rows)), s.Reconcile.MaxLinesPerReconcile)),
		MaxWavesPerHour:   4, MaxOpenWaves: 1, Interlock: "UNAVAILABLE"}
	if int64(len(rows)) > s.Ceiling.MaxDevices {
		return &IntentExecutionPreview{Code: intentseam.CodeTargetTooLarge}, nil
	}
	// A selector may shrink. It may never substitute a new id for the
	// reviewed token, change a reviewed id's token, or add a member.
	next := 0
	var last int64
	for _, row := range rows {
		if row.DeviceID <= last {
			return nil, errors.New("execution observation is not strictly ordered")
		}
		last = row.DeviceID
		for next < len(r.Reviewed) && r.Reviewed[next].DeviceID < row.DeviceID {
			next++
		}
		if next == len(r.Reviewed) || r.Reviewed[next] != (ExecutionIdentity{row.DeviceID, row.Token}) {
			return &IntentExecutionPreview{Code: "UNREVIEWED_MEMBER"}, nil
		}
		m, err := executionMember(s, row, version.at, coverage[uint(row.DeviceID)])
		if err != nil {
			return nil, err
		}
		if m.Code == "ELIGIBLE" {
			if len(out.Wave) < int(out.MaxDevicesPerWave) {
				out.Wave = append(out.Wave, m)
			} else {
				m.Code = "WAVE_LIMIT"
			}
		}
		out.Members = append(out.Members, m)
	}
	// Validate the exact explicit list with the bulk planner. Stop before
	// sealing a HUMAN_DIRECT contract. There is no reservation or approval.
	one := int32(1)
	req := &FleetOperationCreateRequest{Kind: FleetKindConfigSet,
		ConfigSet: &FleetConfigSetIntent{Key: s.Point.ConfigKey, ValueType: s.Value.ValueType, Value: s.Value.Value},
		Safety:    FleetSafetyRequest{MaxPostsPerSecond: &one, FailureThreshold: &one, AmbiguityThreshold: &one}}
	for _, m := range out.Wave {
		req.DeviceTokens = append(req.DeviceTokens, m.Token)
	}
	if len(out.Wave) > 0 {
		n, err := normalizeFleetRequest(req)
		if err != nil {
			return nil, err
		}
		if err := n.validateNewIntent(req); err != nil {
			return nil, err
		}
		out.Safety = n.safety
	} else {
		safety, err := normalizeFleetSafety(req.Safety)
		if err != nil {
			return nil, err
		}
		out.Safety = safety
	}
	// Canonical v1 binds both cohorts (including in-sync, refused and
	// deferred rows), not just the wave. Exclude the observation clock and
	// expected digest so unchanged observations compare equal.
	digest, err := ledger.Digest(struct {
		Kind, Tenant  string
		TenantEpoch   time.Time
		CoverageEpoch int64
		Request       IntentExecutionRequest
		Preview       *IntentExecutionPreview
	}{"intent.config.set", tenant, version.incarnation.Epoch.UTC(), version.epoch, r, out})
	if err != nil {
		return nil, err
	}
	if expected != "" && expected != digest {
		return &IntentExecutionPreview{Code: "STALE_PREVIEW"}, nil
	}
	out.Digest = digest
	return out, nil
}

func executionMember(s intent.Spec, row intentseam.ExecutionRow, at time.Time, coverage *ControlDeviceCoverage) (ExecutionMember, error) {
	head := AttributeGeneration{Generation: row.Generation, OriginClass: row.OriginClass,
		OriginWriter: row.OriginWriter, OriginGeneration: row.OriginGeneration}
	origin, recorded := head.Origin()
	m := ExecutionMember{Row: row.Row, ProfileVersionID: row.ProfileVersionID, Generation: row.Generation,
		Revision: row.Revision, WrittenAt: row.UpdatedAt.UTC(), Origin: origin}
	code, err := intent.Classify(s, row.Row, at)
	if err != nil {
		return m, err
	}
	if coverage == nil {
		return m, fmt.Errorf("missing claim coverage for device %d", row.DeviceID)
	}
	// Never borrow the existing planner's HUMAN_DIRECT origin or project
	// SHADOW's effective continue as a positive arbitration result.
	admission, err := coverage.Admit(control.Effect{Kind: control.KindBulk,
		Stamp: control.Stamp{Class: control.ClassOptimization}}, s.Point.ConfigKey, at)
	if err != nil {
		return m, err
	}
	m.Claim = string(admission.Verdict.Outcome)
	if admission.Undecided {
		m.Claim = "UNKNOWN"
	}
	switch {
	case code != intent.CodeDrifted:
		m.Code = string(code)
	case row.Generation < 0 || (row.Present && row.Generation == 0) || (row.Generation > 0 && (!recorded || row.UpdatedAt.IsZero() || row.UpdatedAt.After(at))):
		m.Code = "HEAD_UNVERIFIED"
	case strings.HasPrefix(row.ValueDigest, "OVERSIZE:"):
		m.Code = "VALUE_OVERSIZE"
	case origin.Class == control.ClassManual && int64(at.Sub(row.UpdatedAt)/time.Second) < s.Reconcile.ManualDwellSeconds:
		m.Code = "MANUAL_DWELL"
	case admission.Undecided:
		m.Code = "CLAIM_UNKNOWN"
	case admission.Verdict.Outcome == control.OutcomeWouldRefuse:
		m.Code = admission.Verdict.Code
	case admission.Verdict.Outcome != control.OutcomeAdmitted:
		m.Code = "CLAIM_UNKNOWN"
	default:
		m.Code = "ELIGIBLE"
	}
	return m, nil
}
