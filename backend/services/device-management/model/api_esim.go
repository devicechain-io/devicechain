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
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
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
//
// The read-only tags keep general device updates, including saves of stale structs,
// from writing these columns. The inventory writer supplies an explicit SET clause.
//
// A nil ObservedAt on a Device means "nothing recorded" only when the row was read in full.
// The device-by-token cache and the credential lookups do not carry these columns, so a
// cached or authenticated Device can look unrecorded when it is not.
type ESIMInventory struct {
	EID                  *string    `gorm:"column:eid;type:text;<-:false" json:"-"`
	ICCID                *string    `gorm:"column:iccid;type:text;<-:false" json:"-"`
	ActiveProfile        *string    `gorm:"type:text;<-:false"`
	ConnectivityProvider *string    `gorm:"type:text;<-:false"`
	Source               ESIMSource `gorm:"type:text;<-:false"`
	ObservedAt           *time.Time `gorm:"<-:false"`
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

// RecordESIMObservation is for authenticated ingest paths. The caller derives the source
// and tenant from the authenticated sender and supplies the resolved device's internal ID.
// Create, update, bulk, import and self-registration do not write inventory.
//
// Each newer observation replaces the whole snapshot (see ESIMInventory): a nil field clears
// the stored value, and an empty string is refused, so a caller maps "not reported" to nil.
// The observation time alone determines which source wins.
//
// False with no error means the observation changed nothing: it is stale or a duplicate, it is
// it predates the unit now in the field (ReplaceDevice),
// or the tenant has no such device. An identifier another device holds is
// ErrESIMIdentifierInUse, but only for an observation that would otherwise be recorded.
func (api *Api) RecordESIMObservation(ctx context.Context, deviceID uint, observation ESIMInventory) (bool, error) {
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
	if observedAt.After(time.Now().Add(maxESIMClockSkew)) {
		return false, errors.New("the eSIM observation time is in the future")
	}
	if observation.EID == nil && observation.ICCID == nil {
		return false, errors.New("eSIM inventory requires an EID or ICCID")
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
		if stored := current.ESIM; stored.ObservedAt != nil && !observedAt.After(*stored.ObservedAt) {
			return nil
		}
		var replaced []DeviceReplacement
		if err := tx.Where("device_id = ?", deviceID).
			Order("occurred_time DESC").Limit(1).Find(&replaced).Error; err != nil {
			return err
		}
		if len(replaced) > 0 && !observedAt.After(replaced[0].OccurredTime) {
			return nil
		}
		if err := protectESIMSQL(tx); err != nil {
			return err
		}
		// Serialise claims within the tenant before checking for duplicates. This keeps
		// expected conflicts out of PostgreSQL's unique-violation DETAIL, which can
		// include the key even when bind parameters are redacted.
		if tx.Dialector.Name() == "postgres" {
			key := rdb.AdvisoryLockKey(tenant + "\x00esim-claim\x00")
			if err := tx.Exec(`SELECT pg_advisory_xact_lock(?)`, key).Error; err != nil {
				return err
			}
		}
		for column, id := range map[string]*string{"esim_eid": observation.EID, "esim_iccid": iccid} {
			if id == nil {
				continue
			}
			var holders int64
			if err := tx.Model(&Device{}).Where(column+" = ?", *id).Where("id <> ?", deviceID).
				Count(&holders).Error; err != nil {
				return err
			}
			if holders > 0 {
				return ErrESIMIdentifierInUse
			}
		}
		recorded = true
		return writeESIMColumns(tx, deviceID, map[string]any{
			"esim_eid":                   observation.EID,
			"esim_iccid":                 iccid,
			"esim_active_profile":        observation.ActiveProfile,
			"esim_connectivity_provider": observation.ConnectivityProvider,
			"esim_source":                observation.Source,
			"esim_observed_at":           observedAt,
		})
	})
	switch {
	case err == nil:
		return recorded, nil
	case conflict.Is(err), rdb.IsUniqueViolation(err):
		return false, ErrESIMIdentifierInUse
	case errors.Is(err, errESIMSQLLogging):
		return false, errESIMSQLLogging
	case ctx.Err() != nil:
		return false, ctx.Err()
	default:
		// The state names the kind of failure without the driver's text.
		return false, fmt.Errorf("%w (SQLSTATE %q)", errESIMWrite, rdb.SQLState(err))
	}
}

// clearESIMOnTx forgets a unit's eSIM when the unit leaves the field. The identifiers belong to
// the hardware, so they become free for whichever device it is fitted to next.
func clearESIMOnTx(tx *gorm.DB, deviceID uint) error {
	return writeESIMColumns(tx, deviceID, map[string]any{
		"esim_eid": nil, "esim_iccid": nil, "esim_active_profile": nil,
		"esim_connectivity_provider": nil, "esim_source": nil, "esim_observed_at": nil,
	})
}

// writeESIMColumns is the one statement that writes the snapshot; the columns are read-only to
// every other update (see ESIMInventory).
func writeESIMColumns(tx *gorm.DB, deviceID uint, columns map[string]any) error {
	return tx.Model(&Device{Model: gorm.Model{ID: deviceID}}).Where("id = ?", deviceID).
		Clauses(clause.Assignments(columns)).Updates(map[string]any{}).Error
}
