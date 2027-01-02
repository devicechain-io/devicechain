// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type ESIMSource string

const (
	ESIMOperatorSeed ESIMSource = "OPERATOR_SEED"
	ESIMDeviceReport ESIMSource = "DEVICE_REPORT"
)

// ESIMInventory is a snapshot: one observation of the unit's eUICC. A nil field was absent
// from the observation, and recording it clears the stored value; no field is carried over
// from an earlier observation, so identifiers and labels always belong together.
type ESIMInventory struct {
	EID                  *string `gorm:"column:eid" json:"-"`
	ICCID                *string `gorm:"column:iccid" json:"-"`
	ActiveProfile        *string
	ConnectivityProvider *string
	Source               ESIMSource `gorm:"not null"`
	ObservedAt           *time.Time `gorm:"not null"`
}

// DeviceESIM belongs to a device incarnation. Device IDs come from the
// devices sequence and do not follow a token through delete and recreate.
// Naming the device key ID also gives the audit journal its numeric subject.
type DeviceESIM struct {
	TenantId      string `gorm:"size:128;primaryKey;not null"`
	ID            uint   `gorm:"column:device_id;primaryKey;autoIncrement:false"`
	ESIMInventory `gorm:"embedded"`
}

func (DeviceESIM) TableName() string { return "device_esim" }

// Read through Device so the live, tenant and customer predicates also apply
// to cache hits. Never take inventory from a cached copy or look it up by token.
func loadESIM(db *gorm.DB, devices ...*Device) error {
	ids := make([]uint, 0, len(devices))
	for _, device := range devices {
		if device != nil {
			ids = append(ids, device.ID)
		}
	}
	rows, err := rdb.LoadByKeyBatches(ids, func(batch []uint) ([]DeviceESIM, error) {
		var rows []DeviceESIM
		err := db.Model(&Device{}).Select("device_esim.*").
			Joins("JOIN device_esim ON device_esim.tenant_id = devices.tenant_id AND device_esim.device_id = devices.id").
			Where("devices.id IN ?", batch).Find(&rows).Error
		return rows, err
	})
	if err != nil {
		return errESIMRead
	}
	byID := make(map[uint]DeviceESIM, len(rows))
	for _, row := range rows {
		byID[row.ID] = row
	}
	for _, device := range devices {
		if device != nil {
			row := byID[device.ID]
			device.ESIM = ESIMInventory{}
			if row.TenantId == device.TenantId {
				device.ESIM = row.ESIMInventory
			}
		}
	}
	return nil
}

func loadDevicePageESIM(db *gorm.DB, devices []Device) error {
	rows := make([]*Device, len(devices))
	for i := range devices {
		rows[i] = &devices[i]
	}
	return loadESIM(db, rows...)
}

const (
	// maxESIMLabelLength bounds a profile or provider label, in characters.
	maxESIMLabelLength = 128
	// minICCIDDigits is the shortest ICCID accepted, so a label with this many digits
	// could hold a whole identifier.
	minICCIDDigits = 18
	// maxESIMClockSkew is how far ahead of this server an observation may be dated. A later
	// observation wins, so one dated far ahead would block every real one until then.
	maxESIMClockSkew = 5 * time.Minute
)

var (
	// An EID is 32 digits whose last two are check digits: the whole number leaves 1 on
	// division by 97 (GSMA SGP.29 v1.1, EID.R01 and section 10). Every EID is issued with
	// them, so one that fails was mistyped or truncated.
	eidDigits = regexp.MustCompile(`^[0-9]{32}$`)
	// ICCID observations must include the Luhn check digit (ITU-T E.118, section 4.1).
	iccidDigits = regexp.MustCompile(`^[0-9]{18,20}$`)

	// The messages never quote the value: it would reach logs and API responses.
	errESIMEID        = integrity.NewRefusal(integrity.ClassInvalid, "an EID must be 32 decimal digits with valid check digits")
	errESIMICCID      = integrity.NewRefusal(integrity.ClassInvalid, "an ICCID must be 18 to 20 decimal digits with a valid check digit, optionally padded to 20 characters with F")
	errESIMLabel      = integrity.NewRefusal(integrity.ClassInvalid, "an eSIM profile or provider label must be 1 to 128 characters without surrounding spaces, and may not contain an identifier")
	errESIMRead       = errors.New("could not read eSIM inventory")
	errESIMWrite      = errors.New("could not record eSIM inventory")
	errESIMSQLLogging = errors.New("eSIM identifier access requires PostgreSQL bind parameter redaction")

	// ErrESIMIdentifierInUse refuses an observation whose EID or ICCID another live device of
	// the tenant already holds. It carries CONFLICT and does not say which device holds it.
	ErrESIMIdentifierInUse = conflict.New("the EID or ICCID is already recorded for another device")

	// ErrESIMObservationInFuture refuses an observation dated more than maxESIMClockSkew ahead of
	// this server. For a device report the observation time is the broker's append time, so it
	// means the broker's clock and this service's disagree, and every report is refused until they agree.
	ErrESIMObservationInFuture = integrity.NewRefusal(integrity.ClassInvalid, "the eSIM observation time is in the future")
)

// canonicalESIMIdentifiers validates both identifiers and returns the ICCID as stored. A SIM
// keeps its ICCID in 10 bytes, so a shorter one reads back padded with F to 20 characters.
func canonicalESIMIdentifiers(eid, iccid *string) (*string, error) {
	if eid != nil && (!eidDigits.MatchString(*eid) || !validEIDCheckDigits(*eid)) {
		return nil, errESIMEID
	}
	if iccid == nil {
		return nil, nil
	}
	digits := *iccid
	if len(digits) == 20 {
		digits = strings.TrimRight(digits, "Ff")
	}
	if !iccidDigits.MatchString(digits) || !validICCIDCheckDigit(digits) {
		return nil, errESIMICCID
	}
	return &digits, nil
}

func validEIDCheckDigits(eid string) bool {
	remainder := 0
	for _, digit := range eid {
		remainder = (remainder*10 + int(digit-'0')) % 97
	}
	return remainder == 1
}

func validICCIDCheckDigit(iccid string) bool {
	sum := 0
	for i := range len(iccid) {
		digit := int(iccid[i] - '0')
		if (len(iccid)-i)%2 == 0 {
			digit *= 2
			if digit > 9 {
				digit -= 9
			}
		}
		sum += digit
	}
	return sum%10 == 0
}

// protectESIMSQL runs on the transaction that binds identifiers. A restricted role
// can suppress parameters on errors. If the server logs successful statements, its
// operator must suppress bind parameters there too before we send any identifiers.
func protectESIMSQL(tx *gorm.DB) error {
	if tx.Dialector.Name() != "postgres" {
		return nil
	}
	if err := tx.Exec(`SET LOCAL log_parameter_max_length_on_error = 0`).Error; err != nil {
		return err
	}
	var safe bool
	if err := tx.Raw(`SELECT current_setting('log_parameter_max_length')::integer = 0 OR (
		current_setting('log_statement') IN ('none', 'ddl') AND
		current_setting('log_min_duration_statement') = '-1' AND
		current_setting('log_min_duration_sample') = '-1' AND
		current_setting('log_transaction_sample_rate')::numeric = 0)`).Scan(&safe).Error; err != nil {
		return err
	}
	if !safe {
		return errESIMSQLLogging
	}
	return nil
}

// validESIMLabel keeps identifiers out of the labels, which readers without the identifier
// authority see and may filter on. It counts every digit in the label rather than looking for
// a run of them, so spaces or punctuation between the digits do not help.
func validESIMLabel(label *string) bool {
	if label == nil {
		return true
	}
	if *label == "" || strings.TrimSpace(*label) != *label || !utf8.ValidString(*label) ||
		utf8.RuneCountInString(*label) > maxESIMLabelLength {
		return false
	}
	digits := 0
	for _, r := range *label {
		if r == 0 {
			return false
		}
		if unicode.IsNumber(r) {
			digits++
		}
	}
	return digits < minICCIDDigits
}

// outgoingSessionLimit is how long after a hardware replacement a report on the device's ordinary
// topic may still be from the outgoing unit. The replacement retires every credential in its own
// transaction, so the outgoing unit opens no session afterwards and extends none; a session it
// already had ends at its grant's expiry, at most natsauth.DefaultUserJWTTTL after it was signed
// (12h in every release). The hour on top covers a connect in flight at the swap, and the clocks
// that each decide a part of this: the pod that signed the grant, the broker that ends the
// session, the broker that stamps the report, and whatever stamped the replacement (a v1.18
// replica uses its own clock, and stamps before it takes the device's lock).
const outgoingSessionLimit = natsauth.DefaultUserJWTTTL + time.Hour

// esimReportProof is what a device report shows about the physical unit that sent it.
type esimReportProof struct {
	replacementID uint      // from the topic the broker let the session publish on; zero for the ordinary one
	publishedAt   time.Time // zero when the message does not prove it
}

// fromUnitAfter reports whether the sender is the unit the latest replacement put in the field.
func (p esimReportProof) fromUnitAfter(latest DeviceReplacement) bool {
	if p.replacementID != 0 || latest.ID == 0 {
		return p.replacementID == latest.ID
	}
	// While a credential of earlier hardware is enabled, a session that uses this topic may be that
	// unit's, so only the topic with the id tells them apart. Once the last one is disabled, deleted
	// or moved, a session it opened lasts at most as long as one from before the swap: count from
	// the later of the two.
	if latest.PriorUnitEnabled {
		return false
	}
	since := latest.OccurredTime
	if latest.PriorUnitReleasedAt != nil && latest.PriorUnitReleasedAt.After(since) {
		since = *latest.PriorUnitReleasedAt
	}
	return p.publishedAt.After(since.Add(outgoingSessionLimit))
}

// ApplyDeviceESIMReport takes the last segment of the subject the broker let the device publish
// on: its token, or token~replacementID (messaging.DeviceReportSegment), which only a session of
// the unit that replacement put in the field is granted. Never infer a missing id from today's
// database: a report on the ordinary topic is the current unit's only once no session of an
// earlier one can be open (outgoingSessionLimit).
func (api *Api) ApplyDeviceESIMReport(ctx context.Context, segment string, observation ESIMInventory) error {
	token, replacementID, ok := messaging.ParseDeviceReportSegment(segment)
	if !ok {
		return gorm.ErrRecordNotFound // no device can have this name, and no grant covers it
	}
	publishedAt, _ := ctx.Value(deviceReportPublishTimeKey{}).(time.Time)
	proof := esimReportProof{replacementID: replacementID, publishedAt: publishedAt}
	at, _ := ctx.Value(deviceReportAppendTimeKey{}).(time.Time)
	if at.IsZero() {
		return integrity.NewRefusal(integrity.ClassInvalid, "missing device report append time")
	}
	resolve := ctx
	if replacementID != 0 {
		// The replacement proves which device of this name reported, under the lock below and without
		// a clock, so the append time is not held against the token's reuse.
		resolve = context.WithValue(ctx, deviceReportAppendTimeKey{}, nil)
	}
	id, err := api.reportingDeviceId(resolve, token)
	if err != nil {
		return err
	}
	observation.Source, observation.ObservedAt = ESIMDeviceReport, &at
	recorded, err := api.recordESIMObservation(ctx, id, observation, false, proof)
	if err == nil && !recorded {
		return &ConfigurationReportRefusal{Reason: ReportRejectedStale}
	}
	return err
}

// SeedDeviceESIM only fills or revises operator inventory. Check the source under
// the same lock as the write, since a delayed report can land during the lookup.
func (api *Api) SeedDeviceESIM(ctx context.Context, token string, observation ESIMInventory) (bool, error) {
	// The database clock, because ReplaceDevice stamps its journal with it: a seed entered just
	// after a swap must not read as older than the swap because this pod's clock is behind.
	now, err := rdb.WallNow(api.RDB.DB(ctx), time.Now)
	if err != nil {
		return false, err
	}
	now = now.UTC()
	id, err := api.deviceIdByToken(ctx, token)
	if err != nil {
		return false, err
	}
	observation.Source, observation.ObservedAt = ESIMOperatorSeed, &now
	return api.recordESIMObservation(ctx, id, observation, true, esimReportProof{})
}

// RecordESIMObservation is for authenticated ingest paths. The caller derives the source
// and tenant from the authenticated sender and supplies the resolved device's internal ID.
// Create, update, bulk, import and self-registration do not write inventory.
//
// Each newer observation replaces the whole snapshot (see ESIMInventory): a nil field clears
// the stored value, and an empty string is refused, so a caller maps "not reported" to nil.
// No proof of the sending unit is available here: once the hardware has been replaced, a device
// report must come through ApplyDeviceESIMReport, and is refused here (ReportRejectedReplacedUnit).
//
// False with no error means the observation is stale or a duplicate,
// predates the unit now in the field (ReplaceDevice),
// or the tenant has no such device. An identifier another device holds is
// ErrESIMIdentifierInUse, but only for an observation that would otherwise be recorded.
func (api *Api) RecordESIMObservation(ctx context.Context, deviceID uint, observation ESIMInventory) (bool, error) {
	return api.recordESIMObservation(ctx, deviceID, observation, false, esimReportProof{})
}

func (api *Api) recordESIMObservation(ctx context.Context, deviceID uint, observation ESIMInventory, seedOnly bool, proof esimReportProof) (bool, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || core.IsSystemContext(ctx) {
		return false, auth.ErrForbidden
	}
	if err := refuseScopedWrite(ctx); err != nil {
		return false, err
	}
	if deviceID == 0 || observation.ObservedAt == nil ||
		(observation.Source != ESIMOperatorSeed && observation.Source != ESIMDeviceReport) {
		return false, errors.New("eSIM inventory requires a device, source and observation time")
	}
	// Use the precision the database persists so a retried observation compares equal.
	observedAt := observation.ObservedAt.UTC().Truncate(time.Microsecond)
	if observedAt.IsZero() {
		return false, errors.New("eSIM inventory requires an observation time")
	}
	// A report whose topic names the unit may still be its first, which no clock can refuse; that
	// is known only under the lock.
	ahead := observedAt.After(time.Now().Add(maxESIMClockSkew))
	if ahead && proof.replacementID == 0 {
		return false, ErrESIMObservationInFuture
	}
	if observation.EID == nil && observation.ICCID == nil {
		return false, integrity.NewRefusal(integrity.ClassInvalid, "eSIM inventory requires an EID or ICCID")
	}
	iccid, err := canonicalESIMIdentifiers(observation.EID, observation.ICCID)
	if err != nil {
		return false, err
	}
	if !validESIMLabel(observation.ActiveProfile) || !validESIMLabel(observation.ConnectivityProvider) {
		return false, errESIMLabel
	}

	ctx = rdb.WithAuditActor(ctx, string(observation.Source))
	// Driver error text can include bound values. Suppress SQL tracing here and return
	// a fixed error so the caller can safely log or classify a failed observation.
	db := api.RDB.DB(ctx).Session(&gorm.Session{Logger: logger.Discard})
	var token string
	recorded := false
	err = db.Transaction(func(tx *gorm.DB) error {
		// The row lock orders this with ReplaceDevice and with other observations of the same
		// device: everything read below is what the write at the end applies to.
		current, err := rdb.LockPinned[Device](tx, deviceID, "NO KEY UPDATE")
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		// A disable can commit while a report waits for the lock.
		if observation.Source == ESIMDeviceReport && current.IsDisabled() {
			return &ConfigurationReportRefusal{Reason: ReportRejectedDeviceDisabled}
		}
		token = current.Token
		var stored DeviceESIM
		if err := tx.Where("device_id = ?", deviceID).Limit(1).Find(&stored).Error; err != nil {
			return err
		}
		if seedOnly && stored.Source == ESIMDeviceReport {
			return nil
		}
		// A late report can be newer than the swap even with perfect clocks.
		// Read the journal only after the lock wait. Older writers insert here
		// too, and their insert trigger clears inventory in the same transaction.
		latest, err := latestReportingUnit(tx, deviceID)
		if err != nil {
			return err
		}
		if observation.Source == ESIMDeviceReport {
			if !proof.fromUnitAfter(latest) {
				return &ConfigurationReportRefusal{Reason: ReportRejectedReplacedUnit}
			}
		} else if latest.ID != 0 && !observedAt.After(latest.OccurredTime) {
			return nil
		}
		// The first report of a unit its topic identifies is recorded whatever the clocks say: a
		// replacement clears the inventory, so nothing recorded, or only an operator's entry, means
		// this unit has not reported yet. Subsequent reports use append order.
		firstReport := proof.replacementID != 0 && stored.Source != ESIMDeviceReport
		if ahead {
			if !firstReport {
				return ErrESIMObservationInFuture
			}
			// The unit was not observed in the future: by the database's clock it was observed by
			// now. Recording the broker's time would also refuse every report until then.
			at, err := rdb.WallNow(tx, time.Now)
			if err != nil {
				return err
			}
			observedAt = at.UTC().Truncate(time.Microsecond)
		}
		if !firstReport && stored.ObservedAt != nil && !observedAt.After(*stored.ObservedAt) {
			return nil
		}
		if err := protectESIMSQL(tx); err != nil {
			return err
		}
		// Lock order, including first inserts: own device, tenant claim lock,
		// then inventory deletes and insert/update. Never lock a second device.
		// The liveness probe is a plain MVCC read. A racing delete/replacement
		// can still own a live identifier at that read, or have released it.
		// Neither path waits for the claim lock while holding inventory.
		// Checking under this lock keeps expected conflicts out of PostgreSQL's
		// unique-violation DETAIL, which can include the key even with redacted binds.
		if tx.Dialector.Name() == "postgres" {
			key := rdb.AdvisoryLockKey(tenant + "\x00esim-claim\x00")
			if err := tx.Exec(`SELECT pg_advisory_xact_lock(?)`, key).Error; err != nil {
				return err
			}
		}
		// At READ COMMITTED a waiter sees the preceding claim. Old deletes
		// leave at most one holder per unique key. Reap only those without
		// a live device, before either unique index can reject the write.
		live := tx.Model(&Device{}).Select("1").
			Where("devices.tenant_id = device_esim.tenant_id AND devices.id = device_esim.device_id")
		conflicts := func() *gorm.DB {
			return tx.Model(&DeviceESIM{}).Where("device_id <> ?", deviceID).
				Where("(eid = ? OR iccid = ?)", observation.EID, iccid)
		}
		if err := conflicts().Where("NOT EXISTS (?)", live).Delete(&DeviceESIM{}).Error; err != nil {
			return err
		}
		var holders int64
		if err := conflicts().Count(&holders).Error; err != nil {
			return err
		}
		if holders > 0 {
			return ErrESIMIdentifierInUse
		}

		recorded = true
		observation.ICCID, observation.ObservedAt = iccid, &observedAt
		row := DeviceESIM{TenantId: tenant, ID: deviceID, ESIMInventory: observation}
		if stored.ObservedAt == nil {
			return tx.Create(&row).Error
		}
		return tx.Model(&stored).Select("eid", "iccid", "active_profile", "connectivity_provider", "source", "observed_at").Updates(&row).Error
	})
	var refusal *ConfigurationReportRefusal
	switch {
	case errors.As(err, &refusal):
		return false, refusal
	case errors.Is(err, ErrESIMObservationInFuture):
		return false, ErrESIMObservationInFuture
	case errors.Is(err, rdb.ErrTenantPurged):
		return false, rdb.ErrTenantPurged
	case err == nil:
		if recorded {
			api.evictDeviceCredentials(ctx, tenant, deviceID)
			api.evictDeviceByToken(ctx, token)
		}
		return recorded, nil
	case conflict.Is(err), rdb.IsUniqueViolation(err):
		return false, ErrESIMIdentifierInUse
	case errors.Is(err, errESIMSQLLogging):
		return false, errESIMSQLLogging
	case ctx.Err() != nil:
		return false, ctx.Err()
	case rdb.IsStoreRefusingWrites(err), rdb.IsConnectionFailure(err):
		// Preserve outage classification for storehold without exposing driver text.
		return false, esimStoreFailure{err}
	default:
		// The state names the kind of failure without the driver's text.
		return false, fmt.Errorf("%w (SQLSTATE %q)", errESIMWrite, rdb.SQLState(err))
	}
}

type esimStoreFailure struct{ cause error }

func (esimStoreFailure) Error() string   { return errESIMWrite.Error() }
func (e esimStoreFailure) Unwrap() error { return e.cause }

// clearESIMOnTx forgets a unit's eSIM when the unit leaves the field. The identifiers belong to
// the hardware, so they become free for whichever device it is fitted to next.
func clearESIMOnTx(tx *gorm.DB, deviceID uint) error {
	return tx.Where("device_id = ?", deviceID).Delete(&DeviceESIM{}).Error
}

func latestReportingUnit(tx *gorm.DB, deviceID uint) (DeviceReplacement, error) {
	var latest DeviceReplacement
	err := tx.Select("id", "occurred_time", "prior_unit_enabled", "prior_unit_released_at").Where("device_id = ?", deviceID).
		Order("id DESC").Limit(1).Find(&latest).Error
	return latest, err
}
