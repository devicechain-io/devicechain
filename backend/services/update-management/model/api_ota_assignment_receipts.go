// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deviceidentity"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrOTAReceiptConflict indicates that the key already binds a different frozen assignment request.
var ErrOTAReceiptConflict = errors.New("the OTA receipt key already binds a different assignment request")

// ErrOTASignedArtifactRequired leaves the handoff retryable until an active signer is available.
var ErrOTASignedArtifactRequired = errors.New("the approved OTA assignment requires an active signer")

// OTAReceiptKey is the source's immutable line identity within the request tenant.
type OTAReceiptKey struct {
	SourceInstance string
	OperationID    int64
	LineID         int64
	TenantEpoch    time.Time `gorm:"-"`
}

// OTAArtifactIdentity is the immutable artifact and minimum trust sealed by the caller.
type OTAArtifactIdentity struct {
	ArtifactID    uint
	ArtifactToken string
	Digest        string
	Component     string
	MinimumTrust  string
	SignerToken   string
}

// OTAAssignmentRequest names the exact device incarnation and artifact the caller approved.
type OTAAssignmentRequest struct {
	OTAReceiptKey       `gorm:"embedded"`
	DeviceToken         string
	DeviceIncarnation   int64
	OTAArtifactIdentity `gorm:"embedded"`
	UnitGeneration      sql.NullInt64 `gorm:"type:bigint"`
}

// OTAAssignmentDecision is a committed decision. A definitive refusal has a code and no references.
// Errors from AssignWithOTAReceipt carry no committed decision for the request.
type OTAAssignmentDecision struct {
	AssignmentToken string
	AttemptToken    string
	RefusalCode     string
	RefusalDetail   string
}

type otaAssignmentReceipt struct {
	TenantId              string
	OTAAssignmentRequest  `gorm:"embedded"`
	OTAAssignmentDecision `gorm:"embedded"`
}

func (k OTAReceiptKey) query(db *gorm.DB) *gorm.DB {
	return db.Model(&otaAssignmentReceipt{}).
		Where("source_instance = ? AND operation_id = ? AND line_id = ?", k.SourceInstance, k.OperationID, k.LineID)
}

func (k OTAReceiptKey) read(db *gorm.DB) (*otaAssignmentReceipt, error) {
	var rows []otaAssignmentReceipt
	if err := k.query(db).Limit(1).Find(&rows).Error; err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

func (r *otaAssignmentReceipt) replay(req OTAAssignmentRequest) (OTAAssignmentDecision, error) {
	if r == nil {
		return OTAAssignmentDecision{}, errors.New("OTA receipt disappeared after a concurrent insert")
	}
	frozen := r.OTAAssignmentRequest
	frozen.TenantEpoch = req.TenantEpoch // Validated against the local fence before reading the receipt.
	if frozen != req {
		return OTAAssignmentDecision{}, ErrOTAReceiptConflict
	}
	return r.OTAAssignmentDecision, nil
}

func (api *Api) checkOTAReceiptKey(ctx context.Context, key OTAReceiptKey) error {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) {
		return core.ErrNoTenant
	}
	if api.RDB.Microservice == nil || key.SourceInstance != api.RDB.Microservice.InstanceId ||
		core.ValidateToken(key.SourceInstance) != nil || key.OperationID <= 0 || key.LineID <= 0 {
		return refuse(CodeInvalidAssignment, "invalid OTA receipt key")
	}
	return nil
}

// otaReceiptTx pins the tenant life for both reads and writes, including receipt replay.
func (api *Api) otaReceiptTx(ctx context.Context, key OTAReceiptKey, scope *issuerScope, fn func(*gorm.DB) error) error {
	if err := api.checkOTAReceiptKey(ctx, key); err != nil {
		return err
	}
	tenant, _ := core.TenantFromContext(ctx)
	if scope != nil {
		s := api.issuers()
		return s.transaction(ctx, func(tx *gorm.DB) error {
			if _, err := s.locked(tx, *scope, false); err != nil {
				return err
			}
			if !key.TenantEpoch.Equal(timeFromErasureEpoch(scope.ErasureEpoch)) {
				return rdb.ErrTenantPurged
			}
			return fn(tx)
		})
	}
	return api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := controljournal.LockCaptureFence(tx); err != nil {
			return err
		}
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		inc, err := controljournal.EvidenceIncarnation(tx, tenant, now)
		if err != nil {
			return err
		}
		if !inc.Known || !inc.Epoch.Equal(key.TenantEpoch) {
			return rdb.ErrTenantPurged
		}
		return fn(tx)
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
}

func timeFromErasureEpoch(epoch int64) time.Time {
	if epoch == 0 {
		return time.Time{}
	}
	return time.UnixMicro(epoch)
}

func (api *Api) ReadOTAReceipt(ctx context.Context, req OTAAssignmentRequest) (*OTAAssignmentDecision, error) {
	if err := req.validate(); err != nil {
		return nil, err
	}
	var decision *OTAAssignmentDecision
	err := api.otaReceiptTx(ctx, req.OTAReceiptKey, nil, func(tx *gorm.DB) error {
		// A committed receipt belongs to its frozen unit, even after the
		// admission gate has closed and the device resolves to a successor.
		row, err := req.OTAReceiptKey.read(tx)
		if err != nil || row == nil {
			return err
		}
		found, err := row.replay(req)
		decision = &found
		return err
	})
	return decision, err
}

func (req OTAAssignmentRequest) validate() error {
	if core.ValidateToken(req.DeviceToken) != nil || core.ValidateToken(req.ArtifactToken) != nil ||
		req.DeviceIncarnation <= 0 || req.ArtifactID == 0 || req.UnitGeneration.Int64 < 0 ||
		(req.MinimumTrust != TrustSigned && req.MinimumTrust != TrustUnverified) {
		return refuse(CodeInvalidAssignment, "invalid frozen OTA assignment request")
	}
	digest, err := NormalizeDigest(req.Digest)
	if err != nil || digest != req.Digest || len(req.Component) == 0 || len(req.Component) > 64 {
		return refuse(CodeInvalidAssignment, "invalid frozen OTA artifact digest or component")
	}
	if req.MinimumTrust == TrustSigned && core.ValidateToken(req.SignerToken) != nil ||
		req.MinimumTrust == TrustUnverified && req.SignerToken != "" {
		return refuse(CodeInvalidAssignment, "invalid approved OTA signer")
	}
	return nil
}

// AssignWithOTAReceipt gives each committed line one durable decision even after reply loss.
func (api *Api) AssignWithOTAReceipt(ctx context.Context, req OTAAssignmentRequest) (OTAAssignmentDecision, error) {
	if err := req.validate(); err != nil {
		return OTAAssignmentDecision{}, err
	}
	tenant, _ := core.TenantFromContext(ctx)
	issuers := api.issuers()
	var scope issuerScope
	var scopePin *issuerScope
	var facts DeviceFacts
	var unitErr, preflightErr error
	if issuers.enabled {
		if err := api.checkOTAReceiptKey(ctx, req.OTAReceiptKey); err != nil {
			return OTAAssignmentDecision{}, err
		}
		var err error
		scope, err = issuers.capture(ctx)
		if err != nil {
			return OTAAssignmentDecision{}, err
		}
		if !req.TenantEpoch.Equal(timeFromErasureEpoch(scope.ErasureEpoch)) {
			return OTAAssignmentDecision{}, rdb.ErrTenantPurged
		}
		scopePin = &scope
		facts, unitErr = api.resolveOTAReceiptUnit(ctx, req)
		if unitErr == nil && api.requireUpdatePlane() == nil {
			facts, preflightErr = api.prepareOTAReceiptAssignment(ctx, tenant, req, facts)
		}
	}
	var decision OTAAssignmentDecision
	var created *UpdateAssignmentView
	admitUnit := func(tx *gorm.DB) error {
		if !issuers.enabled {
			facts, unitErr = api.admitOTAReceiptUnit(ctx, tx, req)
			return unitErr
		}
		if unitErr != nil {
			return unitErr
		}
		if api.PhysicalUnits && facts.Unit != nil {
			return unitswap.AdmitResolved(tx, *facts.Unit)
		}
		return nil
	}
	err := api.otaReceiptTx(ctx, req.OTAReceiptKey, scopePin, func(tx *gorm.DB) error {
		if prior, err := req.OTAReceiptKey.read(tx); err != nil {
			return err
		} else if prior != nil {
			decision, err = prior.replay(req)
			return err
		}
		if issuers.enabled {
			if err := issuers.admitLocked(tx, api.issuerBoot, tenant); err != nil {
				return err
			}
		}
		// A replaced or missing unit is a durable answer, recorded on the receipt below. Any
		// other admission failure records nothing.
		admissionErr := admitUnit(tx)
		if admissionErr != nil {
			var refusal *RefusalError
			if !errors.As(admissionErr, &refusal) || (refusal.Code != CodeDeviceReplaced && refusal.Code != CodeDeviceNotFound) {
				return admissionErr
			}
		}
		// The unique key arbitrates across replicas. A loser waits for the winner's
		// commit and then reads its finalized decision in a new READ COMMITTED statement.
		row := otaAssignmentReceipt{OTAAssignmentRequest: req}
		insert := tx
		if !req.UnitGeneration.Valid {
			insert = tx.Omit("UnitGeneration")
		}
		res := insert.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "source_instance"}, {Name: "operation_id"}, {Name: "line_id"}},
			DoNothing: true,
		}).Create(&row)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			prior, err := req.OTAReceiptKey.read(tx)
			if err != nil {
				return err
			}
			decision, err = prior.replay(req)
			return err
		}

		if err := api.RefuseDeletedTenant(ctx); err != nil {
			return err
		}
		if err := api.requireUpdatePlane(); err != nil {
			return err
		}
		// A refusal can follow a supersede CAS, and a PostgreSQL conflict aborts
		// its statement. Roll back the assignment work before recording either.
		err := admissionErr
		if err == nil {
			err = preflightErr
		}
		if err == nil {
			err = tx.Transaction(func(sp *gorm.DB) error {
				if !issuers.enabled {
					facts, err = api.prepareOTAReceiptAssignment(ctx, tenant, req, facts)
					if err != nil {
						return err
					}
				}
				created, err = api.assignOTAInTx(ctx, sp, req, facts)
				return err
			})
		}
		switch {
		case err == nil:
			decision.AssignmentToken, decision.AttemptToken = created.Assignment.Token, created.Attempt.Token
		case currentAssignmentConflict(err):
			decision.RefusalCode, decision.RefusalDetail = CodeUpdateInProgress, "a concurrent assignment won the device component"
		default:
			var refusal *RefusalError
			if !errors.As(err, &refusal) || refusal.Code == CodeDeviceLookupUnavailable {
				return err
			}
			decision.RefusalCode, decision.RefusalDetail = refusal.Code, refusal.Msg
		}
		res = req.OTAReceiptKey.query(tx).Select("assignment_token", "attempt_token", "refusal_code", "refusal_detail").Updates(decision)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return errors.New("failed to finalize the OTA receipt")
		}
		return nil
	})
	if err != nil {
		return OTAAssignmentDecision{}, err
	}
	if created != nil {
		api.publishCurrentAssignment(ctx, created, scope)
	}
	return decision, nil
}

func (api *Api) admitOTAReceiptUnit(ctx context.Context, tx *gorm.DB, req OTAAssignmentRequest) (DeviceFacts, error) {
	facts, err := api.resolveOTAReceiptUnit(ctx, req)
	if err != nil || facts.Unit == nil {
		return facts, err
	}
	return facts, unitswap.AdmitResolved(tx, *facts.Unit)
}

func (api *Api) resolveOTAReceiptUnit(ctx context.Context, req OTAAssignmentRequest) (DeviceFacts, error) {
	if !api.PhysicalUnits {
		if req.UnitGeneration.Valid {
			return DeviceFacts{}, unitswap.ErrUnavailable
		}
		return DeviceFacts{}, nil
	}
	if !req.UnitGeneration.Valid {
		return DeviceFacts{}, unitswap.ErrUnavailable
	}
	tenant, _ := core.TenantFromContext(ctx)
	facts, found, err := api.deviceOf(ctx, tenant, req.DeviceToken)
	if err != nil {
		return DeviceFacts{}, refuse(CodeDeviceLookupUnavailable, "reading fresh OTA device facts: %v", err)
	}
	if !found {
		return DeviceFacts{}, refuse(CodeDeviceNotFound, "no device with token %q", req.DeviceToken)
	}
	code, detail, hold := rolloutTargetIdentity(UpdateRolloutTarget{DeviceToken: req.DeviceToken,
		DeviceIncarnation: sql.NullInt64{Int64: req.DeviceIncarnation, Valid: true}, UnitGeneration: req.UnitGeneration}, facts, sql.NullTime{})
	if hold {
		return DeviceFacts{}, unitswap.ErrUnavailable
	}
	if code != "" {
		return DeviceFacts{}, refuse(code, "%s", detail)
	}
	return facts, nil
}

func (api *Api) prepareOTAReceiptAssignment(ctx context.Context, tenant string, req OTAAssignmentRequest, facts DeviceFacts) (DeviceFacts, error) {
	if facts.Unit == nil {
		var found bool
		var err error
		facts, found, err = api.Devices.DeviceOf(ctx, tenant, req.DeviceToken)
		if err != nil {
			return facts, refuse(CodeDeviceLookupUnavailable, "reading fresh OTA device facts: %v", err)
		}
		if !found {
			return facts, refuse(CodeDeviceNotFound, "no device with token %q", req.DeviceToken)
		}
	}
	if err := deviceidentity.ValidateID(facts.Incarnation); err != nil {
		return facts, refuse(CodeDeviceLookupUnavailable, "device %q has no valid incarnation", req.DeviceToken)
	}
	code, detail, hold := rolloutTargetIdentity(UpdateRolloutTarget{
		DeviceToken: req.DeviceToken, DeviceIncarnation: sql.NullInt64{Int64: req.DeviceIncarnation, Valid: true},
	}, facts, sql.NullTime{})
	if hold {
		return facts, refuse(CodeDeviceLookupUnavailable, "device %q identity is older than the approved incarnation", req.DeviceToken)
	}
	if code != "" {
		return facts, refuse(code, "%s", detail)
	}
	if facts.Disabled {
		return facts, refuse(CodeDeviceDisabled, "device %q is disabled", req.DeviceToken)
	}
	return facts, api.admitUpdate(ctx, req.DeviceToken, req.ArtifactToken)
}

func (api *Api) assignOTAInTx(ctx context.Context, tx *gorm.DB, req OTAAssignmentRequest, facts DeviceFacts) (*UpdateAssignmentView, error) {
	artifact, err := rdb.LockPinned[Artifact](tx, req.ArtifactID, clause.LockingStrengthShare)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, refuse(CodeArtifactNotAvailable, "the approved artifact %q is missing", req.ArtifactToken)
	}
	if err != nil {
		return nil, err
	}
	if artifact.State != StateAvailable || artifact.Token != req.ArtifactToken ||
		artifact.Component != req.Component || artifact.Digest != req.Digest {
		return nil, refuse(CodeArtifactNotAvailable, "the approved artifact %q is no longer available with the sealed identity", req.ArtifactToken)
	}
	if err := checkAssignmentProfile(artifact, req.DeviceToken, facts.Profile); err != nil {
		return nil, err
	}
	mode := assignmentCreateOnly
	if req.MinimumTrust == TrustSigned {
		mode = assignmentCreateSigned
	}
	return api.assignInTx(ctx, tx, req.DeviceToken, artifact, facts, mode, nil, req.SignerToken)
}

// OTAAssignmentEligibility reads the artifact contract and compatible profiles for preview.
// Assignment rechecks these facts and pins an active signer under the write transaction.
func (api *Api) OTAAssignmentEligibility(ctx context.Context, artifactToken string) (OTAArtifactIdentity, []string, error) {
	if tenant, ok := core.TenantFromContext(ctx); !ok || tenant == "" || core.IsSystemContext(ctx) {
		return OTAArtifactIdentity{}, nil, core.ErrNoTenant
	}
	var artifact *Artifact
	var signer string
	err := api.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{}, func(ctx context.Context, tx *gorm.DB) error {
		var err error
		artifact, err = api.ArtifactByToken(ctx, artifactToken)
		if err != nil || artifact == nil || artifact.Trust != TrustSigned {
			return err
		}
		pin, err := api.selectSignature(tx, artifact, false)
		if pin != nil {
			signer = pin.Signer.Token
		}
		return err
	})
	if err != nil {
		return OTAArtifactIdentity{}, nil, err
	}
	if artifact == nil {
		return OTAArtifactIdentity{}, nil, refuse(CodeArtifactNotAvailable, "no artifact with token %q", artifactToken)
	}
	if err := api.artifactAssignable(artifact); err != nil {
		return OTAArtifactIdentity{}, nil, err
	}
	profiles, err := assignmentProfiles(artifact)
	if err != nil {
		return OTAArtifactIdentity{}, nil, err
	}
	return OTAArtifactIdentity{
		ArtifactID: artifact.ID, ArtifactToken: artifact.Token, Digest: artifact.Digest,
		Component: artifact.Component, MinimumTrust: artifact.Trust, SignerToken: signer,
	}, profiles, nil
}

// ReadOTAAttemptStatus returns nil when the receipt and the two references do not identify a
// readable attempt. Superseded assignments still resolve to their original attempt.
func (api *Api) ReadOTAAttemptStatus(ctx context.Context, req OTAAssignmentRequest, assignmentToken, attemptToken string) (*ota.FleetAttemptStatus, error) {
	key := req.OTAReceiptKey
	var rows []ota.FleetAttemptStatus
	err := api.otaReceiptTx(ctx, key, nil, func(tx *gorm.DB) error {
		q := key.query(tx).
			Select("at.state, at.version, at.failure_code, at.failure_detail").
			Joins("JOIN update_assignments a ON a.tenant_id = ota_assignment_receipts.tenant_id AND a.token = ota_assignment_receipts.assignment_token").
			Joins("JOIN update_attempts at ON at.tenant_id = a.tenant_id AND at.assignment_id = a.id AND at.token = ota_assignment_receipts.attempt_token").
			Where("a.token = ? AND at.token = ?", assignmentToken, attemptToken)
		if api.PhysicalUnits || req.UnitGeneration.Valid {
			q = q.Where("ota_assignment_receipts.device_token = ? AND ota_assignment_receipts.device_incarnation = ? AND ota_assignment_receipts.unit_generation IS NOT DISTINCT FROM ?",
				req.DeviceToken, req.DeviceIncarnation, req.UnitGeneration).
				Where("a.device_token = ota_assignment_receipts.device_token AND a.device_incarnation = ota_assignment_receipts.device_incarnation AND a.unit_generation IS NOT DISTINCT FROM ota_assignment_receipts.unit_generation")
		}
		return q.Limit(1).Find(&rows).Error
	})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}
