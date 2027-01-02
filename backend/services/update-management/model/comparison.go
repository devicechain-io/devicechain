// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/comparison"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type RolloutComparison struct {
	TenantId        string    `gorm:"size:128;primaryKey"`
	RolloutId       uint      `gorm:"primaryKey;autoIncrement:false"`
	ArtifactId      uint      `gorm:"not null"`
	TenantEpoch     int64     `gorm:"not null"`
	State           string    `gorm:"size:16;not null"`
	DecisionVersion int       `gorm:"not null"`
	EvidenceDigest  string    `gorm:"size:71;not null"`
	Frozen          string    `gorm:"type:text;not null"`
	PlannedAt       time.Time `gorm:"not null"`
	StartedAt       *time.Time
	DecidedAt       *time.Time
}

// ComparisonMember is inserted once with the draw. Later evidence belongs to the plan.
type ComparisonMember struct {
	TenantId    string `gorm:"size:128;primaryKey"`
	RolloutId   uint   `gorm:"primaryKey;autoIncrement:false"`
	DeviceToken string `gorm:"size:128;primaryKey"`
	TenantEpoch int64  `gorm:"not null"`
	DeviceID    uint64 `gorm:"not null"`
	Incarnation uint64 `gorm:"not null"`
	Generation  *uint64
	PairIndex   int `gorm:"not null"`
	Cohort      int `gorm:"not null"`
}

func (p RolloutComparison) AuditLabel() string { return p.EvidenceDigest }
func (m ComparisonMember) AuditLabel() string  { return m.DeviceToken }

type comparisonBaseline struct {
	Metric  comparison.Metric
	Devices []comparison.Device
}

var errComparison = errors.New("firmware comparison refused")

// planComparison takes owner-verified baseline evidence. A nil baseline is
// the start preflight: reload the original draw and recheck every identity.
// Neither path starts work. The future start must keep these checks and the
// target inserts in one transaction, after writer convergence.
func (api *Api) planComparison(ctx context.Context, id uint, input *comparisonBaseline) (*RolloutComparison, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) || api.Groups == nil || api.Incarnations == nil {
		return nil, errComparison
	}
	db := api.RDB.DB(ctx)
	var draft UpdateRollout
	if err := db.Where("id = ?", id).First(&draft).Error; err != nil {
		return nil, err
	}
	tokens, version, err := api.resolveRolloutGroup(ctx, draft.GroupToken, nil)
	if err != nil {
		return nil, err
	}
	if len(tokens) == 0 || len(tokens) > comparison.MaxDevices || input != nil && len(input.Devices) != len(tokens) {
		return nil, errComparison
	}
	ids, err := api.Incarnations.DeviceIncarnations(ctx, tenant, tokens)
	if err != nil {
		return nil, err
	}
	units := map[uint]unitswap.ResolvedUnit{}
	if api.PhysicalUnits {
		lookup, ok := api.Devices.(DeviceUnitsLookup)
		if !ok {
			return nil, unitswap.ErrUnavailable
		}
		resolved, err := lookup.DeviceUnitsOf(ctx, tenant, tokens)
		if err != nil {
			return nil, err
		}
		for _, token := range tokens {
			u := resolved[token]
			if u.Tenant != tenant || uint64(u.DeviceID) != ids[token] {
				return nil, errComparison
			}
			units[u.DeviceID] = u
		}
	}
	again, v, err := api.resolveRolloutGroup(ctx, draft.GroupToken, version)
	if err != nil {
		return nil, err
	}
	slices.Sort(tokens)
	slices.Sort(again)
	if !slices.Equal(tokens, again) || (version == nil) != (v == nil) || version != nil && *version != *v {
		return nil, errComparison
	}
	var saved RolloutComparison
	err = db.Transaction(func(tx *gorm.DB) error {
		// Purge fence, sorted unit gates, rollout FOR UPDATE, artifact SHARE,
		// then installed rows in token order. The latter serialize overlapping
		// draws across drafts. All remote lookups precede the transaction.
		if err := cj.LockCaptureFence(tx); err != nil {
			return err
		}
		blocked, err := admitRolloutUnits(tx, units)
		if err != nil {
			return err
		}
		if len(blocked) != 0 {
			return unitswap.ErrBlocked
		}
		r, found, err := api.lockRollout(tx, id, false)
		if err != nil {
			return err
		}
		if !found || r.State != RolloutDraft || r.ArtifactId != draft.ArtifactId || r.GroupToken != draft.GroupToken {
			return errComparison
		}
		stages, err := r.Cohorts()
		if err != nil || len(stages) != 2 || !stages[0].ManualPromotion || stages[1].Percentage != 100 {
			return errComparison
		}
		var a Artifact
		if err := tx.Where("id = ?", r.ArtifactId).First(&a).Error; err != nil {
			return err
		}
		available, err := lockAvailableArtifact(tx, a.ID)
		if err != nil {
			return err
		}
		if !available || a.Kind != KindFirmware || api.artifactAssignable(&a) != nil {
			return errComparison
		}
		var installed []DeviceInstalledComponent
		q := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Order("device_token, device_incarnation, component")
		if err := rdb.FindByKeys(q, &installed, "device_token", tokens); err != nil {
			return err
		}
		now, err := rdb.WallNow(tx, api.now)
		if err != nil {
			return err
		}
		inc, err := cj.EvidenceIncarnation(tx, tenant, now)
		if err != nil {
			return err
		}
		owner := comparison.Tenant{ID: tenant, Known: inc.Known, Epoch: inc.Epoch.UTC()}
		var epoch int64
		if !inc.Epoch.IsZero() {
			epoch = inc.Epoch.UnixMicro()
		}
		pins := make([]comparison.Pin, 0, len(tokens))
		for _, token := range tokens {
			device := ids[token]
			pins = append(pins, comparison.Pin{Tenant: owner, Token: token, DeviceID: device, Incarnation: device,
				TrackingDisabled: !api.PhysicalUnits, GenerationKnown: api.PhysicalUnits, UnitGeneration: uint64(units[uint(device)].Generation)})
		}
		if err := comparisonConflicts(tx, tokens, id, a.ID); err != nil {
			return err
		}
		var plan comparison.Plan
		if input == nil {
			if err := tx.Where("rollout_id = ?", id).First(&saved).Error; err != nil {
				return err
			}
			if saved.TenantEpoch != epoch || saved.DecisionVersion != 1 || saved.State != "PLANNED" ||
				saved.ArtifactId != a.ID || comparisonDigest([]byte(saved.Frozen)) != saved.EvidenceDigest {
				return errComparison
			}
			if err := plan.UnmarshalJSON([]byte(saved.Frozen)); err != nil {
				return err
			}
		} else {
			var count int64
			if err := tx.Model(&RolloutComparison{}).Where("rollout_id = ?", id).Count(&count).Error; err != nil {
				return err
			}
			if count != 0 || stages[0].Percentage != 50 {
				return errComparison
			}
			var seed [8]byte
			if _, err := rand.Read(seed[:]); err != nil {
				return err
			}
			plan, _, err = comparison.Draw(input.Devices, len(tokens)/2, input.Metric, binary.LittleEndian.Uint64(seed[:]))
			if err != nil {
				return err
			}
		}
		if err := plan.CheckRoster(pins); err != nil {
			return err
		}
		versions := make(map[string]DeviceInstalledComponent)
		for _, row := range installed {
			if row.Component == a.Component && row.DeviceIncarnation == int64(ids[row.DeviceToken]) {
				versions[row.DeviceToken] = row
			}
		}
		var members []ComparisonMember
		original := stages[0].DeviceTokens
		stages[0].Percentage, stages[0].DeviceTokens = 0, nil
		for i, pair := range plan.Pairs() {
			stages[0].DeviceTokens = append(stages[0].DeviceTokens, pair.Treated.Token)
			for arm, d := range []comparison.Device{pair.Treated, pair.Control} {
				current := versions[d.Token]
				if strings.TrimSpace(current.Version) == "" || current.Version != d.ConfirmedStart ||
					current.Version == a.Version || current.Digest == a.Digest {
					return fmt.Errorf("%w: unconfirmed or existing target firmware", errComparison)
				}
				pin := d.Before.Pin
				m := ComparisonMember{TenantId: tenant, RolloutId: id, DeviceToken: d.Token, TenantEpoch: epoch,
					DeviceID: pin.DeviceID, Incarnation: pin.Incarnation, PairIndex: i, Cohort: arm}
				if pin.GenerationKnown {
					m.Generation = &pin.UnitGeneration
				}
				members = append(members, m)
			}
		}
		if input == nil {
			var stored []ComparisonMember
			if err := tx.Where("rollout_id = ?", id).Order("pair_index, cohort").Find(&stored).Error; err != nil {
				return err
			}
			if !reflect.DeepEqual(stored, members) || !slices.Equal(original, stages[0].DeviceTokens) {
				return errComparison
			}
			return nil
		}
		frozen, err := plan.MarshalJSON()
		if err != nil {
			return err
		}
		saved = RolloutComparison{TenantId: tenant, RolloutId: id, ArtifactId: a.ID, TenantEpoch: epoch, State: "PLANNED",
			DecisionVersion: 1, EvidenceDigest: comparisonDigest(frozen), Frozen: string(frozen), PlannedAt: now}
		if err := tx.Create(&saved).Error; err != nil {
			return err
		}
		if err := tx.Create(&members).Error; err != nil {
			return err
		}
		return tx.Model(r).Where("id = ?", id).Update("cohort_plan", safetyJSON(stages)).Error
	})
	if err != nil {
		return nil, err
	}
	return &saved, nil
}

func comparisonDigest(data []byte) string {
	return fmt.Sprintf("%s%x", DigestPrefix, sha256.Sum256(data))
}

// A device keeps its last assignment as the current one after it finishes, so only an
// unfinished assignment, or one for the firmware on trial, takes the device out.
func comparisonConflicts(tx *gorm.DB, tokens []string, id, artifact uint) error {
	finished := tx.Model(&UpdateAttempt{}).Select("1").Where("assignment_id = update_assignments.id AND state IN ?",
		[]ota.State{ota.StateUpdated, ota.StateFailed, ota.StateTimedOut, ota.StateCancelled})
	active := tx.Model(&UpdateRollout{}).Select("id").Where("state IN ?", []string{RolloutRunning, RolloutPaused})
	drafts := tx.Model(&UpdateRollout{}).Select("id").Where("state = ? AND id <> ?", RolloutDraft, id)
	for _, q := range []*gorm.DB{
		tx.Model(&UpdateAssignment{}).Where("superseded_at IS NULL AND (artifact_id = ? OR NOT EXISTS (?))", artifact, finished),
		tx.Model(&UpdateRolloutTarget{}).Where("rollout_id IN (?)", active),
		tx.Model(&ComparisonMember{}).Where("rollout_id IN (?)", drafts),
	} {
		var hits []struct{ DeviceToken string }
		if err := rdb.FindByKeys(q.Limit(1).Select("device_token"), &hits, "device_token", tokens); err != nil {
			return err
		}
		if len(hits) > 0 {
			return fmt.Errorf("%w: assignment or overlapping rollout", errComparison)
		}
	}
	return nil
}
