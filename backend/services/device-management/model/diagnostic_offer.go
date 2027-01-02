// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/secrets"
	"gorm.io/gorm"
)

type CrashOffer struct {
	ID        string
	Kind      string
	SizeBytes int64
	SHA256    string
}

var ErrInvalidOffer = errors.New("invalid crash offer")

// CrashReservation exposes only the opaque handle and the upload deadline.
type CrashReservation struct {
	RequestID  string     `json:"requestId"`
	Status     string     `json:"status"`
	AttemptID  string     `json:"attemptId,omitempty"`
	LeaseUntil *time.Time `json:"leaseUntil,omitempty"`
}

// OfferCrash rechecks the pre-body identity and consent under the same locks
// as the reservation. The caller supplies a fresh server-side storage target.
func (api *Api) OfferCrash(ctx context.Context, token, bearer string, pin DiagnosticIdentity, o CrashOffer,
	target DiagnosticAttempt, keys secrets.SecretStore) (CrashReservation, error) {
	digest, err := hex.DecodeString(o.SHA256)
	if core.ValidateToken(o.ID) != nil || o.Kind != "crash" || o.SizeBytes <= 0 || o.SizeBytes > MaxCrashBytes ||
		err != nil || len(digest) != 32 {
		return CrashReservation{}, ErrInvalidOffer
	}
	o.SHA256 = strings.ToLower(o.SHA256)
	var reply CrashReservation
	err = api.admitCrash(ctx, pin.TenantId, token, bearer, &pin, func(tx *gorm.DB, id DiagnosticIdentity, q *DiagnosticQuota, now time.Time) error {
		var r DiagnosticRequest
		// Search across generations so a replacement cannot inherit a retry ID.
		err := tx.Where("tenant_epoch = ? AND device_id = ? AND retry_id = ?", id.TenantEpoch, id.DeviceID, o.ID).Take(&r).Error
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
			r = DiagnosticRequest{TenantId: id.TenantId, TenantEpoch: id.TenantEpoch, DeviceID: id.DeviceID,
				UnitGeneration: id.UnitGeneration, RequestID: rand.Text(), RetryID: o.ID, Kind: o.Kind,
				SizeBytes: &o.SizeBytes, SHA256: &o.SHA256, ExpiresAt: now.Add(15 * time.Minute)}
		case err != nil:
			return err
		case r.UnitGeneration != id.UnitGeneration || r.Kind != o.Kind || r.SizeBytes == nil || *r.SizeBytes != o.SizeBytes ||
			r.SHA256 == nil || *r.SHA256 != o.SHA256:
			return ErrDiagnosticStale
		case r.CurrentAttemptID != nil:
			var held DiagnosticAttempt
			err := tx.Where("attempt_id = ? AND request_id = ? AND device_id = ? AND credential_id = ?",
				*r.CurrentAttemptID, r.RequestID, id.DeviceID, id.CredentialID).Take(&held).Error
			if err != nil {
				return err
			}
			if held.UnitGeneration != r.UnitGeneration || !held.TenantEpoch.Equal(id.TenantEpoch) {
				return ErrDiagnosticStale
			}
			if r.Status == "ready" && r.AcceptedAt != nil && held.LeaseUntil == nil {
				reply = CrashReservation{RequestID: r.RequestID, Status: r.Status}
				return nil
			}
			if r.Status != "uploading" || held.LeaseUntil == nil || !now.Before(*held.LeaseUntil) || !now.Before(r.ExpiresAt) {
				return ErrDiagnosticStale
			}
			reply = CrashReservation{r.RequestID, r.Status, held.AttemptID, held.LeaseUntil}
			return nil
		case r.Status != "released":
			return ErrDiagnosticStale
		}
		a := target
		a.CredentialID = id.CredentialID
		reserve := diagnosticReservation(r, &a, keys)
		if err := reserve(tx, q, now); err != nil {
			return err
		}
		reply = CrashReservation{r.RequestID, "uploading", a.AttemptID, a.LeaseUntil}
		return nil
	})
	if err != nil {
		return CrashReservation{}, err
	}
	return reply, nil
}
