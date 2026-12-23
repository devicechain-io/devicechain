// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
)

// retryFixture is a fired batch whose targets span every outcome class.
//
//	pump-0000  SUCCEEDED
//	pump-0001  REJECTED       (the device said no)
//	pump-0002  NOT_DELIVERED  (undeliverable)
//	pump-0003  UNKNOWN        (sent, no answer)
//	pump-0004  still QUEUED   (in flight)
//	pump-0005  refused at creation (DEVICE_DISABLED), no command row
type retryFixture struct {
	api      *Api
	ctx      context.Context
	original *CommandBatch
	gate     *countingValidator
}

func newRetryFixture(t *testing.T) *retryFixture {
	t.Helper()
	api := newBatchTestApi(t)
	ctx := core.WithTenant(context.Background(), "A")
	gate := &countingValidator{refuse: map[string]RejectionCode{"pump-0005": "DEVICE_DISABLED"}}
	api.BatchValidator = gate

	payload := `{"delay":5}`
	tokens := deviceTokens(6)
	gate.incarnations = identitiesOf(tokens)
	original, err := api.CreateCommandBatch(ctx, &CommandBatchCreateRequest{
		Token: "fleet-reboot", Name: "reboot", Payload: &payload, DeviceTokens: &tokens, AllowPartial: true,
	})
	if err != nil {
		t.Fatalf("create original: %v", err)
	}
	f := &retryFixture{api: api, ctx: ctx, original: original, gate: gate}

	byDevice := map[string]*Command{}
	for _, c := range commandsOf(t, api, ctx, original.Token) {
		byDevice[c.DeviceToken] = c
	}
	respond := func(device string, success bool, reach Reach) {
		c := byDevice[device]
		if _, won, err := api.MarkSent(ctx, c.ID); err != nil || !won {
			t.Fatalf("claim %s: %v %v", device, won, err)
		}
		nonce := nonceOf(t, api, ctx, c.ID)
		if _, err := api.MarkResponse(ctx, c.Token, device, nonce, success, reach, nil, strPtr("because")); err != nil {
			t.Fatalf("respond %s: %v", device, err)
		}
	}
	respond("pump-0000", true, ReachAnswered)
	respond("pump-0001", false, ReachAnswered)
	if ok, err := api.MarkUndeliverable(ctx, byDevice["pump-0002"].ID, "no path"); err != nil || !ok {
		t.Fatalf("undeliverable: %v %v", ok, err)
	}
	respond("pump-0003", false, ReachUnanswered)
	return f
}

// identitiesOf is the answer of a device-management where every token names a live device.
func identitiesOf(tokens []string) map[string]uint64 {
	ids := make(map[string]uint64, len(tokens))
	for i, token := range tokens {
		ids[token] = uint64(i + 1)
	}
	return ids
}

func (f *retryFixture) retry(token string, include bool, partial bool, devices ...string) (*CommandBatch, error) {
	return f.api.RetryCommandBatch(f.ctx, &CommandBatchRetryRequest{
		Token: token, Of: f.original.Token, DeviceTokens: devices,
		IncludeUnknown: include, AllowPartial: partial,
	})
}

func wantCode(t *testing.T, err error, want RejectionCode) *BatchRejected {
	t.Helper()
	var br *BatchRejected
	if errors.As(err, &br) {
		if br.Code != want {
			t.Fatalf("rejected with %s, want %s (%s)", br.Code, want, br.Reason)
		}
		return br
	}
	var er *EnqueueRejected
	if errors.As(err, &er) {
		if er.Code != want {
			t.Fatalf("rejected with %s, want %s (%s)", er.Code, want, er.Reason)
		}
		return nil
	}
	t.Fatalf("err = %v, want a %s rejection", err, want)
	return nil
}

// After the quarantine, device-management permits a deleted device's token again and validation
// succeeds for its new owner. A retry must not hand that owner the original's command.
func TestRetryRejectsTokenReuseAfterQuarantine(t *testing.T) {
	f := newRetryFixture(t)
	const device = "pump-0002" // NOT_DELIVERED
	_, err := f.api.CancelDeletedDeviceCommands(f.ctx, device, f.gate.incarnations[device], time.Now())
	require.NoError(t, err)
	f.gate.incarnations[device] = 42

	_, err = f.retry("retry-reused", true, false, "pump-0001", device)
	br := wantCode(t, err, RejectBatchPartialRefused)
	require.Len(t, br.Refusals, 1)
	require.Equal(t, device, br.Refusals[0].DeviceToken)
	require.Equal(t, RejectRetryNotEligible, br.Refusals[0].Code)

	// allowPartial still reaches the devices that are the same ones.
	partial, err := f.retry("retry-reused", true, true, "pump-0001", device)
	require.NoError(t, err)
	require.Equal(t, 1, partial.Accepted)
	sent := commandsOf(t, f.api, f.ctx, partial.Token)
	require.Len(t, sent, 1)
	require.Equal(t, "pump-0001", sent[0].DeviceToken)

	// The retry's own record must not make the new owner a member of it.
	_, err = f.api.RetryCommandBatch(f.ctx, &CommandBatchRetryRequest{
		Token: "retry-again", Of: partial.Token, DeviceTokens: []string{device}, IncludeUnknown: true, AllowPartial: true,
	})
	wantCode(t, err, RejectRetryNotAMember)
}

// An identity device-management did not return cannot be shown to be the original's.
func TestRetryRejectsAnUnverifiableDevice(t *testing.T) {
	f := newRetryFixture(t)
	delete(f.gate.incarnations, "pump-0002")
	_, err := f.retry("retry-unknown", false, false, "pump-0002")
	br := wantCode(t, err, RejectBatchPartialRefused)
	require.Equal(t, RejectRetryNotEligible, br.Refusals[0].Code)
}

// A target with no recorded id is judged by whether its token was deleted since the original.
func TestRetryWithoutARecordedIdentityUsesTheDeletionRecord(t *testing.T) {
	for _, tc := range []struct {
		name, device string
		deleted      time.Duration // from the original's creation; zero means never
		refused      bool
	}{
		{"refused by the original, then replaced", "pump-0005", time.Hour, true},
		{"refused by the original, deleted before it", "pump-0005", -time.Hour, false},
		{"refused by the original, never deleted", "pump-0005", 0, false},
		{"older command, then replaced", "pump-0002", time.Hour, true},
		{"older command, never deleted", "pump-0002", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRetryFixture(t)
			delete(f.gate.refuse, "pump-0005")
			require.NoError(t, f.api.RDB.DB(f.ctx).Model(&Command{}).Where("batch_id = ?", f.original.ID).
				Update("device_incarnation", nil).Error)
			if tc.deleted != 0 {
				_, err := f.api.CancelDeletedDeviceCommands(f.ctx, tc.device, 0, f.original.CreatedAt.Add(tc.deleted))
				require.NoError(t, err)
			}
			retry, err := f.retry("retry-legacy", false, false, tc.device)
			if !tc.refused {
				require.NoError(t, err)
				require.Equal(t, 1, retry.Accepted)
				return
			}
			br := wantCode(t, err, RejectBatchPartialRefused)
			require.Equal(t, RejectRetryNotEligible, br.Refusals[0].Code)
		})
	}
}

func TestARetryCopiesTheCommandAndLinksToTheOriginal(t *testing.T) {
	f := newRetryFixture(t)
	retry, err := f.retry("retry-1", false, false, "pump-0001", "pump-0002")
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if !retry.RetryOf.Valid || retry.RetryOf.String != f.original.Token {
		t.Fatalf("retry_of = %+v, want %s", retry.RetryOf, f.original.Token)
	}
	if retry.Name != "reboot" || retry.Payload == nil || string(*retry.Payload) != `{"delay":5}` {
		t.Fatalf("the retry must carry the original's command: %s %v", retry.Name, retry.Payload)
	}
	if retry.TargetKind != BatchTargetDeviceList.String() || retry.Accepted != 2 || retry.Resolved != 2 {
		t.Fatalf("retry record = %+v", retry)
	}
	cmds := commandsOf(t, f.api, f.ctx, "retry-1")
	if len(cmds) != 2 || cmds[0].Name != "reboot" || cmds[0].Status != CommandQueued.String() ||
		cmds[0].Payload == nil || string(*cmds[0].Payload) != `{"delay":5}` {
		t.Fatalf("retry commands = %+v", cmds)
	}
	// The original is untouched: its failed command stays failed and the batch row is unchanged.
	for _, c := range commandsOf(t, f.api, f.ctx, f.original.Token) {
		if c.DeviceToken == "pump-0001" && c.Status != CommandFailed.String() {
			t.Fatalf("the original command was altered: %s", c.Status)
		}
	}
	if got, _ := f.api.CommandBatchesByToken(f.ctx, []string{f.original.Token}); got[0].RetryOf.Valid {
		t.Fatal("the original batch gained a retry_of")
	}
}

func TestRetryRefusesNonMembersAndIneligibleTargets(t *testing.T) {
	f := newRetryFixture(t)

	_, err := f.retry("r-stranger", false, true, "pump-0001", "stranger")
	br := wantCode(t, err, RejectRetryNotAMember)
	if len(br.Refusals) != 1 || br.Refusals[0].DeviceToken != "stranger" {
		t.Fatalf("the refusal must name the offending device: %+v", br.Refusals)
	}

	_, err = f.retry("r-done", false, true, "pump-0000")
	wantCode(t, err, RejectRetryNotEligible)

	_, err = f.retry("r-flight", false, true, "pump-0004")
	wantCode(t, err, RejectRetryNotEligible)

	// Nothing was created by any of the refusals, and the tokens are unspent.
	for _, tok := range []string{"r-stranger", "r-done", "r-flight"} {
		if got, _ := f.api.CommandBatchesByToken(f.ctx, []string{tok}); len(got) != 0 {
			t.Fatalf("a refused retry created batch %s", tok)
		}
	}

	_, err = f.retry("r-empty", false, true)
	wantCode(t, err, RejectRetryNoTargets)

	_, err = f.api.RetryCommandBatch(f.ctx, &CommandBatchRetryRequest{
		Token: "r-ghost", Of: "no-such-batch", DeviceTokens: []string{"pump-0001"}, AllowPartial: true,
	})
	wantCode(t, err, RejectRetryOriginalNotFound)
}

func TestRetryIdempotencyRunsBothWays(t *testing.T) {
	f := newRetryFixture(t)
	first, err := f.retry("retry-1", false, false, "pump-0001")
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	callsAfterFirst := f.gate.calls

	// The retry's own token replays the retry: same row, no new commands, no gate consulted.
	replay, err := f.retry("retry-1", false, false, "pump-0001", "pump-0002")
	if err != nil || replay.ID != first.ID {
		t.Fatalf("replay = %+v %v, want batch %d", replay, err, first.ID)
	}
	if n := len(commandsOf(t, f.api, f.ctx, "retry-1")); n != 1 {
		t.Fatalf("a replayed retry must admit nothing more, has %d commands", n)
	}
	if f.gate.calls != callsAfterFirst {
		t.Fatal("a replayed retry consulted the enqueue gate")
	}

	// The ORIGINAL token replays the original and executes nothing.
	before := len(commandsOf(t, f.api, f.ctx, f.original.Token))
	orig, err := f.api.CreateCommandBatch(f.ctx, batchRequest(f.original.Token, deviceTokens(6)))
	if err != nil || orig.ID != f.original.ID || orig.RetryOf.Valid {
		t.Fatalf("original replay = %+v %v", orig, err)
	}
	if after := len(commandsOf(t, f.api, f.ctx, f.original.Token)); after != before {
		t.Fatalf("replaying the original token changed its commands: %d -> %d", before, after)
	}

	// A retry token that names a batch which is not a retry of this original is refused, not
	// answered with that batch.
	_, err = f.retry(f.original.Token, false, false, "pump-0002")
	wantCode(t, err, RejectRetryTokenInUse)
	other, _ := f.api.CreateCommandBatch(f.ctx, batchRequest("unrelated", deviceTokens(1)))
	_, err = f.retry(other.Token, false, false, "pump-0002")
	wantCode(t, err, RejectRetryTokenInUse)
}

func TestUnknownTargetsNeedAcknowledgement(t *testing.T) {
	f := newRetryFixture(t)

	_, err := f.retry("r-unack", false, true, "pump-0001", "pump-0003")
	br := wantCode(t, err, RejectRetryUnknownNotAcknowledged)
	if len(br.Refusals) != 1 || br.Refusals[0].DeviceToken != "pump-0003" {
		t.Fatalf("only the unknown device should be flagged: %+v", br.Refusals)
	}
	if got, _ := f.api.CommandBatchesByToken(f.ctx, []string{"r-unack"}); len(got) != 0 {
		t.Fatal("an unacknowledged retry created a batch")
	}

	ok, err := f.retry("r-ack", true, true, "pump-0001", "pump-0003")
	if err != nil || ok.Accepted != 2 {
		t.Fatalf("acknowledged retry = %+v %v", ok, err)
	}
}

func TestRetryGoesThroughTheSameEnqueueGate(t *testing.T) {
	f := newRetryFixture(t)
	// The device has since been disabled: a retry must be refused for it exactly as a fresh batch.
	f.gate.refuse["pump-0002"] = "DEVICE_DISABLED"

	_, err := f.retry("r-gate", false, false, "pump-0001", "pump-0002")
	br := wantCode(t, err, RejectBatchPartialRefused)
	if len(br.Refusals) != 1 || br.Refusals[0].DeviceToken != "pump-0002" || br.Refusals[0].Code != "DEVICE_DISABLED" {
		t.Fatalf("refusals = %+v", br.Refusals)
	}

	partial, err := f.retry("r-gate", false, true, "pump-0001", "pump-0002")
	if err != nil || partial.Accepted != 1 || partial.Resolved != 2 {
		t.Fatalf("partial retry = %+v %v", partial, err)
	}
}

func TestACoveredTargetIsNotRetriedTwiceFromOneParent(t *testing.T) {
	f := newRetryFixture(t)
	first, err := f.retry("retry-1", false, false, "pump-0001")
	if err != nil {
		t.Fatal(err)
	}
	// Its command is still live: a second retry from the same parent would send twice.
	_, err = f.retry("retry-2", false, false, "pump-0001")
	wantCode(t, err, RejectRetryNotEligible)

	// Once the retry's own command fails, retrying the RETRY is the way forward, and it names
	// the retry as its parent.
	c := commandsOf(t, f.api, f.ctx, first.Token)[0]
	if _, won, _ := f.api.MarkSent(f.ctx, c.ID); !won {
		t.Fatal("claim")
	}
	if _, err := f.api.MarkResponse(f.ctx, c.Token, "pump-0001", nonceOf(t, f.api, f.ctx, c.ID),
		false, ReachAnswered, nil, strPtr("still no")); err != nil {
		t.Fatal(err)
	}
	second, err := f.api.RetryCommandBatch(f.ctx, &CommandBatchRetryRequest{
		Token: "retry-of-retry", Of: first.Token, DeviceTokens: []string{"pump-0001"}, AllowPartial: false,
	})
	if err != nil || second.RetryOf.String != first.Token {
		t.Fatalf("retry of a retry = %+v %v", second, err)
	}
	listed, err := f.api.RetriesOfBatch(f.ctx, first.Token)
	if err != nil || len(listed) != 1 || listed[0] != "retry-of-retry" {
		t.Fatalf("retries of the first retry = %v %v", listed, err)
	}
	listed, _ = f.api.RetriesOfBatch(f.ctx, f.original.Token)
	if len(listed) != 1 || listed[0] != "retry-1" {
		t.Fatalf("retries of the original = %v", listed)
	}
}

func TestRefusedDevicesAreOfferedOnlyWhenTheirSampleIsComplete(t *testing.T) {
	f := newRetryFixture(t)

	// pump-0005 was refused DEVICE_DISABLED and the record holds all 1 of 1: it is a member. The
	// device has since been re-enabled, so the gate now lets it through.
	delete(f.gate.refuse, "pump-0005")
	ok, err := f.retry("r-refused", false, true, "pump-0005")
	if err != nil || ok.Accepted != 1 {
		t.Fatalf("a completely-recorded refused device must be retryable: %+v %v", ok, err)
	}

	// Now a record whose sample is truncated: 1 kept of 150 refused for the code.
	sample, _ := json.Marshal([]BatchDeviceRefusal{{DeviceToken: "kept", Code: "DEVICE_DISABLED", Reason: "x"}})
	counts, _ := json.Marshal([]RefusalCount{{Code: "DEVICE_DISABLED", Count: 150}})
	refs, cnts := datatypes.JSON(sample), datatypes.JSON(counts)
	trunc := &CommandBatch{
		Name: "reboot", TargetKind: BatchTargetDeviceList.String(),
		Refusals: &refs, RefusalCounts: &cnts,
	}
	trunc.Token = "truncated"
	if err := f.api.RDB.DB(f.ctx).Create(withOriginClass(trunc)).Error; err != nil {
		t.Fatal(err)
	}
	_, err = f.api.RetryCommandBatch(f.ctx, &CommandBatchRetryRequest{
		Token: "r-trunc", Of: "truncated", DeviceTokens: []string{"kept"}, AllowPartial: true,
	})
	wantCode(t, err, RejectRetryNotAMember)
}

func TestAFinishedCommandWithNoRecordedClassIsTreatedAsUnknown(t *testing.T) {
	f := newRetryFixture(t)
	// Simulate a legacy/defective row: terminal, outcome NULL (bypassing the write guard).
	if err := f.api.RDB.DB(f.ctx).Exec(
		"UPDATE commands SET outcome = NULL WHERE device_token = ?", "pump-0002").Error; err != nil {
		t.Fatal(err)
	}
	_, err := f.retry("r-legacy", false, true, "pump-0002")
	wantCode(t, err, RejectRetryUnknownNotAcknowledged)
}

// A command held because its device is disabled is in flight from the platform's point of view:
// it will still be delivered when the device is enabled, so retrying it would send it twice.
func TestAHeldCommandIsNotRetryable(t *testing.T) {
	f := newRetryFixture(t)
	c := commandsOf(t, f.api, f.ctx, f.original.Token)
	var id uint
	for _, cmd := range c {
		if cmd.DeviceToken == "pump-0004" {
			id = cmd.ID
		}
	}
	if err := forceStatus(f.api, f.ctx, id, CommandHeld); err != nil {
		t.Fatal(err)
	}
	_, err := f.retry("r-held", false, true, "pump-0004")
	wantCode(t, err, RejectRetryNotEligible)
}

// A device is covered by a live or successful command ANYWHERE in the retry family, not only in a
// direct retry of the batch named: a grandchild or a sibling's retry sends it just the same.
func TestACoveredTargetIsNotRetriedAcrossGenerations(t *testing.T) {
	f := newRetryFixture(t)
	failRetry := func(token string) {
		t.Helper()
		c := commandsOf(t, f.api, f.ctx, token)[0]
		if _, won, _ := f.api.MarkSent(f.ctx, c.ID); !won {
			t.Fatal("claim")
		}
		if _, err := f.api.MarkResponse(f.ctx, c.Token, c.DeviceToken, nonceOf(t, f.api, f.ctx, c.ID),
			false, ReachAnswered, nil, strPtr("still no")); err != nil {
			t.Fatal(err)
		}
	}
	first, err := f.retry("retry-1", false, false, "pump-0001")
	if err != nil {
		t.Fatal(err)
	}
	failRetry(first.Token)
	if _, err := f.api.RetryCommandBatch(f.ctx, &CommandBatchRetryRequest{
		Token: "retry-of-retry", Of: first.Token, DeviceTokens: []string{"pump-0001"},
	}); err != nil {
		t.Fatal(err)
	}
	// The grandchild is live: retrying the ORIGINAL again would send pump-0001 a second time.
	_, err = f.retry("retry-again", false, false, "pump-0001")
	wantCode(t, err, RejectRetryNotEligible)

	// And the other way round: a sibling retry of the original is live, so retrying the first
	// retry (whose own command failed) must not send it again either.
	g := newRetryFixture(t)
	f = g
	first, err = f.retry("retry-1", false, false, "pump-0001")
	if err != nil {
		t.Fatal(err)
	}
	failRetry(first.Token)
	if _, err := f.retry("retry-sibling", false, false, "pump-0001"); err != nil {
		t.Fatal(err)
	}
	_, err = f.api.RetryCommandBatch(f.ctx, &CommandBatchRetryRequest{
		Token: "retry-of-first", Of: first.Token, DeviceTokens: []string{"pump-0001"},
	})
	wantCode(t, err, RejectRetryNotEligible)
}

// A retry's token replayed returns the retry; but if the decisive replay is only discovered inside
// createCommandBatch's path, it must still refuse a batch that is not a retry of the same original.
func TestARetryNeverReturnsABatchThatIsNotItsRetry(t *testing.T) {
	f := newRetryFixture(t)
	tokens := []string{"pump-0001"}
	if _, err := f.api.CreateCommandBatch(f.ctx, &CommandBatchCreateRequest{
		Token: "plain", Name: "reboot", DeviceTokens: &tokens,
	}); err != nil {
		t.Fatal(err)
	}
	plain, err := f.api.CommandBatchesByToken(f.ctx, []string{"plain"})
	if err != nil || len(plain) != 1 {
		t.Fatalf("load plain: %v %v", plain, err)
	}
	wantCode(t, retryProvenance(plain[0], "plain", &retryPlan{original: f.original}), RejectRetryTokenInUse)
	if err := retryProvenance(plain[0], "plain", nil); err != nil {
		t.Fatalf("an ordinary create replays any batch under its token: %v", err)
	}
	_, err = f.retry("plain", false, false, "pump-0001")
	wantCode(t, err, RejectRetryTokenInUse)
}

// retryChain runs the retry-of-a-retry case: pump-0002 was sent the original's command, and its
// first retry (with allowPartial) refuses it for the reason refuse names. It returns that retry.
func (f *retryFixture) firstRetryRefusing(t *testing.T, refuse RejectionCode) *CommandBatch {
	t.Helper()
	f.gate.refuse["pump-0002"] = refuse
	r1, err := f.retry("retry-1", true, true, "pump-0001", "pump-0002")
	require.NoError(t, err)
	require.Equal(t, 1, r1.Accepted)
	require.Equal(t, 2, r1.Resolved)
	requireRefusalCounts(t, r1, 1) // the device is refused once, whatever the validator said of it
	return r1
}

func (f *retryFixture) retryOf(parent *CommandBatch, token string) error {
	_, err := f.api.RetryCommandBatch(f.ctx, &CommandBatchRetryRequest{
		Token: token, Of: parent.Token, DeviceTokens: []string{"pump-0002"}, IncludeUnknown: true, AllowPartial: true,
	})
	return err
}

func refusalCode(t *testing.T, batch *CommandBatch, device string) RejectionCode {
	t.Helper()
	var sample []BatchDeviceRefusal
	require.NotNil(t, batch.Refusals)
	require.NoError(t, json.Unmarshal(*batch.Refusals, &sample))
	for _, r := range sample {
		if r.DeviceToken == device {
			return r.Code
		}
	}
	t.Fatalf("batch %s holds no refusal for %s", batch.Token, device)
	return ""
}

// A device deleted and re-created under its token, whose new owner a retry refuses, is refused as
// replaced, not as the new owner's own state. Retrying that retry, once the new owner is fine, must
// not hand it the original's command.
func TestRetryOfARetryDoesNotReachAReplacedDevice(t *testing.T) {
	for _, refuse := range []RejectionCode{"DEVICE_DISABLED", "DEVICE_NOT_FOUND"} {
		t.Run(string(refuse), func(t *testing.T) {
			f := newRetryFixture(t)
			const device = "pump-0002"
			_, err := f.api.CancelDeletedDeviceCommands(f.ctx, device, f.gate.incarnations[device], time.Now())
			require.NoError(t, err)
			f.gate.incarnations[device] = 42
			r1 := f.firstRetryRefusing(t, refuse)
			require.Equal(t, RejectRetryNotEligible, refusalCode(t, r1, device))

			delete(f.gate.refuse, device) // the new owner is enabled, or the token now exists
			wantCode(t, f.retryOf(r1, "retry-2"), RejectRetryNotAMember)
			require.Empty(t, commandsOf(t, f.api, f.ctx, "retry-2"))
		})
	}
}

// A device refused for its own state (never replaced) stays retryable once that clears.
func TestRetryOfARetryReachesADeviceRefusedOnlyForItsOwnState(t *testing.T) {
	f := newRetryFixture(t)
	r1 := f.firstRetryRefusing(t, "DEVICE_DISABLED")
	require.Equal(t, RejectionCode("DEVICE_DISABLED"), refusalCode(t, r1, "pump-0002"))

	delete(f.gate.refuse, "pump-0002")
	require.NoError(t, f.retryOf(r1, "retry-2"))
	sent := commandsOf(t, f.api, f.ctx, "retry-2")
	require.Len(t, sent, 1)
	require.Equal(t, "pump-0002", sent[0].DeviceToken)
}

// The judgment follows the whole line: a deletion fact that reaches the gate after the first retry
// was written, and is dated before it, is not covered by the first retry's own creation time, but
// the id the original recorded still shows the token was reused.
func TestRetryOfARetryJudgesTheDeviceAgainstTheOriginalsRecordedIdentity(t *testing.T) {
	f := newRetryFixture(t)
	const device = "pump-0002"
	r1 := f.firstRetryRefusing(t, "DEVICE_DISABLED")

	_, err := f.api.CancelDeletedDeviceCommands(f.ctx, device, f.gate.incarnations[device], f.original.CreatedAt.Add(time.Millisecond))
	require.NoError(t, err)
	f.gate.incarnations[device] = 42
	delete(f.gate.refuse, device)

	r2, err := f.api.RetryCommandBatch(f.ctx, &CommandBatchRetryRequest{
		Token: "retry-2", Of: r1.Token, DeviceTokens: []string{device}, IncludeUnknown: true, AllowPartial: true,
	})
	require.NoError(t, err)
	require.Zero(t, r2.Accepted, "the original's command reached the token's new owner")
	require.Equal(t, RejectRetryNotEligible, refusalCode(t, r2, device))
	require.Empty(t, commandsOf(t, f.api, f.ctx, "retry-2"))
}

func requireRefusalCounts(t *testing.T, batch *CommandBatch, want int) {
	t.Helper()
	var counts []RefusalCount
	require.NotNil(t, batch.RefusalCounts)
	require.NoError(t, json.Unmarshal(*batch.RefusalCounts, &counts))
	total := 0
	for _, c := range counts {
		total += c.Count
	}
	require.Equal(t, want, total, "refusal counts: %+v", counts)
}
