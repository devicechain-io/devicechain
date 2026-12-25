// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/callbacks"
)

// Exercise the predecessor CAS, pagination, and lock-failure fixtures in
// isolation. No production writer can install this test participant.
type predecessorClaim struct{}

func (predecessorClaim) observe(*gorm.DB, Command) error                              { return nil }
func (predecessorClaim) lock(*gorm.DB) error                                          { return nil }
func (predecessorClaim) persist(*gorm.DB, Command, string, *controljournal.Row) error { return nil }

var bootHolder = regexp.MustCompile(`(a\.)?attempt::jsonb #>> '\{Holder,(\w+)\}'`)

func commandActivationFixture(t *testing.T) (*Api, context.Context) {
	t.Helper()
	api := newCampaignTestApi(t)
	ctx := as(tenantCtx(), personClaims())
	db := api.RDB.DB(ctx)
	require.NoError(t, db.WithContext(core.WithSystemContext(ctx)).AutoMigrate(&controljournal.Policy{}, &controljournal.ActivationStage{}, &rdb.PurgedTenant{},
		&commandControlFloor{}, &commandControlVerdict{}, &controljournal.Row{}, &controljournal.ActivationUndo{}, &controljournal.ActivationAbort{}, &controljournal.DeliveryHold{},
		&commandIdentity{}, &commandRelease{}, &dispatchGate{}, &dispatchReservation{}, &handoffReceipt{}, &shadowBoot{}, &CommandUnit{}, &unitswap.Gate{}))
	// ActivationBinding also supplies the composite release key. The
	// identity has a stronger, tenant-only conflict key in PostgreSQL.
	require.NoError(t, db.Exec("CREATE UNIQUE INDEX identity_tenant ON control_activation_identities (tenant_id)").Error)
	require.NoError(t, db.Create(&controljournal.Policy{TenantId: "acme", Requested: control.ModeEnforce, Effective: control.ModeEnforce, Revision: 3}).Error)
	require.NoError(t, db.Model(&controljournal.Policy{}).Where("tenant_id = ?", "acme").UpdateColumn("activation_epoch", 17).Error)
	// Some tests present SQLite as PostgreSQL. It has no database clock: any stored time does.
	require.NoError(t, api.RDB.Database.Callback().Row().Before("gorm:row").Register("test:clock", func(tx *gorm.DB) {
		if tx.Statement.SQL.String() == "SELECT clock_timestamp()" {
			tx.Statement.SQL.Reset()
			tx.Statement.SQL.WriteString("SELECT synced_at FROM control_admission_policies LIMIT 1")
		}
		// Nor does it have row locks or isolation levels: it serializes every transaction.
		if sql := tx.Statement.SQL.String(); strings.HasPrefix(sql, "WITH policy AS MATERIALIZED") {
			tx.Statement.SQL.Reset()
			_, _ = strings.NewReplacer(" FOR SHARE", "", "current_setting('transaction_isolation')", "'read committed'").
				WriteString(&tx.Statement.SQL, sql)
		}
	}))
	// Nor jsonb operators: an enforcing STAGE reads which boot holds an attempt with one.
	holder := func(tx *gorm.DB) {
		callbacks.BuildQuerySQL(tx)
		if sql := tx.Statement.SQL.String(); strings.Contains(sql, "::jsonb #>>") {
			tx.Statement.SQL.Reset()
			tx.Statement.SQL.WriteString(bootHolder.ReplaceAllString(sql, "json_extract(CAST(${1}attempt AS TEXT), '$$.Holder.$2')"))
		}
	}
	require.NoError(t, api.RDB.Database.Callback().Query().Before("gorm:query").Register("test:boot_holder", holder))
	require.NoError(t, api.RDB.Database.Callback().Row().Before("gorm:row").Register("test:boot_holder", holder))
	installReleasedCommandOwner(t, db, 17, 3)
	releaseForTest(t, api, 17, 3)
	now := time.Now().UTC()
	require.NoError(t, db.Create(&commandControlFloor{TenantId: "acme", Generation: 7, CoverageEpoch: 4,
		Presence: control.FloorPresent, ObservedAt: now, SyncedAt: &now}).Error)
	api.commandBoundary = func(row *controljournal.Row, active control.Activation, stamp control.PolicyStamp) control.Action {
		require.True(t, active.Verified)
		require.Equal(t, control.ModeEnforce, active.Mode)
		require.Equal(t, active.PolicyStamp, stamp)
		require.Equal(t, row.TenantId, stamp.Tenant)
		api.ControlJournal.BoundaryFor(row, active, stamp)
		row.Mode = active.Mode
		switch row.Decision.Result {
		case control.OutcomeAdmitted:
			return control.ActionContinue
		case control.OutcomeWouldRefuse:
			return control.ActionRefuse
		default:
			return control.ActionDefer
		}
	}
	api.ControlEvidence = readerFunc(func(_ context.Context, devices []string) (ControlEvidenceAnswer, error) {
		decisions := make(map[string]control.Decision)
		for _, device := range devices {
			now := time.Now().UTC()
			v := commandControlVerdict{ReadAt: now, RefreshAfter: now.Add(time.Second), Generation: 7, CoverageEpoch: 4,
				Decision: control.Decision{Result: control.OutcomeAdmitted, Reason: control.ReasonNone}}
			stampReadinessDecision(&v)
			if device == "held" {
				v.Decision.Result, v.Decision.Reason, v.Decision.ClaimToken = control.OutcomeWouldRefuse, control.ReasonControlHold, "hold"
			}
			decisions[device] = v.Decision
		}
		return ControlEvidenceAnswer{Decisions: decisions}, nil
	})
	return api, context.WithValue(ctx, dispatchClaimKey{}, predecessorClaim{})
}

func TestControlBeforeEnqueue(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	var refusal *EnqueueRejected
	req := &CommandCreateRequest{Token: "one", DeviceToken: "held", Name: "reboot"}
	_, err := api.CreateCommand(ctx, req)
	require.ErrorAs(t, err, &refusal)
	require.Equal(t, control.CodeControlHold, string(refusal.Code))
	req.Cause = ruleCause()
	_, err = api.CreateCommand(as(tenantCtx(), serviceSubjectClaims()), req)
	require.ErrorAs(t, err, &refusal)
	_, err = api.CreateCommandBatch(ctx, batchRequest("bulk", []string{"free", "held"}))
	require.ErrorAs(t, err, &refusal)

	var count int64
	require.NoError(t, api.RDB.DB(ctx).Model(&CommandBatch{}).Count(&count).Error)
	require.Zero(t, count, "strict admission must roll back the batch")
	api.ServiceWriter = "service:command-delivery"
	api.GroupTargetResolver = &pagingResolver{members: []string{"held"}}
	_, err = api.CreateCampaign(ctx, cronRequest("nightly", "0 20 * * *"))
	require.NoError(t, err)
	tick(t, api, at("2026-06-21T22:00:00Z"), "plan")
	tick(t, api, at("2026-06-22T00:00:30Z"), "fire")
	require.Equal(t, string(ElementRefused), elementOf(t, api, "nightly", "held").Status)
	require.NoError(t, api.RDB.DB(ctx).Model(&Command{}).Count(&count).Error)
	require.Zero(t, count)
	var batch CommandBatch
	require.NoError(t, api.RDB.DB(ctx).Take(&batch).Error)
	require.Zero(t, batch.Accepted)
	req.Cause, req.DeviceToken = nil, "free"
	_, err = api.CreateCommand(ctx, req)
	require.NoError(t, err)
	api.ControlEvidence = nil
	req.Token = "missing"
	_, err = api.CreateCommand(ctx, req)
	require.ErrorIs(t, err, errControlDeferred)
}

func TestPartialControlAdmissionBeforeCeiling(t *testing.T) {
	api, _ := commandActivationFixture(t)
	api.DefaultHeldCommandCeiling = 1
	ctx := machineryCtx(tenantCtx())
	req := batchRequest("partial", []string{"held", "free", "overflow"})
	req.AllowPartial = true
	var acct batchAccounting
	batch, err := api.decideCommandBatch(ctx, req, control.ClassSchedule, &acct, nil, nil)
	require.NoError(t, err)
	require.Equal(t, 1, batch.Accepted)
	require.Equal(t, 1, acct.accepted)
	require.Equal(t, 2, acct.refusalTotal)
	require.Equal(t, 1, acct.refusals[refusalRecord{control.CodeControlHold, boundNone}])
	require.Len(t, decodeRefusalCounts(t, batch), 2)
	written := commandsOf(t, api, ctx, batch.Token)
	require.Len(t, written, 1)
	require.Equal(t, "free", written[0].DeviceToken)
}

func TestCampaignRecoversEnforcedDecision(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	api.ServiceWriter = "service:original"
	api.GroupTargetResolver = &pagingResolver{members: []string{"held", "free"}}
	recoverer := &Api{RDB: api.RDB, ServiceWriter: "service:recoverer"}
	recoverer.commandBoundary = func(row *controljournal.Row, active control.Activation, stamp control.PolicyStamp) control.Action {
		if !active.Verified {
			return control.ActionDefer
		}
		return api.commandBoundary(row, active, stamp)
	}
	recoverer.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	t.Cleanup(func() { _ = recoverer.ControlJournal.Close(context.Background()) })
	_, err := api.CreateCampaign(ctx, cronRequest("nightly", "0 20 * * *"))
	require.NoError(t, err)
	tick(t, api, at("2026-06-21T22:00:00Z"), "plan")
	due := at("2026-06-22T00:00:30Z")
	db := api.RDB.DB(ctx)
	var token string
	api.campaignBatchCommittedHook = func(batch *CommandBatch) {
		member := elementOf(t, api, "nightly", "free")
		require.Equal(t, string(ElementClaimed), member.Status)
		commands := commandsOf(t, api, ctx, batch.Token)
		require.Len(t, commands, 1)
		require.Equal(t, "free", commands[0].DeviceToken)
		token = commands[0].Token
		require.NoError(t, db.Model(&controljournal.Policy{}).Where("tenant_id = ?", "acme").UpdateColumn("revision", 4).Error)
		require.NoError(t, recoverer.settleTokenedClaims(ctx, member.CampaignId, batch.Token, SkipMissed, nil, due))
	}
	tick(t, api, due, "fire")
	require.Equal(t, string(ElementDispatched), elementOf(t, api, "nightly", "free").Status)
	held := elementOf(t, api, "nightly", "held")
	require.Equal(t, string(ElementRefused), held.Status)
	require.Equal(t, control.CodeControlHold, held.Reason.String)
	require.NoError(t, recoverer.ControlJournal.Close(ctx))
	var rows []controljournal.Row
	require.NoError(t, db.Where("stage = ?", controljournal.StageCampaignFiring).Order("device").Find(&rows).Error)
	require.Len(t, rows, 2)
	for _, row := range rows {
		require.Equal(t, control.ModeEnforce, row.Mode)
		require.EqualValues(t, 3, row.PolicyRevision)
		require.Equal(t, "DECISION", row.PolicyRevisionSource)
		require.Equal(t, api.ServiceWriter, row.Writer)
	}
	require.NotEmpty(t, token)
	require.Equal(t, token, rows[0].RelatedEffectID)
	require.Equal(t, control.OutcomeAdmitted, rows[0].Decision.Result)
	require.Equal(t, control.ActionContinue, rows[0].Action)
	require.Empty(t, rows[1].RelatedEffectID)
	require.Equal(t, control.ActionRefuse, rows[1].Action)
	require.Equal(t, "hold", rows[1].Decision.ClaimToken)
}

// Intercept only the PostgreSQL lock. The transaction and evidence reads
// still run on SQLite, so an unavailable lock must stop the actual claim.
func TestCoverageLockPrecedesPeerRead(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	cmd := enqueueFor(t, api, ctx, "lock", "pump")
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
	api.syncDispatchGroup(ctx, "acme", cmd.Name, dispatchControlEffect(*cmd), []Command{*cmd},
		dispatchScanCapture{placement: api.RDB.EvidencePlacementOf(ctx), incarnation: rdb.TenantIncarnation{Known: true}, at: time.Now()})
	db := api.RDB.Database
	db.Dialector = admissionDialect{db.Dialector}
	locked := false
	require.NoError(t, db.Callback().Raw().Replace("gorm:raw", func(tx *gorm.DB) {
		if tx.Statement.SQL.String() == sharedOwnerFence {
			return
		}
		require.Equal(t, "SELECT pg_advisory_xact_lock(hashtext(?), hashtext(?))", tx.Statement.SQL.String())
		require.Equal(t, []any{"acme", "pump"}, tx.Statement.Vars)
		locked = true
		tx.AddError(context.DeadlineExceeded)
	}))
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:coverage", func(tx *gorm.DB) {
		if _, peers := tx.Statement.Dest.(*[]commandControlVerdict); peers {
			t.Error("read peers without acquiring the coverage lock")
		}
	}))
	_, won, err := api.MarkSent(ctx, cmd.ID)
	require.True(t, locked)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.False(t, won)
	require.Equal(t, CommandQueued.String(), loadOrFail(t, api, ctx, cmd.ID).Status)
}

func TestDispatchNonceIsTransactionLocal(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	cmd := enqueueFor(t, api, ctx, "claim", "pump")
	journal := controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	api.ControlJournal = journal
	t.Cleanup(func() { _ = journal.Close(context.Background()) })
	api.syncDispatchGroup(ctx, "acme", cmd.Name, dispatchControlEffect(*cmd), []Command{*cmd},
		dispatchScanCapture{placement: api.RDB.EvidencePlacementOf(ctx), incarnation: rdb.TenantIncarnation{Known: true}, at: time.Now()})
	require.NoError(t, journal.Close(ctx))
	api.ControlJournal = nil
	db := api.RDB.Database
	db.Dialector = admissionDialect{db.Dialector}
	var marked string
	var connection gorm.ConnPool
	require.NoError(t, db.Callback().Raw().Replace("gorm:raw", func(tx *gorm.DB) {
		switch tx.Statement.SQL.String() {
		case sharedOwnerFence:
		case "SELECT pg_advisory_xact_lock(hashtext(?), hashtext(?))":
			connection = tx.Statement.ConnPool
		case "SELECT set_config('dc.dispatch_nonce', ?, true)":
			require.Same(t, connection, tx.Statement.ConnPool)
			marked = tx.Statement.Vars[0].(string)
		default:
			t.Fatalf("unexpected statement %s", tx.Statement.SQL.String())
		}
	}))
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:writer", func(tx *gorm.DB) {
		require.Same(t, connection, tx.Statement.ConnPool)
		require.NotEmpty(t, marked)
	}))
	nonce, won, err := api.MarkSent(ctx, cmd.ID)
	require.NoError(t, err)
	require.True(t, won)
	require.Equal(t, nonce, marked)
}

func TestControlActivationRaceAndPrepare(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	db := api.RDB.DB(ctx)
	reader := api.ControlEvidence
	api.ControlEvidence = readerFunc(func(ctx context.Context, devices []string) (ControlEvidenceAnswer, error) {
		require.NoError(t, db.Model(&controljournal.Policy{}).Where("tenant_id = ?", "acme").UpdateColumn("revision", 4).Error)
		return reader.ReadControlEvidence(ctx, devices, "reboot", ControlEffect{})
	})
	req := &CommandCreateRequest{Token: "race", DeviceToken: "pump", Name: "reboot"}
	_, err := api.CreateCommand(ctx, req)
	require.ErrorIs(t, err, errControlDeferred)
	require.NoError(t, db.Create(&controljournal.ActivationStage{TenantId: "acme", PreparedEpoch: 18, PreparedRevision: 4}).Error)
	_, err = api.CreateCommand(ctx, req)
	require.ErrorIs(t, err, errControlDeferred)
}

func TestStampedDispatchClaims(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	cmd, err := api.CreateCommand(ctx, &CommandCreateRequest{Token: "test", DeviceToken: "pump", Name: "reboot"})
	require.NoError(t, err)
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
	db := api.RDB.DB(ctx)
	refresh := func(epoch, revision int64) {
		t.Helper()
		current := loadOrFail(t, api, ctx, cmd.ID)
		api.syncDispatchGroup(ctx, "acme", current.Name, dispatchControlEffect(*current), []Command{*current},
			dispatchScanCapture{placement: api.RDB.EvidencePlacementOf(ctx), incarnation: rdb.TenantIncarnation{Known: true}, at: time.Now().UTC()})
		var v commandControlVerdict
		require.NoError(t, db.Where("command_id = ?", cmd.ID).Take(&v).Error)
		require.Equal(t, &epoch, v.ActivationEpoch)
		require.Equal(t, &revision, v.PolicyRevision)
		require.Equal(t, current.DispatchNonce, v.DispatchNonce)
	}
	_, won, err := api.MarkSent(ctx, cmd.ID)
	require.ErrorIs(t, err, errControlDeferred)
	require.False(t, won)
	_, won, err = api.MarkSentByToken(ctx, cmd.Token)
	require.ErrorIs(t, err, errControlDeferred)
	require.False(t, won)
	claimed, err := api.claimForPull(ctx, cmd, cmd.DeviceToken)
	require.ErrorIs(t, err, errControlDeferred)
	require.Nil(t, claimed)
	require.Equal(t, CommandQueued.String(), loadOrFail(t, api, ctx, cmd.ID).Status)
	refresh(17, 3)
	// A different point on this device can observe newer group membership
	// while the floor is unchanged.
	var peer commandControlVerdict
	require.NoError(t, db.Where("command_id = ?", cmd.ID).Take(&peer).Error)
	peer.CommandId++
	peer.Point = "other"
	peer.Decision.DeviceCoverage.Generation++
	require.NoError(t, db.Create(&peer).Error)
	_, won, err = api.MarkSent(ctx, cmd.ID)
	require.ErrorIs(t, err, errControlDeferred)
	require.False(t, won)
	require.NoError(t, db.Where("command_id = ?", peer.CommandId).Delete(&commandControlVerdict{}).Error)
	policy := db.Model(&controljournal.Policy{}).Where("tenant_id = ?", "acme")
	require.NoError(t, policy.UpdateColumn("activation_epoch", 18).Error)
	installReleasedCommandOwner(t, db, 18, 3)
	_, won, err = api.MarkSent(ctx, cmd.ID)
	require.ErrorIs(t, err, errControlDeferred)
	require.False(t, won)
	refresh(18, 3)
	require.NoError(t, policy.UpdateColumn("revision", 4).Error)
	installReleasedCommandOwner(t, db, 18, 4)
	_, won, err = api.MarkSentByToken(ctx, cmd.Token)
	require.ErrorIs(t, err, errControlDeferred)
	require.False(t, won)
	refresh(18, 4)
	var held commandControlVerdict
	require.NoError(t, db.Where("command_id = ?", cmd.ID).Take(&held).Error)
	held.Decision.Result, held.Decision.Reason, held.Decision.ClaimToken = control.OutcomeWouldRefuse, control.ReasonControlHold, "hold"
	require.NoError(t, db.Model(&held).Where("command_id = ?", cmd.ID).Select("decision").Updates(&held).Error)
	_, won, err = api.MarkSentByToken(ctx, cmd.Token)
	var refused *EnqueueRejected
	require.ErrorAs(t, err, &refused)
	require.False(t, won)
	refresh(18, 4)
	nonce, won, err := api.MarkSent(ctx, cmd.ID)
	require.NoError(t, err)
	require.True(t, won)
	require.NoError(t, api.CheckDispatchHandoff(ctx, cmd, nonce))
	require.ErrorIs(t, api.CheckDispatchHandoff(ctx, cmd, "stale"), errControlDeferred)
	_, won, err = api.ConfirmDispatch(ctx, cmd.Token, nonce)
	require.ErrorIs(t, err, errControlDeferred, "a queued verdict cannot rotate a SENT nonce")
	require.False(t, won)
	refresh(18, 4)
	require.NoError(t, api.CheckDispatchHandoff(ctx, cmd, nonce), "the worker refreshed the winning SENT nonce")
	require.NoError(t, db.Where("command_id = ?", cmd.ID).Take(&held).Error)
	held.Decision.Result, held.Decision.Reason, held.Decision.ClaimToken = control.OutcomeWouldRefuse, control.ReasonControlHold, "hold"
	require.NoError(t, db.Model(&held).Where("command_id = ?", cmd.ID).Select("decision").Updates(&held).Error)
	require.ErrorAs(t, api.CheckDispatchHandoff(ctx, cmd, nonce), &refused)
	refresh(18, 4)
	// A guard may still refuse the locked nonce, e.g. when evidence
	// expires between Go admission and the SQL check. Keep it retryable.
	require.NoError(t, db.Exec(`CREATE TRIGGER wait_for_verdict BEFORE UPDATE ON commands
WHEN OLD.status = 'SENT' BEGIN SELECT RAISE(IGNORE); END`).Error)
	_, won, err = api.ConfirmDispatch(ctx, cmd.Token, nonce)
	require.ErrorIs(t, err, errControlDeferred)
	require.False(t, won)
	require.NoError(t, db.Exec("DROP TRIGGER wait_for_verdict").Error)
	next, won, err := api.ConfirmDispatch(ctx, cmd.Token, nonce)
	require.NoError(t, err)
	require.True(t, won)
	require.NotEqual(t, nonce, next)
	require.NoError(t, api.DeferClaim(ctx, cmd.ID, nonce))
	require.Equal(t, CommandSent.String(), loadOrFail(t, api, ctx, cmd.ID).Status)
	_, won, err = api.ConfirmDispatch(ctx, cmd.Token, nonce)
	require.NoError(t, err)
	require.False(t, won)
	sent := loadOrFail(t, api, ctx, cmd.ID)
	claimed, err = api.claimForPull(ctx, sent, sent.DeviceToken)
	require.ErrorIs(t, err, errControlDeferred)
	require.Nil(t, claimed)
	require.Equal(t, sent.DeliveryAttempts, loadOrFail(t, api, ctx, cmd.ID).DeliveryAttempts)
	refresh(18, 4)
	claimed, err = api.claimForPull(ctx, sent, sent.DeviceToken)
	require.NoError(t, err)
	require.NotNil(t, claimed)
	require.NotEqual(t, next, claimed.DispatchNonce.String)
	require.Equal(t, loadOrFail(t, api, ctx, cmd.ID).DispatchNonce, claimed.DispatchNonce)
	require.EqualValues(t, 1, claimed.DeliveryAttempts.Int32)
	require.NoError(t, api.ControlJournal.Close(context.Background()))
	var rows []controljournal.Row
	require.NoError(t, db.Where("stage = ?", controljournal.StageCommandDispatch).Find(&rows).Error)
	require.Len(t, rows, 3)
	for _, row := range rows {
		require.EqualValues(t, 4, row.PolicyRevision)
		require.Equal(t, "DECISION", row.PolicyRevisionSource)
	}
}

func TestPullKeepsAdmittedCommands(t *testing.T) {
	for _, order := range [][]string{{"free", "missing"}, {"held", "free"}} {
		t.Run(order[0], func(t *testing.T) {
			api, ctx := commandActivationFixture(t)
			api.PullChannels = pullResolver{pull: map[string]bool{"d": true}}
			for _, token := range order {
				enqueuePull(t, api, ctx, token, nil, ptr(int32(1)))
			}
			db := api.RDB.DB(ctx)
			var commands []Command
			require.NoError(t, db.Order("id").Find(&commands).Error)
			require.Len(t, commands, 2)
			api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
			t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
			api.syncDispatchGroup(ctx, "acme", "reboot", dispatchControlEffect(commands[0]), commands,
				dispatchScanCapture{placement: api.RDB.EvidencePlacementOf(ctx), incarnation: rdb.TenantIncarnation{Known: true}, at: time.Now()})
			if order[0] == "held" {
				var v commandControlVerdict
				require.NoError(t, db.Where("token = ?", "held").Take(&v).Error)
				v.Decision.Result, v.Decision.Reason, v.Decision.ClaimToken = control.OutcomeWouldRefuse, control.ReasonControlHold, "hold"
				require.NoError(t, db.Model(&v).Where("token = ?", "held").Select("decision").Updates(&v).Error)
			} else {
				require.NoError(t, db.Where("token = ?", "missing").Delete(&commandControlVerdict{}).Error)
			}
			limit := 2
			if order[0] == "held" {
				limit = 1
			}
			got, err := api.PullCommands(ctx, "d", limit)
			require.NoError(t, err)
			require.Len(t, got, 1)
			require.Equal(t, "free", got[0].Command.Token)
			require.Equal(t, 1, got[0].Attempt)
			var skipped Command
			require.NoError(t, db.Where("token <> ?", "free").Take(&skipped).Error)
			require.Equal(t, CommandQueued.String(), skipped.Status)
			require.Zero(t, skipped.DeliveryAttempts.Int32)
			require.NoError(t, api.ControlJournal.Close(ctx))
			var rows []controljournal.Row
			require.NoError(t, db.Where("stage = ?", controljournal.StageCommandDispatch).Find(&rows).Error)
			require.Len(t, rows, 1)
			require.Equal(t, "free/"+got[0].Command.DispatchNonce.String, rows[0].EffectID)
		})
	}
}

func heldPullPage(t *testing.T, size int, includeFree bool) (*Api, context.Context) {
	t.Helper()
	api, ctx := commandActivationFixture(t)
	api.PullChannels = pullResolver{pull: map[string]bool{"d": true}}
	for i := range size {
		enqueuePull(t, api, ctx, fmt.Sprintf("held-%d", i), nil, ptr(int32(1)))
	}
	if includeFree {
		enqueuePull(t, api, ctx, "free", nil, ptr(int32(1)))
	}
	db := api.RDB.DB(ctx)
	var commands []Command
	require.NoError(t, db.Order("id").Find(&commands).Error)
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
	api.syncDispatchGroup(ctx, "acme", "reboot", dispatchControlEffect(commands[0]), commands,
		dispatchScanCapture{placement: api.RDB.EvidencePlacementOf(ctx), incarnation: rdb.TenantIncarnation{Known: true}, at: time.Now()})
	var v commandControlVerdict
	require.NoError(t, db.Where("token = ?", "held-0").Take(&v).Error)
	v.Decision.Result, v.Decision.Reason, v.Decision.ClaimToken = control.OutcomeWouldRefuse, control.ReasonControlHold, "hold"
	require.NoError(t, db.Model(&commandControlVerdict{}).Where("token LIKE ?", "held-%").Select("decision").Updates(&v).Error)
	return api, ctx
}

func TestPullStopsAtInitialBacklog(t *testing.T) {
	synctest.Test(t, checkPullStopsAtInitialBacklog)
}

func checkPullStopsAtInitialBacklog(t *testing.T) {
	api, ctx := heldPullPage(t, MaxPullBatch, false)
	db := api.RDB.DB(ctx)
	appended := false
	// The first page is already materialized and MAX(id) fixed. Give the new
	// command an admitted verdict before the poll asks for its next page.
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:append_after_page", func(tx *gorm.DB) {
		page, ok := tx.Statement.Dest.(*[]*Command)
		if !ok || appended || len(*page) != MaxPullBatch {
			return
		}
		appended = true
		enqueuePull(t, api, ctx, "late", nil, ptr(int32(1)))
		late := commandRow(t, api, ctx, "late")
		api.syncDispatchGroup(ctx, "acme", "reboot", dispatchControlEffect(*late), []Command{*late},
			dispatchScanCapture{placement: api.RDB.EvidencePlacementOf(ctx), incarnation: rdb.TenantIncarnation{Known: true}, at: time.Now()})
	}))
	got, err := api.PullCommands(ctx, "d", 1)
	require.NoError(t, err)
	require.True(t, appended)
	require.Empty(t, got, "current poll crossed its initial maximum ID")
	late := commandRow(t, api, ctx, "late")
	require.Equal(t, CommandQueued.String(), late.Status)
	require.False(t, late.DeliveryAttempts.Valid)
	got, err = api.PullCommands(ctx, "d", 1)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, "late", got[0].Command.Token)
	require.Equal(t, 1, got[0].Attempt)
}

func TestPullPastHeldPage(t *testing.T) {
	// SQLite work must not spend the pull's time budget or age the held verdicts.
	synctest.Test(t, checkPullPastHeldPage)
}

func checkPullPastHeldPage(t *testing.T) {
	api, ctx := heldPullPage(t, 2*MaxPullBatch, true)
	db := api.RDB.DB(ctx)
	got, err := api.PullCommands(ctx, "d", 1)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, "free", got[0].Command.Token)
	require.Equal(t, 1, got[0].Attempt)
	require.EqualValues(t, 1, commandRow(t, api, ctx, "free").DeliveryAttempts.Int32)
	var spent int64
	require.NoError(t, db.Model(&Command{}).Where("delivery_attempts IS NOT NULL").Count(&spent).Error)
	require.EqualValues(t, 1, spent)
}

func admittedPullPair(t *testing.T) (*Api, context.Context, []Command) {
	t.Helper()
	api, ctx := commandActivationFixture(t)
	api.PullChannels = pullResolver{pull: map[string]bool{"d": true}}
	for _, token := range []string{"first", "second"} {
		enqueuePull(t, api, ctx, token, nil, ptr(int32(1)))
	}
	db := api.RDB.DB(ctx)
	var commands []Command
	require.NoError(t, db.Order("id").Find(&commands).Error)
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	api.syncDispatchGroup(ctx, "acme", "reboot", dispatchControlEffect(commands[0]), commands,
		dispatchScanCapture{placement: api.RDB.EvidencePlacementOf(ctx), incarnation: rdb.TenantIncarnation{Known: true}, at: time.Now()})
	require.NoError(t, api.ControlJournal.Close(ctx))
	api.ControlJournal = nil
	return api, ctx, commands
}

func TestPullBoundsBackgroundScan(t *testing.T) {
	api, ctx, _ := admittedPullPair(t)
	// An HTTP client's deadline need not reach the server's request context.
	var deadline time.Time
	require.NoError(t, api.RDB.Database.Callback().Query().Before("gorm:query").Register("test:deadline", func(tx *gorm.DB) {
		if tx.Statement.Table == "control_admission_policies" {
			deadline, _ = tx.Statement.Context.Deadline()
		}
	}))
	start := time.Now()
	got, err := api.PullCommands(ctx, "d", 1)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.True(t, deadline.After(start) && deadline.Before(start.Add(10*time.Second)))
}

func TestPullReservesResponseTime(t *testing.T) {
	api, ctx, commands := admittedPullPair(t)
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	// Block the second candidate's policy read until its database deadline.
	reads := 0
	require.NoError(t, api.RDB.Database.Callback().Query().Before("gorm:query").Register("test:slow", func(tx *gorm.DB) {
		if tx.Statement.Table == "control_admission_policies" {
			reads++
			if reads == 2 {
				<-tx.Statement.Context.Done()
				tx.AddError(tx.Statement.Context.Err())
			}
		}
	}))
	got, err := api.PullCommands(ctx, "d", 2)
	require.NoError(t, ctx.Err(), "the caller already timed out")
	require.NoError(t, err)
	require.Equal(t, 2, reads)
	require.Len(t, got, 1)
	require.Equal(t, "first", got[0].Command.Token)
	require.Equal(t, 1, got[0].Attempt)
	require.False(t, loadOrFail(t, api, ctx, commands[1].ID).DeliveryAttempts.Valid)
}

func TestPullAdmissionFailure(t *testing.T) {
	for _, failure := range []string{"fence", "policy", "stage", "floor", "verdict", "peers", "lock", "nonce"} {
		t.Run(failure, func(t *testing.T) {
			api, ctx, commands := admittedPullPair(t)
			db := api.RDB.Database
			db.Dialector = admissionDialect{db.Dialector}
			hits := 0
			inject := func(tx *gorm.DB, step string) {
				if step == failure {
					hits++
					if hits >= 2 {
						tx.AddError(context.DeadlineExceeded)
					}
				}
			}
			require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:read", func(tx *gorm.DB) {
				switch tx.Statement.Table {
				case "control_admission_policies":
					inject(tx, "policy")
				case "control_activation_stages":
					inject(tx, "stage")
				case "command_control_floors":
					inject(tx, "floor")
				case "command_control_verdicts":
					if _, peers := tx.Statement.Dest.(*[]commandControlVerdict); peers {
						inject(tx, "peers")
					} else {
						inject(tx, "verdict")
					}
				}
			}))
			require.NoError(t, db.Callback().Raw().Replace("gorm:raw", func(tx *gorm.DB) {
				switch tx.Statement.SQL.String() {
				case sharedOwnerFence:
					inject(tx, "fence")
				case "SELECT pg_advisory_xact_lock(hashtext(?), hashtext(?))":
					inject(tx, "lock")
				case "SELECT set_config('dc.dispatch_nonce', ?, true)":
					inject(tx, "nonce")
				default:
					t.Fatalf("unexpected statement %s", tx.Statement.SQL.String())
				}
			}))
			got, err := api.PullCommands(ctx, "d", 2)
			require.NoError(t, err)
			require.Equal(t, 2, hits)
			require.Len(t, got, 1)
			require.Equal(t, "first", got[0].Command.Token)
			_, err = api.PullCommands(ctx, "d", 2)
			require.ErrorIs(t, err, context.DeadlineExceeded)
			require.False(t, loadOrFail(t, api, ctx, commands[1].ID).DeliveryAttempts.Valid)
		})
	}
}

func TestPullNeedsNoPostCommitReload(t *testing.T) {
	api, ctx, commands := admittedPullPair(t)
	db := api.RDB.Database
	reloads := 0
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:reload", func(tx *gorm.DB) {
		if _, single := tx.Statement.Dest.(*Command); single && tx.Statement.ConnPool == db.ConnPool {
			reloads++
			tx.AddError(context.DeadlineExceeded)
		}
	}))
	got, err := api.PullCommands(ctx, "d", 1)
	require.NoError(t, err)
	require.Zero(t, reloads)
	require.Len(t, got, 1)
	require.Equal(t, "first", got[0].Command.Token)
	require.Equal(t, 1, got[0].Attempt)
	require.NotEmpty(t, got[0].Command.DispatchNonce.String)
	_, err = api.loadCommand(ctx, commands[0].ID)
	require.ErrorIs(t, err, context.DeadlineExceeded, "control: reloading the winner must fail")
}

func TestPullKeepsCommittedPrefixOnDatabaseError(t *testing.T) {
	api, ctx, commands := admittedPullPair(t)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Exec(`CREATE TRIGGER fail_second BEFORE UPDATE ON commands
WHEN NEW.status = 'SENT' AND OLD.token = 'second' BEGIN SELECT RAISE(ABORT, 'claim failed'); END`).Error)
	got, err := api.PullCommands(ctx, "d", 2)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, "first", got[0].Command.Token)
	require.Equal(t, 1, got[0].Attempt)
	require.Equal(t, loadOrFail(t, api, ctx, commands[0].ID).DispatchNonce, got[0].Command.DispatchNonce)
	require.False(t, loadOrFail(t, api, ctx, commands[1].ID).DeliveryAttempts.Valid)
	_, err = api.PullCommands(ctx, "d", 2)
	require.ErrorContains(t, err, "claim failed", "surface errors before the first win")
}

func TestPreparedCommandGrantsMustSettle(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	api.commandBoundary = nil // a previous-release writer
	cmd := enqueueFor(t, api, ctx, "outstanding", "pump")
	nonce, won, err := api.MarkSent(ctx, cmd.ID)
	require.NoError(t, err)
	require.True(t, won)
	stamp := control.PolicyStamp{Tenant: "acme", Epoch: 18, Revision: 4}
	require.NoError(t, api.RDB.DB(ctx).Create(&controljournal.ActivationStage{TenantId: "acme", PreparedEpoch: 18, PreparedRevision: 4}).Error)
	_, clear, err := api.CommandGrantsClear(ctx, stamp)
	require.NoError(t, err)
	require.False(t, clear)
	_, won, err = api.ParkClaim(ctx, cmd.Token, nonce)
	require.NoError(t, err)
	require.True(t, won)
	_, clear, err = api.CommandGrantsClear(ctx, stamp)
	require.NoError(t, err)
	require.True(t, clear)
	stamp.Epoch--
	_, clear, err = api.CommandGrantsClear(ctx, stamp)
	require.ErrorIs(t, err, errControlDeferred)
	require.False(t, clear)
}

func TestCommandDrainRequiresTableLock(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	stamp := control.PolicyStamp{Tenant: "acme", Epoch: 18, Revision: 4}
	db := api.RDB.Database
	require.NoError(t, api.RDB.DB(ctx).Create(&controljournal.ActivationStage{TenantId: "acme", PreparedEpoch: 18, PreparedRevision: 4}).Error)
	db.Dialector = admissionDialect{db.Dialector}
	require.NoError(t, db.Callback().Raw().Replace("gorm:raw", func(tx *gorm.DB) {
		require.Equal(t, `LOCK TABLE "command-delivery".commands IN SHARE MODE`, tx.Statement.SQL.String())
		tx.AddError(context.DeadlineExceeded)
	}))
	_, clear, err := api.CommandGrantsClear(ctx, stamp)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.False(t, clear)
}
