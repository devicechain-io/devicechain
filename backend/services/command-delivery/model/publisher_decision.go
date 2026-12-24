// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A decided boot can start no send (checkUndecided). Its record outlives the registration, the
// tenants and their receipts, and names no tenant.
const (
	shadowDecided = "DECIDED"
	shadowAssumed = string(cj.DecisionApplied)
)

// storedDecision keeps the exact signed bytes beside the readable copy.
type storedDecision struct {
	Decision cj.PublisherDecision
	Signed   []byte
}

var errBootDecided = errors.New("an operator has decided about the sends of this boot")

func (o shadowObservation) decided() bool {
	return o.State == shadowDecided || o.State == shadowAssumed
}

// checkUndecided keeps a boot that an operator declared stopped from starting a
// send, should it still run. The decision holds the registration exclusively. A
// send takes it shared until its attempt is committed, so the decision counts
// that attempt or the send reads the decision. The read must be a statement of
// its own, with a snapshot from after the lock. A process can hold a right it
// took before the decision: MQTT checks again just before the wire, but a
// SHADOW publish already begun is not recalled.
func checkUndecided(tx *gorm.DB, id string) error {
	if tx.Dialector.Name() != "postgres" {
		return nil
	}
	var boot shadowBoot
	if err := tx.Select("boot_id").Clauses(clause.Locking{Strength: "SHARE"}).Where("boot_id = ?", id).Limit(1).Find(&boot).Error; err != nil {
		return err
	}
	var record shadowObservation
	err := tx.Select("state").Where("boot_id = ?", id).Limit(1).Find(&record).Error
	if err == nil && record.decided() {
		err = errors.Join(errControlDeferred, errBootDecided)
	}
	return err
}

func (o shadowObservation) decision() (storedDecision, h.Digest, error) {
	var d storedDecision
	if !o.decided() || json.Unmarshal([]byte(o.SecondLook), &d) != nil || !d.Decision.Valid() {
		return d, h.Digest{}, errControlDeferred
	}
	return d, sha256.Sum256(d.Signed), nil
}

// publisherScopes lists what a boot still holds, in every tenant: an operator
// decides for the whole process. It reads counts, never command content.
func publisherScopes(db *gorm.DB, boot string) ([]cj.PublisherScope, error) {
	scopes := []cj.PublisherScope{}
	err := db.WithContext(core.WithSystemContext(db.Statement.Context)).Model(&dispatchReservation{}).
		Select("tenant_id AS tenant, incarnation, attempt::jsonb #>> '{Holder,Workload}' AS workload, count(*) AS sends").
		Where("state IN ? AND attempt::jsonb #>> '{Holder,BootID}' = ?", []h.AttemptState{h.Reserved, h.InFlight, h.Unknown}, boot).
		Group("1, 2, 3").Order("1, 2, 3").Scan(&scopes).Error
	return scopes, err
}

// inspectPublisher reads one registration for an operator. Nil means that the
// boot is no longer registered.
func (api *Api) inspectPublisher(ctx context.Context, instance, id string) (*cj.BlockedPublisher, error) {
	var out *cj.BlockedPublisher
	db := api.RDB.Database.WithContext(ctx)
	err := rdb.ReadSnapshotDB(ctx, db, rdb.SnapshotOptions{}, func(tx *gorm.DB) error {
		var boot shadowBoot
		found := tx.Where("boot_id = ?", id).Limit(1).Find(&boot)
		if found.Error != nil || found.RowsAffected == 0 {
			return found.Error
		}
		var pin shadowPublisher
		var brokers shadowBrokers
		var record shadowObservation
		scopes, err := publisherScopes(tx, id)
		if err = errors.Join(err, tx.Where("boot_id = ?", id).Limit(1).Find(&pin).Error, tx.Where("boot_id = ?", id).Limit(1).Find(&brokers).Error,
			tx.Where("boot_id = ?", id).Limit(1).Find(&record).Error); err != nil {
			return err
		}
		hash, err := cj.HashPublisherScope(instance, boot.ShadowBoot, scopes)
		if err != nil {
			return err
		}
		out = &cj.BlockedPublisher{ShadowBoot: boot.ShadowBoot, NodeName: boot.NodeName, Registered: pin.PublisherIdentity,
			BrokersChanged: record.State == shadowBrokerChanged, ScopeHash: hash}
		out.Registered.Brokers = brokers.Generation
		out.Registered.ContainerStartedAt, out.Registered.ProcessStartedAt = pin.ContainerStartedAt.UTC(), pin.ProcessStartedAt.UTC()
		for _, s := range scopes {
			out.Sends += s.Sends
		}
		out.Scopes = scopes[:min(len(scopes), cj.MaxPublisherScopes)]
		if record.State == shadowDecided {
			out.DecisionID = record.LookID
		}
		return nil
	})
	return out, err
}

func refuseDecision(format string, args ...any) *cj.DecidedPublisher {
	return &cj.DecidedPublisher{State: cj.DecisionRefused, Refusal: fmt.Sprintf(format, args...)}
}

// decidePublisher records an operator's decision before it changes any send, so
// a crash at any later point leaves one that the same request continues. The
// transport has verified the signature. UM has checked the operator, the
// cluster and the brokers.
func (api *Api) decidePublisher(ctx context.Context, d *cj.PublisherDecision, signed []byte) (*cj.DecidedPublisher, error) {
	if d == nil {
		return nil, errControlDeferred
	}
	if api.shadow != nil && api.shadow.boot.BootID == d.Boot.BootID {
		return refuseDecision("this process is running and answered the request itself"), nil
	}
	record, refused, err := api.recordDecision(ctx, *d, signed)
	if err != nil || refused != nil {
		return refused, err
	}
	if record.State == shadowAssumed {
		return &cj.DecidedPublisher{State: cj.DecisionApplied}, nil
	}
	// A repeated request can carry another signature. Only the stored one counts.
	first, digest, err := record.decision()
	if err != nil {
		return nil, err
	}
	if err := api.endStoppedSends(ctx, first.Decision.Boot, stoppedBoot{digest: digest, decision: first.Decision.DecisionID}); err != nil {
		log.Warn().Err(err).Str("boot", d.Boot.BootID).Msg("Some sends of a decided boot remain open")
	}
	return api.finishDecision(ctx, d.Boot.BootID)
}

// lockedPublisher serializes with a review, a begin and another replica on the
// registration. No tenant lock is held here.
func (api *Api) lockedPublisher(ctx context.Context, id string, apply func(tx *gorm.DB, boot *shadowBoot, record *shadowObservation) error) error {
	db := api.RDB.Database.WithContext(ctx)
	return db.Transaction(func(tx *gorm.DB) error {
		var boot *shadowBoot
		var row shadowBoot
		found := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("boot_id = ?", id).Limit(1).Find(&row)
		if found.Error != nil {
			return found.Error
		}
		if found.RowsAffected == 1 {
			boot = &row
		}
		var record shadowObservation
		if err := tx.Where("boot_id = ?", id).Limit(1).Find(&record).Error; err != nil {
			return err
		}
		return apply(tx, boot, &record)
	}, api.activationTx(db)...)
}

func (api *Api) recordDecision(ctx context.Context, d cj.PublisherDecision, signed []byte) (stored shadowObservation, refused *cj.DecidedPublisher, err error) {
	err = api.lockedPublisher(ctx, d.Boot.BootID, func(tx *gorm.DB, boot *shadowBoot, record *shadowObservation) error {
		if record.decided() {
			first, _, err := record.decision()
			if err != nil {
				return err
			}
			if !d.Repeats(first.Decision) {
				refused = refuseDecision("decision %s is already recorded for this boot and cannot be replaced", first.Decision.DecisionID)
			}
			stored = *record
			return nil
		}
		if boot == nil {
			refused = refuseDecision("this boot is no longer registered, so nothing is left to decide")
			return nil
		}
		now, err := rdb.WallNow(tx, nil)
		if err != nil {
			return err
		}
		now = now.UTC()
		scopes, err := publisherScopes(tx, d.Boot.BootID)
		if err != nil {
			return err
		}
		hash, err := cj.HashPublisherScope(d.Instance, boot.ShadowBoot, scopes)
		if err != nil {
			return err
		}
		switch {
		case now.Before(d.DecidedAt.Add(-cj.OwnerClockSkew)) || !now.Before(d.DecidedAt.Add(h.MaxDecisionAge)):
			refused = refuseDecision("the decision is too old, read the boot again and decide anew")
		case boot.ShadowBoot != d.Boot || hash != d.ScopeHash:
			refused = refuseDecision("what this boot holds has changed, read it again and decide anew")
		}
		if refused != nil {
			return nil
		}
		raw, err := json.Marshal(storedDecision{d, signed})
		if err != nil {
			return err
		}
		registration, err := json.Marshal(boot)
		if err != nil {
			return err
		}
		fresh := record.BootID == ""
		record.BootID, record.State, record.LookID = d.Boot.BootID, shadowDecided, d.DecisionID
		record.Registration, record.BeganAt, record.ObservedAt, record.SecondLook = string(registration), now, &now, string(raw)
		stored = *record
		if fresh {
			return tx.Create(record).Error
		}
		return tx.Select("*").Updates(record).Error
	})
	return stored, refused, err
}

// finishDecision removes the registration once nothing is left open. The record
// keeps the decision.
func (api *Api) finishDecision(ctx context.Context, id string) (*cj.DecidedPublisher, error) {
	out := &cj.DecidedPublisher{State: cj.DecisionApplied}
	err := api.lockedPublisher(ctx, id, func(tx *gorm.DB, _ *shadowBoot, record *shadowObservation) error {
		if record.State == shadowAssumed {
			return nil // another replica finished
		}
		// The process may have removed its own registration in the meantime.
		if record.State != shadowDecided {
			return errReviewChanged
		}
		scopes, err := publisherScopes(tx, id)
		if err != nil {
			return err
		}
		if len(scopes) != 0 {
			out = &cj.DecidedPublisher{State: cj.DecisionPending, Tenant: scopes[0].Tenant, Refusal: "sends remain open, send the same decision again"}
			return nil
		}
		at, err := rdb.WallNow(tx, nil)
		if err != nil {
			return err
		}
		at = at.UTC()
		if err := tx.Model(record).Select("state", "observed_at").Updates(&shadowObservation{State: shadowAssumed, ObservedAt: &at}).Error; err != nil {
			return err
		}
		return deleteShadowBoot(tx, id)
	})
	return out, err
}
