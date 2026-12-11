// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"slices"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"gorm.io/gorm"
)

const (
	DeviceManagement = "device-management"
	CommandDelivery  = "command-delivery"
	SharedAttribute  = "shared_attribute"
	BulkAttribute    = "bulk_attribute"

	GuardDormant   = "DORMANT"
	GuardMissing   = "MISSING"
	GuardIncorrect = "INCORRECT"
)

type ReadinessEvidence struct {
	Tenant          string
	WriterUID       string
	Guard           string
	Paths           []string
	PolicyRevision  string
	Floor           string
	FloorCurrent    bool
	VerdictsCurrent bool
}

// ReadinessProbe identifies the process addressed by the writer census. The
// chart supplies the Pod UID through the downward API.
func ReadinessProbe(tenant string) ReadinessEvidence {
	return ReadinessEvidence{Tenant: tenant, WriterUID: os.Getenv("DC_POD_UID"), Paths: []string{}}
}

type ReadinessBlocker struct {
	Area    string
	Code    string
	Subject string
}

// AssessReadiness combines independent evidence. Missing evidence cannot be
// interpreted as an empty store, and a dormant guard proves installation only.
func AssessReadiness(tenant, revision string, evidence map[string]ReadinessEvidence, blockers []ReadinessBlocker) []ReadinessBlocker {
	add := func(area, code, subject string) {
		blockers = append(blockers, ReadinessBlocker{Area: area, Code: code, Subject: subject})
	}
	if !ledger.ControlClaimsSupported || !ledger.Drivable(2) {
		add("core", "LEDGER_CONTROL_CLAIMS_UNAVAILABLE", "")
	}
	for _, area := range []string{DeviceManagement, CommandDelivery} {
		owner, ok := evidence[area]
		if !ok || owner.Tenant != tenant {
			add(area, "STORE_EVIDENCE_UNAVAILABLE", "")
			continue
		}
		switch owner.Guard {
		case GuardDormant:
		case GuardMissing:
			add(area, "DATABASE_GUARD_MISSING", "")
		default:
			add(area, "DATABASE_GUARD_INCORRECT", "")
		}
		if owner.PolicyRevision != revision {
			add(area, "POLICY_FLOOR_STALE", "")
		}
		required := []string{SharedAttribute, BulkAttribute}
		if area == CommandDelivery {
			required = []string{string(StageCommandEnqueue), string(StageCommandDispatch), string(StageCampaignFiring)}
		}
		for _, path := range required {
			if !slices.Contains(owner.Paths, path) {
				add(area, "PATH_OBSERVATION_MISSING", path)
			}
		}
		if area == CommandDelivery && (!owner.FloorCurrent || owner.Floor == "" || owner.Floor != evidence[DeviceManagement].Floor ||
			evidence[DeviceManagement].Tenant != tenant) {
			add(area, "CLAIM_FLOOR_STALE", "")
		}
		if area == CommandDelivery && !owner.VerdictsCurrent {
			add(area, "COMMAND_VERDICT_STALE", "")
		}
	}
	return blockers
}

// FloorVersion ties the dispatch floor to the primary claim source and placement.
func FloorVersion(f control.ClaimFloor) string {
	if !f.Valid() {
		return ""
	}
	return f.Presence + "/" + strconv.Itoa(f.Group) + "/" + strconv.FormatUint(f.Placement, 10) +
		"/" + strconv.FormatInt(f.Incarnation, 10) + "/" + strconv.FormatInt(f.Generation, 10) +
		"/" + strconv.FormatInt(f.CoverageEpoch, 10)
}

// AuthorizeReadinessEvidence admits only user-management's existing tenant:read
// service token. The data-plane handler resolves the tenant from its request.
func AuthorizeReadinessEvidence(ctx context.Context) (string, error) {
	if err := auth.AuthorizeService(ctx, auth.TenantRead); err != nil {
		return "", err
	}
	claims, ok := auth.ClaimsFromContext(ctx)
	if !ok || claims.Subject != "user-management" || auth.IsAgentOrigin(claims) {
		return "", auth.ErrForbidden
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) {
		return "", core.ErrNoTenant
	}
	return tenant, nil
}

// ReadReadiness uses the same routed, capped pool as the observational journal.
// The transaction is read-only, including the owner's additional evidence.
func (j *Journal) ReadReadiness(ctx context.Context, tenant string, guard GuardContract,
	owner func(*gorm.DB, time.Time, *ReadinessEvidence) error,
) (ReadinessEvidence, error) {
	out := ReadinessEvidence{Tenant: tenant, Paths: []string{}}
	if routed, ok := core.TenantFromContext(ctx); !ok || tenant == "" || routed != tenant || core.IsSystemContext(ctx) {
		return out, core.ErrNoTenant
	}
	db := j.EvidenceDB(ctx)
	if db == nil || db.Dialector.Name() != "postgres" {
		return out, ErrStoreUnavailable
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		var now time.Time
		if err := tx.Raw("SELECT statement_timestamp()").Scan(&now).Error; err != nil {
			return err
		}
		var err error
		out.Guard, err = readGuard(tx, guard)
		if err != nil {
			return err
		}
		var policy Policy
		err = tx.Where("tenant_id = ?", tenant).Take(&policy).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		out.PolicyRevision = readinessPolicyRevision(policy, now)
		return owner(tx, now, &out)
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	return out, err
}

func readinessPolicyRevision(policy Policy, now time.Time) string {
	age := now.Sub(policy.SyncedAt)
	if _, err := control.ResolveV112Mode(policy.Requested, policy.Effective); err != nil ||
		policy.Effective != control.ModeShadow || policy.Revision < 0 || age < 0 || age >= 2*policyRefreshInterval {
		return ""
	}
	return strconv.FormatInt(policy.Revision, 10)
}

// ObservedPath checks for a recent committed SHADOW decision. A missing or
// unavailable observation cannot certify a path.
func ObservedPath(tx *gorm.DB, tenant string, now time.Time, stage Stage, kind control.Kind, baseline string) (bool, error) {
	query := tx.Model(&Row{}).Select("1").Where(
		"tenant_id = ? AND stage = ? AND inserted_at > ? AND inserted_at <= ? AND mode = ? AND action = ? AND baseline = ? AND result IN ?",
		tenant, stage, now.Add(-retention), now, control.ModeShadow, control.ActionContinue, baseline,
		[]control.Outcome{control.OutcomeAdmitted, control.OutcomeManualOverHold, control.OutcomeWouldRefuse})
	if kind != "" {
		query = query.Where("kind = ?", kind)
	}
	var observed bool
	err := tx.Raw("SELECT EXISTS (?)", query).Scan(&observed).Error
	return observed, err
}
