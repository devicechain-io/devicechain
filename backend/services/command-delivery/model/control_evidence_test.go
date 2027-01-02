// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
)

// evidenceCall is one question the fake was asked, with what was true when it was asked.
type evidenceCall struct {
	devices  []string
	pointKey string
	effect   ControlEffect
	tenant   string
	// connsInUse is how many database connections were checked out at the moment of the call. A
	// transaction holds one for its whole life, so a call made inside one reads above the
	// fixture's resting count.
	connsInUse int
}

// fakeEvidence is a ControlEvidenceReader a test scripts. With no answer function it judges
// every device as `all` at generation 7.
type fakeEvidence struct {
	mu     sync.Mutex
	db     *sql.DB
	rest   int
	all    string
	calls  []evidenceCall
	answer func(call evidenceCall) (ControlEvidenceAnswer, error)
}

// watchEvidence wires a fake onto the api. `all` is what every device is judged as.
func watchEvidence(t *testing.T, api *Api, all string) *fakeEvidence {
	t.Helper()
	db, err := api.RDB.Database.DB()
	require.NoError(t, err)
	f := &fakeEvidence{db: db, rest: db.Stats().InUse, all: all}
	api.ControlEvidence = f
	return f
}

func (f *fakeEvidence) ReadControlEvidence(ctx context.Context, devices []string, pointKey string,
	effect ControlEffect) (ControlEvidenceAnswer, error) {
	tenant, _ := core.TenantFromContext(ctx)
	call := evidenceCall{devices: append([]string(nil), devices...), pointKey: pointKey, effect: effect,
		tenant: tenant, connsInUse: f.db.Stats().InUse}
	f.mu.Lock()
	f.calls = append(f.calls, call)
	answer := f.answer
	f.mu.Unlock()
	if answer != nil {
		return answer(call)
	}
	out := ControlEvidenceAnswer{Evidence: map[string]ControlEvidence{}}
	for _, d := range devices {
		out.Evidence[d] = ControlEvidence{WouldRefuse: f.all, Generation: 7}
	}
	return out, nil
}

func (f *fakeEvidence) asked() []evidenceCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]evidenceCall(nil), f.calls...)
}

// requireAskedOutsideATransaction fails when any question was asked while this fixture held a
// database connection beyond its resting count, which is what an open transaction looks like.
func (f *fakeEvidence) requireAskedOutsideATransaction(t *testing.T) {
	t.Helper()
	calls := f.asked()
	require.NotEmpty(t, calls, "no evidence question was asked")
	for _, c := range calls {
		require.Equalf(t, f.rest, c.connsInUse,
			"the evidence question for %v was asked with a database connection checked out: it ran inside the creating transaction",
			c.devices)
	}
}

func requireEvidence(t *testing.T, c *Command, want string, generation int64) {
	t.Helper()
	require.Truef(t, c.ControlWouldRefuse.Valid, "%s: control_would_refuse is NULL, want %q", c.DeviceToken, want)
	require.Equalf(t, want, c.ControlWouldRefuse.String, "%s", c.DeviceToken)
	require.Truef(t, c.ControlGeneration.Valid, "%s: control_generation is NULL", c.DeviceToken)
	require.Equalf(t, generation, c.ControlGeneration.Int64, "%s", c.DeviceToken)
}

func requireNoEvidence(t *testing.T, c *Command) {
	t.Helper()
	require.Falsef(t, c.ControlWouldRefuse.Valid, "%s: control_would_refuse = %q, want NULL", c.DeviceToken, c.ControlWouldRefuse.String)
	require.Falsef(t, c.ControlGeneration.Valid, "%s: control_generation = %d, want NULL", c.DeviceToken, c.ControlGeneration.Int64)
}

func TestCommandEffectStampKeepsAnUnknownWriterNull(t *testing.T) {
	api := newBatchTestApi(t)
	ctx := core.WithTenant(context.Background(), "A")
	cmd, err := api.CreateCommand(ctx, &CommandCreateRequest{Token: "anonymous", DeviceToken: "pump-0001", Name: "reboot"})
	require.NoError(t, err)
	stored := loadOrFail(t, api, ctx, cmd.ID)
	require.False(t, stored.ControlWriter.Valid, "an unknown writer has no persisted identity")
	require.Equal(t, ControlEffect{Class: control.ClassOptimization, Kind: control.KindDirect}, dispatchControlEffect(*stored))
}

// The four values a command row may record, with the device-management answer each stands for.
var recordableEvidence = []string{
	string(control.OutcomeAdmitted), string(control.OutcomeManualOverHold),
	control.CodeControlHold, control.CodeControlClaim,
}

// TestEveryRecordableAnswerIsStampedAsGiven: each of the four values lands on the row with its
// generation, on the returned command and on the stored one. Generation zero (a tenant that has
// never held a claim) is evidence, not the absence of it, and the largest 64-bit value survives.
func TestEveryRecordableAnswerIsStampedAsGiven(t *testing.T) {
	for _, want := range recordableEvidence {
		for _, generation := range []int64{0, 7, math.MaxInt64} {
			api := newTestApi(t)
			f := watchEvidence(t, api, want)
			f.answer = func(c evidenceCall) (ControlEvidenceAnswer, error) {
				return ControlEvidenceAnswer{Evidence: map[string]ControlEvidence{
					c.devices[0]: {WouldRefuse: want, Generation: generation}}}, nil
			}
			ctx := as(core.WithTenant(context.Background(), "A"), personClaims())
			created, err := api.CreateCommand(ctx, &CommandCreateRequest{Token: "cmd-1", DeviceToken: "dev-1", Name: "reboot"})
			require.NoError(t, err)
			requireEvidence(t, created, want, generation)
			requireEvidence(t, loadOrFail(t, api, ctx, created.ID), want, generation)
		}
	}
}

// TestNoEvidenceIsRecordedAsNullAndNeverAsAValue is the NULL table at the model: every way the
// reader can fail to give a recordable answer leaves BOTH columns NULL, and the command is
// created, queued and returned without error exactly as with no reader at all.
func TestNoEvidenceIsRecordedAsNullAndNeverAsAValue(t *testing.T) {
	answer := func(e ControlEvidence) func(evidenceCall) (ControlEvidenceAnswer, error) {
		return func(c evidenceCall) (ControlEvidenceAnswer, error) {
			return ControlEvidenceAnswer{Evidence: map[string]ControlEvidence{c.devices[0]: e}}, nil
		}
	}
	for _, tc := range []struct {
		name   string
		answer func(evidenceCall) (ControlEvidenceAnswer, error)
		noRead bool
	}{
		{name: "no reader is wired", noRead: true},
		{name: "the read fails", answer: func(evidenceCall) (ControlEvidenceAnswer, error) {
			return ControlEvidenceAnswer{}, errors.New("device-management is down")
		}},
		{name: "the read fails and still returns entries", answer: func(c evidenceCall) (ControlEvidenceAnswer, error) {
			return ControlEvidenceAnswer{Evidence: map[string]ControlEvidence{
				c.devices[0]: {WouldRefuse: control.CodeControlHold, Generation: 3}}}, errors.New("half an answer")
		}},
		{name: "the device is not in the answer", answer: func(evidenceCall) (ControlEvidenceAnswer, error) {
			return ControlEvidenceAnswer{Evidence: map[string]ControlEvidence{"someone-else": {WouldRefuse: "ADMITTED"}}}, nil
		}},
		{name: "the device was counted unavailable", answer: func(evidenceCall) (ControlEvidenceAnswer, error) {
			return ControlEvidenceAnswer{Unavailable: 1}, nil
		}},
		{name: "a nil answer", answer: func(evidenceCall) (ControlEvidenceAnswer, error) { return ControlEvidenceAnswer{}, nil }},
		{name: "the empty string", answer: answer(ControlEvidence{WouldRefuse: "", Generation: 3})},
		{name: "the raw WOULD_REFUSE outcome, which is not a stored value", answer: answer(ControlEvidence{WouldRefuse: "WOULD_REFUSE", Generation: 3})},
		{name: "a code this build does not know", answer: answer(ControlEvidence{WouldRefuse: "CONTROL_FUTURE", Generation: 3})},
		{name: "a lower-case value", answer: answer(ControlEvidence{WouldRefuse: "admitted", Generation: 3})},
		{name: "a negative generation", answer: answer(ControlEvidence{WouldRefuse: "ADMITTED", Generation: -1})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newTestApi(t)
			if !tc.noRead {
				watchEvidence(t, api, "").answer = tc.answer
			}
			ctx := as(core.WithTenant(context.Background(), "A"), personClaims())
			created, err := api.CreateCommand(ctx, &CommandCreateRequest{Token: "cmd-1", DeviceToken: "dev-1", Name: "reboot"})
			require.NoError(t, err, "an evidence failure reached the enqueue result")
			require.Equal(t, CommandQueued.String(), created.Status)
			requireNoEvidence(t, created)
			stored := loadOrFail(t, api, ctx, created.ID)
			requireNoEvidence(t, stored)
			var raw struct {
				ControlWouldRefuse *string
				ControlGeneration  *int64
			}
			require.NoError(t, api.RDB.DB(ctx).Raw(
				"SELECT control_would_refuse, control_generation FROM commands WHERE id = ?", created.ID).Scan(&raw).Error)
			require.Nil(t, raw.ControlWouldRefuse, "the stored column is not SQL NULL")
			require.Nil(t, raw.ControlGeneration, "the stored column is not SQL NULL")
		})
	}
}

// TestStampControlEvidenceWritesBothColumnsOrNeither is the one writer, directly: a recordable
// answer sets both, anything else sets neither, and it never writes the empty string.
func TestStampControlEvidenceWritesBothColumnsOrNeither(t *testing.T) {
	for _, want := range recordableEvidence {
		cmd := &Command{DeviceToken: "d"}
		stampControlEvidence(cmd, enqueueControlEvidence{devices: map[string]ControlEvidence{"d": {WouldRefuse: want, Generation: 9}}})
		requireEvidence(t, cmd, want, 9)
	}
	for _, bad := range []ControlEvidence{{}, {WouldRefuse: "", Generation: 9}, {WouldRefuse: "WOULD_REFUSE"},
		{WouldRefuse: "CONTROL_FUTURE"}, {WouldRefuse: "ADMITTED", Generation: -5}} {
		cmd := &Command{DeviceToken: "d"}
		stampControlEvidence(cmd, enqueueControlEvidence{devices: map[string]ControlEvidence{"d": bad}})
		requireNoEvidence(t, cmd)
	}
	cmd := &Command{DeviceToken: "d"}
	stampControlEvidence(cmd, enqueueControlEvidence{})
	requireNoEvidence(t, cmd)
	stampControlEvidence(cmd, enqueueControlEvidence{devices: map[string]ControlEvidence{"other": {WouldRefuse: "ADMITTED"}}})
	requireNoEvidence(t, cmd)
}

// TestASingleCommandAsksAboutItsOwnEffect: one question, about the device and the command key,
// DIRECT, at exactly the class the row is stamped with and as the writer the token names. Asked
// before the transaction; never asked for a replay.
func TestASingleCommandAsksAboutItsOwnEffect(t *testing.T) {
	for _, tc := range []struct {
		name   string
		claims *auth.Claims
		cause  bool
		class  control.Class
		writer string
	}{
		{"a person", personClaims(), false, control.ClassManual, "principal:alice"},
		{"an agent", agentClaims(), false, control.ClassOptimization, "principal:alice"},
		{"a rule reacting with a cause", serviceSubjectClaims(), true, control.ClassSchedule, "service:event-processing"},
		{"a service resend without a cause", serviceSubjectClaims(), false, control.ClassOptimization, "service:event-processing"},
		{"no token at all", nil, false, control.ClassOptimization, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newTestApi(t)
			f := watchEvidence(t, api, control.CodeControlHold)
			ctx := as(core.WithTenant(context.Background(), "A"), tc.claims)
			startCommandCoverageJournal(t, api, ctx)
			req := &CommandCreateRequest{Token: "cmd-1", DeviceToken: "dev-1", Name: "reboot"}
			if tc.cause {
				req.Cause = ruleCause()
			}
			created, err := api.CreateCommand(ctx, req)
			require.NoError(t, err)

			calls := f.asked()
			require.Len(t, calls, 1)
			require.Equal(t, []string{"dev-1"}, calls[0].devices)
			require.Equal(t, "reboot", calls[0].pointKey)
			require.Equal(t, "A", calls[0].tenant)
			require.Equal(t, ControlEffect{Class: tc.class, Kind: control.KindDirect, Writer: tc.writer}, calls[0].effect)
			requireClass(t, calls[0].effect.Class, created.OriginClass, "the class asked about is the class stamped")
			require.Equal(t, calls[0].effect, dispatchControlEffect(*loadOrFail(t, api, ctx, created.ID)))
			f.requireAskedOutsideATransaction(t)

			// A replay creates nothing, so it asks nothing and returns the first row's evidence.
			again, err := api.CreateCommand(ctx, req)
			require.NoError(t, err)
			require.Len(t, f.asked(), 1, "a replay asked for evidence")
			requireEvidence(t, again, control.CodeControlHold, 7)
			requireCommandEnqueueStage(t, api, ctx, created)
		})
	}
}

func serviceSubjectClaims() *auth.Claims {
	c := serviceClaims()
	c.Subject = "event-processing"
	return c
}

// TestABatchAsksOncePerChunkOfDistinctDevices: 1,201 devices are asked about in three questions
// of 500, 500 and 201 distinct devices, BULK, at the batch's class, before the transaction; every
// command gets its own device's answer, and a replay asks nothing.
func TestABatchAsksOncePerChunkOfDistinctDevices(t *testing.T) {
	api := newBatchTestApi(t)
	f := watchEvidence(t, api, "")
	// Each device gets an answer of its own, so a fan-out that crossed two devices would show.
	f.answer = func(c evidenceCall) (ControlEvidenceAnswer, error) {
		out := ControlEvidenceAnswer{Evidence: map[string]ControlEvidence{}}
		for _, d := range c.devices {
			out.Evidence[d] = evidenceOf(d)
		}
		return out, nil
	}
	ctx := as(core.WithTenant(context.Background(), "A"), personClaims())
	tokens := deviceTokens(1201)
	batch, err := api.CreateCommandBatch(ctx, batchRequest("push", tokens))
	require.NoError(t, err)
	require.Equal(t, 1201, batch.Accepted)

	calls := f.asked()
	require.Len(t, calls, 3)
	seen := map[string]int{}
	for i, want := range []int{500, 500, 201} {
		require.Lenf(t, calls[i].devices, want, "question %d", i)
		require.Equal(t, "reboot", calls[i].pointKey)
		require.Equal(t, "A", calls[i].tenant)
		require.Equal(t, ControlEffect{Class: control.ClassManual, Kind: control.KindBulk, Writer: "principal:alice"}, calls[i].effect)
		for _, d := range calls[i].devices {
			seen[d]++
		}
	}
	require.Len(t, seen, 1201)
	for d, n := range seen {
		require.Equalf(t, 1, n, "%s was asked about %d times", d, n)
	}
	f.requireAskedOutsideATransaction(t)
	requireClass(t, control.ClassManual, batch.OriginClass, "batch")

	rows := commandsOf(t, api, ctx, "push")
	require.Len(t, rows, 1201)
	for _, c := range rows {
		want := evidenceOf(c.DeviceToken)
		requireEvidence(t, c, want.WouldRefuse, want.Generation)
	}

	_, err = api.CreateCommandBatch(ctx, batchRequest("push", tokens))
	require.NoError(t, err)
	require.Len(t, f.asked(), 3, "a replayed batch asked for evidence")
}

// evidenceOf is a per-device answer that differs from its neighbours'.
func evidenceOf(device string) ControlEvidence {
	n := int64(0)
	for _, r := range device {
		n = n*31 + int64(r)
	}
	return ControlEvidence{WouldRefuse: recordableEvidence[int(n%4)], Generation: n % 1000}
}

// TestRepeatedDevicesAreAskedAboutOnce: the helper deduplicates before it chunks, and the one
// answer is what every command for that device would be stamped with.
func TestRepeatedDevicesAreAskedAboutOnce(t *testing.T) {
	api := newBatchTestApi(t)
	f := watchEvidence(t, api, control.CodeControlClaim)
	ctx := core.WithTenant(context.Background(), "A")
	got := api.controlEvidenceFor(ctx, evidencePathBatch, []string{"a", "b", "a", "c", "b", "a"}, "reboot",
		ControlEffect{Class: control.ClassManual, Kind: control.KindBulk}, false)
	calls := f.asked()
	require.Len(t, calls, 1)
	require.Equal(t, []string{"a", "b", "c"}, calls[0].devices)
	require.Len(t, got.devices, 3)
	for _, d := range []string{"a", "b", "c"} {
		cmd := &Command{DeviceToken: d}
		stampControlEvidence(cmd, got)
		requireEvidence(t, cmd, control.CodeControlClaim, 7)
	}
}

// TestAFailedChunkLeavesOnlyItsOwnCommandsWithoutEvidence: a question that fails records no
// evidence for the WHOLE chunk it asked about, the other chunks keep theirs, and the batch is
// created in full either way.
func TestAFailedChunkLeavesOnlyItsOwnCommandsWithoutEvidence(t *testing.T) {
	api := newBatchTestApi(t)
	metrics := observableEvidenceMetrics()
	api.ControlEvidenceMetrics = metrics
	f := watchEvidence(t, api, "")
	failed := map[string]bool{}
	f.answer = func(c evidenceCall) (ControlEvidenceAnswer, error) {
		if c.devices[0] == "pump-0500" { // the second chunk
			for _, d := range c.devices {
				failed[d] = true
			}
			return ControlEvidenceAnswer{}, errors.New("CONTROL_ADMISSION_UNAVAILABLE")
		}
		out := ControlEvidenceAnswer{Evidence: map[string]ControlEvidence{}}
		for _, d := range c.devices {
			out.Evidence[d] = ControlEvidence{WouldRefuse: control.CodeControlHold, Generation: 4}
		}
		return out, nil
	}
	ctx := as(core.WithTenant(context.Background(), "A"), personClaims())
	batch, err := api.CreateCommandBatch(ctx, batchRequest("push", deviceTokens(1100)))
	require.NoError(t, err)
	require.Equal(t, 1100, batch.Accepted)
	require.Len(t, failed, 500)
	for _, c := range commandsOf(t, api, ctx, "push") {
		if failed[c.DeviceToken] {
			requireNoEvidence(t, c)
		} else {
			requireEvidence(t, c, control.CodeControlHold, 4)
		}
	}
	require.Equal(t, float64(600), counterValue(t, metrics.devices, evidencePathBatch, evidenceRecorded))
	require.Equal(t, float64(500), counterValue(t, metrics.devices, evidencePathBatch, evidenceUnavailable))
	require.Equal(t, float64(0), counterValue(t, metrics.devices, evidencePathBatch, evidenceNotFound))
}

// TestARetryAsksAsTheRetryingCaller: BULK, at the retrying caller's class and as that caller.
func TestARetryAsksAsTheRetryingCaller(t *testing.T) {
	f := newRetryFixture(t)
	ev := watchEvidence(t, f.api, "")
	ev.answer = judgeEnqueueAgainstOwnHold
	metrics := observableEvidenceMetrics()
	f.api.ControlEvidenceMetrics = metrics
	f.ctx = as(core.WithTenant(context.Background(), "A"), personClaims())
	startCommandCoverageJournal(t, f.api, f.ctx)
	retried, err := f.retry("retry-person", false, true, "pump-0001", "pump-0002")
	require.NoError(t, err)
	calls := ev.asked()
	require.Len(t, calls, 1)
	require.ElementsMatch(t, []string{"pump-0001", "pump-0002"}, calls[0].devices)
	require.Equal(t, "reboot", calls[0].pointKey)
	require.Equal(t, ControlEffect{Class: control.ClassManual, Kind: control.KindBulk, Writer: "principal:alice"}, calls[0].effect)
	requireClass(t, control.ClassManual, retried.OriginClass, "retry")
	ev.requireAskedOutsideATransaction(t)
	rows := commandsOf(t, f.api, f.ctx, "retry-person")
	require.Len(t, rows, 2)
	for _, c := range rows {
		requireEvidence(t, c, control.CodeControlHold, 7)
		require.Equal(t, calls[0].effect, dispatchControlEffect(*c))
	}
	requireCommandEnqueueStage(t, f.api, f.ctx, rows...)
	baseline := newRetryFixture(t)
	baseline.ctx = as(core.WithTenant(context.Background(), "A"), personClaims())
	withoutEvidence, err := baseline.retry("retry-person", false, true, "pump-0001", "pump-0002")
	require.NoError(t, err)
	require.Equal(t, withoutEvidence.Accepted, retried.Accepted)
	require.Equal(t, withoutEvidence.RefusalCounts, retried.RefusalCounts)
	for _, c := range commandsOf(t, baseline.api, baseline.ctx, "retry-person") {
		requireNoEvidence(t, c)
	}
	require.Equal(t, float64(2), counterValue(t, metrics.devices, evidencePathRetry, evidenceRecorded))
	require.Equal(t, float64(0), counterValue(t, metrics.devices, evidencePathBatch, evidenceRecorded))
}

func judgeEnqueueAgainstOwnHold(call evidenceCall) (ControlEvidenceAnswer, error) {
	now := time.Unix(100, 0)
	hold := control.Claim{Token: "alice-hold", Holder: "principal:alice", Purpose: control.PurposeHold,
		Class: control.ClassManual, LeaseUntil: now.Add(time.Hour)}
	verdict := control.Admit(control.Effect{
		Stamp: control.Stamp{Writer: call.effect.Writer, Class: call.effect.Class}, Kind: call.effect.Kind,
	}, []control.Claim{hold}, now)
	answer := ControlEvidenceAnswer{Evidence: make(map[string]ControlEvidence)}
	stored := string(verdict.Outcome)
	if verdict.Code != "" {
		stored = verdict.Code
	}
	for _, device := range call.devices {
		answer.Evidence[device] = ControlEvidence{WouldRefuse: stored, Generation: 7}
	}
	return answer, nil
}

func TestOwnBulkHoldRecordsRefusalAndLetsBatchEnqueue(t *testing.T) {
	api := newBatchTestApi(t)
	ctx := as(core.WithTenant(context.Background(), "A"), personClaims())
	baseline, err := api.CreateCommandBatch(ctx, batchRequest("baseline", deviceTokens(2)))
	require.NoError(t, err)
	reader := watchEvidence(t, api, "")
	startCommandCoverageJournal(t, api, ctx)
	reader.answer = judgeEnqueueAgainstOwnHold
	held, err := api.CreateCommandBatch(ctx, batchRequest("with-hold", deviceTokens(2)))
	require.NoError(t, err)
	require.Equal(t, baseline.Accepted, held.Accepted)
	commands := commandsOf(t, api, ctx, "with-hold")
	require.Len(t, commands, 2)
	for _, cmd := range commands {
		require.Equal(t, CommandQueued.String(), cmd.Status)
		requireEvidence(t, cmd, control.CodeControlHold, 7)
	}
	requireCommandEnqueueStage(t, api, ctx, commands...)
}

func startCommandCoverageJournal(t *testing.T, api *Api, ctx context.Context) {
	t.Helper()
	pool, err := api.RDB.Database.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).AutoMigrate(&controljournal.Policy{}, &controljournal.Row{}))
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
}

func requireCommandEnqueueStage(t *testing.T, api *Api, ctx context.Context, commands ...*Command) {
	t.Helper()
	closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, api.ControlJournal.Close(closeCtx))
	var rows []controljournal.Row
	require.NoError(t, api.RDB.DB(ctx).Where("stage = ?", controljournal.StageCommandEnqueue).Find(&rows).Error)
	require.Len(t, rows, len(commands), "each committed enqueue must have a stage decision")
	for _, cmd := range commands {
		var row controljournal.Row
		for _, candidate := range rows {
			if candidate.EffectID == cmd.Token {
				row = candidate
				break
			}
		}
		require.Equal(t, cmd.Token, row.EffectID)
		require.Equal(t, cmd.DeviceToken, row.Device)
		require.Equal(t, cmd.Name, row.Point)
		require.Equal(t, control.OutcomeWouldRefuse, row.Decision.Result)
		require.Equal(t, control.ReasonControlHold, row.Decision.Reason)
		require.Equal(t, control.ModeShadow, row.Mode)
		require.Equal(t, control.ActionContinue, row.Action)
		require.Equal(t, controljournal.BaselineCommitted, row.Baseline)
	}
}

func TestV112CommandJournalKeepsBaselineWithEnforceAndTimeout(t *testing.T) {
	api := newBatchTestApi(t)
	pool, err := api.RDB.Database.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1) // the fixture uses a connection-local in-memory database
	ctx := as(core.WithTenant(context.Background(), "A"), personClaims())
	req := func(token string) *CommandCreateRequest {
		return &CommandCreateRequest{Token: token, DeviceToken: "pump-0001", Name: "reboot"}
	}
	baseline, err := api.CreateCommand(ctx, req("baseline"))
	require.NoError(t, err)
	db := api.RDB.DB(core.WithSystemContext(context.Background()))
	require.NoError(t, db.AutoMigrate(&controljournal.Policy{}, &controljournal.Row{}))
	require.NoError(t, api.RDB.DB(ctx).Create(&controljournal.Policy{
		TenantId: "A", Requested: control.Mode("ENFORCE"), Effective: control.Mode("ENFORCE"), Revision: 3,
	}).Error)
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
	reader := watchEvidence(t, api, control.CodeControlHold)
	held, err := api.CreateCommand(ctx, req("held"))
	require.NoError(t, err)
	require.Equal(t, baseline.Status, held.Status)
	reader.script(func(evidenceCall) (ControlEvidenceAnswer, error) {
		return ControlEvidenceAnswer{}, context.DeadlineExceeded
	})
	timedOut, err := api.CreateCommand(ctx, req("timed-out"))
	require.NoError(t, err)
	require.Equal(t, baseline.Status, timedOut.Status)
	require.NoError(t, api.ControlJournal.Close(closeCtx))

	var rows []controljournal.Row
	require.NoError(t, api.RDB.DB(ctx).Order("effect_id").Find(&rows).Error)
	require.Len(t, rows, 2)
	require.Equal(t, control.OutcomeWouldRefuse, rows[0].Decision.Result)
	require.Equal(t, control.ReasonControlHold, rows[0].Decision.Reason)
	require.Equal(t, control.OutcomeUnknown, rows[1].Decision.Result)
	require.Equal(t, control.ReasonTimeout, rows[1].Decision.Reason)
	require.Nil(t, rows[1].Decision.Generation)
	for _, row := range rows {
		require.Equal(t, control.ModeShadow, row.Mode)
		require.Equal(t, control.ActionContinue, row.Action)
		require.Equal(t, controljournal.BaselineCommitted, row.Baseline)
	}
}

func TestEnqueueJournalDistinguishesReusedCommandToken(t *testing.T) {
	api := newBatchTestApi(t)
	pool, err := api.RDB.Database.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	ctx := as(core.WithTenant(context.Background(), "A"), personClaims())
	startCommandCoverageJournal(t, api, ctx)
	create := func(device string) *Command {
		t.Helper()
		cmd, err := api.CreateCommand(ctx, &CommandCreateRequest{Token: "reused", DeviceToken: device, Name: "reboot"})
		require.NoError(t, err)
		return cmd
	}
	first := create("pump-0001")
	require.NoError(t, api.RDB.DB(ctx).Delete(first).Error)
	second := create("pump-0002")
	require.NotEqual(t, first.ID, second.ID)
	require.NoError(t, api.ControlJournal.Close(context.Background()))
	var rows []controljournal.Row
	require.NoError(t, api.RDB.DB(ctx).Where("stage = ? AND effect_id = ? AND point = ?",
		controljournal.StageCommandEnqueue, first.Token, first.Name).Order("device").Find(&rows).Error)
	require.Len(t, rows, 2)
	require.Equal(t, first.DeviceToken, rows[0].Device)
	require.Equal(t, second.DeviceToken, rows[1].Device)
}

func TestV112DispatchObservesHoldPlacedAfterEnqueue(t *testing.T) {
	api := newBatchTestApi(t)
	pool, err := api.RDB.Database.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	ctx := as(core.WithTenant(context.Background(), "A"), personClaims())
	db := api.RDB.DB(core.WithSystemContext(context.Background()))
	require.NoError(t, db.AutoMigrate(&controljournal.Policy{}, &controljournal.Row{}, &commandControlFloor{}, &commandControlVerdict{}))
	cmd, err := api.CreateCommand(ctx, &CommandCreateRequest{Token: "before-hold", DeviceToken: "pump-0001", Name: "reboot"})
	require.NoError(t, err)
	tokenCmd, err := api.CreateCommand(ctx, &CommandCreateRequest{Token: "by-token", DeviceToken: "pump-0001", Name: "reboot"})
	require.NoError(t, err)
	pullCmd, err := api.CreateCommand(ctx, &CommandCreateRequest{Token: "by-pull", DeviceToken: "pump-0001", Name: "reboot"})
	require.NoError(t, err)
	reader := watchEvidence(t, api, control.CodeControlHold)
	reader.script(func(call evidenceCall) (ControlEvidenceAnswer, error) {
		now, until, generation := time.Now().UTC(), time.Now().Add(time.Minute).UTC(), int64(7)
		return ControlEvidenceAnswer{Decisions: map[string]control.Decision{call.devices[0]: {
			Result: control.OutcomeWouldRefuse, Reason: control.ReasonControlHold, ClaimToken: "new-hold", CoverageEpoch: "held",
			Generation: &generation, ObservedAt: &now, ValidUntil: &until,
		}}}, nil
	})
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
	api.ControlEvidence = dispatchTestReader{ControlEvidenceReader: reader, floor: control.ClaimFloor{
		Tenant: "A", Presence: control.FloorPresent, Generation: 7, ObservedAt: time.Now(),
	}}
	var after controlFloorScan
	populated, complete, ok := api.syncControlFloors(context.Background(), 0, &after)
	require.True(t, populated && complete && ok, "correction discovers a hold whose fact was dropped")
	var cursor dispatchScan
	api.syncDispatchEvidence(context.Background(), 0, &cursor)
	require.Len(t, reader.asked(), 1, "the floor learns about the hold before the first dispatch")
	nonce, won, err := api.MarkSent(ctx, cmd.ID)
	require.NoError(t, err)
	require.True(t, won)
	require.NotEmpty(t, nonce)
	next, won, err := api.ConfirmDispatch(ctx, cmd.Token, nonce)
	require.NoError(t, err)
	require.True(t, won)
	require.NotEqual(t, nonce, next)
	byToken, won, err := api.MarkSentByToken(ctx, tokenCmd.Token)
	require.NoError(t, err)
	require.True(t, won)
	// A page pins the tenant's history, which the purge ledger is part of. Added only now:
	// the floor and the other claims above are keyed without an incarnation.
	require.NoError(t, db.AutoMigrate(&rdb.PurgedTenant{}))
	pulled, err := api.claimForPull(pagePinned(t, api, ctx), pullCmd, pullCmd.DeviceToken)
	require.NoError(t, err)
	require.NotNil(t, pulled)
	// An enforcing claim also asks that the acknowledgement wait has passed, as a page does.
	ageSent(t, api, ctx, pulled.Token, 2*PullAckWait)
	reclaimed, err := api.claimForPull(pagePinned(t, api, ctx), pulled, pulled.DeviceToken)
	require.NoError(t, err)
	require.NotNil(t, reclaimed)
	require.NotEqual(t, pulled.DispatchNonce, reclaimed.DispatchNonce)
	require.EqualValues(t, 2, reclaimed.DeliveryAttempts.Int32)
	closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, api.ControlJournal.Close(closeCtx))
	var rows []controljournal.Row
	require.NoError(t, api.RDB.DB(ctx).Where("stage = ?", controljournal.StageCommandDispatch).Find(&rows).Error)
	require.Len(t, rows, 5)
	want := map[string]struct {
		route  string
		result control.Outcome
	}{
		cmd.Token + "/" + nonce:                              {"MARK_SENT", control.OutcomeWouldRefuse},
		cmd.Token + "/" + next:                               {"CONFIRM_DISPATCH", control.OutcomeWouldDefer},
		tokenCmd.Token + "/" + byToken:                       {"MARK_SENT_BY_TOKEN", control.OutcomeWouldRefuse},
		pullCmd.Token + "/" + pulled.DispatchNonce.String:    {"PULL_CLAIM", control.OutcomeWouldRefuse},
		pullCmd.Token + "/" + reclaimed.DispatchNonce.String: {"PULL_RECLAIM", control.OutcomeWouldDefer},
	}
	for _, row := range rows {
		boundary, found := want[row.EffectID]
		require.True(t, found, row.EffectID)
		require.Equal(t, boundary.route, row.BaselineReason)
		require.Equal(t, boundary.result, row.Decision.Result, row.BaselineReason)
		if boundary.result == control.OutcomeWouldRefuse {
			require.Equal(t, "new-hold", row.Decision.ClaimToken)
		} else {
			require.Equal(t, control.ReasonVerdictExpired, row.Decision.Reason)
		}
		require.Equal(t, control.ActionContinue, row.Action)
		delete(want, row.EffectID)
	}
	require.Empty(t, want)
	require.Len(t, reader.asked(), 1, "dispatch does not refresh the floor")
}

type dispatchTestReader struct {
	ControlEvidenceReader
	floor control.ClaimFloor
}

func (r dispatchTestReader) ReadControlFloor(context.Context) (control.ClaimFloor, error) {
	return r.floor, nil
}

func TestControlFloorRejectsDelayedFactsAndSyncs(t *testing.T) {
	api := newBatchTestApi(t)
	ctx := core.WithTenant(context.Background(), "A")
	db := api.RDB.DB(core.WithSystemContext(ctx))
	require.NoError(t, db.AutoMigrate(&commandControlFloor{}))
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
	now := time.Now().UTC().Truncate(time.Microsecond)
	initial := control.ClaimFloor{Tenant: "A", Presence: control.FloorAbsent, ObservedAt: now}
	require.NoError(t, api.ingestControlFloor(ctx, initial, true))
	newer := control.ClaimFloor{Tenant: "A", Presence: control.FloorPresent, Generation: 8, CoverageEpoch: 2,
		ObservedAt: now.Add(time.Second)}
	require.NoError(t, api.ObserveControlFloor(ctx, newer))
	delayed := newer
	delayed.Generation, delayed.CoverageEpoch, delayed.ObservedAt = 7, 1, now.Add(2*time.Second)
	require.NoError(t, api.ObserveControlFloor(ctx, delayed))
	require.NoError(t, api.ingestControlFloor(ctx, delayed, true))
	var stored commandControlFloor
	require.NoError(t, api.RDB.DB(ctx).Take(&stored).Error)
	require.Equal(t, newer.Generation, stored.Generation)
	require.Equal(t, newer.CoverageEpoch, stored.CoverageEpoch)
	require.True(t, newer.ObservedAt.Equal(stored.ObservedAt))
	require.NotNil(t, stored.SyncedAt)
	require.True(t, now.Equal(*stored.SyncedAt), "only an accepted correction advances freshness")
}

func TestDispatchFloorRequiresFreshCorrectionForThisPlacementAndLease(t *testing.T) {
	now := time.Now()
	leaseEnd := now.Add(500 * time.Millisecond)
	observed := now.Add(-time.Millisecond)
	gen := int64(4)
	cmd := Command{}
	cmd.ID, cmd.Token, cmd.DeviceToken, cmd.Name, cmd.CreatedAt = 12, "queued", "pump", "reboot", observed
	placement := rdb.EvidencePlacement{Known: true, Group: 1, Generation: 5}
	epoch := dispatchEpoch("A", placement, rdb.TenantIncarnation{Known: true})
	key := dispatchFloorKey{tenant: epoch, id: cmd.ID}
	floor := commandControlFloor{Presence: control.FloorPresent, Generation: gen, CoverageEpoch: 2, ObservedAt: observed}
	verdict := commandControlVerdict{Token: cmd.Token, Device: cmd.DeviceToken, Point: cmd.Name, Kind: control.KindDirect,
		Class:     dispatchControlEffect(cmd).Class,
		CreatedAt: cmd.CreatedAt, Status: CommandQueued.String(), Generation: gen, CoverageEpoch: 2,
		ReadAt: observed, RefreshAfter: leaseEnd, Decision: control.Decision{Generation: &gen, Result: control.OutcomeWouldRefuse,
			Reason: control.ReasonControlHold, ClaimToken: "hold", ObservedAt: &observed, ValidUntil: &leaseEnd}}
	var state dispatchFloor
	state.publishHead(epoch, floor)
	state.publishVerdict(key, verdict)
	check := func(key dispatchFloorKey, at time.Time) control.Decision {
		decision, _ := state.observe(key, &cmd, CommandQueued.String(), sql.NullString{},
			dispatchCapture{at: at, revision: state.revision.Load()}, at)
		return decision
	}
	require.Equal(t, control.ReasonFloorUninitialized, check(key, now).Reason, "a fact alone gives no corrective proof")
	floor.SyncedAt = &observed
	state.publishHead(epoch, floor)
	require.Equal(t, control.OutcomeWouldRefuse, check(key, now).Result)
	require.Equal(t, control.ReasonVerdictExpired, check(key, leaseEnd).Reason)
	require.Equal(t, control.ReasonFloorStale, check(key, now.Add(dispatchFloorFreshness)).Reason)
	moved := key
	moved.tenant.placement.Generation++
	require.Equal(t, control.ReasonFloorUninitialized, check(moved, now).Reason)
	reused := key
	reused.tenant.epoch = now.UnixMicro()
	require.Equal(t, control.ReasonFloorUninitialized, check(reused, now).Reason)
}

type instantDispatchFloorReader struct{ ControlEvidenceReader }

func (instantDispatchFloorReader) ReadControlFloor(ctx context.Context) (control.ClaimFloor, error) {
	tenant, _ := core.TenantFromContext(ctx)
	return control.ClaimFloor{Tenant: tenant, Presence: control.FloorPresent, Generation: 1, ObservedAt: time.Now()}, nil
}

func TestDispatchFloorStaysFreshAcrossHealthy129TenantScan(t *testing.T) {
	api := newBatchTestApi(t)
	pool, err := api.RDB.Database.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	ctx := context.Background()
	require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).AutoMigrate(&commandControlFloor{}))
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
	api.ControlEvidence = instantDispatchFloorReader{}
	tenants := make([]string, 129)
	for i := range tenants {
		tenants[i] = fmt.Sprintf("floor-%03d", i)
	}
	api.ControlFloorTenants = func(context.Context) ([]string, error) { return tenants, nil }
	var cursor controlFloorScan
	for page := range 3 {
		populated, complete, ok := api.syncControlFloors(ctx, 0, &cursor)
		require.True(t, populated && ok)
		require.Equal(t, page == 2, complete)
	}
	tctx := core.WithTenant(ctx, tenants[0])
	placement := api.RDB.EvidencePlacementOf(tctx)
	db := api.ControlJournal.EvidenceDB(tctx, placement)
	var floor commandControlFloor
	require.NoError(t, db.Where("tenant_id = ?", tenants[0]).Take(&floor).Error)
	require.NotNil(t, floor.SyncedAt)
	incarnation, err := controljournal.EvidenceIncarnation(db, tenants[0], time.Now())
	require.NoError(t, err)
	key := dispatchFloorKey{tenant: dispatchEpoch(tenants[0], placement, incarnation), id: 1}
	cmd := Command{DeviceToken: "pump", Name: "reboot"}
	cmd.ID, cmd.Token, cmd.CreatedAt = 1, "queued", *floor.SyncedAt
	validUntil := cmd.CreatedAt.Add(time.Minute)
	api.dispatchFloor.publishVerdict(key, commandControlVerdict{
		Token: cmd.Token, CreatedAt: cmd.CreatedAt, Device: cmd.DeviceToken, Point: cmd.Name,
		Class: dispatchControlEffect(cmd).Class, Kind: control.KindDirect, Status: CommandQueued.String(), Generation: floor.Generation,
		CoverageEpoch: floor.CoverageEpoch, SourceEpoch: floor.SourceEpoch, ReadAt: cmd.CreatedAt, RefreshAfter: validUntil,
		Decision: control.Decision{Result: control.OutcomeWouldRefuse, Reason: control.ReasonControlHold, ValidUntil: &validUntil},
	})
	// Use the tick schedule as the clock. The first tenant is next at tick three.
	at := floor.SyncedAt.Add(3*dispatchFloorInterval - time.Millisecond)
	decision, _ := api.dispatchFloor.observe(key, &cmd, CommandQueued.String(), sql.NullString{},
		dispatchCapture{at: at, revision: api.dispatchFloor.version()}, at)
	require.Equal(t, control.ReasonControlHold, decision.Reason)
	at = at.Add(2 * dispatchFloorInterval)
	decision, _ = api.dispatchFloor.observe(key, &cmd, CommandQueued.String(), sql.NullString{},
		dispatchCapture{at: at, revision: api.dispatchFloor.version()}, at)
	require.Equal(t, control.ReasonFloorStale, decision.Reason)
}

func TestPullWithNoFloorDeliversAndJournalsBothWinningAttempts(t *testing.T) {
	api, ctx := pullApi(t)
	pool, err := api.RDB.Database.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	db := api.RDB.DB(core.WithSystemContext(ctx))
	require.NoError(t, db.AutoMigrate(&controljournal.Policy{}, &controljournal.Row{}))
	enqueuePull(t, api, ctx, "pulled", nil, nil)
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
	first, err := api.PullCommands(ctx, "d", 1)
	require.NoError(t, err)
	require.Len(t, first, 1)
	ageSent(t, api, ctx, "pulled", time.Hour)
	second, err := api.PullCommands(ctx, "d", 1)
	require.NoError(t, err)
	require.Len(t, second, 1)
	require.EqualValues(t, 1, first[0].Attempt)
	require.EqualValues(t, 2, second[0].Attempt)
	require.NotEqual(t, first[0].Command.DispatchNonce, second[0].Command.DispatchNonce)
	require.NoError(t, api.ControlJournal.Close(context.Background()))
	for _, pull := range []*PulledCommand{first[0], second[0]} {
		var receipt controljournal.Row
		require.NoError(t, api.RDB.DB(ctx).Where("stage = ? AND effect_id = ?", controljournal.StageCommandDispatch,
			"pulled/"+pull.Command.DispatchNonce.String).Take(&receipt).Error)
		require.Equal(t, control.OutcomeWouldDefer, receipt.Decision.Result)
		require.Equal(t, control.ReasonFloorUninitialized, receipt.Decision.Reason)
		require.Equal(t, control.ActionContinue, receipt.Action)
	}
}

func TestLateDispatchVerdictLeavesTheClaimReceiptAndRecordsTheConfirmation(t *testing.T) {
	api := newBatchTestApi(t)
	pool, err := api.RDB.Database.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	ctx := as(core.WithTenant(context.Background(), "A"), personClaims())
	db := api.RDB.DB(core.WithSystemContext(ctx))
	require.NoError(t, db.AutoMigrate(&controljournal.Policy{}, &controljournal.Row{}, &commandControlFloor{}, &commandControlVerdict{}))
	cmd, err := api.CreateCommand(ctx, &CommandCreateRequest{Token: "late-verdict", DeviceToken: "pump-0001", Name: "reboot"})
	require.NoError(t, err)
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
	first, won, err := api.MarkSent(ctx, cmd.ID)
	require.NoError(t, err)
	require.True(t, won)
	require.Eventually(t, func() bool {
		var count int64
		err := api.RDB.DB(ctx).Model(&controljournal.Row{}).Where("stage = ? AND effect_id = ?",
			controljournal.StageCommandDispatch, cmd.Token+"/"+first).Count(&count).Error
		return err == nil && count == 1
	}, time.Second, 10*time.Millisecond)

	generation := int64(1)
	read := readerFunc(func(_ context.Context, devices []string) (ControlEvidenceAnswer, error) {
		now, end := time.Now(), time.Now().Add(time.Minute)
		return ControlEvidenceAnswer{Decisions: map[string]control.Decision{devices[0]: {
			Result: control.OutcomeWouldRefuse, Reason: control.ReasonControlHold, ClaimToken: "later-hold",
			Generation: &generation, ObservedAt: &now, ValidUntil: &end, CoverageEpoch: "held",
		}}}, nil
	})
	api.ControlEvidence = dispatchTestReader{ControlEvidenceReader: read, floor: control.ClaimFloor{
		Tenant: "A", Presence: control.FloorPresent, Generation: generation, ObservedAt: time.Now(),
	}}
	var after controlFloorScan
	_, _, ok := api.syncControlFloors(context.Background(), 0, &after)
	require.True(t, ok)
	var cursor dispatchScan
	api.syncDispatchEvidence(context.Background(), 0, &cursor)
	second, won, err := api.ConfirmDispatch(ctx, cmd.Token, first)
	require.NoError(t, err)
	require.True(t, won)
	require.NotEqual(t, first, second)
	require.NoError(t, api.ControlJournal.Close(context.Background()))
	receipt := func(nonce string) controljournal.Row {
		var row controljournal.Row
		require.NoError(t, api.RDB.DB(ctx).Where("stage = ? AND effect_id = ?", controljournal.StageCommandDispatch,
			cmd.Token+"/"+nonce).Take(&row).Error)
		return row
	}
	require.Equal(t, control.ReasonFloorUninitialized, receipt(first).Decision.Reason)
	require.Equal(t, control.ReasonControlHold, receipt(second).Decision.Reason)
	require.Equal(t, control.ActionContinue, receipt(second).Action)
}

func TestDispatchReportsLegacyEvidenceGap(t *testing.T) {
	api := newBatchTestApi(t)
	pool, err := api.RDB.Database.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	ctx := as(core.WithTenant(context.Background(), "A"), personClaims())
	db := api.RDB.DB(core.WithSystemContext(context.Background()))
	require.NoError(t, db.AutoMigrate(&controljournal.Policy{}, &controljournal.Row{}))
	cmd, err := api.CreateCommand(ctx, &CommandCreateRequest{Token: "legacy", DeviceToken: "pump-0001", Name: "reboot"})
	require.NoError(t, err)
	require.NoError(t, api.RDB.DB(ctx).Model(&Command{}).Where("id = ?", cmd.ID).UpdateColumn("control_kind", nil).Error)
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
	nonce, won, err := api.MarkSent(ctx, cmd.ID)
	require.NoError(t, err)
	require.True(t, won)
	closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, api.ControlJournal.Close(closeCtx))

	var row controljournal.Row
	require.NoError(t, api.RDB.DB(ctx).Where("stage = ? AND attempt = 0", controljournal.StageCommandDispatch).Take(&row).Error)
	require.Equal(t, control.OutcomeWouldDefer, row.Decision.Result)
	require.Equal(t, control.ReasonFloorUninitialized, row.Decision.Reason)
	require.Equal(t, cmd.Token+"/"+nonce, row.EffectID)
	require.Equal(t, "unknown", row.Writer)
}

func TestDispatchDoesNotUseNeverHeldEnqueueStamp(t *testing.T) {
	api, reader, _ := neverHeldFixture(t)
	pool, err := api.RDB.Database.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	ctx := as(core.WithTenant(context.Background(), "A"), personClaims())
	db := api.RDB.DB(core.WithSystemContext(context.Background()))
	require.NoError(t, db.AutoMigrate(&controljournal.Policy{}, &controljournal.Row{}))
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
	enqueueOne(t, api, "A")
	cmd := enqueueOne(t, api, "A")
	requireEvidence(t, cmd, "ADMITTED", 0)
	require.Len(t, reader.asked(), 1, "the second enqueue used cached absence")
	reader.script(answerAll(control.CodeControlHold, 1))
	nonce, won, err := api.MarkSent(ctx, cmd.ID)
	require.NoError(t, err)
	require.True(t, won)
	require.NotEmpty(t, nonce)
	require.Equal(t, CommandSent.String(), loadOrFail(t, api, ctx, cmd.ID).Status)
	require.NoError(t, api.ControlJournal.Close(context.Background()))
	require.Len(t, reader.asked(), 1, "dispatch spends no DM call")
	var enqueue controljournal.Row
	require.NoError(t, api.RDB.DB(ctx).Where("stage = ? AND effect_id = ?", controljournal.StageCommandEnqueue, cmd.Token).Take(&enqueue).Error)
	require.Equal(t, control.GenerationEnqueueCache, enqueue.Decision.GenerationFrom)
	var row controljournal.Row
	require.NoError(t, api.RDB.DB(ctx).Where("stage = ?", controljournal.StageCommandDispatch).Take(&row).Error)
	require.Equal(t, control.OutcomeWouldDefer, row.Decision.Result)
	require.Equal(t, control.ReasonFloorUninitialized, row.Decision.Reason)
	require.Nil(t, row.Decision.Generation)
	require.Equal(t, control.ActionContinue, row.Action)
}

// TestACampaignCycleAsksAsScheduleWrittenByThisService: BULK, SCHEDULE, and the writer is this
// service, never the token the scheduler pass happens to run under.
func TestACampaignCycleAsksAsScheduleWrittenByThisService(t *testing.T) {
	api := newCampaignTestApi(t)
	api.ServiceWriter = "service:command-delivery"
	metrics := observableEvidenceMetrics()
	api.ControlEvidenceMetrics = metrics
	f := watchEvidence(t, api, control.CodeControlHold)
	person := as(tenantCtx(), &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "acme", Username: "alice"})
	api.GroupTargetResolver = &pagingResolver{members: []string{"a", "b"}}
	_, err := api.CreateCampaign(person, cronRequest("nightly", "0 20 * * *"))
	require.NoError(t, err)
	for _, step := range []struct{ at, pass string }{{"2026-06-21T22:00:00Z", "plan"}, {"2026-06-22T00:00:30Z", "fire"}} {
		now := at(step.at)
		api.campaignNow = func() time.Time { return now }
		require.NoError(t, api.TickCampaigns(as(context.Background(), personClaims()), now, step.pass))
	}
	calls := f.asked()
	require.Len(t, calls, 1)
	require.ElementsMatch(t, []string{"a", "b"}, calls[0].devices)
	require.Equal(t, "acme", calls[0].tenant)
	require.Equal(t, ControlEffect{Class: control.ClassSchedule, Kind: control.KindBulk, Writer: "service:command-delivery"}, calls[0].effect)
	f.requireAskedOutsideATransaction(t)

	var commands []Command
	require.NoError(t, api.RDB.DB(tenantCtx()).Find(&commands).Error)
	require.Len(t, commands, 2)
	for i := range commands {
		requireClass(t, control.ClassSchedule, commands[i].OriginClass, "campaign command")
		requireEvidence(t, &commands[i], control.CodeControlHold, 7)
		require.Equal(t, CommandQueued.String(), commands[i].Status)
	}
	require.Equal(t, float64(2), counterValue(t, metrics.devices, evidencePathCampaign, evidenceRecorded))
}

func TestCampaignFiringReceiptsCoverEveryEligibleDeviceAndStep(t *testing.T) {
	run := func(t *testing.T, observe bool) []string {
		api := newCampaignTestApi(t)
		ctx := tenantCtx()
		api.GroupTargetResolver = &pagingResolver{members: []string{"a", "b"}}
		api.ServiceWriter = "service:scheduler"
		if observe {
			require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).AutoMigrate(&controljournal.Policy{}, &controljournal.Row{}))
			api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
			t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
			watchEvidence(t, api, "").answer = func(call evidenceCall) (ControlEvidenceAnswer, error) {
				answers := make(map[string]ControlEvidence, len(call.devices))
				for _, device := range call.devices {
					verdict := string(control.OutcomeAdmitted)
					if device == "a" {
						verdict = control.CodeControlHold
					}
					answers[device] = ControlEvidence{WouldRefuse: verdict, Generation: 7}
				}
				return ControlEvidenceAnswer{Evidence: answers}, nil
			}
		}
		req := cronRequest("nightly", "0 20 * * *")
		req.Steps = append(req.Steps, req.Steps[0])
		_, err := api.CreateCampaign(ctx, req)
		require.NoError(t, err)
		tick(t, api, at("2026-06-21T22:00:00Z"), "plan")
		fire := at("2026-06-22T00:00:30Z")
		tick(t, api, fire, "fire")
		db := api.RDB.DB(ctx)
		var elements []CampaignElement
		require.NoError(t, db.Where("due_at <= ?", fire).Order("device_token, step").Find(&elements).Error)
		require.Len(t, elements, 4)
		if observe {
			require.NoError(t, api.ControlJournal.Close(context.Background()))
			var rows []controljournal.Row
			require.NoError(t, db.Where("stage = ?", controljournal.StageCampaignFiring).Find(&rows).Error)
			require.Len(t, rows, len(elements), "every winning element must have its own firing receipt")
			byElement := make(map[string]controljournal.Row, len(rows))
			for _, row := range rows {
				byElement[row.EffectID] = row
			}
			for _, element := range elements {
				row := byElement[fmt.Sprint(element.ID)]
				require.Equal(t, element.ClaimedAt.Time.UnixNano(), row.Attempt)
				require.Equal(t, element.DeviceToken, row.Device)
				require.Equal(t, control.ClassSchedule, row.Class)
				require.Equal(t, control.KindBulk, row.Kind)
				require.Equal(t, api.ServiceWriter, row.Writer)
				require.Equal(t, control.ActionContinue, row.Action)
				want := control.OutcomeAdmitted
				if element.DeviceToken == "a" {
					want = control.OutcomeWouldRefuse
				}
				require.Equal(t, want, row.Decision.Result)
				var cmd Command
				require.NoError(t, db.Where("token = ?", row.RelatedEffectID).Take(&cmd).Error)
				require.Equal(t, element.BatchToken.String, cmd.BatchToken.String)
				require.Equal(t, cmd.Name, row.Point)
			}
		}
		var outcomes []string
		for _, element := range elements {
			require.Equal(t, string(ElementDispatched), element.Status)
			outcomes = append(outcomes, element.Status+":"+element.Reason.String)
		}
		return outcomes
	}
	require.Equal(t, run(t, false), run(t, true))
}

func TestCampaignFiringReceiptRequiresWinningSettlement(t *testing.T) {
	api := newCampaignTestApi(t)
	ctx := tenantCtx()
	db := api.RDB.DB(ctx)
	require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).AutoMigrate(&controljournal.Policy{}, &controljournal.Row{}))
	now := time.Now()
	member := CampaignElement{CampaignId: 1, CycleId: 1, DeviceToken: "a", Status: string(ElementClaimed),
		ClaimedAt: sql.NullTime{Time: now, Valid: true}, DueAt: now, OriginClass: originClassOf(control.ClassSchedule)}
	require.NoError(t, db.Create(&member).Error)
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })

	batch := &CommandBatch{Name: "reboot"}
	batch.Token = "no-command"
	receipt := api.controlEnqueueReceipt(ctx, ControlEffect{Class: control.ClassSchedule, Kind: control.KindBulk})
	loser := []BatchDeviceRefusal{{DeviceToken: "a", Code: "LOSER"}}
	require.NoError(t, db.Model(&CampaignElement{}).Where("id = ?", member.ID).
		Updates(map[string]any{"status": string(ElementRefused), "reason": "WINNER"}).Error)
	require.NoError(t, api.settleFromBatch(ctx, batch, []CampaignElement{member}, loser, now, receipt))
	require.NoError(t, api.ControlJournal.Close(context.Background()))

	var settled CampaignElement
	require.NoError(t, db.First(&settled, member.ID).Error)
	require.Equal(t, string(ElementRefused), settled.Status)
	var rows []controljournal.Row
	require.NoError(t, db.Where("stage = ?", controljournal.StageCampaignFiring).Find(&rows).Error)
	require.Equal(t, "WINNER", settled.Reason.String)
	require.Empty(t, rows)
}

func TestRecoveredCampaignFiringUsesCommittedBatchAndRecordsRefusal(t *testing.T) {
	api, _, due, token := failedMembershipCampaign(t)
	api.ServiceWriter = "service:scheduler"
	ctx := tenantCtx()
	db := api.RDB.DB(ctx)
	watchEvidence(t, api, control.CodeControlHold)
	req := batchRequest(token, []string{"a"})
	req.Name = "lights-on"
	_, err := api.CreateCommandBatch(ctx, req)
	require.NoError(t, err)
	require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).AutoMigrate(&controljournal.Policy{}, &controljournal.Row{}))
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })

	member := elementOf(t, api, "nightly", "a")
	require.NoError(t, api.settleTokenedClaims(ctx, member.CampaignId, token, SkipMissed, nil, due))
	require.NoError(t, api.ControlJournal.Close(context.Background()))
	var rows []controljournal.Row
	require.NoError(t, db.Where("stage = ?", controljournal.StageCampaignFiring).Order("device").Find(&rows).Error)
	require.Len(t, rows, 2)
	require.Equal(t, "a", rows[0].Device)
	require.Equal(t, string(ElementDispatched), rows[0].Baseline)
	require.Equal(t, control.OutcomeWouldRefuse, rows[0].Decision.Result)
	require.Equal(t, control.GenerationEnqueueStamp, rows[0].Decision.GenerationFrom)
	require.NotEmpty(t, rows[0].RelatedEffectID)
	require.Equal(t, member.ClaimedAt.Time.UnixNano(), rows[0].Attempt)
	require.Equal(t, "b", rows[1].Device)
	require.Equal(t, string(ElementRefused), rows[1].Baseline)
	require.Equal(t, "NOT_ADMITTED", rows[1].BaselineReason)
	require.Equal(t, control.OutcomeNoEvidence, rows[1].Decision.Result)
	require.Equal(t, "unknown", rows[0].Writer, "the dispatched command has a legacy NULL writer")
	require.Equal(t, "unknown", rows[1].Writer)
}

func TestCampaignRecoverySettlesWhenEvidenceProjectionFails(t *testing.T) {
	api, _, due, token := failedMembershipCampaign(t)
	ctx := tenantCtx()
	db := api.RDB.DB(ctx)
	req := batchRequest(token, []string{"a"})
	req.Name = "lights-on"
	_, err := api.CreateCommandBatch(ctx, req)
	require.NoError(t, err)
	require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).AutoMigrate(&controljournal.Policy{}, &controljournal.Row{}))
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
	projections := 0
	require.NoError(t, api.RDB.Database.Callback().Query().Before("gorm:query").Register("test:evidence-projection", func(tx *gorm.DB) {
		for _, column := range tx.Statement.Selects {
			if column == "control_would_refuse" {
				projections++
				_ = tx.AddError(errors.New("planted evidence projection error"))
			}
		}
	}))
	member := elementOf(t, api, "nightly", "a")
	require.NoError(t, api.settleTokenedClaims(ctx, member.CampaignId, token, SkipMissed, nil, due))
	require.NoError(t, api.ControlJournal.Close(context.Background()))
	require.Equal(t, 1, projections)
	require.Equal(t, string(ElementDispatched), elementOf(t, api, "nightly", "a").Status)
	require.Equal(t, string(ElementRefused), elementOf(t, api, "nightly", "b").Status)
	var rows []controljournal.Row
	require.NoError(t, db.Where("stage = ?", controljournal.StageCampaignFiring).Find(&rows).Error)
	require.Len(t, rows, 2)
	for _, row := range rows {
		require.Equal(t, control.OutcomeNoEvidence, row.Decision.Result)
	}
}

func TestCampaignRecoveryReplaysTheCommittedDecisionAndWriter(t *testing.T) {
	for _, nullWriter := range []bool{false, true} {
		t.Run(fmt.Sprintf("null_writer=%t", nullWriter), func(t *testing.T) {
			a := newCampaignTestApi(t)
			a.GroupTargetResolver = &pagingResolver{members: []string{"a", "b"}}
			a.ServiceWriter = "service:original"
			b := &Api{RDB: a.RDB, ServiceWriter: "service:recoverer"}
			ctx := tenantCtx()
			db := a.RDB.DB(ctx)
			require.NoError(t, a.RDB.DB(core.WithSystemContext(ctx)).AutoMigrate(&controljournal.Policy{}, &controljournal.Row{}))
			for _, api := range []*Api{a, b} {
				api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
				t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
			}
			observed := time.Now().UTC().Truncate(time.Microsecond)
			generation := int64(7)
			hold := control.Decision{Result: control.OutcomeWouldRefuse, Reason: control.ReasonControlHold,
				ClaimToken: "original-hold", ObservedAt: &observed, Generation: &generation, GenerationFrom: control.GenerationSnapshot}
			timedOut := control.UnknownDecision(control.ReasonTimeout)
			watchEvidence(t, a, "").answer = func(evidenceCall) (ControlEvidenceAnswer, error) {
				return ControlEvidenceAnswer{
					Decisions: map[string]control.Decision{"a": hold, "b": timedOut},
					Evidence:  map[string]ControlEvidence{"a": {WouldRefuse: control.CodeControlHold, Generation: generation}},
				}, nil
			}
			recoverReader := watchEvidence(t, b, string(control.OutcomeAdmitted))
			var submitted atomic.Int32
			for _, api := range []*Api{a, b} {
				api.controlBoundaryAdapter = func(_ control.Mode, decision control.Decision) control.Action {
					submitted.Add(1)
					return control.ActionContinue
				}
			}
			_, err := a.CreateCampaign(ctx, cronRequest("nightly", "0 20 * * *"))
			require.NoError(t, err)
			tick(t, a, at("2026-06-21T22:00:00Z"), "plan")
			due := at("2026-06-22T00:00:30Z")
			var commandToken string
			wantWriter := a.ServiceWriter
			a.campaignBatchCommittedHook = func(batch *CommandBatch) {
				member := elementOf(t, a, "nightly", "a")
				require.Equal(t, string(ElementClaimed), member.Status)
				var writer any = "service:persisted-command"
				if nullWriter {
					writer = nil
				} else {
					wantWriter = "service:persisted-command"
				}
				q := db.Model(&Command{}).Where("batch_token = ? AND device_token = ?", batch.Token, "a")
				require.NoError(t, q.UpdateColumn("control_writer", writer).Error)
				require.NoError(t, q.Pluck("token", &commandToken).Error)
				require.NoError(t, b.settleTokenedClaims(ctx, member.CampaignId, batch.Token, SkipMissed, nil, due))
			}
			tick(t, a, due, "fire")
			for _, api := range []*Api{a, b} {
				require.NoError(t, api.ControlJournal.Close(context.Background()))
			}
			require.Empty(t, recoverReader.asked())
			require.EqualValues(t, 4, submitted.Load(), "two enqueue and two firing receipts before deduplication")
			var rows []controljournal.Row
			require.NoError(t, db.Where("stage = ?", controljournal.StageCampaignFiring).Order("device").Find(&rows).Error)
			require.Len(t, rows, 2)
			require.Equal(t, "a", rows[0].Device)
			require.Equal(t, commandToken, rows[0].RelatedEffectID)
			require.Equal(t, string(ElementDispatched), rows[0].Baseline)
			require.Equal(t, hold, rows[0].Decision)
			require.Equal(t, wantWriter, rows[0].Writer)
			require.Equal(t, timedOut, rows[1].Decision)
			require.Equal(t, a.ServiceWriter, rows[1].Writer)
		})
	}
}

func TestEvidenceReaderPanicDoesNotAbortEnqueueOrFiring(t *testing.T) {
	for _, campaign := range []bool{false, true} {
		t.Run(fmt.Sprintf("campaign=%t", campaign), func(t *testing.T) {
			api := newCampaignTestApi(t)
			api.GroupTargetResolver = &pagingResolver{members: []string{"a", "b"}}
			ctx := tenantCtx()
			require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).AutoMigrate(&controljournal.Policy{}, &controljournal.Row{}))
			registry := prometheus.NewRegistry()
			ms := &core.Microservice{FunctionalArea: "command-delivery"}
			ms.UseMetricsRegistry(registry)
			api.ControlJournal = controljournal.New(ms, api.RDB, controljournal.StageCommandEnqueue, nil)
			t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
			api.ControlEvidence = readerFunc(func(context.Context, []string) (ControlEvidenceAnswer, error) {
				panic("planted reader panic")
			})
			stage := controljournal.StageCommandEnqueue
			want := 1
			if campaign {
				_, err := api.CreateCampaign(ctx, cronRequest("nightly", "0 20 * * *"))
				require.NoError(t, err)
				tick(t, api, at("2026-06-21T22:00:00Z"), "plan")
				tick(t, api, at("2026-06-22T00:00:30Z"), "fire")
				stage, want = controljournal.StageCampaignFiring, 2
			} else {
				_, err := api.CreateCommandBatch(ctx, batchRequest("panic", []string{"a"}))
				require.NoError(t, err)
			}
			require.NoError(t, api.ControlJournal.Close(context.Background()))
			var rows []controljournal.Row
			require.NoError(t, api.RDB.DB(ctx).Where("stage = ?", stage).Find(&rows).Error)
			require.Len(t, rows, want)
			for _, row := range rows {
				require.Equal(t, control.UnknownDecision("READER_PANIC"), row.Decision)
			}
			families, err := registry.Gather()
			require.NoError(t, err)
			var counted float64
			for _, family := range families {
				if !strings.HasSuffix(family.GetName(), "control_admission_decisions_total") {
					continue
				}
				for _, metric := range family.GetMetric() {
					labels := map[string]string{}
					for _, label := range metric.GetLabel() {
						labels[label.GetName()] = label.GetValue()
					}
					if labels["stage"] == string(stage) && labels["reason"] == "READER_PANIC" {
						counted += metric.GetCounter().GetValue()
					}
				}
			}
			require.Equal(t, float64(want), counted)
		})
	}
}

func TestSyncReportsLegacyEvidenceGapWithoutDispatch(t *testing.T) {
	api := newBatchTestApi(t)
	pool, err := api.RDB.Database.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	ctx := as(core.WithTenant(context.Background(), "A"), personClaims())
	cmd, err := api.CreateCommand(ctx, &CommandCreateRequest{Token: "old", DeviceToken: "pump-0001", Name: "reboot"})
	require.NoError(t, err)
	require.NoError(t, api.RDB.DB(ctx).Model(&Command{}).Where("id = ?", cmd.ID).
		UpdateColumns(map[string]any{"control_kind": nil, "status": CommandCancelled.String()}).Error)
	require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).AutoMigrate(&controljournal.Policy{}, &controljournal.Row{},
		&commandControlFloor{}, &commandControlVerdict{}))
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	var cursor dispatchScan
	api.syncDispatchEvidence(context.Background(), 0, &cursor)
	require.NoError(t, api.ControlJournal.Close(context.Background()))
	var row controljournal.Row
	require.NoError(t, api.RDB.DB(ctx).Where("stage = ? AND effect_id = ?", controljournal.StageCommandEnqueue, cmd.Token).Take(&row).Error)
	require.Equal(t, control.OutcomeNoEvidence, row.Decision.Result)
	require.Equal(t, CommandCancelled.String(), loadOrFail(t, api, ctx, cmd.ID).Status)
}

func TestDispatchPageLoadsDetailsUnderEachOwningTenant(t *testing.T) {
	api := newBatchTestApi(t)
	ctx := context.Background()
	require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).AutoMigrate(&controljournal.Policy{}, &controljournal.Row{}))
	for _, tenant := range []string{"A", "B"} {
		tctx := as(core.WithTenant(ctx, tenant), personClaims())
		_, err := api.CreateCommand(tctx, &CommandCreateRequest{Token: "cmd-" + tenant, DeviceToken: "dev-" + tenant, Name: "reboot"})
		require.NoError(t, err)
	}

	var loaded []string
	callbacks := api.RDB.Database.Callback().Query()
	const hook = "test:dispatch_detail_tenant"
	require.NoError(t, callbacks.After("gorm:query").Register(hook, func(tx *gorm.DB) {
		if tx.Statement.Table != "commands" || !slices.Contains(tx.Statement.Selects, "dispatch_nonce") {
			return
		}
		tenant, ok := core.TenantFromContext(tx.Statement.Context)
		assertions := require.New(t)
		assertions.True(ok, "a command detail read must name its tenant")
		assertions.False(core.IsSystemContext(tx.Statement.Context))
		assertions.Contains(tx.Statement.SQL.String(), "tenant_id = ?", "bind the owning tenant explicitly")
		commands := *tx.Statement.Dest.(*[]Command)
		assertions.Len(commands, 1, "one tenant's read must never load the other tenant's details")
		assertions.Equal(tenant, commands[0].TenantId)
		assertions.Equal("dev-"+tenant, commands[0].DeviceToken)
		loaded = append(loaded, tenant)
	}))
	defer func() { require.NoError(t, callbacks.Remove(hook)) }()
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	defer func() { require.NoError(t, api.ControlJournal.Close(ctx)) }()
	var cursor dispatchScan
	api.syncDispatchEvidence(ctx, 0, &cursor)
	require.ElementsMatch(t, []string{"A", "B"}, loaded)
}

func TestDispatchExpiryDeletesOnlyTheSelectedTenantsVerdicts(t *testing.T) {
	api := newBatchTestApi(t)
	ctx := context.Background()
	require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).AutoMigrate(&controljournal.Policy{}, &controljournal.Row{},
		&commandControlVerdict{}))
	a, b := core.WithTenant(ctx, "A"), core.WithTenant(ctx, "B")
	// SQLite compares timestamps as text. Use the same UTC clock for the fixtures and the cutoff.
	now := time.Date(2026, time.January, 1, 12, 0, 0, 0, time.UTC)
	api.dispatchNow = func() time.Time { return now }
	// The order of deletes is under test, not the 50ms cleanup budget, which a loaded
	// machine can spend on the first tenant.
	api.dispatchCleanup = time.Minute
	var page []commandControlVerdict
	for id := 1; id <= dispatchFloorPage; id++ {
		page = append(page, commandControlVerdict{TenantId: "A", CommandId: uint(id), Token: strconv.Itoa(id),
			RefreshAfter: now.Add(-3 * time.Minute), Decision: control.UnknownDecision(control.ReasonVerdictExpired)})
	}
	require.NoError(t, api.RDB.DB(a).Create(&page).Error)
	// The next oldest row belongs to B and shares A's remaining locator values.
	require.NoError(t, api.RDB.DB(b).Create(&commandControlVerdict{
		TenantId: "B", CommandId: page[0].CommandId, Token: page[0].Token,
		RefreshAfter: now.Add(-2 * time.Minute), Decision: control.UnknownDecision(control.ReasonVerdictExpired),
	}).Error)
	var deleteTenants []string
	callbacks := api.RDB.Database.Callback().Delete()
	const hook = "test:dispatch_expiry_tenant"
	require.NoError(t, callbacks.After("gorm:delete").Register(hook, func(tx *gorm.DB) {
		if tx.Statement.Table != "command_control_verdicts" {
			return
		}
		tenant, ok := core.TenantFromContext(tx.Statement.Context)
		assertions := require.New(t)
		assertions.True(ok, "verdict expiry must carry the owning tenant")
		assertions.False(core.IsSystemContext(tx.Statement.Context))
		assertions.Contains(tx.Statement.SQL.String(), "tenant_id = ?", "bind the owning tenant explicitly")
		deleteTenants = append(deleteTenants, tenant)
		if tenant == "A" {
			assertions.EqualValues(dispatchFloorPage, tx.RowsAffected)
		} else {
			assertions.EqualValues(1, tx.RowsAffected, "A's expiry must leave B's stale row for the next page")
		}
	}))
	defer func() { require.NoError(t, callbacks.Remove(hook)) }()
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	defer func() { require.NoError(t, api.ControlJournal.Close(ctx)) }()
	var cursor dispatchScan
	api.syncDispatchEvidence(ctx, 0, &cursor)
	require.Equal(t, []string{"A", "B"}, deleteTenants)
	var count int64
	require.NoError(t, api.RDB.DB(a).Model(&commandControlVerdict{}).Count(&count).Error)
	require.Zero(t, count)
	require.NoError(t, api.RDB.DB(b).Model(&commandControlVerdict{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestLegacyEnqueueScanKeepsItsReadBeforeErasure(t *testing.T) {
	api := newBatchTestApi(t)
	pool, err := api.RDB.Database.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	db := api.RDB.DB(core.WithSystemContext(context.Background()))
	require.NoError(t, db.AutoMigrate(&controljournal.Policy{}, &controljournal.Row{}, &rdb.PurgedTenant{}))
	checkLegacyEnqueueScanErasure(t, api, "A", func(tenant string, completed time.Time) {
		require.NoError(t, db.Unscoped().Where("tenant_id = ?", tenant).Delete(&Command{}).Error)
		require.NoError(t, db.Create(&rdb.PurgedTenant{Token: tenant, Epoch: completed, PlantedAt: completed, CompletedAt: &completed}).Error)
	})
}

// checkLegacyEnqueueScanErasure drives the scan's clock, because the cutoff it judges is a comparison of
// instants: a capture survives an erasure only if it is strictly AFTER the erasure's completion. On the wall
// clock the successor's capture can land on the very tick the erasure completed on (a coarse clock, or two
// reads in one microsecond), and the scan then rejects the fresh command, so the exact-row assertion at the
// end saw zero rows. Three distinct instants, anchored near real time (the journal also checks receipt
// expiry): the old command's capture, the erasure's completion (handed to erase), and the successor's
// capture. The assertion is unchanged.
func checkLegacyEnqueueScanErasure(t *testing.T, api *Api, tenant string, erase func(tenant string, completed time.Time)) {
	t.Helper()
	base := time.Now().UTC().Truncate(time.Microsecond)
	completedAt := base.Add(time.Second)
	var clock atomic.Int64
	clock.Store(base.UnixNano())
	api.dispatchNow = func() time.Time { return time.Unix(0, clock.Load()).UTC() }
	ctx := as(core.WithTenant(context.Background(), tenant), personClaims())
	create := func(token, device, point string) {
		t.Helper()
		cmd, err := api.CreateCommand(ctx, &CommandCreateRequest{Token: token, DeviceToken: device, Name: point})
		require.NoError(t, err)
		require.NoError(t, api.RDB.DB(ctx).Model(&Command{}).Where("id = ?", cmd.ID).
			UpdateColumns(map[string]any{"control_kind": nil, "status": CommandCancelled.String()}).Error)
	}
	create("erased-token", "erased-device", "erased-point")
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
	// The hook goes on the shard store before any evidence is queued, so the journal's worker is
	// idle, and comes off only after the journal has closed: gorm's callback chain is shared, and
	// changing it while the worker runs a statement is a data race. The hook tests the statement's
	// table before the flag, so the worker's statements, which never name commands, never read it.
	callbacks := api.ControlJournal.EvidenceDB(ctx).Callback().Query()
	erased := false
	const hook = "test:erase_after_legacy_read"
	require.NoError(t, callbacks.After("gorm:query").Register(hook, func(tx *gorm.DB) {
		if tx.Statement.Table == "commands" && slices.Contains(tx.Statement.Selects, "dispatch_nonce") &&
			!erased && tx.Error == nil && tx.RowsAffected == 1 {
			erased = true
			erase(tenant, completedAt)
			clock.Store(completedAt.Add(time.Second).UnixNano())
		}
	}))
	var cursor dispatchScan
	api.syncDispatchEvidence(context.Background(), 0, &cursor)
	require.True(t, erased, "erase the tenant after the scan reads the old command")

	// A second scan must still observe a legitimate command in the new incarnation.
	journal := api.ControlJournal
	api.ControlJournal = nil
	create("fresh-token", "fresh-device", "fresh-point")
	api.ControlJournal = journal
	cursor.after = 0
	api.syncDispatchEvidence(context.Background(), 0, &cursor)
	require.NoError(t, journal.Close(context.Background()))
	require.NoError(t, callbacks.Remove(hook))
	var rows []controljournal.Row
	require.NoError(t, api.RDB.DB(ctx).Where("stage = ?", controljournal.StageCommandEnqueue).Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, "fresh-token", rows[0].EffectID)
	require.Equal(t, "fresh-device", rows[0].Device)
	require.Equal(t, "fresh-point", rows[0].Point)
}

// TestAnApprovedProposalAsksAsTheAgentNeverTheApprover: DIRECT, OPTIMIZATION and the proposer,
// although the request that executes it carries the approver's access token (which would derive
// MANUAL). Asked before the transaction that locks the proposal.
func TestAnApprovedProposalAsksAsTheAgentNeverTheApprover(t *testing.T) {
	r := newCommandRig(t)
	ctx := core.WithTenant(context.Background(), "acme")
	startCommandCoverageJournal(t, r.api, ctx)
	metrics := observableEvidenceMetrics()
	r.api.ControlEvidenceMetrics = metrics
	f := watchEvidence(t, r.api, control.CodeControlHold)
	p := r.propose(t, commandReq("one")).Proposal
	require.Empty(t, f.asked(), "a proposal that has created no command asked for evidence")
	done, err := r.approve(p) // approved by "boss", a person under an access token
	require.NoError(t, err)
	require.Equal(t, "EXECUTED", done.State)

	calls := f.asked()
	require.Len(t, calls, 1)
	require.Equal(t, []string{"dev-1"}, calls[0].devices)
	require.Equal(t, "reboot", calls[0].pointKey)
	require.Equal(t, "acme", calls[0].tenant)
	require.Equal(t, ControlEffect{Class: control.ClassOptimization, Kind: control.KindDirect, Writer: "principal:agent-person"}, calls[0].effect)
	f.requireAskedOutsideATransaction(t)

	rows := r.commands(t)
	require.Len(t, rows, 1)
	requireClass(t, calls[0].effect.Class, rows[0].OriginClass, "the class asked about is the class stamped")
	require.Equal(t, calls[0].effect, dispatchControlEffect(rows[0]))
	requireEvidence(t, &rows[0], control.CodeControlHold, 7)
	requireCommandEnqueueStage(t, r.api, ctx, &rows[0])
	require.Equal(t, float64(1), counterValue(t, metrics.devices, evidencePathProposal, evidenceRecorded))
}

// TestAProposalWithoutEvidenceIsExecutedTheSame: a failed read leaves the proposal's command
// without evidence and changes nothing about its execution.
func TestAProposalWithoutEvidenceIsExecutedTheSame(t *testing.T) {
	r := newCommandRig(t)
	watchEvidence(t, r.api, "").answer = func(evidenceCall) (ControlEvidenceAnswer, error) {
		return ControlEvidenceAnswer{}, errors.New("Cannot query field \"controlAdmission\" on type \"Query\"")
	}
	p := r.propose(t, commandReq("one")).Proposal
	done, err := r.approve(p)
	require.NoError(t, err)
	require.Equal(t, "EXECUTED", done.State)
	rows := r.commands(t)
	require.Len(t, rows, 1)
	requireNoEvidence(t, &rows[0])
	require.Equal(t, CommandQueued.String(), rows[0].Status)
}

// comparable strips what legitimately differs between two runs of the same enqueue (clocks, the
// dispatch nonce) and the two evidence columns, leaving everything the evidence must not touch.
func comparable(c Command) Command {
	c.CreatedAt, c.UpdatedAt, c.QueuedTime = time.Time{}, time.Time{}, time.Time{}
	c.SentTime, c.RespondedTime, c.DeliveredTime = sql.NullTime{}, sql.NullTime{}, sql.NullTime{}
	c.ExpiresAt = sql.NullTime{}
	c.DispatchNonce = sql.NullString{}
	c.ControlWouldRefuse, c.ControlGeneration = sql.NullString{}, sql.NullInt64{}
	return c
}

// evidenceVariants are the worlds the same enqueue is run in: no reader, a failing reader, and
// every recordable answer. The refusal codes are the ones that matter: a build that acted on
// them would diverge from the others here.
func evidenceVariants() map[string]func(t *testing.T, api *Api) {
	variants := map[string]func(t *testing.T, api *Api){
		"no reader": func(*testing.T, *Api) {},
		"a failing reader": func(t *testing.T, api *Api) {
			watchEvidence(t, api, "").answer = func(evidenceCall) (ControlEvidenceAnswer, error) {
				return ControlEvidenceAnswer{}, errors.New("unavailable")
			}
		},
	}
	for _, value := range recordableEvidence {
		variants[value] = func(t *testing.T, api *Api) { watchEvidence(t, api, value) }
	}
	return variants
}

// TestASingleCommandIsEnqueuedAndDispatchedTheSameWhateverTheEvidence: the same command in every
// evidence world is created, listed for dispatch, claimed and answered identically. Only the two
// evidence columns differ.
func TestASingleCommandIsEnqueuedAndDispatchedTheSameWhateverTheEvidence(t *testing.T) {
	type trace struct {
		created, pending, sent, answered Command
		pendingCount                     int
		won                              bool
	}
	run := func(t *testing.T, arm func(*testing.T, *Api)) trace {
		api := newTestApi(t)
		arm(t, api)
		ctx := as(core.WithTenant(context.Background(), "A"), personClaims())
		created, err := api.CreateCommand(ctx, &CommandCreateRequest{Token: "cmd-1", DeviceToken: "dev-1", Name: "reboot"})
		require.NoError(t, err)
		var out trace
		out.created = comparable(*created)
		pending, err := api.PendingCommands(ctx)
		require.NoError(t, err)
		out.pendingCount = len(pending)
		require.Len(t, pending, 1)
		out.pending = comparable(*pending[0])
		nonce, won, err := api.MarkSent(ctx, created.ID)
		require.NoError(t, err)
		out.won = won
		out.sent = comparable(*loadOrFail(t, api, ctx, created.ID))
		_, err = api.MarkResponse(ctx, created.Token, "dev-1", nonce, true, ReachAnswered, nil, nil)
		require.NoError(t, err)
		out.answered = comparable(*loadOrFail(t, api, ctx, created.ID))
		return out
	}
	baseline := run(t, func(*testing.T, *Api) {})
	require.True(t, baseline.won, "the baseline command was not dispatched: the comparison would prove nothing")
	require.Equal(t, CommandSent.String(), baseline.sent.Status)
	require.Equal(t, CommandSuccessful.String(), baseline.answered.Status)
	for name, arm := range evidenceVariants() {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, baseline, run(t, arm))
		})
	}
}

// TestABatchIsEnqueuedAndDispatchedTheSameWhateverTheEvidence is the same control for a fleet
// write: the batch record, every command, and each command's claim.
func TestABatchIsEnqueuedAndDispatchedTheSameWhateverTheEvidence(t *testing.T) {
	type trace struct {
		accepted, resolved int
		refusals           string
		commands           []Command
		claims             []bool
	}
	run := func(t *testing.T, arm func(*testing.T, *Api)) trace {
		api := newBatchTestApi(t)
		arm(t, api)
		ctx := as(core.WithTenant(context.Background(), "A"), personClaims())
		batch, err := api.CreateCommandBatch(ctx, batchRequest("push", deviceTokens(5)))
		require.NoError(t, err)
		out := trace{accepted: batch.Accepted, resolved: batch.Resolved}
		if batch.Refusals != nil {
			out.refusals = string(*batch.Refusals)
		}
		for _, c := range commandsOf(t, api, ctx, "push") {
			_, won, err := api.MarkSent(ctx, c.ID)
			require.NoError(t, err)
			out.claims = append(out.claims, won)
			out.commands = append(out.commands, comparable(*loadOrFail(t, api, ctx, c.ID)))
		}
		return out
	}
	baseline := run(t, func(*testing.T, *Api) {})
	require.Equal(t, 5, baseline.accepted)
	require.Equal(t, []bool{true, true, true, true, true}, baseline.claims, "the baseline batch was not dispatched")
	for name, arm := range evidenceVariants() {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, baseline, run(t, arm))
		})
	}
}

// TestASlowReaderCostsABoundedWaitAndNoEvidence: a reader that never answers is cut off by the
// per-question deadline, the whole enqueue's questions share one budget (so later chunks are not
// even asked once it is spent), and the commands are created without evidence.
func TestASlowReaderCostsABoundedWaitAndNoEvidence(t *testing.T) {
	hang := func(ctx context.Context) (ControlEvidenceAnswer, error) {
		select {
		case <-ctx.Done():
			return ControlEvidenceAnswer{}, ctx.Err()
		case <-time.After(30 * time.Second):
			return ControlEvidenceAnswer{}, errors.New("the deadline did not reach the reader")
		}
	}
	t.Run("single", func(t *testing.T) {
		api := newTestApi(t)
		api.controlEvidenceCallTimeout = 40 * time.Millisecond
		api.ControlEvidence = readerFunc(func(ctx context.Context, _ []string) (ControlEvidenceAnswer, error) { return hang(ctx) })
		ctx := as(core.WithTenant(context.Background(), "A"), personClaims())
		start := time.Now()
		created, err := api.CreateCommand(ctx, &CommandCreateRequest{Token: "cmd-1", DeviceToken: "dev-1", Name: "reboot"})
		require.NoError(t, err)
		// Well under the five-second budget: it is the per-question deadline that ends the wait.
		require.Less(t, time.Since(start), 2*time.Second)
		requireNoEvidence(t, created)
		require.Equal(t, CommandQueued.String(), created.Status)
	})
	t.Run("a batch shares one budget across its chunks", func(t *testing.T) {
		api := newBatchTestApi(t)
		api.controlEvidenceCallTimeout = 40 * time.Millisecond
		api.controlEvidenceBudget = 100 * time.Millisecond
		metrics := observableEvidenceMetrics()
		api.ControlEvidenceMetrics = metrics
		var mu sync.Mutex
		asked := 0
		var waited time.Duration // time spent inside the reader: the wait the slow reader costs
		api.ControlEvidence = readerFunc(func(ctx context.Context, _ []string) (ControlEvidenceAnswer, error) {
			mu.Lock()
			asked++
			mu.Unlock()
			began := time.Now()
			answer, err := hang(ctx)
			mu.Lock()
			waited += time.Since(began)
			mu.Unlock()
			return answer, err
		})
		ctx := as(core.WithTenant(context.Background(), "A"), personClaims())
		batch, err := api.CreateCommandBatch(ctx, batchRequest("push", deviceTokens(5000))) // ten chunks
		require.NoError(t, err)
		// The bound is on the wait the reader costs, not on the whole call's wall time: creating
		// five thousand commands is the call's own work and takes tens of seconds under -race.
		// Ten per-question deadlines would be 400ms; the shared budget allows far fewer.
		require.Less(t, waited, 2*time.Second)
		require.Equal(t, 5000, batch.Accepted)
		require.Less(t, asked, 10, "every chunk was asked although the budget had run out")
		require.GreaterOrEqual(t, asked, 1)
		for _, c := range commandsOf(t, api, ctx, "push") {
			requireNoEvidence(t, c)
		}
		require.Equal(t, float64(5000), counterValue(t, metrics.devices, evidencePathBatch, evidenceUnavailable))
	})
	t.Run("the defaults are bounded", func(t *testing.T) {
		api := &Api{}
		require.Equal(t, time.Second, api.evidenceCallTimeout())
		require.Equal(t, 5*time.Second, api.evidenceBudget())
	})
}

// readerFunc adapts a function to ControlEvidenceReader.
type readerFunc func(ctx context.Context, devices []string) (ControlEvidenceAnswer, error)

func (f readerFunc) ReadControlEvidence(ctx context.Context, devices []string, _ string, _ ControlEffect) (ControlEvidenceAnswer, error) {
	return f(ctx, devices)
}

// TestTheEvidenceReadEndsWithTheRequest: the evidence read gives up when the request does, and
// answers no evidence rather than an error.
//
// The request is cancelled only once the reader is inside its call, and the read must then
// return far sooner than its own one-second deadline would end it: a read detached from the
// request would still come back empty, a second later, and must not pass for this.
func TestTheEvidenceReadEndsWithTheRequest(t *testing.T) {
	api := newTestApi(t)
	entered := make(chan struct{})
	api.ControlEvidence = readerFunc(func(ctx context.Context, _ []string) (ControlEvidenceAnswer, error) {
		close(entered)
		<-ctx.Done()
		return ControlEvidenceAnswer{}, ctx.Err()
	})
	require.Equal(t, time.Second, api.evidenceCallTimeout(), "the bound this test must beat")
	ctx, cancel := context.WithCancel(core.WithTenant(context.Background(), "A"))
	defer cancel()
	done := make(chan map[string]ControlEvidence, 1)
	go func() {
		done <- api.controlEvidenceFor(ctx, evidencePathSingle, []string{"dev-1"}, "reboot", ControlEffect{}, false).devices
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the reader was never asked")
	}
	cancelled := time.Now()
	cancel()
	select {
	case got := <-done:
		require.Empty(t, got)
		require.Less(t, time.Since(cancelled), 400*time.Millisecond,
			"the read ended on its own deadline, not with the request")
	case <-time.After(5 * time.Second):
		t.Fatal("the evidence read outlived its request")
	}
}

// hangingReader never answers: it returns when its context ends, and counts its calls.
type hangingReader struct {
	mu    sync.Mutex
	calls int
}

func (h *hangingReader) ReadControlEvidence(ctx context.Context, _ []string, _ string, _ ControlEffect) (ControlEvidenceAnswer, error) {
	h.mu.Lock()
	h.calls++
	h.mu.Unlock()
	<-ctx.Done()
	return ControlEvidenceAnswer{}, ctx.Err()
}

func (h *hangingReader) asked() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.calls
}

// TestEvidenceLeavesTheCallersDeadlineForTheInsert: a caller with 500 ms left and a
// device-management that never answers. The caller's deadline belongs to the business operation.
func TestEvidenceLeavesTheCallersDeadlineForTheInsert(t *testing.T) {
	t.Run("single", func(t *testing.T) {
		api := newTestApi(t)
		reader := &hangingReader{}
		api.ControlEvidence = reader
		ctx, cancel := context.WithTimeout(as(core.WithTenant(context.Background(), "A"), personClaims()), 500*time.Millisecond)
		defer cancel()
		// The insert must run on the caller's context, deadline and all: never on the shorter
		// one the evidence read was given.
		callerDeadline, _ := ctx.Deadline()
		var insertDeadline time.Time
		require.NoError(t, api.RDB.Database.Callback().Create().Before("gorm:create").Register("test:insert-context", func(tx *gorm.DB) {
			if tx.Statement.Table == "commands" {
				insertDeadline, _ = tx.Statement.Context.Deadline()
			}
		}))
		start := time.Now()
		created, err := api.CreateCommand(ctx, &CommandCreateRequest{Token: "cmd-1", DeviceToken: "dev-1", Name: "reboot"})
		require.NoError(t, err, "the evidence read cost the enqueue its deadline")
		require.Equal(t, callerDeadline, insertDeadline, "the insert ran on a context other than the caller's")
		require.Zero(t, reader.asked())
		require.NoError(t, ctx.Err(), "the caller's deadline had passed by the time the command was created")
		require.Less(t, time.Since(start), 400*time.Millisecond)
		require.Equal(t, CommandQueued.String(), created.Status)
		requireNoEvidence(t, created)
	})
	t.Run("batch", func(t *testing.T) {
		api := newBatchTestApi(t)
		reader := &hangingReader{}
		api.ControlEvidence = reader
		ctx, cancel := context.WithTimeout(as(core.WithTenant(context.Background(), "A"), personClaims()), 800*time.Millisecond)
		defer cancel()
		batch, err := api.CreateCommandBatch(ctx, batchRequest("push", deviceTokens(3)))
		require.NoError(t, err, "the evidence read cost the batch its deadline")
		require.NoError(t, ctx.Err())
		require.Equal(t, 3, batch.Accepted)
		require.Equal(t, 1, reader.asked(), "a bounded evidence read should use the remaining slack")
		for _, c := range commandsOf(t, api, core.WithTenant(context.Background(), "A"), "push") {
			requireNoEvidence(t, c)
		}
	})
	t.Run("too little time left to ask at all", func(t *testing.T) {
		api := newTestApi(t)
		reader := &hangingReader{}
		api.ControlEvidence = reader
		metrics := observableEvidenceMetrics()
		api.ControlEvidenceMetrics = metrics
		ctx, cancel := context.WithTimeout(as(core.WithTenant(context.Background(), "A"), personClaims()), 150*time.Millisecond)
		defer cancel()
		created, err := api.CreateCommand(ctx, &CommandCreateRequest{Token: "cmd-1", DeviceToken: "dev-1", Name: "reboot"})
		require.NoError(t, err)
		require.Zero(t, reader.asked(), "evidence spent the caller's remaining time")
		requireNoEvidence(t, created)
		require.Equal(t, float64(1), counterValue(t, metrics.devices, evidencePathSingle, evidenceUnavailable))
	})
	t.Run("the allowance", func(t *testing.T) {
		api := &Api{}
		free, _, ask := api.evidenceAllowance(context.Background())
		require.True(t, ask)
		require.Equal(t, 5*time.Second, free, "no caller deadline: the package budget")
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		bounded, _, ask := api.evidenceAllowance(ctx)
		require.True(t, ask)
		require.InDelta(t, 1500*time.Millisecond, bounded, float64(100*time.Millisecond))
		aged, cancelAged := context.WithDeadline(ctx, time.Now().Add(250*time.Millisecond))
		defer cancelAged()
		remaining, _, ask := api.evidenceAllowance(aged)
		require.False(t, ask)
		require.Zero(t, remaining)
		long, cancelLong := context.WithTimeout(context.Background(), time.Hour)
		defer cancelLong()
		bounded, _, ask = api.evidenceAllowance(long)
		require.True(t, ask)
		require.Equal(t, free, bounded, "ample caller time still uses the package budget")
	})
}

func TestCancelledEvidenceReadIsNotABudgetExhaustion(t *testing.T) {
	api := &Api{ControlEvidence: &hangingReader{}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	receipt := new(enqueueControlReceipt)
	api.controlEvidenceFor(ctx, evidencePathSingle, []string{"device"}, "reboot", ControlEffect{}, false, receipt)
	require.Equal(t, controljournal.ClaimReadFailure(context.Canceled), receipt.devices["device"].Decision)
}

func TestBatchReservesDeadlineForBusinessWork(t *testing.T) {
	for _, withEvidence := range []bool{false, true} {
		t.Run(fmt.Sprintf("evidence=%t", withEvidence), func(t *testing.T) {
			api := newBatchTestApi(t)
			tenant := core.WithTenant(context.Background(), "A")
			clock := &steppedClock{}
			api.controlEvidenceNow = clock.read
			require.NoError(t, api.RDB.DB(core.WithSystemContext(tenant)).AutoMigrate(&controljournal.Policy{}, &controljournal.Row{}))
			if withEvidence {
				api.ControlEvidence = readerFunc(func(context.Context, []string) (ControlEvidenceAnswer, error) {
					clock.advance(100 * time.Millisecond)
					return ControlEvidenceAnswer{}, context.DeadlineExceeded
				})
			}
			require.NoError(t, api.RDB.Database.Callback().Create().Before("gorm:create").Register("test:business-reserve", func(tx *gorm.DB) {
				if tx.Statement.Table == "commands" {
					clock.advance(330 * time.Millisecond)
					deadline, _ := tx.Statement.Context.Deadline()
					if !clock.read().Before(deadline) {
						_ = tx.AddError(context.DeadlineExceeded)
					}
				}
			}))
			// The caller's 400 ms start after the set-up, on a clock that only the work under
			// test moves: the bubble's clock stands still while nothing is blocked. The journal's
			// writer is in the bubble too, so that it stamps and writes on the same clock.
			synctest.Test(t, func(t *testing.T) {
				api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
				defer func() { require.NoError(t, api.ControlJournal.Close(context.Background())) }()
				clock.now = time.Now()
				ctx, cancel := context.WithDeadline(tenant, clock.now.Add(400*time.Millisecond))
				defer cancel()
				batch, err := api.CreateCommandBatch(ctx, batchRequest("tight", []string{"a"}))
				require.NoError(t, err)
				require.Equal(t, 1, batch.Accepted)
			})
			if withEvidence {
				var row controljournal.Row
				require.NoError(t, api.RDB.DB(tenant).Where("stage = ?", controljournal.StageCommandEnqueue).Take(&row).Error)
				require.Equal(t, control.UnknownDecision(control.ReasonBudgetExhausted), row.Decision)
			}
		})
	}
}

// campaignOutcome is everything a firing pass decided, for comparison between two runs.
type campaignOutcome struct {
	elements map[string]string // campaign/device -> status and reason
	commands int
}

// TestAHangingDeviceManagementDefersNoCampaign runs the same firing pass twice on a REAL,
// advancing clock: with no evidence reader, and with one that never answers. Five campaigns are
// due at once, each a batch of its own, and the tenant's firing budget is three seconds: evidence
// reads left to their own one-second deadline would spend all of it by the fourth campaign and
// push the rest to another pass (and, near their lateness limit, to MISSED). The whole pass may spend a tenth of the
// firing budget on evidence between all its batches, so the outcome is the same as without it:
// every campaign fires in the one pass, nothing is deferred, nothing is MISSED.
func TestAHangingDeviceManagementDefersNoCampaign(t *testing.T) {
	savedBudget := campaignTenantBudget
	campaignTenantBudget = 3 * time.Second
	defer func() { campaignTenantBudget = savedBudget }()

	run := func(t *testing.T, reader ControlEvidenceReader) (campaignOutcome, time.Duration) {
		api := newCampaignTestApi(t)
		api.ControlEvidence = reader
		api.GroupTargetResolver = &pagingResolver{members: []string{"a", "b"}}
		const campaigns = 5
		for i := 0; i < campaigns; i++ {
			_, err := api.CreateCampaign(tenantCtx(), cronRequest("nightly-"+string(rune('a'+i)), "0 20 * * *"))
			require.NoError(t, err)
		}
		tick(t, api, at("2026-06-21T22:00:00Z"), "plan")
		// From here the scheduler's clock advances with the wall clock, so time spent reading
		// evidence is time the firing budget sees.
		fire := at("2026-06-22T00:00:30Z")
		started := time.Now()
		api.campaignNow = func() time.Time { return fire.Add(time.Since(started)) }
		require.NoError(t, api.TickCampaigns(context.Background(), fire, "fire"))
		took := time.Since(started)

		out := campaignOutcome{elements: map[string]string{}}
		var elements []CampaignElement
		require.NoError(t, api.RDB.DB(tenantCtx()).Find(&elements).Error)
		for _, e := range elements {
			if e.DueAt.After(fire) {
				continue // the next night's cycle, planned by this same pass and not yet due
			}
			out.elements[fmt.Sprintf("%d/%d/%s/%d", e.CampaignId, e.CycleId, e.DeviceToken, e.Step)] = e.Status + ":" + e.Reason.String
		}
		var n int64
		require.NoError(t, api.RDB.DB(tenantCtx()).Model(&Command{}).Count(&n).Error)
		out.commands = int(n)
		require.Len(t, out.elements, campaigns*2)
		return out, took
	}

	baseline, _ := run(t, nil)
	require.Equal(t, 10, baseline.commands, "the baseline pass did not fire every campaign: the comparison would prove nothing")
	for key, status := range baseline.elements {
		require.NotContainsf(t, status, string(ElementPending), "baseline %s was left for another pass", key)
	}

	reader := &hangingReader{}
	hanging, took := run(t, reader)
	require.Equal(t, baseline, hanging, "a device-management that never answers changed what the pass did")
	require.GreaterOrEqual(t, reader.asked(), 1, "the reader was never asked: the run proves nothing")
	require.Less(t, reader.asked(), 5, "every batch got an allowance of its own")
	require.Less(t, took, campaignTenantBudget, "evidence reading used up the tenant's firing budget")

	var commands int
	for _, status := range hanging.elements {
		require.NotContains(t, status, "MISSED")
		commands++
	}
	require.Equal(t, 10, commands)
}

// steppedClock is a scheduler clock that moves only when a test moves it.
type steppedClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *steppedClock) read() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *steppedClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// TestEvidenceTimeIsNotChargedToTheFiringBudget: the firing budget at its shipped five seconds,
// two campaigns due at once, and a controlled clock. The first campaign's insert and settlement
// use the entire business budget. The read overruns its 500 ms allowance. The second campaign
// still fires in the same pass because all of the read's elapsed time is credited back.
func TestEvidenceTimeIsNotChargedToTheFiringBudget(t *testing.T) {
	require.Equal(t, 5*time.Second, campaignTenantBudget, "the shipped firing budget this test is about")
	settlementWork := 75 * time.Millisecond
	ordinaryWork := campaignTenantBudget - settlementWork
	evidenceTime := campaignTenantBudget / campaignEvidenceShare
	require.Equal(t, 500*time.Millisecond, evidenceTime)

	run := func(t *testing.T, withEvidence bool) (campaignOutcome, int) {
		api := newCampaignTestApi(t)
		api.GroupTargetResolver = &pagingResolver{members: []string{"a", "b"}}
		for _, name := range []string{"nightly-a", "nightly-b"} {
			_, err := api.CreateCampaign(tenantCtx(), cronRequest(name, "0 20 * * *"))
			require.NoError(t, err)
		}
		tick(t, api, at("2026-06-21T22:00:00Z"), "plan")

		fire := at("2026-06-22T00:00:30Z")
		clock := &steppedClock{now: fire}
		api.campaignNow = clock.read
		var mu sync.Mutex
		asked, inserts := 0, 0
		var journalMetrics *prometheus.Registry
		if withEvidence {
			journalMetrics = prometheus.NewRegistry()
			ms := &core.Microservice{FunctionalArea: "command-delivery"}
			ms.UseMetricsRegistry(journalMetrics)
			api.ControlJournal = controljournal.New(ms, api.RDB, controljournal.StageCommandEnqueue, nil)
			t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
			started, release := make(chan struct{}), make(chan struct{})
			defer close(release)
			require.True(t, api.ControlJournal.TryWork(controljournal.StageCommandEnqueue, 1, func(_ context.Context, _ func(controljournal.Row)) {
				close(started)
				<-release
			}))
			<-started
			api.ControlEvidence = readerFunc(func(context.Context, []string) (ControlEvidenceAnswer, error) {
				mu.Lock()
				asked++
				mu.Unlock()
				clock.advance(evidenceTime + 25*time.Millisecond)
				return ControlEvidenceAnswer{}, context.DeadlineExceeded
			})
		}
		require.NoError(t, api.RDB.Database.Callback().Create().Before("gorm:create").Register("test:slow-first-insert", func(tx *gorm.DB) {
			if tx.Statement.Table != "commands" {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if inserts == 0 {
				clock.advance(ordinaryWork) // the first campaign's own work
			}
			inserts++
		}))
		var settlements int
		require.NoError(t, api.RDB.Database.Callback().Update().Before("gorm:update").Register("test:slow-first-settlement", func(tx *gorm.DB) {
			set, ok := tx.Statement.Dest.(map[string]any)
			if tx.Statement.Table == "campaign_elements" && ok && set["status"] == string(ElementDispatched) {
				_, returnsWinners := tx.Statement.Clauses["RETURNING"]
				if !returnsWinners {
					t.Error("the business settlement statement changed with evidence disabled")
				}
				if settlements == 0 {
					clock.advance(settlementWork)
				}
				settlements++
			}
		}))
		require.NoError(t, api.TickCampaigns(context.Background(), fire, "fire"))
		if journalMetrics != nil {
			families, err := journalMetrics.Gather()
			require.NoError(t, err)
			for _, family := range families {
				if strings.HasSuffix(family.GetName(), "control_admission_decisions_total") {
					for _, metric := range family.GetMetric() {
						require.Zero(t, metric.GetCounter().GetValue(), "campaign pass expanded a receipt inline while the audit worker was blocked")
					}
				}
			}
		}

		out := campaignOutcome{elements: map[string]string{}}
		var elements []CampaignElement
		require.NoError(t, api.RDB.DB(tenantCtx()).Find(&elements).Error)
		for _, e := range elements {
			if e.DueAt.After(fire) {
				continue // the next night's cycle, not yet due
			}
			out.elements[fmt.Sprintf("%d/%d/%s/%d", e.CampaignId, e.CycleId, e.DeviceToken, e.Step)] = e.Status + ":" + e.Reason.String
		}
		var n int64
		require.NoError(t, api.RDB.DB(tenantCtx()).Model(&Command{}).Count(&n).Error)
		out.commands = int(n)
		require.Len(t, out.elements, 4)
		mu.Lock()
		defer mu.Unlock()
		return out, asked
	}

	baseline, _ := run(t, false)
	require.Equal(t, 4, baseline.commands, "the baseline pass did not fire both campaigns: the comparison would prove nothing")
	for key, status := range baseline.elements {
		require.NotContainsf(t, status, string(ElementPending), "baseline %s was left for another pass", key)
	}

	slow, asked := run(t, true)
	require.GreaterOrEqual(t, asked, 1, "the reader was never asked: the run proves nothing")
	require.Equal(t, baseline, slow, "time spent reading evidence deferred the second campaign")
}

// TestACampaignPassSharesOneEvidenceAllowance: the allowance is a tenth of the firing budget, it
// is drawn down by the time each read really took, and once it is spent nothing more is asked.
func TestACampaignPassSharesOneEvidenceAllowance(t *testing.T) {
	api := newBatchTestApi(t)
	reader := &hangingReader{}
	api.ControlEvidence = reader
	metrics := observableEvidenceMetrics()
	api.ControlEvidenceMetrics = metrics
	ctx, budget := withCampaignEvidenceBudget(core.WithTenant(context.Background(), "A"), time.Second, time.Now)
	first, shared, ask := api.evidenceAllowance(ctx)
	require.True(t, ask)
	require.Equal(t, 100*time.Millisecond, first)
	require.Same(t, budget, shared)
	require.Zero(t, budget.spent())

	start := time.Now()
	require.Empty(t, api.controlEvidenceFor(ctx, evidencePathCampaign, []string{"a"}, "dim", ControlEffect{}, false).devices)
	require.Equal(t, 1, reader.asked())
	require.Less(t, time.Since(start), 900*time.Millisecond, "the read ran to its own deadline, not the pass's allowance")
	_, _, ask = api.evidenceAllowance(ctx)
	require.False(t, ask, "the allowance was not drawn down")
	require.GreaterOrEqual(t, budget.spent(), 100*time.Millisecond, "the firing deadline excludes the full wait")

	require.Empty(t, api.controlEvidenceFor(ctx, evidencePathCampaign, []string{"b", "c"}, "dim", ControlEffect{}, false).devices)
	require.Equal(t, 1, reader.asked(), "a question was asked after the pass's allowance was spent")
	require.Equal(t, float64(3), counterValue(t, metrics.devices, evidencePathCampaign, evidenceUnavailable))

	// Another pass starts with a full allowance of its own.
	fresh, _ := withCampaignEvidenceBudget(core.WithTenant(context.Background(), "A"), time.Second, time.Now)
	_, _, ask = api.evidenceAllowance(fresh)
	require.True(t, ask)
}

func TestCampaignEvidenceDoesNotSpendPassTimeout(t *testing.T) {
	ctx, cancel := withCampaignPassTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	ctx, _ = withCampaignEvidenceBudget(ctx, 2*time.Second, time.Now)
	api := &Api{ControlEvidence: readerFunc(func(ctx context.Context, _ []string) (ControlEvidenceAnswer, error) {
		select {
		case <-ctx.Done():
			return ControlEvidenceAnswer{}, ctx.Err()
		case <-time.After(125 * time.Millisecond):
			return ControlEvidenceAnswer{}, nil
		}
	})}
	api.controlEvidenceFor(ctx, evidencePathCampaign, []string{"a"}, "dim", ControlEffect{}, false)
	require.NoError(t, ctx.Err(), "evidence timed out the business pass")
	select {
	case <-ctx.Done():
		require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
	case <-time.After(time.Second):
		t.Fatal("the business timeout did not resume after evidence")
	}
}

// observableEvidenceMetrics builds the counter against a vector this test owns, for the reason
// observableBatchMetrics does.
func observableEvidenceMetrics() *ControlEvidenceMetrics {
	return NewControlEvidenceMetrics(&core.Microservice{FunctionalArea: "command-delivery"})
}

// TestEvidenceCountsEveryDeviceAskedAboutOnce: recorded, unavailable and not-found add up to the
// devices asked about, a reader's over-count cannot push a chunk past its own size, and an
// answer the stamp would refuse is counted unavailable, not recorded.
func TestEvidenceCountsEveryDeviceAskedAboutOnce(t *testing.T) {
	api := newBatchTestApi(t)
	metrics := observableEvidenceMetrics()
	api.ControlEvidenceMetrics = metrics
	watchEvidence(t, api, "").answer = func(c evidenceCall) (ControlEvidenceAnswer, error) {
		return ControlEvidenceAnswer{Evidence: map[string]ControlEvidence{
			"a":       {WouldRefuse: "ADMITTED", Generation: 1},
			"b":       {WouldRefuse: control.CodeControlHold, Generation: 1},
			"c":       {WouldRefuse: "", Generation: 1},         // not recordable
			"unasked": {WouldRefuse: "ADMITTED", Generation: 1}, // not a device of this chunk
		}, Unavailable: 2}, nil // d and e; f is not found
	}
	got := api.controlEvidenceFor(core.WithTenant(context.Background(), "A"), evidencePathBatch,
		[]string{"a", "b", "c", "d", "e", "f"}, "reboot", ControlEffect{}, false).devices
	require.Len(t, got, 2)
	require.NotContains(t, got, "unasked")
	require.Equal(t, float64(2), counterValue(t, metrics.devices, evidencePathBatch, evidenceRecorded))
	require.Equal(t, float64(3), counterValue(t, metrics.devices, evidencePathBatch, evidenceUnavailable))
	require.Equal(t, float64(1), counterValue(t, metrics.devices, evidencePathBatch, evidenceNotFound))

	over := observableEvidenceMetrics()
	api.ControlEvidenceMetrics = over
	api.ControlEvidence = readerFunc(func(context.Context, []string) (ControlEvidenceAnswer, error) {
		return ControlEvidenceAnswer{Unavailable: 99}, nil
	})
	api.controlEvidenceFor(core.WithTenant(context.Background(), "A"), evidencePathSingle, []string{"a"}, "reboot", ControlEffect{}, false)
	require.Equal(t, float64(1), counterValue(t, over.devices, evidencePathSingle, evidenceUnavailable))
	require.Equal(t, float64(0), counterValue(t, over.devices, evidencePathSingle, evidenceNotFound))
}

// TestEveryEvidenceSeriesExistsBeforeTheFirstEnqueue checks that all fixed labels start at zero.
func TestEveryEvidenceSeriesExistsBeforeTheFirstEnqueue(t *testing.T) {
	m := observableEvidenceMetrics()
	require.Equal(t, 20, testutil.CollectAndCount(m.devices))
	for _, path := range []string{"single", "batch", "retry", "campaign", "proposal"} {
		for _, outcome := range []string{"recorded", "unavailable", "not_found", "shortcircuit"} {
			require.Zero(t, counterValue(t, m.devices, path, outcome))
		}
	}
	require.Equal(t, 20, testutil.CollectAndCount(m.devices), "reading outcomes created an unseeded series")
	require.Equal(t, 4, testutil.CollectAndCount(m.refreshOutcomes))
	require.Equal(t, 2, testutil.CollectAndCount(m.refreshLimited))
	for _, outcome := range []string{"renewed", "invalidated", "failed", "superseded"} {
		require.Zero(t, counterValue(t, m.refreshOutcomes, outcome))
	}
	for _, limit := range []string{"concurrency", "rate"} {
		require.Zero(t, counterValue(t, m.refreshLimited, limit))
	}
	require.Equal(t, 4, testutil.CollectAndCount(m.refreshOutcomes), "reading outcomes created an unseeded series")
	require.Equal(t, 2, testutil.CollectAndCount(m.refreshLimited), "reading limits created an unseeded series")
	require.Zero(t, testutil.ToFloat64(m.refreshAttempts))
	require.Zero(t, testutil.ToFloat64(m.refreshInflight))
	require.Zero(t, testutil.ToFloat64(m.expiries))
	var none *ControlEvidenceMetrics
	none.seedZero()
	none.record("single", "recorded", 1)
	require.Nil(t, NewControlEvidenceMetrics(nil))
}

// TestEveryCommandWriteSiteStampsControlEvidence is the write-site inventory: every function that
// builds a Command row calls stampControlEvidence, and the evidence is read in exactly the three
// functions that decide an enqueue. A new creation path fails here until it does both.
func TestEveryCommandWriteSiteStampsControlEvidence(t *testing.T) {
	sites := scanOriginClassLiterals(t, ".")
	calls := scanCalls(t, ".", "stampControlEvidence", "controlEvidenceFor")
	var missing []string
	for site := range sites {
		kind, fn, _ := strings.Cut(site, "@")
		if kind != "Command" {
			continue
		}
		fn = strings.TrimSuffix(fn, ".func")
		if fn == "prepareBatchCommands" {
			// The insert site stamps only the admitted children.
			fn = "insertBatchCommands"
		}
		if !calls["stampControlEvidence"][fn] {
			missing = append(missing, fn)
		}
	}
	sort.Strings(missing)
	require.Emptyf(t, missing, "functions that build a Command row without calling stampControlEvidence")

	var readers []string
	for fn := range calls["controlEvidenceFor"] {
		readers = append(readers, fn)
	}
	sort.Strings(readers)
	require.Equal(t, []string{"CreateCommand", "decideCommandBatch", "executeCommandProposalAttempt"}, readers,
		"the functions that read control-admission evidence; update control_evidence.go when this changes")
}

// Compare the effect-side entry points with the callers of the journal sinks.
// The legacy Command-literal inventory above also catches a new enqueue writer
// that skips both the existing batch and single-command paths.
func TestCommandEntryPointCoverage(t *testing.T) {
	inventory := map[string][]string{
		"journalCommandEnqueue": {"CreateCommand", "executeCommandProposalAttempt"},
		"journalBatchEnqueue":   {"decideCommandBatch"},
		"insertBatchCommands":   {"decideCommandBatch"},
		"decideCommandBatch":    {"CreateCommandBatch", "decideRetry", "dispatchCampaignBatch"},
		"decideRetry":           {"RetryCommandBatch"},
		"journalCampaignFiring": {"settleElements"},
		"journalDispatch":       {"MarkSent", "MarkSentByToken", "ConfirmDispatch", "claimForPull", "reserveDispatch"},
		"rotateDispatch":        {"ConfirmDispatch"},
		"newDispatchNonce":      {"MarkSent", "MarkSentByToken", "rotateDispatch", "claimForPull", "reserveDispatch"},
		"claimForPull":          {"PullCommands"},
	}
	names := make([]string, 0, len(inventory))
	for name := range inventory {
		names = append(names, name)
	}
	for name, actual := range scanCalls(t, ".", names...) {
		t.Run(name, func(t *testing.T) {
			callers := make([]string, 0, len(actual))
			for caller := range actual {
				callers = append(callers, caller)
			}
			require.ElementsMatch(t, inventory[name], callers, "live callers of %s need an evidence fixture", name)
		})
	}
	processorCalls := scanCalls(t, "../processor", "sweepLocked", "deliverTenantBatch", "MarkSent")
	require.Equal(t, map[string]bool{"ExecuteStart": true, "runSweepTicker": true}, processorCalls["sweepLocked"])
	require.Equal(t, map[string]bool{"deliverPendingCommands": true, "DrainDevice": true, "ResumeDevice": true}, processorCalls["deliverTenantBatch"])
	require.Equal(t, map[string]bool{"deliverCommand": true}, processorCalls["MarkSent"])
}

// scanCalls reports, for each named function, the top-level functions of this package's non-test
// code that call it.
func scanCalls(t *testing.T, dir string, names ...string) map[string]map[string]bool {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	require.NoError(t, err)
	found := map[string]map[string]bool{}
	for _, n := range names {
		found[n] = map[string]bool{}
	}
	fset := token.NewFileSet()
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		src, err := os.ReadFile(path)
		require.NoError(t, err)
		f, err := parser.ParseFile(fset, path, src, 0)
		require.NoError(t, err)
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				var name string
				switch fun := call.Fun.(type) {
				case *ast.Ident:
					name = fun.Name
				case *ast.SelectorExpr:
					name = fun.Sel.Name
				}
				if callers, wanted := found[name]; wanted {
					callers[fn.Name.Name] = true
				}
				return true
			})
		}
	}
	return found
}

func TestUnexpectedActionAtDispatchLeavesLiveClaimAndRaisesSignalWithoutSink(t *testing.T) {
	api := newBatchTestApi(t)
	pool, err := api.RDB.Database.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	ctx := as(core.WithTenant(context.Background(), "A"), personClaims())
	cmd, err := api.CreateCommand(ctx, &CommandCreateRequest{Token: "observe-bad-action", DeviceToken: "pump-0001", Name: "reboot"})
	require.NoError(t, err)

	registry := prometheus.NewRegistry()
	ms := &core.Microservice{FunctionalArea: "command-delivery"}
	ms.UseMetricsRegistry(registry)
	api.ControlJournal = controljournal.New(ms, api.RDB, controljournal.StageCommandEnqueue, nil)
	require.NoError(t, api.ControlJournal.Close(context.Background()))
	api.controlBoundaryAdapter = func(_ control.Mode, decision control.Decision) control.Action {
		if decision.Result == control.OutcomeWouldDefer {
			return control.Action("DEFER")
		}
		return control.ActionContinue
	}

	nonce, won, err := api.MarkSent(ctx, cmd.ID)
	require.NoError(t, err)
	require.True(t, won)
	require.NotEmpty(t, nonce)
	require.Equal(t, CommandSent.String(), loadOrFail(t, api, ctx, cmd.ID).Status)
	const metric = "devicechain_commanddelivery_control_admission_unexpected_enforcement_total"
	require.NoError(t, testutil.GatherAndCompare(registry, strings.NewReader(
		"# HELP "+metric+" Control admission actions other than CONTINUE.\n"+
			"# TYPE "+metric+" counter\n"+
			metric+"{stage=\"campaign_firing\"} 0\n"+
			metric+"{stage=\"command_dispatch\"} 1\n"+
			metric+"{stage=\"command_enqueue\"} 0\n"), metric))
}
