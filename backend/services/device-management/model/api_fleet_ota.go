// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deviceidentity"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Only the caller's intent belongs in request identity. Resolve the artifact
// once per fresh plan, never as a prerequisite to replay.
type FleetOTAAssignIntent struct {
	ArtifactToken string `json:"artifactToken"`
	MaxInFlight   int32  `json:"maxInFlight"`
	CanaryFirst   bool   `json:"canaryFirst,omitempty"`
}

type FleetOTAArtifact struct {
	ArtifactID    string `json:"artifactId"`
	ArtifactToken string `json:"artifactToken"`
	Digest        string `json:"digest"`
	Component     string `json:"component"`
	MinimumTrust  string `json:"minimumTrust"`
	SignerToken   string `json:"signerToken"`
}

type fleetOTAContractIntent struct {
	FleetOTAArtifact
	MaxInFlight int32 `json:"maxInFlight"`
	CanaryFirst bool  `json:"canaryFirst,omitempty"`
}

func normalizeFleetOTA(in FleetOTAAssignIntent) (FleetOTAAssignIntent, error) {
	in.ArtifactToken = strings.TrimSpace(in.ArtifactToken)
	if core.ValidateToken(in.ArtifactToken) != nil || in.MaxInFlight < 1 || in.MaxInFlight > 1000 {
		return in, fleetErr(FleetCodeInvalidRequest, "otaAssign requires an artifact token and maxInFlight from 1 to 1000")
	}
	return in, nil
}

// FleetOTAPeer uses the mounted credential for device-management's OTA calls.
type FleetOTAPeer struct{ svcclient.Seam }

func NewFleetOTAPeer(um config.UserManagementConfiguration, url string) FleetOTAPeer {
	return FleetOTAPeer{svcclient.NewFleetOTASeam(um, url)}
}

// FleetOTAEligibilityReader reads eligibility using the bound OTA peer.
func FleetOTAEligibilityReader(peer svcclient.Seam) func(context.Context, string) (FleetOTAArtifact, []string, error) {
	return func(ctx context.Context, token string) (FleetOTAArtifact, []string, error) {
		tenant, ok := core.TenantFromContext(ctx)
		if !ok || tenant == "" || core.IsSystemContext(ctx) {
			return FleetOTAArtifact{}, nil, core.ErrNoTenant
		}
		var out struct {
			Eligibility struct {
				FleetOTAArtifact
				Profiles []string `json:"compatibleProfiles"`
			} `json:"otaAssignmentEligibility"`
		}
		const query = `query($token:String!){ otaAssignmentEligibility(artifactToken:$token){
			artifactId artifactToken digest component minimumTrust signerToken compatibleProfiles
		} }`
		err := peer.Client.Query(ctx, peer.URL, tenant, query, map[string]any{"token": token}, &out)
		return out.Eligibility.FleetOTAArtifact, out.Eligibility.Profiles, err
	}
}

var fleetOTADigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func (api *Api) planFleetOTA(ctx context.Context, n *fleetNormalized) (*FleetPlan, error) {
	unavailable := fleetErr(FleetCodeActivationUnverified, "OTA eligibility could not be verified; retry")
	if api.OTAEligibility == nil {
		return nil, unavailable
	}
	in := n.intent.(FleetOTAAssignIntent)
	artifact, profiles, err := api.OTAEligibility(ctx, in.ArtifactToken)
	if err != nil {
		var refusal *svcclient.GraphQLError
		if errors.As(err, &refusal) && len(refusal.Codes) == 1 {
			switch code := refusal.Codes[0]; code {
			case "ARTIFACT_NOT_AVAILABLE", "UNVERIFIED_ARTIFACT_REFUSED":
				return nil, fleetErr(code, "the artifact is not eligible for assignment")
			}
		}
		return nil, unavailable
	}
	id, err := strconv.ParseInt(artifact.ArtifactID, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != artifact.ArtifactID || artifact.ArtifactToken != in.ArtifactToken ||
		!fleetOTADigest.MatchString(artifact.Digest) || artifact.Component == "" || len(artifact.Component) > 64 ||
		(artifact.MinimumTrust != ota.TrustSigned && artifact.MinimumTrust != ota.TrustUnverified) ||
		(artifact.MinimumTrust == ota.TrustSigned && core.ValidateToken(artifact.SignerToken) != nil) ||
		(artifact.MinimumTrust == ota.TrustUnverified && artifact.SignerToken != "") || len(profiles) == 0 {
		return nil, unavailable
	}
	compatible := make(map[string]bool, len(profiles))
	for _, p := range profiles {
		if core.ValidateToken(p) != nil {
			return nil, unavailable
		}
		compatible[p] = true
	}
	ids := make(map[string]uint, len(n.tokens))
	generations := map[uint]int64{}
	refusals := map[string]string{}
	err = api.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{}, func(ctx context.Context, tx *gorm.DB) error {
		return rdb.ForEachKeyBatch(n.tokens, func(batch []string) error {
			rows, err := api.rosterEntries(ctx, func(q *gorm.DB) *gorm.DB { return q.Where("devices.token IN ?", batch) })
			if err != nil {
				return err
			}
			for _, row := range rows {
				if err := deviceidentity.ValidateID(uint64(row.DeviceId)); err != nil {
					return unavailable
				}
				ids[row.DeviceToken] = row.DeviceId
				switch {
				case row.Disabled:
					refusals[row.DeviceToken] = "DEVICE_DISABLED"
				case !compatible[row.ProfileToken]:
					refusals[row.DeviceToken] = "INCOMPATIBLE_PROFILE"
				}
			}
			if api.Replacement != nil {
				var units []unitDevice
				query := tx.Model(&Device{}).Select("devices.id, (?) AS unit_generation", unitGenerationQuery(tx, "devices.id"))
				if err := rdb.FindByKeys(query, &units, "token", batch); err != nil {
					return err
				}
				if len(units) != len(rows) {
					return unavailable
				}
				for _, unit := range units {
					generations[unit.ID] = int64(unit.UnitGeneration)
				}
			}
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	sealed := *n
	sealed.intent = fleetOTAContractIntent{artifact, in.MaxInFlight, in.CanaryFirst}
	body, err := ledger.Canonical(sealed.intent)
	if err != nil {
		return nil, err
	}
	sealed.intentJSON = string(body)
	plan, err := buildFleetPlanWithDecisions(&sealed, ids, refusals, generations)
	if err == nil && in.CanaryFirst && plan.Lines[0].TargetId == nil {
		return nil, fleetErr(FleetCodeInvalidRequest, "the first OTA device must be admitted for a canary")
	}
	return plan, err
}

// DeleteDevice locks the device FOR UPDATE before redacting existing lines.
// Hold the frozen IDs through commit so deletion either sees the new lines
// or wins first and invalidates this plan. A reused token cannot stand in.
func lockFleetOTATargets(tx *gorm.DB, plan *FleetPlan) error {
	ids := make([]uint, 0, plan.Admitted)
	for _, line := range plan.Lines {
		if line.TargetId != nil {
			ids = append(ids, *line.TargetId)
		}
	}
	return rdb.ForEachKeyBatch(ids, func(batch []uint) error {
		q := tx.Select("id").Order("id").Clauses(clause.Locking{Strength: "KEY SHARE"})
		rows, err := rdb.FindByIds[Device](q, batch)
		if err != nil {
			return err
		}
		if len(rows) != len(batch) {
			return fleetErr(FleetCodeConflict, "an OTA target was deleted during planning; retry")
		}
		return nil
	})
}

// Filter before counting and paging. Omitting a kind filter must never
// expose an artifact contract or even include its row in the total.
func fleetVisibleOperations(ctx context.Context, db *gorm.DB) *gorm.DB {
	if auth.Authorize(ctx, auth.ArtifactRead) != nil {
		return db.Where("kind <> ?", FleetKindOTAAssign)
	}
	return db
}

func checkFleetOTARead(ctx context.Context, op *FleetOperation) error {
	if op.Kind == FleetKindOTAAssign {
		return auth.Authorize(ctx, auth.ArtifactRead)
	}
	return nil
}

func fleetOTAExplicit(op *FleetOperation) bool {
	return op.Kind == FleetKindOTAAssign && op.TargetKind == fleetTargetKindDeviceList &&
		ledger.DriverProtocol(op.DriverProtocol) == fleetRequiredProtocol(FleetKindOTAAssign, fleetTargetKindDeviceList)
}

func sealedOTAReplay(op *FleetOperation) (*FleetOperation, error) {
	if !fleetOTAExplicit(op) || op.Dispatch == FleetDispatchPlanning || op.ContractDigest == "" || op.PlanDigest == "" {
		return nil, fleetErr(FleetCodeConflict, "the OTA operation has no complete seal")
	}
	return op, nil
}

// Check the actual token, including on approval handover under the operation
// fence. A claimed authority string in FleetApprover is not proof of a grant.
func checkFleetOTAWriter(ctx context.Context, actor string) error {
	person, err := actiongate.AuthorizeApprover(ctx, auth.DeviceWrite)
	if err != nil {
		return err
	}
	c := person.Claims
	tenant, _ := core.TenantFromContext(ctx)
	if tenant == "" || c.Tenant != tenant || core.IsSystemContext(ctx) ||
		(actor != "" && actor != person.Principal) ||
		strings.HasPrefix(c.Username, auth.ServiceAccountSubjectPrefix) ||
		strings.HasPrefix(c.Subject, auth.ServiceAccountSubjectPrefix) {
		return auth.ErrForbidden
	}
	if err := auth.Authorize(ctx, auth.FleetOperate); err != nil {
		return err
	}
	return auth.Authorize(ctx, auth.ArtifactWrite)
}
