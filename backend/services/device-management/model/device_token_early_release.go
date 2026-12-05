// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// TokenDownstreamDrain captures each stage's cut and returns a check of that fixed cut.
// A broker without this capability leaves quarantine governed by retention.
type TokenDownstreamDrain interface {
	DownstreamStages() int
	DownstreamCut(ctx context.Context, stage int) (TokenDownstreamCut, error)
}

type TokenDownstreamCut struct {
	Streams []TokenStreamCut
	Check   func(context.Context) (bool, error)
}

type TokenStreamCut struct {
	Stream       string    `json:"stream"`
	LastSequence uint64    `json:"lastSequence"`
	CreatedAt    time.Time `json:"createdAt"`
}

const (
	// Let in-flight admissions settle after the delete and MQTT drain before taking a cut.
	tokenDownstreamSettle = 30 * time.Second
	// Bound all optional downstream probes together.
	tokenDownstreamProbeBudget = time.Second
)

type tokenDownstreamProof struct {
	settledThrough time.Time
	cuts           []TokenDownstreamCut
}

func (api *Api) tokenQuarantineRolloutFenceRaised() bool {
	if api.tokenQuarantineFenceForTest {
		return true
	}
	// TODO: Read the shared rollout fence.
	return false
}

// probeDownstreamDrain advances one stream-wide proof for all tombstones settled before its
// first cut. Only the prune pass calls it, outside the per-token transactions.
func (api *Api) probeDownstreamDrain(ctx context.Context) *tokenDownstreamProof {
	drain, ok := api.TokenQuarantine.(TokenDownstreamDrain)
	if !ok {
		return nil
	}
	stages := drain.DownstreamStages()
	if stages <= 0 {
		return nil
	}
	budget := tokenDownstreamProbeBudget
	if deadline, ok := ctx.Deadline(); ok {
		// Reserve most of the remaining pass even when its caller set a shorter deadline.
		budget = min(budget, time.Until(deadline)/4)
	}
	probeCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	proof := api.tokenDownstream
	if proof == nil {
		proof = &tokenDownstreamProof{settledThrough: api.deletionNow()}
	}
	// Recheck earlier cuts on every pass. An epoch change discards downstream cuts too, since
	// their boundaries relied on the earlier stage having drained.
	for stage := range stages {
		if probeCtx.Err() != nil {
			return nil
		}
		if len(proof.cuts) == stage {
			cut, err := drain.DownstreamCut(probeCtx, stage)
			if err != nil || cut.Check == nil || len(cut.Streams) == 0 {
				return nil
			}
			proof.cuts = append(proof.cuts, cut)
			api.tokenDownstream = proof
		}
		drained, err := proof.cuts[stage].Check(probeCtx)
		if err != nil {
			api.tokenDownstream = nil
			return nil
		}
		if !drained {
			return nil
		}
	}
	api.tokenDownstream = nil
	return proof
}

func recordTokenEarlyRelease(tx *gorm.DB, row DeviceTokenTombstone, proof *tokenDownstreamProof) error {
	evidence := struct {
		Generation     int64              `json:"generation"`
		SettledThrough time.Time          `json:"settledThrough"`
		StageCuts      [][]TokenStreamCut `json:"stageCuts"`
	}{Generation: row.Generation, SettledThrough: proof.settledThrough}
	for _, cut := range proof.cuts {
		evidence.StageCuts = append(evidence.StageCuts, cut.Streams)
	}
	detail, err := json.Marshal(evidence)
	if err != nil {
		return err
	}
	return tx.Create(&rdb.AuditEvent{
		TenantId: row.TenantId, OccurredTime: time.Now().UTC(), Category: rdb.AuditCategoryAuth,
		Actor: "system", Operation: "device.token-quarantine-early-release", EntityLabel: row.Token + " " + string(detail),
	}).Error
}
