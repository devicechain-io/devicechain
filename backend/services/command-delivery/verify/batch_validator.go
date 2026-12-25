// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package verify

import (
	"context"
	"fmt"
	"slices"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/devicechain-io/dc-microservice/unitswap"

	"github.com/devicechain-io/dc-command-delivery/model"
)

// BatchValidator asks device-management which of MANY devices may receive one command.
// It satisfies command-delivery's model.BatchEnqueueValidator.
type BatchValidator struct {
	client *svcclient.Client
	url    string
}

// NewBatchValidator binds a fleet validator to a service client and device-management's
// GraphQL endpoint URL.
func NewBatchValidator(client *svcclient.Client, graphqlURL string) *BatchValidator {
	return &BatchValidator{client: client, url: graphqlURL}
}

// validateCommandEnqueueBatch answers with REFUSALS ONLY: a device that may receive the
// command produces no entry, so a healthy fleet costs an empty response rather than one
// verdict per device. Gated on device:read, like its single-device sibling.
const validateCommandEnqueueBatch = `query($deviceTokens: [String!]!, $commandKey: String!, $payload: String) {
  validateCommandEnqueueBatch(deviceTokens: $deviceTokens, commandKey: $commandKey, payload: $payload) {
    deviceToken
    code
    reason
  }
}`

// ValidateEnqueueBatch reports which of deviceTokens may NOT receive commandKey.
//
// 🔴 THE REFUSAL LIST IS DECODED THROUGH A POINTER SO THAT "ABSENT" IS NOT READ AS "NONE",
// and on this call that distinction is a fail-open. Everywhere else in the codebase an
// empty answer is unusual enough to notice; here the empty list is the HEALTHY answer —
// it means every device may receive the command — so a response that lost the field
// entirely decodes to a nil slice and reads as unanimous approval of a fleet.
//
// svcclient already covers the reachable failures: a non-200, a malformed body, an
// oversized body, and any GraphQL `errors` array all come back as errors. What it cannot
// cover is a 200 with an empty `errors` array and no `data` for this field, because it
// skips the decode entirely when data is absent, leaving the slice at its zero value.
// That shape is not produced by a correct server — it means a broken or intercepted
// response — and the correct reading of one is that we did not get a verdict, not that
// the verdict was yes.
func (v *BatchValidator) ValidateEnqueueBatch(ctx context.Context, deviceTokens []string,
	commandKey string, payload []byte) ([]model.BatchDeviceRefusal, map[string]uint64, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return nil, nil, fmt.Errorf("verify: no tenant in context")
	}
	incarnations, err := readEnqueueIdentities(ctx, deviceTokens, func(ctx context.Context, document string, vars map[string]any, out any) error {
		return v.client.Query(ctx, v.url, tenant, document, vars, out)
	})
	if err != nil {
		return nil, nil, err
	}
	var out struct {
		ValidateCommandEnqueueBatch *[]struct {
			DeviceToken string `json:"deviceToken"`
			Code        string `json:"code"`
			Reason      string `json:"reason"`
		} `json:"validateCommandEnqueueBatch"`
	}
	vars := map[string]any{
		"deviceTokens": deviceTokens,
		"commandKey":   commandKey,
	}
	// An absent payload is sent as a GraphQL null rather than an empty string, matching
	// the single-device gate: the owner treats null as "no arguments supplied", whereas
	// "" would be a present-but-unparseable body.
	if payload != nil {
		vars["payload"] = string(payload)
	} else {
		vars["payload"] = nil
	}
	if err := v.client.Query(ctx, v.url, tenant, validateCommandEnqueueBatch, vars, &out); err != nil {
		return nil, nil, err
	}
	if out.ValidateCommandEnqueueBatch == nil {
		return nil, nil, fmt.Errorf("verify: device-management returned no batch enqueue verdict")
	}

	refusals := make([]model.BatchDeviceRefusal, 0, len(*out.ValidateCommandEnqueueBatch))
	for _, refusal := range *out.ValidateCommandEnqueueBatch {
		// The code is relayed EXACTLY as the owner sent it, including a value this build
		// has never heard of: device-management owns the command vocabulary and therefore
		// owns the reasons a command can be refused. A translation table here would
		// silently drop any case added after this was written.
		refusals = append(refusals, model.BatchDeviceRefusal{
			DeviceToken: refusal.DeviceToken,
			Code:        model.RejectionCode(refusal.Code),
			Reason:      refusal.Reason,
		})
	}
	return refusals, incarnations, nil
}

const validateCommandUnits = `query($deviceTokens: [String!]!, $commandKey: String!, $payload: String) {
  validateCommandUnits: validateCommandEnqueueBatch(physicalUnit: true, deviceTokens: $deviceTokens, commandKey: $commandKey, payload: $payload) {
    deviceToken allowed code reason
    unit { tenant deviceId generation anchors since }
  }
}`

type commandUnitAnswer struct {
	DeviceToken string
	Allowed     *bool
	Code        model.RejectionCode
	Reason      string
	Unit        *commandTargetUnit
	resolved    unitswap.ResolvedUnit
}

func (v *EnqueueValidator) readCommandUnits(ctx context.Context, tokens []string, key string, payload []byte,
	query func(context.Context, string, string, string, map[string]any, any) error) (map[string]commandUnitAnswer, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return nil, fmt.Errorf("verify: no tenant in context")
	}
	var out struct{ ValidateCommandUnits *[]commandUnitAnswer }
	var body any
	if payload != nil {
		body = string(payload)
	}
	vars := map[string]any{"deviceTokens": tokens, "commandKey": key, "payload": body}
	if err := query(ctx, v.url, tenant, validateCommandUnits, vars, &out); err != nil {
		return nil, err
	}
	if out.ValidateCommandUnits == nil {
		return nil, unitswap.ErrUnavailable
	}
	rows := make(map[string]commandUnitAnswer, len(tokens))
	for _, token := range tokens {
		rows[token] = commandUnitAnswer{}
	}
	if len(*out.ValidateCommandUnits) != len(rows) {
		return nil, unitswap.ErrUnavailable
	}
	for _, row := range *out.ValidateCommandUnits {
		slot, requested := rows[row.DeviceToken]
		if !requested || slot.Allowed != nil || row.Allowed == nil {
			return nil, unitswap.ErrUnavailable
		}
		if row.Unit != nil || *row.Allowed || row.Code != model.RejectDeviceNotFound {
			unit, err := row.Unit.resolve(tenant)
			if err != nil {
				return nil, err
			}
			row.resolved = unit
		}
		rows[row.DeviceToken] = row
	}
	return rows, nil
}

// distinctTokens returns the tokens once each, in first-seen order: the caller's order is the order a
// partial batch admits in.
func distinctTokens(tokens []string) []string {
	seen := make(map[string]struct{}, len(tokens))
	ordered := make([]string, 0, len(tokens))
	for _, token := range tokens {
		if _, already := seen[token]; !already {
			seen[token] = struct{}{}
			ordered = append(ordered, token)
		}
	}
	return ordered
}

// ValidateUnitEnqueueBatch implements the sibling batch hook on the replacement validator.
func (v *EnqueueValidator) ValidateUnitEnqueueBatch(ctx context.Context, tokens []string, key string, payload []byte) ([]model.BatchDeviceRefusal, map[string]unitswap.ResolvedUnit, error) {
	units := make(map[string]unitswap.ResolvedUnit, len(tokens))
	var refusals []model.BatchDeviceRefusal
	// A token named twice is asked once, so a repeat cannot straddle a chunk boundary and make the
	// second chunk's answer count against a row the first already settled.
	for chunk := range slices.Chunk(distinctTokens(tokens), rdb.MaxLookupKeys) {
		rows, err := v.readCommandUnits(ctx, chunk, key, payload, v.client.Query)
		if err != nil {
			return nil, nil, err
		}
		for _, token := range chunk {
			row, exists := rows[token]
			if !exists {
				continue
			}
			delete(rows, token)
			if row.Unit != nil {
				units[token] = row.resolved
			}
			if !*row.Allowed {
				reason := row.Reason
				if reason == "" {
					reason = "command is not valid for this device"
				}
				refusals = append(refusals, model.BatchDeviceRefusal{DeviceToken: token, Code: row.Code, Reason: reason})
			}
		}
	}
	return refusals, units, nil
}
