// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"slices"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The two operator controls over what self-registration issued. Both take the profile's row
// lock FIRST and the device's second, the order a registration keeps, so neither can deadlock
// with one.

// errResetRetry is internal: a credential from a profile that is not among the profiles locked
// appeared between the reset's unlocked read and its locked one. Deleting it would act on a
// profile this transaction does not hold, so the pass starts again with the right set. It keeps
// the "profile before device" order true to the letter; it is not known to prevent a deadlock
// (none could be constructed without it), and TestProvisionResetWaitsForAnAdoptInFlight...
// is what drives it.
var errResetRetry = errors.New("the device's provisioning changed while it was being reset")

// ResetDeviceProvisioning hard-deletes every credential self-registration issued to the device
// and ends its live broker sessions, returning how many credentials it removed. The EARMARK
// stays, so the unit can register again, which is the way back from a revoke: revocation sticks
// until this is called.
//
// A credential an operator created is not touched. A device that holds none from any profile
// is a no-op returning zero. An unknown device is gorm.ErrRecordNotFound.
//
// A kick that could not be confirmed is recorded (PendingSessionKick) with the delete, so
// repeating the reset asks the broker again even though no credential is left to remove: the
// repeat returns zero and the kick's outcome.
//
// LOCK ORDER: the issuing profiles in id order, then the device, then its credentials in id
// order. An unlocked read finds the issuing profiles. If a credential from an unlocked
// profile appears before the device and its credentials are locked, retry the transaction.
func (api *Api) ResetDeviceProvisioning(ctx context.Context, deviceToken string) (int, error) {
	return api.resetDeviceProvisioning(ctx, deviceToken, false)
}

// ResetDeviceCertificates removes the device's certificate pins and ends its sessions.
// Its row, token, enrolment profile and other kinds of credential stay on the device.
func (api *Api) ResetDeviceCertificates(ctx context.Context, deviceToken string) (int, error) {
	if err := auth.Authorize(ctx, auth.DeviceWrite); err != nil {
		return 0, err
	}
	return api.resetDeviceProvisioning(ctx, deviceToken, true)
}

func (api *Api) resetDeviceProvisioning(ctx context.Context, deviceToken string, certificatesOnly bool) (int, error) {
	unit, err := deviceUnit(api.RDB.DB(ctx), deviceToken)
	if err != nil {
		return 0, err
	}
	var removed int
	var tenant string
	var deviceId uint
	err = retryUnitWrite(ctx, false, func() error {
		var err error
		removed, tenant, deviceId, err = api.resetDeviceProvisioningOnce(ctx, unit, certificatesOnly)
		if errors.Is(err, errResetRetry) {
			return errDevicesBusy
		}
		return err
	})
	if err != nil {
		return 0, err
	}
	if removed > 0 {
		api.evictDeviceCredentials(ctx, tenant, deviceId)
	}
	// Pending kicks are drained whether or not this call removed anything: a retry after a
	// failed kick finds no credentials left, and still owes the broker the kick.
	if kerr := api.drainSessionKicks(ctx, tenant, 0, func(db *gorm.DB) *gorm.DB {
		// Every origin: a reset ends the device's sessions, which settles a revoke's debt too.
		return db.Where("device_token = ?", deviceToken)
	}); kerr != nil {
		return removed, kerr
	}
	return removed, nil
}

func (api *Api) resetDeviceProvisioningOnce(ctx context.Context, unit *unitDevice, certificatesOnly bool) (removed int, tenant string, deviceId uint, err error) {
	device := &unit.Device
	scope := func(db *gorm.DB) *gorm.DB {
		db = db.Where("device_id = ?", device.ID)
		if certificatesOnly {
			return db.Where("credential_type = ?", CredentialX509Certificate)
		}
		return db.Where("provisioning_profile_id IS NOT NULL")
	}
	var profileIds []uint
	if err := scope(api.RDB.DB(ctx).Model(&DeviceCredential{})).Where("provisioning_profile_id IS NOT NULL").
		Distinct().Order("provisioning_profile_id ASC").Pluck("provisioning_profile_id", &profileIds).Error; err != nil {
		return 0, "", 0, err
	}

	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		removed = 0
		// Bounded: this can hold one issuing profile while it waits for the next, and a tenant
		// purge deletes them in no particular order.
		if err := boundedUnitWrite(tx, func() error {
			return rdb.ForEachKeyBatch(profileIds, func(batch []uint) error {
				var locked []ProvisioningProfile
				return tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id IN ?", batch).Order("id ASC").Find(&locked).Error
			})
		}); err != nil {
			return err
		}
		admit := AdmitUnit
		if len(profileIds) > 0 {
			admit = admitLaterUnit
		}
		if err := admit(tx, device.ID, unit.UnitGeneration); err != nil {
			return err
		}
		var issued []DeviceCredential
		if err := scope(tx).Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).
			Order("id ASC").Find(&issued).Error; err != nil {
			return err
		}
		return boundedUnitWrite(tx, func() error {
			if len(issued) == 0 {
				if certificatesOnly {
					return markDeviceCertificateReset(tx, device, api.deletionNow())
				}
				return nil
			}
			ids := make([]uint, 0, len(issued))
			for _, c := range issued {
				if c.ProvisioningProfileId != nil && !slices.Contains(profileIds, *c.ProvisioningProfileId) {
					return errResetRetry
				}
				ids = append(ids, c.ID)
			}
			if err := rdb.ForEachKeyBatch(ids, func(batch []uint) error {
				var gone []DeviceCredential
				if err := deleteCredentialsReturningOwners(tx.Unscoped().Where("id IN ? AND device_id = ?", batch, device.ID), &gone); err != nil {
					return err
				}
				removed += len(gone)
				return nil
			}); err != nil {
				return err
			}
			if certificatesOnly {
				if err := markDeviceCertificateReset(tx, device, api.deletionNow()); err != nil {
					return err
				}
			}
			if removed == 0 {
				return nil
			}
			// The kick is recorded in the same transaction as the delete, because the credentials
			// are about to be gone and a retry could not rediscover the device from them.
			return api.queueSessionKicksOnTx(tx, device.TenantId, kickOriginReset, []string{device.Token})
		})
	})
	return removed, device.TenantId, device.ID, err
}

// RevokeProvisionedDevices disables every credential the profile issued that is still enabled,
// ends the live broker sessions of the devices that held them, and returns how many credentials
// it disabled. The compromise answer: together with RotateProvisioningProfileSecret it shuts
// out whoever holds the fleet secret AND whatever it already registered. New registrations
// against the profile are untouched; a revoked device stays refused until its provisioning is
// reset.
//
// 🔴 THE PROFILE'S ROW LOCK IS TAKEN FIRST and held to the commit. A registration against the
// same profile holds it for the whole of its transaction, so one either committed before this
// read its credentials (and is revoked with the rest) or starts after this commits (and finds
// the revoke already in force). Without it a registration that was mid-flight would issue a
// credential this call never saw, and the operator would be told the fleet was revoked.
//
// A failure to confirm the sessions ended is ErrSessionsNotEnded: the revoke is saved, the
// count is the number disabled, and repeating the call asks again.
func (api *Api) RevokeProvisionedDevices(ctx context.Context, profileToken string) (int, error) {
	var disabled []DeviceCredential
	var profileId uint
	var tenant string
	// A move that commits while this waits on a credential's old owner is retried.
	err := retryWithdrawal(ctx, func() error {
		return api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
			disabled = disabled[:0]
			// The first attempt resolves the profile by token; a retry locks THAT profile by id,
			// so a profile deleted and re-created under the token meanwhile is never revoked by it.
			var profile *ProvisioningProfile
			var err error
			if profileId == 0 {
				profile, err = lockProfileByToken(tx, profileToken)
			} else {
				profile, err = rdb.LockPinned[ProvisioningProfile](tx, profileId, "UPDATE")
			}
			if err != nil {
				return err
			}
			profileId, tenant = profile.ID, profile.TenantId
			// Include disabled rows: an enable could be queued on a device.
			pins, err := lockWithdrawal(tx, tx.Where("provisioning_profile_id = ?", profile.ID))
			if err != nil {
				return err
			}
			return boundedUnitWrite(tx, func() error {
				var pinIDs []uint
				for _, pin := range pins {
					if pin.Enabled || pin.CertificateRenewalPending {
						pinIDs = append(pinIDs, pin.ID)
					}
				}
				if err := rdb.ForEachKeyBatch(pinIDs, func(batch []uint) error {
					var rows []DeviceCredential
					if err := tx.Clauses(clause.Returning{Columns: []clause.Column{{Name: "tenant_id"}, {Name: "device_id"}}}).
						Model(&rows).Where("id IN ?", batch).
						Updates(map[string]any{"enabled": false, "certificate_renewal_pending": false}).Error; err != nil {
						return err
					}
					disabled = append(disabled, rows...)
					return nil
				}); err != nil || len(disabled) == 0 {
					return err
				}
				// Record the kick with the disable, in the same transaction: a repeat finds nothing
				// enabled, and must still know which devices' sessions were never confirmed ended.
				ids := make([]uint, 0, len(disabled))
				for _, c := range disabled {
					ids = append(ids, c.DeviceId)
				}
				tokens, err := deviceTokensOf(tx, ids)
				if err != nil {
					return err
				}
				return api.queueSessionKicksOnTx(tx, tenant, profileId, tokens)
			})
		})
	})
	if err != nil {
		return 0, err
	}
	for _, c := range disabled {
		api.evictDeviceCredentials(ctx, c.TenantId, c.DeviceId)
	}
	// Drained whether or not this call disabled anything: kicks left pending by an earlier
	// revoke of the profile are retried here, and success means they were all confirmed.
	if kerr := api.drainSessionKicks(ctx, tenant, 0, func(db *gorm.DB) *gorm.DB {
		return db.Where("origin = ?", profileId)
	}); kerr != nil {
		return len(disabled), kerr
	}
	return len(disabled), nil
}
