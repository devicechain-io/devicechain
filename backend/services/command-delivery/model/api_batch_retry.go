// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"

	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/control"
)

// maxRetriesListed bounds CommandBatch.retries: a batch can be retried by many scripts, and the
// list is a navigation aid rather than an inventory.
const maxRetriesListed = 100

// retryLookupChunk is how many device tokens go into one IN list when checking eligibility.
// Smaller than the 65,535-bind ceiling by a wide margin, so a full 10,000-device retry is ten
// cheap indexed reads instead of one that depends on the driver's limit.
const retryLookupChunk = 1000

// CommandBatchRetryRequest asks for a chosen subset of a batch's unsuccessful targets to be
// sent the SAME command again, as a new batch linked to the original.
//
// 🔴 THE COMMAND IS NOT IN THE REQUEST, AND THAT IS THE DESIGN. A retry means "the same
// operation to a subset of the same devices"; letting the caller restate name or payload would
// make "retry" a way to send a different command to a fleet while the record says it was a
// retry. The server reads both from the original.
type CommandBatchRetryRequest struct {
	// Token is the retry's OWN idempotency key. Replaying it returns the retry; it must not be
	// the original's.
	Token string
	// Of is the token of the batch being retried (which may itself be a retry).
	Of string
	// DeviceTokens are the devices to retry, in the order they are admitted if the retry is
	// only partially admitted.
	DeviceTokens []string
	// IncludeUnknown acknowledges that UNKNOWN-outcome targets may already have acted.
	IncludeUnknown bool
	AllowPartial   bool
	ExpiresAt      *string
	Metadata       *string

	// provenRefused is in-process evidence, never set from the API: devices the caller KNOWS the
	// original batch refused, from its own per-device record of that batch. It stands in for the
	// batch's refusal sample, which keeps at most a hundred per code, when proving a device with
	// no command row was a member. Only the campaign retry sets it, from elements it recorded as
	// REFUSED by that very batch; every other eligibility check (the retry family's coverage
	// among them) applies unchanged.
	provenRefused map[string]bool
}

// retryPlan is the context decideCommandBatch needs to create a retry rather than a fresh batch.
type retryPlan struct {
	original       *CommandBatch
	includeUnknown bool
	provenRefused  map[string]bool
	expected       map[string]frozenUnit
}

// RetryCommandBatch re-issues the original batch's command to a subset of its devices that did
// not succeed, as a new batch whose retry_of names the original.
//
// It is createCommandBatch with two differences, and everything else is shared on purpose: the
// command comes from the original, and the targets must be proven eligible against the original's
// stored per-command outcomes. The same enqueue gate, ceiling, reserve, lock and transaction
// apply, so a retry is refused for a disabled device or a destructive command exactly as a new
// batch is — a retry is not a back door around any of them.
//
// 🔑 IDEMPOTENCY RUNS BOTH WAYS. The retry has its own token: replaying it returns the retry and
// executes nothing. The original's token is untouched: createCommandBatch with it still returns
// the original and never re-executes, because the retry is a different batch row.
func (api *Api) RetryCommandBatch(ctx context.Context, request *CommandBatchRetryRequest) (*CommandBatch, error) {
	acct := batchAccounting{targetKind: targetKindLabel(BatchTargetDeviceList)}
	created, err := api.decideRetry(ctx, request, &acct)
	api.recordBatchOutcome(&acct, err)
	return created, err
}

func (api *Api) decideRetry(ctx context.Context, request *CommandBatchRetryRequest,
	acct *batchAccounting) (*CommandBatch, error) {
	// The retry's own token first, before the original is even loaded: a client whose request
	// timed out and retried must get its batch back even if the original has since been removed.
	if existing, replay, err := api.liveBatchByToken(ctx, request.Token); err != nil {
		return nil, err
	} else if replay {
		if !existing.RetryOf.Valid || existing.RetryOf.String != request.Of {
			return nil, retryTokenInUse(request.Token, request.Of)
		}
		acct.replay = true
		return existing, nil
	}

	if len(request.DeviceTokens) == 0 {
		return nil, rejected(RejectRetryNoTargets, "a retry must name at least one device")
	}
	originals, err := api.CommandBatchesByToken(ctx, []string{request.Of})
	if err != nil {
		return nil, err
	}
	if len(originals) == 0 {
		return nil, rejected(RejectRetryOriginalNotFound, "there is no batch %q to retry", request.Of)
	}
	original := originals[0]
	if request.Token == original.Token {
		return nil, rejected(RejectRetryTokenInUse,
			"the retry's token must differ from the batch it retries (%q)", original.Token)
	}

	var payload *string
	if original.Payload != nil {
		text := string(*original.Payload)
		payload = &text
	}
	devices := dedupeBatchTokens(request.DeviceTokens)
	plan := &retryPlan{original: original, includeUnknown: request.IncludeUnknown,
		provenRefused: request.provenRefused}
	// Cheap, indexed, and ahead of the remote gate: a request naming the wrong devices is
	// refused before anything is asked of device-management.
	if err := api.checkRetryEligibility(api.RDB.DB(ctx), plan, devices); err != nil {
		return nil, err
	}
	create := &CommandBatchCreateRequest{
		Token:        request.Token,
		Name:         original.Name,
		Payload:      payload,
		ExpiresAt:    request.ExpiresAt,
		Metadata:     request.Metadata,
		DeviceTokens: &devices,
		AllowPartial: request.AllowPartial,
	}
	// The retry records the RETRYING caller's class, uncapped by the original's: the caller holds
	// command:write and could issue the same batch as new, and the stamp records how this effect
	// arrived. (A cap would also stamp a person's retry of any pre-upgrade batch OPTIMIZATION,
	// since an unrecorded class parses lowest.)
	return api.decideCommandBatch(ctx, create, control.FromClaims(callerClaims(ctx), false), acct, plan, nil)
}

// retryTargetState is one device's standing in the original batch.
type retryTargetState struct {
	DeviceToken                       string
	Status                            string
	Outcome                           sql.NullString
	DeviceIncarnation, UnitGeneration sql.NullInt64
}

// checkRetryEligibility proves every named device may be retried, or refuses with the devices
// that may not be and why. It reads through db so the SAME check runs once cheaply before the
// remote gate and again inside the creating transaction (where a late response may have moved a
// row since the first read): the race costs a rejection, never a resend.
//
// A device is retryable when it is a member of the original — it has a command row there, or it
// is a refused device whose individual refusal the record holds in full — and
//
//   - its command is NOT_DELIVERED or REJECTED; or UNKNOWN with includeUnknown;
//   - it is not in flight, and did not SUCCEED;
//   - no other batch in the original's retry family (its ancestors and every retry beneath their
//     root, see retryFamilyBatchIds) holds a live or successful command for it — two open
//     generations would otherwise send it twice.
//
// A refused device with no command row is retryable only when its refusal code's stored sample is
// complete (sample size equals the exact count): the record keeps at most 100 per code, so for a
// larger refusal set it cannot say whether a device outside the sample was a member.
func (api *Api) checkRetryEligibility(db *gorm.DB, plan *retryPlan, devices []string) error {
	states := make(map[string]retryTargetState, len(devices))
	if api.Replacement != nil {
		plan.expected = make(map[string]frozenUnit, len(devices))
	}
	for chunk := range slices.Chunk(devices, retryLookupChunk) {
		var rows []retryTargetState
		q := db.Model(&Command{}).Select("device_token", "status", "outcome")
		if plan.expected != nil {
			q = q.Select("commands.device_token, commands.status, commands.outcome, commands.device_incarnation, binding.unit_generation").
				Joins(`LEFT JOIN "command-delivery".command_units AS binding
					ON binding.tenant_id = commands.tenant_id AND binding.command_id = commands.id`)
		}
		if err := q.Where("batch_id = ? AND device_token IN ?", plan.original.ID, chunk).Find(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			states[row.DeviceToken] = row
			if plan.expected != nil {
				plan.expected[row.DeviceToken] = frozenUnit{row.DeviceIncarnation, row.UnitGeneration}
			}
		}
	}

	refusedOK, err := completeRefusals(plan.original)
	if err != nil {
		return err
	}
	for device, proven := range plan.provenRefused {
		if proven {
			refusedOK[device] = true
		}
	}

	// Devices another batch of the same retry family already covers: live, or successful.
	family, err := retryFamilyBatchIds(db, plan.original)
	if err != nil {
		return err
	}
	covered := make(map[string]struct{})
	for start := 0; start < len(devices) && len(family) > 0; start += retryLookupChunk {
		end := min(start+retryLookupChunk, len(devices))
		var rows []Command
		if err := db.Model(&Command{}).
			Select("device_token").
			Where("device_token IN ?", devices[start:end]).
			Where("(outcome IS NULL OR outcome = ?)", OutcomeSucceeded.String()).
			Where("batch_id IN ?", family).
			Find(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			covered[row.DeviceToken] = struct{}{}
		}
	}

	var bad []BatchDeviceRefusal
	first := RejectionCode("")
	flag := func(device string, code RejectionCode, reason string) {
		if first == "" || retryPrecedence(code) < retryPrecedence(first) {
			first = code
		}
		bad = append(bad, BatchDeviceRefusal{DeviceToken: device, Code: code, Reason: reason})
	}
	for _, device := range devices {
		state, hasRow := states[device]
		if plan.expected != nil && (hasRow || refusedOK[device]) && !plan.expected[device].known() {
			flag(device, RejectRetryNotEligible, "this batch did not bind a physical unit; issue a fresh command")
			continue
		}
		if !hasRow {
			if !refusedOK[device] {
				flag(device, RejectRetryNotAMember,
					"this device is not a member of the batch being retried, or its refusal was not "+
						"individually recorded")
			} else if _, dup := covered[device]; dup {
				flag(device, RejectRetryNotEligible, "another retry of this batch, or of a batch it retries or that retries it, already covers this device")
			}
			continue
		}
		if _, dup := covered[device]; dup {
			flag(device, RejectRetryNotEligible, "another retry of this batch, or of a batch it retries or that retries it, already covers this device")
			continue
		}
		if !CommandStatus(state.Status).Terminal() {
			flag(device, RejectRetryNotEligible, "this device's command is still in flight")
			continue
		}
		outcome := CommandOutcome(state.Outcome.String)
		switch {
		case outcome == OutcomeSucceeded:
			flag(device, RejectRetryNotEligible, "this device's command already succeeded")
		case !plan.includeUnknown && retryNeedsAcknowledgement(outcome):
			flag(device, RejectRetryUnknownNotAcknowledged,
				"this device's command may already have acted; set includeUnknown to retry it anyway")
		}
	}
	if len(bad) == 0 {
		return nil
	}
	return batchRejection(first, bad, len(devices),
		"%d of %d named devices cannot be retried", len(bad), len(devices))
}

// An unclassified finished outcome also needs acknowledgement.
func retryNeedsAcknowledgement(outcome CommandOutcome) bool {
	switch outcome {
	case OutcomeSucceeded, OutcomeNotDelivered, OutcomeRejected:
		return false
	default:
		return true
	}
}

// replacedRetryTargets refuses the devices whose token no longer names the device the batch was
// first sent to: deleted since, and its token taken by another device once the quarantine ended.
// devices is every target the retry names; judged is the subset the validator let through, with
// current the identity device-management answered for each (api.validateBatchTargets).
//
// 🔴 THE WHOLE LINE, NOT THE ORIGINAL. A retry of a retry names a device the retry itself may
// have refused (deleted, or its new owner disabled), so its own batch holds no row for it and
// the original it retries tells nothing. The device is judged against the earliest recorded id
// in the original's ancestry, and a deletion is measured from the ROOT batch's creation.
//
// A recorded id must match the current one exactly, and an id device-management did not return is
// a mismatch: the device cannot be shown to be the same. A target with no recorded id (refused by
// every batch of the line, or written before ids were recorded) is judged by the deletion record
// instead, by the time rule deletedCovers uses for such rows. A device the validator refused has
// no current id to compare, so it too is judged by the deletion record alone: a refusal of its
// new owner (disabled, say) must not hide that the token was reused.
//
// It needs no lock. The recorded id never changes, and the retry's own commands are stamped with
// current, so a deletion that lands after this read is caught by deletedCovers at their claim.
func (api *Api) replacedRetryTargets(ctx context.Context, plan *retryPlan, devices []string,
	judged map[string]bool, current map[string]uint64) ([]BatchDeviceRefusal, error) {
	ancestors, err := retryAncestors(api.RDB.DB(ctx), plan.original)
	if err != nil {
		return nil, err
	}
	line := []uint{plan.original.ID}
	rootCreated := plan.original.CreatedAt
	for _, ancestor := range ancestors {
		line = append(line, ancestor.ID)
		rootCreated = ancestor.CreatedAt
	}
	var refusals []BatchDeviceRefusal
	for chunk := range slices.Chunk(devices, retryLookupChunk) {
		var rows []Command
		if err := api.RDB.DB(ctx).Select("device_token", "device_incarnation", "batch_id").
			Where("batch_id IN ? AND device_token IN ? AND device_incarnation IS NOT NULL", line, chunk).
			Order("batch_id ASC").Find(&rows).Error; err != nil {
			return nil, err
		}
		recorded := make(map[string]uint64, len(rows))
		for _, row := range rows {
			if _, earlier := recorded[row.DeviceToken]; !earlier {
				recorded[row.DeviceToken] = uint64(row.DeviceIncarnation.Int64)
			}
		}
		var gone []string
		if err := api.RDB.DB(ctx).Model(&DeviceGate{}).
			Where("device_token IN ? AND deleted_through >= ?", chunk, rootCreated.UTC()).
			Pluck("device_token", &gone).Error; err != nil {
			return nil, err
		}
		for _, device := range chunk {
			id, known := recorded[device]
			if judged[device] && known && id == current[device] || (!judged[device] || !known) && !slices.Contains(gone, device) {
				continue
			}
			refusals = append(refusals, BatchDeviceRefusal{DeviceToken: device, Code: RejectRetryNotEligible,
				Reason: "this token no longer names the device the original batch was sent to"})
		}
	}
	return refusals, nil
}

// retryAncestors is the batches the original retries, nearest first and the root last: its
// retry_of, that batch's retry_of, and so on. A missing parent (removed) ends the walk where it is,
// and so does a cycle or the family bound.
func retryAncestors(db *gorm.DB, original *CommandBatch) ([]CommandBatch, error) {
	seen := map[string]bool{original.Token: true}
	var ancestors []CommandBatch
	for parent := original.RetryOf; parent.Valid && !seen[parent.String] && len(seen) < maxRetryFamily; {
		var rows []CommandBatch
		if err := db.Model(&CommandBatch{}).Select("id", "token", "retry_of", "created_at").
			Where("token = ?", parent.String).Limit(1).Find(&rows).Error; err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			break
		}
		seen[rows[0].Token] = true
		ancestors = append(ancestors, rows[0])
		parent = rows[0].RetryOf
	}
	return ancestors, nil
}

// maxRetryFamily bounds the retry-family walk. A family is a root batch plus every retry beneath
// it, built by hand one retry at a time, so a real one is a handful of batches; the bound exists
// so a pathological lineage costs a refusal-free but bounded read rather than an unbounded one.
const maxRetryFamily = 1000

// retryFamilyBatchIds is every batch in the original's retry FAMILY except the original itself:
// its ancestors up to the root, and every retry beneath that root, at any depth.
//
// 🔴 THE FAMILY, NOT THE DIRECT CHILDREN. Checking only retries of the batch being retried lets a
// device be sent twice whenever two generations are open at once: retry A (R1, fails again),
// retry R1 (R2, live), then retry A again — A's only child R1 has a finished command, so A looks
// clear while R2 is still sending. The same hole runs sideways (a live sibling retry of A while R1
// is retried). Every batch in the family re-attempts the same command to the same devices, so a
// live or successful command for a device anywhere in it covers that device for all of them.
//
// Each read goes through db, so it is tenant-scoped by the same callbacks as every other query,
// and runs inside the creating transaction (under the tenant batch lock) on the second check.
func retryFamilyBatchIds(db *gorm.DB, original *CommandBatch) ([]uint, error) {
	seen := map[string]bool{original.Token: true}
	ids := make([]uint, 0)
	root := original.Token
	// Up: follow retry_of to the root.
	ancestors, err := retryAncestors(db, original)
	if err != nil {
		return nil, err
	}
	for _, ancestor := range ancestors {
		seen[ancestor.Token] = true
		ids = append(ids, ancestor.ID)
		root = ancestor.Token
	}
	// Down: every retry beneath the root, a generation at a time. Its own visited set, because the
	// original and its ancestors are already in `seen` and their subtrees must still be walked.
	inFamily := map[string]bool{root: true}
	for frontier := []string{root}; len(frontier) > 0 && len(inFamily) < maxRetryFamily; {
		var rows []CommandBatch
		if err := db.Model(&CommandBatch{}).Select("id", "token").
			Where("retry_of IN ?", frontier).Limit(maxRetryFamily).Find(&rows).Error; err != nil {
			return nil, err
		}
		next := make([]string, 0, len(rows))
		for _, row := range rows {
			if inFamily[row.Token] {
				continue
			}
			inFamily[row.Token] = true
			next = append(next, row.Token)
			if !seen[row.Token] {
				ids = append(ids, row.ID)
			}
		}
		frontier = next
	}
	return ids, nil
}

// retryPrecedence orders the retry refusals so the headline code is the most fundamental
// problem: a wrong device before an ineligible one before a missing acknowledgement.
func retryPrecedence(code RejectionCode) int {
	switch code {
	case RejectRetryNotAMember:
		return 0
	case RejectRetryNotEligible:
		return 1
	default:
		return 2
	}
}

// completeRefusals returns the devices the original refused and whose refusal the record holds
// in full: the stored sample for a code covers every device the exact count says was refused for
// it. Anything from a truncated code is absent, because the record cannot vouch for membership,
// and so is a device a retry refused as replaced.
func completeRefusals(original *CommandBatch) (map[string]bool, error) {
	out := make(map[string]bool)
	if original.Refusals == nil || original.RefusalCounts == nil {
		return out, nil
	}
	var sample []BatchDeviceRefusal
	if err := json.Unmarshal(*original.Refusals, &sample); err != nil {
		return nil, fmt.Errorf("batch %q has an unreadable refusal record", original.Token)
	}
	var counts []RefusalCount
	if err := json.Unmarshal(*original.RefusalCounts, &counts); err != nil {
		return nil, fmt.Errorf("batch %q has an unreadable refusal record", original.Token)
	}
	total := make(map[RejectionCode]int, len(counts))
	for _, c := range counts {
		total[c.Code] = c.Count
	}
	held := make(map[RejectionCode]int, len(counts))
	for _, r := range sample {
		held[r.Code]++
	}
	for _, r := range sample {
		// A retry refused this device because its token had been reused. The batch was never
		// meant for the token's new owner, so retrying the retry must not reach it either.
		if r.Code == RejectRetryNotEligible {
			continue
		}
		if held[r.Code] == total[r.Code] {
			out[r.DeviceToken] = true
		}
	}
	return out, nil
}

// RetriesOfBatch lists the tokens of the batches that retried the one named, oldest first.
func (api *Api) RetriesOfBatch(ctx context.Context, token string) ([]string, error) {
	var rows []CommandBatch
	if err := api.RDB.DB(ctx).Select("token").
		Where("retry_of = ?", token).
		Order("created_at ASC, token ASC").Limit(maxRetriesListed).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Token)
	}
	return out, nil
}

// retryTokenInUse is the refusal for a retry whose token already names some other batch.
func retryTokenInUse(token, of string) error {
	return rejected(RejectRetryTokenInUse,
		"token %q already names a batch that is not a retry of %q; a retry needs its own token", token, of)
}

// retryProvenance is the replay rule for a retry, applied wherever decideCommandBatch finds a batch
// already under the request's token: an ordinary create (plan nil) replays whatever its token
// names, but a retry may only be answered with a retry of the SAME original. decideRetry checks
// this before anything else, and decideCommandBatch checks it again on its own replay probe and on
// a lost insert race, because either can find a batch another request created in the meantime —
// returning it would hand the caller an unrelated batch as "your retry".
func retryProvenance(existing *CommandBatch, token string, plan *retryPlan) error {
	if plan == nil {
		return nil
	}
	if !existing.RetryOf.Valid || existing.RetryOf.String != plan.original.Token {
		return retryTokenInUse(token, plan.original.Token)
	}
	return nil
}

// retryOfValue is the nullable column value a retry batch stores.
func retryOfValue(plan *retryPlan) sql.NullString {
	if plan == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: plan.original.Token, Valid: true}
}
