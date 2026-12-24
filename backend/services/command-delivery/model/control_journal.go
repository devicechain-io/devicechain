// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

type enqueueControlReceipt struct {
	activation  control.Activation
	incarnation *rdb.TenantIncarnation
	placement   rdb.EvidencePlacement
	captured    time.Time
	effect      ControlEffect
	devices     map[string]enqueueDecision
	allCached   bool
}

func (api *Api) controlBoundary(row *controljournal.Row, active control.Activation, stamp control.PolicyStamp) {
	if api.commandBoundary != nil {
		row.Action = api.commandBoundary(row, active, stamp)
	} else if adapter := api.controlBoundaryAdapter; adapter != nil {
		row.Action = adapter(control.ModeShadow, row.Decision)
		api.ControlJournal.RecordBoundaryAction(row.Stage, row.Action)
	} else {
		api.ControlJournal.BoundaryFor(row, active, stamp)
	}
}

type enqueueDecision struct {
	Decision control.Decision
	Duration time.Duration
}

const unknownCampaignWriter = "unknown"

type campaignFiringEvidence struct {
	Writer     string
	Captured   time.Time
	Devices    map[string]enqueueDecision
	Activation *control.Activation `json:",omitempty"`
}

func (r *enqueueControlReceipt) campaignEvidence() *datatypes.JSON {
	saved := campaignFiringEvidence{Writer: r.effect.Writer, Captured: r.captured, Devices: r.devices}
	if r.activation.Verified {
		saved.Activation = &r.activation
	}
	data, err := json.Marshal(saved)
	if err != nil {
		return nil
	}
	out := datatypes.JSON(data)
	return &out
}

func (api *Api) controlEnqueueReceipt(ctx context.Context, effect ControlEffect) *enqueueControlReceipt {
	if api.ControlJournal == nil && !api.checksControl() {
		return nil
	}
	return &enqueueControlReceipt{captured: time.Now(), placement: api.RDB.EvidencePlacementOf(ctx),
		effect: effect}
}

func (r *enqueueControlReceipt) record(device string, decision control.Decision, legacy ControlEvidence, duration time.Duration) {
	if r == nil {
		return
	}
	if decision.Result == "" {
		var verdict control.Verdict
		if legacy.recordable() {
			switch legacy.WouldRefuse {
			case control.CodeControlHold, control.CodeControlClaim:
				verdict = control.Verdict{Outcome: control.OutcomeWouldRefuse, Code: legacy.WouldRefuse}
			default:
				verdict.Outcome = control.Outcome(legacy.WouldRefuse)
			}
		}
		decision = control.DecisionFromVerdict(verdict)
		if legacy.recordable() {
			decision.Generation, decision.GenerationFrom = &legacy.Generation, control.GenerationSnapshot
		}
	}
	if r.devices == nil {
		r.devices = make(map[string]enqueueDecision)
	}
	r.devices[device] = enqueueDecision{Decision: decision, Duration: duration}
}

func (r *enqueueControlReceipt) unknown(devices []string, decision control.Decision, duration time.Duration) {
	if r == nil {
		return
	}
	for _, device := range devices {
		r.record(device, decision, ControlEvidence{}, duration)
	}
}

var neverHeldEnqueueDecision = control.Decision{
	Result: control.OutcomeAdmitted, Reason: control.ReasonNone,
	Generation: &neverHeldEvidence.Generation, GenerationFrom: control.GenerationEnqueueCache,
}

func (r *enqueueControlReceipt) cacheHit(devices []string) {
	r.unknown(devices, neverHeldEnqueueDecision, 0)
}

func (api *Api) journalCommandEnqueue(ctx context.Context, r *enqueueControlReceipt, cmd *Command) {
	if r == nil || api.ControlJournal == nil {
		return
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return
	}
	api.ControlJournal.Try(api.committedEnqueueRow(r, tenant, cmd))
}

// Only a committed winner reaches this point. An enforcing writer already
// decided before insertion, so keep its revision even if policy has moved.
func (api *Api) committedEnqueueRow(r *enqueueControlReceipt, tenant string, cmd *Command) controljournal.Row {
	row := r.row(tenant, cmd.Token, cmd.DeviceToken, cmd.Name)
	row.Attempt = int64(cmd.ID)
	if r.activation.Verified {
		row.Mode, row.Action = r.activation.Mode, control.ActionContinue
		row.PolicyRevision, row.PolicyRevisionSource = r.activation.Revision, "DECISION"
	} else {
		api.controlBoundary(&row, control.Activation{}, control.PolicyStamp{})
	}
	return row
}

func (r *enqueueControlReceipt) row(tenant, token, device, point string) controljournal.Row {
	got, ok := r.devices[device]
	if r.allCached {
		got.Decision = neverHeldEnqueueDecision
	} else if !ok {
		got.Decision = control.UnknownDecision(control.ReasonClaimStoreUnavailable)
	}
	var incarnation rdb.TenantIncarnation
	if r.incarnation != nil {
		incarnation = *r.incarnation
	}
	return controljournal.Row{
		Incarnation: incarnation, Placement: r.placement, TenantId: tenant, Stage: controljournal.StageCommandEnqueue, EffectID: token,
		Point: point, Device: device, Class: r.effect.Class, Kind: r.effect.Kind, Writer: r.effect.Writer,
		Decision: got.Decision, Duration: got.Duration, Baseline: controljournal.BaselineCommitted, CapturedAt: r.captured,
	}
}

// journalBatchEnqueue hands the committed rows and their evidence to the audit
// worker so each receipt uses the identity returned by the insert.
func (api *Api) journalBatchEnqueue(ctx context.Context, r *enqueueControlReceipt, commands []*Command) {
	if r == nil || api.ControlJournal == nil {
		return
	}
	defer creditCampaignEvidence(ctx)()
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return
	}
	work := func(_ context.Context, emit func(controljournal.Row)) {
		for _, cmd := range commands {
			emit(api.committedEnqueueRow(r, tenant, cmd))
		}
	}
	api.ControlJournal.TryWork(controljournal.StageCommandEnqueue, len(commands), work)
}

type campaignCaptureKey struct{}

func (api *Api) captureCampaignFiring(ctx context.Context) context.Context {
	if api.ControlJournal == nil || ctx.Value(campaignCaptureKey{}) != nil {
		return ctx
	}
	return context.WithValue(ctx, campaignCaptureKey{}, api.controlEnqueueReceipt(ctx,
		ControlEffect{Class: control.ClassSchedule, Kind: control.KindBulk, Writer: unknownCampaignWriter}))
}

func (api *Api) journalCampaignFiring(ctx context.Context, members []CampaignElement, point, batchToken string,
	receipt *enqueueControlReceipt, admitted map[string]string, status CampaignElementStatus, reason string,
	incarnation rdb.TenantIncarnation) {
	defer creditCampaignEvidence(ctx)()
	j := api.ControlJournal
	if j == nil {
		return
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return
	}
	capture, _ := ctx.Value(campaignCaptureKey{}).(*enqueueControlReceipt)
	stage := controljournal.StageCampaignFiring
	j.TryWork(stage, len(members), func(workCtx context.Context, emit func(controljournal.Row)) {
		var stored *enqueueControlReceipt
		var legacy map[string]Command
		if receipt == nil && batchToken != "" {
			stored, legacy = api.projectCampaignEvidence(core.WithTenant(workCtx, tenant), capture, batchToken, members, admitted)
		}
		for _, m := range members {
			id := strconv.FormatUint(uint64(m.ID), 10)
			row := capture.row(tenant, id, m.DeviceToken, point)
			row.Incarnation = incarnation
			if receipt != nil {
				row = receipt.row(tenant, id, m.DeviceToken, point)
				if !row.Incarnation.Known {
					row.Incarnation = incarnation
				}
			} else {
				cmd := legacy[m.DeviceToken]
				if stored != nil {
					row = stored.row(tenant, id, m.DeviceToken, point)
					row.Incarnation = incarnation
				} else {
					row.Decision = recoveredEnqueueDecision(cmd)
				}
				if cmd.ControlWriter.Valid {
					row.Writer = cmd.ControlWriter.String
				}
			}
			if row.Writer == "" {
				row.Writer = unknownCampaignWriter
			}
			row.Stage = stage
			var active control.Activation
			if receipt != nil {
				active = receipt.activation
			} else if stored != nil {
				active = stored.activation
			}
			api.controlBoundary(&row, active, active.PolicyStamp)
			if m.ClaimedAt.Valid {
				row.Attempt = m.ClaimedAt.Time.UnixNano()
			}
			row.Baseline, row.BaselineReason, row.RelatedEffectID = string(status), reason, admitted[m.DeviceToken]
			emit(row)
		}
	})
}

// Projection runs after the winning settlement, on the observational pool. An error
// leaves both the decision and its provenance unknown.
func (api *Api) projectCampaignEvidence(ctx context.Context, capture *enqueueControlReceipt, batchToken string,
	members []CampaignElement, admitted map[string]string) (*enqueueControlReceipt, map[string]Command) {
	db := api.ControlJournal.EvidenceDB(ctx, capture.placement)
	if db == nil {
		return nil, nil
	}
	// Connecting comes before the 250 ms. The journal's one worker serves every tenant, so it
	// waits for a connection for less long than a request would.
	var stored *enqueueControlReceipt
	var legacy map[string]Command
	if err := rdb.ReadOnConnection(ctx, db, 500*time.Millisecond, 250*time.Millisecond, func(db *gorm.DB) error {
		var batch struct{ ControlFiringEvidence *datatypes.JSON }
		if err := db.Model(&CommandBatch{}).Select("control_firing_evidence").Where("token = ?", batchToken).Find(&batch).Error; err != nil {
			return err
		}
		if batch.ControlFiringEvidence != nil {
			var saved campaignFiringEvidence
			if err := json.Unmarshal(*batch.ControlFiringEvidence, &saved); err != nil {
				return err
			}
			r := *capture
			r.effect.Writer, r.captured, r.devices = saved.Writer, saved.Captured, saved.Devices
			if saved.Activation != nil {
				r.activation = *saved.Activation
			}
			stored = &r
		}
		var tokens []string
		for _, member := range members {
			if token := admitted[member.DeviceToken]; token != "" {
				tokens = append(tokens, token)
			}
		}
		if len(tokens) == 0 {
			return nil
		}
		var commands []Command
		if err := db.Select("device_token", "control_would_refuse", "control_generation", "control_writer").
			Where("batch_token = ? AND token IN ?", batchToken, tokens).Find(&commands).Error; err != nil {
			return err
		}
		legacy = make(map[string]Command, len(commands))
		for _, cmd := range commands {
			legacy[cmd.DeviceToken] = cmd
		}
		return nil
	}); err != nil {
		return nil, nil
	}
	return stored, legacy
}

func recoveredEnqueueDecision(cmd Command) control.Decision {
	if !cmd.ControlWouldRefuse.Valid || !cmd.ControlGeneration.Valid {
		return control.Decision{Result: control.OutcomeNoEvidence, Reason: control.ReasonNone}
	}
	var receipt enqueueControlReceipt
	receipt.devices = make(map[string]enqueueDecision, 1)
	receipt.record(cmd.DeviceToken, control.Decision{}, ControlEvidence{
		WouldRefuse: cmd.ControlWouldRefuse.String, Generation: cmd.ControlGeneration.Int64,
	}, 0)
	decision := receipt.devices[cmd.DeviceToken].Decision
	if decision.Generation != nil {
		decision.GenerationFrom = control.GenerationEnqueueStamp
	}
	return decision
}
