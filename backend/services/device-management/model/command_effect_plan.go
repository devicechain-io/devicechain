// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deviceidentity"
	"github.com/devicechain-io/dc-microservice/effect"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const (
	EffectAbsent      effect.Code = "NO_EFFECT"
	EffectUnavailable effect.Code = "EFFECT_UNAVAILABLE"
)

// CommandEffect carries canonical bytes or a fixed unchecked reason. Neither
// result participates in the decision to allow the command.
type CommandEffect struct {
	Plan   []byte
	Reason effect.Code
}

// ResolveCommandEffects accepts one admission batch (a singleton for one send).
// Call inside the admission ReadSnapshot so validation sees the same publication.
// An optional read failure discards even the plans assembled before the error.
func (api *Api) ResolveCommandEffects(ctx context.Context, tokens []string, key string) map[string]CommandEffect {
	return api.resolveCommandEffects(ctx, tokens, key, nil)
}

func (api *Api) resolveCommandEffects(ctx context.Context, tokens []string, key string, targets []*Device) map[string]CommandEffect {
	tenant, ok := core.TenantFromContext(ctx)
	reason := EffectUnavailable
	var plans map[string]CommandEffect
	if !api.EffectChecks {
		reason = ErrEffectChecksDisabled
	} else if ok && !core.IsSystemContext(ctx) && len(tokens) > 0 && len(tokens) <= maxPullDeviceTokens &&
		auth.Authorize(ctx, auth.DeviceRead) == nil && auth.Authorize(ctx, auth.EventRead) == nil {
		err := api.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{}, func(ctx context.Context, tx *gorm.DB) error {
			var err error
			if targets == nil {
				targets, err = rdb.LoadByKeyBatches(tokens, func(batch []string) ([]*Device, error) {
					return api.deviceRowsByToken(ctx, batch)
				})
				if err != nil {
					return err
				}
			}
			plans, err = api.commandEffects(tx, tenant, tokens, key, targets)
			return err
		})
		if err == nil {
			return plans
		}
	}
	out := make(map[string]CommandEffect)
	for _, token := range tokens {
		out[token] = CommandEffect{Reason: reason}
	}
	return out
}

// EnqueueWithEffects returns explicit verdicts for the opted-in service.
// Pin the acting authority before starting the snapshot. The service's own
// rights can admit commands but can never establish visibility of a sensor.
func (api *Api) EnqueueWithEffects(ctx context.Context, actor *auth.Claims, tokens []string, key string, payload []byte, physical bool) ([]CommandUnitVerdict, map[string]CommandEffect, error) {
	tenant, ok := core.TenantFromContext(ctx)
	// ResolveCommandEffects checks both read grants. Only an unscoped
	// device reader can also supply the snapshot's admission authority.
	asActor := auth.WithClaims(ctx, actor)
	verified := ok && actor != nil && actor.TokenType == auth.TokenTypeAccess &&
		actor.Tenant == tenant && auth.Authorize(asActor, auth.DeviceRead) == nil
	if verified {
		ctx = asActor
	}

	var rows []CommandUnitVerdict
	var plans map[string]CommandEffect
	validated := false
	err := api.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{}, func(snapshot context.Context, _ *gorm.DB) error {
		var targets []*Device
		var err error
		if physical {
			rows, err = api.CommandUnits(snapshot, tokens, key, payload)
		} else {
			rows, targets, err = api.enqueueVerdicts(snapshot, tokens, key, payload)
		}
		if err != nil {
			return err
		}
		validated = true
		if !verified {
			return nil
		}
		var allowed []string
		for _, row := range rows {
			if row.Allowed {
				allowed = append(allowed, row.DeviceToken)
			}
		}
		plans = api.resolveCommandEffects(snapshot, allowed, key, targets)
		return nil
	})
	// An optional SQL failure can abort a PostgreSQL read-only transaction
	// even after the gate decided. Discard its evidence, keep the decision.
	if err != nil && !validated {
		return nil, nil, err
	}
	if err != nil {
		plans = nil
	}
	return rows, plans, nil
}

// Keep admitted devices for the planner and preserve the original token order.
func (api *Api) enqueueVerdicts(ctx context.Context, tokens []string, key string, payload []byte) ([]CommandUnitVerdict, []*Device, error) {
	var targets []*Device
	ordered := dedupeTokens(tokens)
	refusals, err := api.validateEnqueueBatch(ctx, ordered, key, payload, func(d *Device) {
		targets = append(targets, d)
	})
	if err != nil {
		return nil, nil, err
	}
	out := make([]CommandUnitVerdict, 0, len(targets)+len(refusals))
	for _, token := range ordered {
		row := CommandUnitVerdict{DeviceToken: token}
		if len(refusals) > 0 && refusals[0].DeviceToken == token {
			row.Code, row.Reason = refusals[0].Code, refusals[0].Reason
			refusals = refusals[1:]
		} else {
			row.Allowed = true
		}
		out = append(out, row)
	}
	return out, targets, nil
}

type effectPublication struct {
	effect.Binding
	*ProfileSnapshot
	metrics map[string]effect.Metric
}

type effectProfiles map[uint]*effectPublication

type effectProfile struct {
	ID        uint
	ProfileId uint
	Version   int32
	Snapshot  datatypes.JSON
}

// Read once per distinct type, even when the targets use different publications.
func (profiles effectProfiles) load(tx *gorm.DB, devices []*Device) error {
	var types []uint
	for _, d := range devices {
		if !d.IsDisabled() && profiles[d.DeviceTypeId] == nil {
			types = append(types, d.DeviceTypeId)
		}
	}
	return rdb.ForEachKeyBatch(types, func(batch []uint) error {
		active := tx.Model(&DeviceProfile{}).Select("active_version").Where("id = device_types.profile_id")
		query := tx.Model(&DeviceType{}).Select("id, profile_id, (?) AS version, (?) AS snapshot", active, commandProfile(tx))
		var rows []effectProfile
		if err := rdb.FindByKeys(query, &rows, "id", batch); err != nil {
			return err
		}
		for _, row := range rows {
			snap, err := parseProfileSnapshot(row.Snapshot)
			if err == nil {
				profiles[row.ID] = &effectPublication{
					Binding:         effect.Binding{ProfileID: uint64(row.ProfileId), Version: row.Version},
					ProfileSnapshot: snap,
					metrics:         effectMetrics(snap.Metrics),
				}
			}
		}
		return nil
	})
}

func (api *Api) commandEffects(tx *gorm.DB, tenant string, tokens []string, key string, targets []*Device) (map[string]CommandEffect, error) {
	profiles := make(effectProfiles)
	if err := profiles.load(tx, targets); err != nil {
		return nil, err
	}
	out := make(map[string]CommandEffect, len(tokens))
	for _, token := range tokens {
		out[token] = CommandEffect{Reason: EffectUnavailable}
	}
	defs := make(map[uint]effect.Definition)
	var ids []uint
	for _, d := range targets {
		snap := profiles[d.DeviceTypeId]
		if d.IsDisabled() || snap == nil || d.TenantId != tenant {
			continue
		}
		out[d.Token] = CommandEffect{Reason: EffectAbsent}
		for _, c := range snap.Commands {
			if c == nil || c.CommandKey != key {
				continue
			}
			if c.ExpectedEffect == nil {
				break
			}
			out[d.Token] = CommandEffect{Reason: EffectUnavailable}
			def, err := effect.Decode(*c.ExpectedEffect)
			if err == nil && def.Validate(snap.metrics, effect.Command) == nil {
				defs[d.ID] = def
				ids = append(ids, d.ID)
				if def.Sensor != effect.Self {
					id, _ := deviceidentity.ParseID(def.Sensor)
					ids = append(ids, uint(id))
				}
			}
			break
		}
	}
	if len(ids) == 0 {
		return out, nil
	}

	at, err := rdb.WallNow(tx, time.Now)
	if err != nil {
		return nil, err
	}
	inc, err := controljournal.EvidenceIncarnation(tx, tenant, at)
	if err != nil || !inc.Known {
		return out, err
	}
	units, err := rdb.LoadByKeyBatches(ids, func(batch []uint) ([]*unitDevice, error) {
		var rows []*unitDevice
		query := tx.Model(&Device{}).Select("devices.*")
		if api.Replacement != nil {
			query = query.Select("devices.*, (?) AS unit_generation", unitGenerationQuery(tx, "devices.id"))
		}
		err := rdb.FindByKeys(query, &rows, "id", batch)
		return rows, err
	})
	if err != nil {
		return nil, err
	}
	live := make(map[uint64]*unitDevice)
	var witnesses []*Device
	for _, u := range units {
		if u.IsDisabled() || u.TenantId != tenant {
			continue
		}
		witnesses = append(witnesses, &u.Device)
		live[uint64(u.ID)] = u
	}
	if err := profiles.load(tx, witnesses); err != nil {
		return nil, err
	}
	pin := func(u *unitDevice) effect.Binding {
		b := profiles[u.DeviceTypeId].Binding
		b.DeviceID = uint64(u.ID)
		if api.Replacement != nil {
			b.Generation = new(uint64(u.UnitGeneration))
		}
		return b
	}
	for id, def := range defs {
		target := live[uint64(id)]
		if target == nil || profiles[target.DeviceTypeId] == nil {
			continue
		}
		sensor := target
		if def.Sensor != effect.Self {
			sensorID, _ := deviceidentity.ParseID(def.Sensor)
			sensor = live[sensorID]
		}
		if sensor == nil || profiles[sensor.DeviceTypeId] == nil {
			continue
		}
		snap := profiles[sensor.DeviceTypeId]
		if def.Validate(snap.metrics, effect.Command) != nil {
			continue
		}
		for _, m := range snap.Metrics {
			if m != nil && m.MetricKey == def.Metric {
				p := effect.Plan{
					Format: effect.PlanVersion, Tenant: tenant, Epoch: inc.Epoch, Definition: def,
					Target: pin(target), Sensor: pin(sensor), MetricID: uint64(m.ID), DataType: m.DataType,
				}
				if raw, err := p.Encode(); err == nil {
					out[target.Token] = CommandEffect{Plan: raw}
				}
				break
			}
		}
	}
	return out, nil
}
