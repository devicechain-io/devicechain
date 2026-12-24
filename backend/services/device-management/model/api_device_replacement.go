// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/devicechain-io/dc-device-management/model/identity"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/google/uuid"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrCredentialIdRequired is returned when a replacement asks for a credential type
// the server cannot invent an identifier for. Only ACCESS_TOKEN is mintable — its id
// IS the bearer, so a random UUID is a complete credential — while MQTT_BASIC
// needs a chosen username. It is a sentinel so
// a caller can distinguish "you forgot the id" from "that type does not exist",
// which are different operator mistakes with different fixes.
//
// The same distinction already exists on the provisioning path
// (provisionableCredentialType); this is the authenticated-operator analogue, where
// supplying the material is possible and so the answer is "supply it" rather than
// "unsupported".
var ErrCredentialIdRequired = errors.New("credentialId is required for this credential type: only ACCESS_TOKEN can be minted server-side")

// ReplaceDevice binds a NEW physical unit to an EXISTING logical device identity
// (ADR-074): it retires every credential the outgoing unit could authenticate with,
// mints one for the incoming unit, and writes an append-only DeviceReplacement
// record of the swap. All three happen in one transaction.
//
// # What carries forward, and why nothing has to be moved
//
// Events, alarms, relationship edges, group memberships and the command vocabulary
// all key on the DEVICE — its row id, or its token across a service seam (ADR-044) —
// and this operation changes neither. So "history carries forward" is not something
// this function does; it is something it is careful NOT to break. The whole design
// of ADR-014 (identity stable, credentials rotatable) is what makes that true, and
// DeviceReplaceRequest carrying no identity field is what keeps it true.
//
// # The retirement is the security-critical half
//
// Minting a credential for the new unit is the obvious half and the harmless one.
// DISABLING the outgoing ones is what this operation is FOR: a failed unit is
// commonly still powered, still in someone's hands, or on a bench — and until its
// credential is disabled it authenticates exactly as it always did, under the
// identity now also held by its replacement. Two units answering as one device
// produces telemetry no reader can attribute and a device-state projection that
// flaps between them.
//
// 🔴 THAT IS ALSO WHY THIS IS NOT "createDeviceCredential, then remember to disable
// the old ones". Those are two mutations with nothing joining them; the second is
// the one an operator under pressure skips, and skipping it leaves a live duplicate
// with no signal that anything is wrong. Here the retirement and the mint are one
// transaction: either the swap happened or it did not.
//
// Credentials are DISABLED, not deleted. The row survives so the historical binding
// stays readable and the replacement record's RetiredCredentialTokens resolve to
// something. presentedCredentialStatement — the one statement both credential
// finders run, DeviceCredentialByCredentialId (events, access-token connects) and
// deviceCredentialForConnect (MQTT password connects) — matches `enabled = true`
// only, so a retired credential authenticates nothing. Its copy in any replica's credential
// cache is evicted after the commit: on this replica before the call returns, on the others
// by broadcast, and within 5 s on one the broadcast does not reach.
//
// MQTT clearance runs before commit and leaves a failed attempt prepared. The eSIM writer
// independently checks the session's replacement ID under this same lock.
//
// # Consequences a caller should know
//
//   - A device with no live credential is replaced successfully, retiring nothing.
//     A unit that died before it ever provisioned is exactly the case the operation
//     exists for, so refusing it would be backwards.
//   - The retired credential ids stay OCCUPIED. The live-rows unique index over
//     (tenant_id, credential_type, credential_id) does not consider `enabled`, so
//     reusing the outgoing unit's credential id for the incoming one is refused by
//     the database. That is the correct answer — reuse would make the two units
//     indistinguishable at authentication, which is the thing being prevented — and
//     it fails loudly rather than silently rebinding.
//   - PostgreSQL stamps the journal when the swap is applied. The caller's
//     clock is the fallback for deterministic SQLite tests.
//
// Preparation and commit both pin the same device. No DM row lock is
// held during an owner call. Until those owners and rollout qualification
// are available the mutation refuses before preparing anything.
func (api *Api) ReplaceDevice(ctx context.Context, request *DeviceReplaceRequest,
	actor string, now time.Time) (*DeviceReplaceResult, error) {
	return api.replaceUnit(ctx, request, actor, now, nil)
}

// ResumeReplacement requires a named operator and the exact operation; it need
// not be the one who prepared it (callers check device:write). A prepared swap
// needs fresh credential input. A committed swap returns its journal entry.
func (api *Api) ResumeReplacement(ctx context.Context, request *DeviceReplaceRequest, actor string, now time.Time, binding unitswap.Binding) (*DeviceReplaceResult, error) {
	return api.replaceUnit(ctx, request, actor, now, &binding)
}

// ResumeReplacementByOperation resolves the operator's operation to its pinned binding.
func (api *Api) ResumeReplacementByOperation(ctx context.Context, request *DeviceReplaceRequest, actor string, now time.Time, operation string) (*DeviceReplaceResult, error) {
	if operation == "" {
		return nil, errors.New("a replacement operation ID is required")
	}
	// The read below answers with replacement off; resuming does not.
	if api.Replacement == nil {
		return nil, unitswap.ErrUnavailable
	}
	// The lookup below is database work, so the slot is taken first.
	release, err := api.takeReplacementSlot()
	if err != nil {
		return nil, err
	}
	defer release()
	op, err := api.DeviceReplacementOperation(ctx, request.DeviceToken, operation)
	if err != nil {
		return nil, err
	}
	if op == nil {
		return nil, errors.New("replacement operation was not found for this device")
	}
	binding := op.binding()
	return api.replaceInSlot(ctx, request, actor, now, &binding)
}

// ErrReplacementBusy refuses a new attempt or resume before any database work.
var ErrReplacementBusy = errors.New("another device replacement is running on this instance; try again when it finishes")

// TryAdvisoryLockSession pins a connection across broker waits. Separate API
// handles can share the same underlying pool.
var replacementSlots sync.Map // *sql.DB -> struct{}, only while an attempt is running

// takeReplacementSlot admits one replacement per pool, and none on a pool that
// could not serve anything else while it runs. Without owners there is nothing
// to wait on, and prepare refuses.
func (api *Api) takeReplacementSlot() (func(), error) {
	if api.Replacement == nil {
		return func() {}, nil
	}
	pool, err := api.RDB.Database.DB()
	if err != nil {
		return nil, err
	}
	// database/sql reports zero for an unlimited pool.
	if pool.Stats().MaxOpenConnections == 1 {
		return nil, errors.New("raise maxOpenConnections to at least 2 so device replacement leaves a connection for other requests")
	}
	if _, busy := replacementSlots.LoadOrStore(pool, struct{}{}); busy {
		return nil, ErrReplacementBusy
	}
	return func() { replacementSlots.Delete(pool) }, nil
}

func (api *Api) replaceUnit(ctx context.Context, request *DeviceReplaceRequest, actor string, now time.Time, resume *unitswap.Binding) (*DeviceReplaceResult, error) {
	release, err := api.takeReplacementSlot()
	if err != nil {
		return nil, err
	}
	defer release()
	return api.replaceInSlot(ctx, request, actor, now, resume)
}

// replaceInSlot runs with the pool's replacement slot already held.
func (api *Api) replaceInSlot(ctx context.Context, request *DeviceReplaceRequest, actor string, now time.Time, resume *unitswap.Binding) (*DeviceReplaceResult, error) {
	var devices []*Device
	var err error
	pinned := resume != nil && api.Replacement != nil
	if pinned {
		// Never resolve, lock or read inventory from a successor under this token.
		if err := resume.Validate(ctx); err != nil {
			return nil, err
		}
		devices, err = api.DevicesById(ctx, []uint{resume.DeviceID})
	} else {
		devices, err = api.DevicesByToken(ctx, []string{request.DeviceToken})
	}
	if err != nil {
		return nil, err
	}
	if len(devices) == 0 || pinned && devices[0].Token != request.DeviceToken {
		return nil, fmt.Errorf("%w: device %q", gorm.ErrRecordNotFound, request.DeviceToken)
	}
	device := devices[0]

	var op UnitReplacement
	if pinned {
		op, err = api.prepareUnit(ctx, device, actor, resume, request.Confirmation)
		if err != nil {
			return nil, err
		}
		if op.Generation != nil {
			var recorded DeviceReplacement
			db := api.RDB.DB(ctx)
			if err := db.Unscoped().Where("device_id = ?", device.ID).Take(&recorded, *op.Generation).Error; err != nil {
				return nil, err
			}
			recorded.Device = device
			api.releaseReplacement(ctx, op)
			return &DeviceReplaceResult{Device: device, Replacement: &recorded}, nil
		}
	}

	credentialRequest, err := replacementCredentialRequest(request, device.Token)
	if err != nil {
		return nil, err
	}
	// Validate and render the new credential BEFORE the transaction opens, so a bad
	// credential type or an unparseable expiry refuses the whole replacement without
	// having retired anything.
	credential, err := buildDeviceCredential(api.DeviceSecretKey, device, credentialRequest)
	if err != nil {
		return nil, err
	}

	// The record is assembled here but its RetiredCredentialTokens are filled INSIDE
	// the transaction, from the same read that decides which rows to disable. Reading
	// the credentials out here and disabling them in there would let a credential
	// minted between the two reads survive the swap, still enabled and absent from
	// the record that claims to list everything this replacement retired.
	replacement := &DeviceReplacement{
		DeviceId:           device.ID,
		Actor:              actor,
		Reason:             rdb.NullStrOf(request.Reason),
		UnitIdentifier:     rdb.NullStrOf(request.UnitIdentifier),
		NewCredentialToken: credential.Token,
		NewCredentialType:  credential.CredentialType,
	}

	if !pinned {
		op, err = api.prepareUnit(ctx, device, actor, nil, request.Confirmation)
		if err != nil {
			return nil, err
		}
	}
	replacement.ID = op.NextGeneration
	if err := api.exchangeUnit(ctx, op); err != nil {
		return nil, err
	}
	if err := api.checkPreparedUnit(ctx, op.binding()); err != nil {
		return nil, err
	}
	open, err := api.Replacement.Drain(ctx, op.binding(), device.Token, op.activation)
	if err != nil {
		return nil, err
	}
	if err := request.Confirmation.record(replacement, op, open); err != nil {
		return nil, err
	}

	var retired []*DeviceCredential
	writeReplacement := func(tx *gorm.DB) error {
		if err := clearESIMOnTx(tx, device.ID); err != nil {
			return err
		}

		if err := tx.Model(&DeviceClaim{}).Where("device_id = ? AND status = ?", device.ID, ClaimStatusOpen).
			Updates(map[string]any{"status": ClaimStatusCanceled, "claim_secret": nil, "claim_secret_digest": nil}).Error; err != nil {
			return err
		}
		if err := deviceCertificateResetOnTx(tx, device).Delete(&DeviceCertificateReset{}).Error; err != nil {
			return err
		}

		// Match the journal trigger's entire lock set, even disabled and
		// soft-deleted rows. Disabling just one prior pin can already lock
		// the previous journal entry.
		var all []*DeviceCredential
		if err := tx.Unscoped().Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).Where("device_id = ?", device.ID).
			Order("id ASC").Find(&all).Error; err != nil {
			return err
		}
		retired = retired[:0]
		var pending []uint
		for _, cred := range all {
			if cred.CertificateRenewalPending {
				pending = append(pending, cred.ID)
			}
			if cred.Enabled && !cred.DeletedAt.Valid {
				retired = append(retired, cred)
			}
		}
		if len(pending) > 0 {
			at, err := rdb.WallNow(tx, func() time.Time { return now })
			if err != nil {
				return err
			}
			if err := rdb.ForEachKeyBatch(pending, func(ids []uint) error {
				return invalidatePendingX509Renewals(tx.Unscoped().Session(&gorm.Session{}), device.TenantId, ids, at)
			}); err != nil {
				return err
			}
		}

		if len(retired) > 0 {
			ids := make([]uint, 0, len(retired))
			for _, cred := range retired {
				ids = append(ids, cred.ID)
			}
			// Disable exactly the rows that were read, by id, so the record's retired
			// list and the rows actually retired cannot disagree.
			if err := rdb.ForEachKeyBatch(ids, func(batch []uint) error {
				return tx.Model(&DeviceCredential{}).Where("id IN ?", batch).Update("enabled", false).Error
			}); err != nil {
				return err
			}
			for _, cred := range retired {
				cred.Enabled = false
			}
		}

		tokens := make([]string, 0, len(retired))
		for _, cred := range retired {
			tokens = append(tokens, cred.Token)
		}
		encoded, err := json.Marshal(tokens)
		if err != nil {
			return err
		}
		replacement.RetiredCredentialTokens = encoded

		// Omit the Device association: the row already carries DeviceId, and letting
		// gorm write through the association would issue an upsert against the devices
		// table — a write to the identity this operation promises not to touch.
		if err := tx.Omit("Device").Create(credential).Error; err != nil {
			return err
		}
		// A truthful journal timestamp, independent of broker clocks or session expiry.
		at, err := rdb.WallNow(tx, func() time.Time { return now })
		if err != nil {
			return err
		}
		replacement.OccurredTime = at
		if err := tx.Omit("Device").Create(replacement).Error; err != nil {
			return err
		}
		credential.ReplacementGeneration = &replacement.ID
		return tx.Model(credential).UpdateColumn("replacement_generation", replacement.ID).Error
	}
	initialCredential, initialReplacement := *credential, *replacement
	err = api.installClearedUnit(ctx, op.binding(), device.Token, func(tx *gorm.DB) error {
		*credential, *replacement = initialCredential, initialReplacement
		if err := api.qualifyUnit(tx, op.binding(), op.activation); err != nil {
			return err
		}
		if op.activation == (control.PolicyStamp{}) {
			routes, err := api.unitRoutesInUse(tx, device.ID)
			if err != nil {
				return err
			}
			if replacement.CoveredRoutes, err = json.Marshal(routes); err != nil {
				return err
			}
		}
		if err := boundedUnitWrite(tx, func() error { return writeReplacement(tx) }); err != nil {
			return err
		}
		return commitUnit(tx, op.binding(), replacement.ID)
	})
	if err != nil {
		return nil, err
	}
	// The retired credentials may be held in memory by any replica: drop them, after the
	// commit, so the unit taken out of service stops authenticating on its next event.
	api.evictDeviceCredentials(ctx, device.TenantId, device.ID)
	api.evictDeviceByToken(ctx, device.Token)

	// The device was read before the transaction cleared this; the caller must not be shown the
	// retired unit's inventory as the replacement's.
	device.ESIM = ESIMInventory{}

	op.Generation = &replacement.ID
	api.releaseReplacement(ctx, op)

	// Attach the device the record points at, AFTER the transaction so no write can
	// go through the association. The row is created with the association omitted —
	// only DeviceId is stored — so without this the returned record carries a nil
	// Device, and every reader of the mutation's response sees a DIFFERENT
	// replacement record than deviceReplacements returns for the same row, which
	// Preloads it. The SDL declares `device: Device!`, so the resolver cannot answer
	// null there and hands back a zero-valued Device instead: an empty token, which
	// is a plausible value that is wrong rather than an error. The device is already
	// in hand here, so the honest answer costs nothing.
	replacement.Device = device

	return &DeviceReplaceResult{
		Device:             device,
		Replacement:        replacement,
		NewCredential:      credential,
		RetiredCredentials: retired,
	}, nil
}

// A release failure leaves the unacknowledged slots available for recovery.
func (api *Api) releaseReplacement(ctx context.Context, op UnitReplacement) {
	if err := api.exchangeUnit(ctx, op); err != nil {
		log.Error().Err(err).Str("operation", op.Operation).Msg("committed replacement awaits owner release")
	}
}

// replacementCredentialRequest folds the replacement's optional credential fields
// into the create request shape, applying the two defaults and the one refusal.
//
// Defaults: the type is ACCESS_TOKEN (matching provisioning), and the entity token
// is a fresh UUID (an operator has no reason to name a credential row).
//
// The refusal is the interesting one. An ACCESS_TOKEN's CredentialId is itself the
// bearer secret, so a random UUID is a complete, usable credential and minting one
// is right. For every other type the id is material that exists outside this system
// — a certificate thumbprint, an MQTT username — and inventing one would produce a
// credential that authenticates nothing while reporting success. That is the
// "unimplemented must fail loudly" line: a plausible value is worse than an error.
//
// The new credential is always ENABLED. A disabled one would leave the device with
// no way to authenticate at all, which is a worse outcome than the state the
// replacement was called to fix.
func replacementCredentialRequest(request *DeviceReplaceRequest, deviceToken string) (*DeviceCredentialCreateRequest, error) {
	credentialType := string(CredentialAccessToken)
	if request.CredentialType != nil {
		credentialType = *request.CredentialType
	}

	credentialId := ""
	switch {
	case request.CredentialId != nil && *request.CredentialId != "":
		credentialId = *request.CredentialId
	case CredentialType(credentialType) == CredentialAccessToken:
		credentialId = uuid.New().String()
	default:
		// An unknown type falls through here too, and that is fine: it reaches
		// buildDeviceCredential's vocabulary check either way. Only report the missing
		// id for a type that actually exists, so an operator who mistyped the TYPE is
		// not told to supply an id for it.
		if CredentialType(credentialType) == CredentialX509Certificate {
			return nil, identity.RefuseX509Elsewhere()
		}
		if CredentialType(credentialType).Valid() {
			return nil, fmt.Errorf("%w (%s)", ErrCredentialIdRequired, credentialType)
		}
	}

	credentialToken := uuid.New().String()
	if request.CredentialToken != nil && *request.CredentialToken != "" {
		credentialToken = *request.CredentialToken
	}

	return &DeviceCredentialCreateRequest{
		Token:           credentialToken,
		DeviceToken:     deviceToken,
		CredentialType:  credentialType,
		CredentialId:    credentialId,
		CredentialValue: request.CredentialValue,
		Enabled:         true,
		ExpiresAt:       request.ExpiresAt,
	}, nil
}

// DeviceReplacements lists replacement records (ADR-074), newest first, optionally
// narrowed to one device. It is a read over an append-only journal, so there is no
// by-id or by-token door to go with it: a single replacement is never addressed on
// its own, only read as part of a device's history.
func (api *Api) DeviceReplacements(ctx context.Context,
	criteria DeviceReplacementSearchCriteria) (*DeviceReplacementSearchResults, error) {

	results := make([]DeviceReplacement, 0)
	db, pag := api.RDB.ListOf(ctx, &DeviceReplacement{}, func(result *gorm.DB) *gorm.DB {
		if criteria.Device != nil {
			result = result.Where("device_id = (?)",
				api.RDB.DB(ctx).Model(&Device{}).Select("id").Where("token = ?", criteria.Device))
		}
		return result.Preload("Device")
	}, criteria.Pagination)
	db.Find(&results)
	if db.Error != nil {
		return nil, db.Error
	}

	devices := make([]*Device, len(results))
	for i := range results {
		devices[i] = results[i].Device
	}
	if err := loadESIM(api.RDB.DB(ctx), devices...); err != nil {
		return nil, err
	}
	return &DeviceReplacementSearchResults{
		Results:    results,
		Pagination: pag,
	}, nil
}

// RetiredCredentialTokenList decodes the stored JSON array of retired credential
// tokens, and NEVER returns nil.
//
// 🔴 THE NEVER-NIL PART IS A CONTRACT, NOT A COURTESY, and it is enforced on every
// exit below rather than asserted here. The SDL field is `retiredCredentialTokens:
// [String!]!` — non-null — so a nil slice renders `null` for a non-null field, which
// errors the WHOLE query rather than that one field. A journal read failing wholesale
// because one row's annotation is unreadable is exactly the outcome to avoid.
//
// 🔴 THE THIRD EXIT IS THE ONE THAT WAS WRONG, AND A MUTANT IS WHAT FOUND IT. The
// stored bytes `null` are VALID JSON: Unmarshal succeeds and leaves the slice nil, so
// a guard covering only "no bytes" and "decode failed" let a nil out through the one
// path that reported no error at all. Nothing written by ReplaceDevice can be `null`
// — it always marshals at least `[]` — which is precisely why no test working through
// ReplaceDevice could reach it. See TestRetiredCredentialTokenListIsAlwaysASlice.
func (r DeviceReplacement) RetiredCredentialTokenList() []string {
	tokens := make([]string, 0)
	if len(r.RetiredCredentialTokens) == 0 {
		return tokens
	}
	if err := json.Unmarshal(r.RetiredCredentialTokens, &tokens); err != nil {
		return make([]string, 0)
	}
	// A SUCCESSFUL decode can still leave a nil slice: `null` unmarshals into one
	// without error, and so does any JSON whose top level is not an array once the
	// error branch above has been passed. This is the exit the never-nil contract is
	// actually enforced on.
	if tokens == nil {
		return make([]string, 0)
	}
	return tokens
}
