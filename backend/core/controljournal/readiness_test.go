// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	putest "github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestRouteSubjectCountsWithoutReadingAWholeFleet(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	type holder struct {
		ID    uint
		Token string
	}
	require.NoError(t, db.AutoMigrate(&holder{}))
	for _, tc := range []struct {
		add  int
		want string
	}{{0, ""}, {1, "setting: 1"}, {routeCountLimit - 2, "setting: 999"}, {1, "setting: 1000 or more"}, {5, "setting: 1000 or more"}} {
		if tc.add > 0 {
			rows := make([]holder, tc.add)
			for i := range rows {
				rows[i].Token = "customer-chosen"
			}
			require.NoError(t, db.CreateInBatches(rows, 100).Error)
		}
		got, err := RouteSubject("setting", db.Model(&holder{}))
		require.NoError(t, err)
		require.Equal(t, tc.want, got)
	}
	require.NoError(t, db.Migrator().DropTable(&holder{}))
	_, err = RouteSubject("setting", db.Model(&holder{}))
	require.Error(t, err, "an unreadable store must not read as no route")
}

// The area is formatted into the statement, so only the two owners may name one.
func TestProveComponentsAcceptsOnlyTheOwners(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	part := RouteComponentEvidence{Route: "HTTP_PULL", Part: "TYPES_CLOSED"}
	for _, area := range []string{DeviceManagement, CommandDelivery} {
		require.NoError(t, new(ReadinessEvidence).ProveComponents(db, area, part))
	}
	for _, area := range []string{"", UserManagement, UpdateManagement, `device-management".x; --`} {
		require.ErrorContains(t, new(ReadinessEvidence).ProveComponents(db, area, part), "unknown owner", area)
	}
}

func TestWriterCapabilities(t *testing.T) {
	t.Setenv("DC_POD_UID", "pod")
	probe := ReadinessProbe("acme")
	require.Equal(t, int32(3), probe.WriterProtocol)
	require.False(t, probe.CanEnforce)
	require.Empty(t, probe.Transports)
	require.Equal(t, "WRITER_ENFORCEMENT_UNAVAILABLE", probe.WriterBlocker(DeviceManagement))
	probe.CanEnforce = true
	require.Empty(t, probe.WriterBlocker(DeviceManagement))
	require.Equal(t, "WRITER_UNVERIFIED", probe.WriterBlocker("other"))
	for _, protocol := range []int32{1, 2} {
		probe.WriterProtocol = protocol
		require.Equal(t, "LIVE_OLD_WRITER", probe.WriterBlocker(DeviceManagement))
	}
	for _, protocol := range []int32{0, 4} {
		probe.WriterProtocol = protocol
		require.Equal(t, "WRITER_PROTOCOL_UNSUPPORTED", probe.WriterBlocker(DeviceManagement))
	}
	probe.WriterProtocol = WriterProtocol
	for _, without := range [][]string{nil, {"unknown"}, {"lwm2m", "http_pull", "sparkplug", "lpwan"}} {
		probe.Transports = without
		require.Equal(t, "WRITER_TRANSPORT_UNSUPPORTED", probe.WriterBlocker(CommandDelivery), without)
	}
	probe.Transports = []string{"mqtt"} // the manifest excludes every other one
	require.Empty(t, probe.WriterBlocker(CommandDelivery))
}

func TestReadinessFloorBindsEverySourceVersion(t *testing.T) {
	floor := control.ClaimFloor{Tenant: "acme", Presence: control.FloorPresent, Group: 1,
		Placement: 2, Incarnation: 3, Generation: 4, CoverageEpoch: 5, ObservedAt: time.Now()}
	require.Equal(t, "PRESENT/1/2/3/4/5", FloorVersion(floor))
	floor.ObservedAt = time.Time{}
	require.Empty(t, FloorVersion(floor))
}

func TestAssessReadiness(t *testing.T) {
	ledger := ReadinessBlocker{Area: "core", Code: "LEDGER_CONTROL_CLAIMS_UNAVAILABLE"}
	for _, tc := range []struct {
		name, area string
		change     func(*ReadinessEvidence)
		want       ReadinessBlocker
	}{
		{name: "clean observations"},
		{"armed DM", DeviceManagement, func(e *ReadinessEvidence) { e.Guard = GuardArmed }, ReadinessBlocker{}},
		{"armed CD", CommandDelivery, func(e *ReadinessEvidence) { e.Guard = GuardArmed }, ReadinessBlocker{}},
		{"missing guard", DeviceManagement, func(e *ReadinessEvidence) { e.Guard = GuardMissing },
			ReadinessBlocker{Area: DeviceManagement, Code: "DATABASE_GUARD_MISSING"}},
		{"incorrect guard", CommandDelivery, func(e *ReadinessEvidence) { e.Guard = GuardIncorrect },
			ReadinessBlocker{Area: CommandDelivery, Code: "DATABASE_GUARD_INCORRECT"}},
		{"missing shared attribute", DeviceManagement, func(e *ReadinessEvidence) { e.Paths = []string{BulkAttribute} },
			ReadinessBlocker{Area: DeviceManagement, Code: "PATH_OBSERVATION_MISSING", Subject: SharedAttribute}},
		{"missing bulk attribute", DeviceManagement, func(e *ReadinessEvidence) { e.Paths = []string{SharedAttribute} },
			ReadinessBlocker{Area: DeviceManagement, Code: "PATH_OBSERVATION_MISSING", Subject: BulkAttribute}},
		{"missing enqueue", CommandDelivery, func(e *ReadinessEvidence) {
			e.Paths = []string{string(StageCommandDispatch), string(StageCampaignFiring)}
		},
			ReadinessBlocker{Area: CommandDelivery, Code: "PATH_OBSERVATION_MISSING", Subject: string(StageCommandEnqueue)}},
		{"missing dispatch", CommandDelivery, func(e *ReadinessEvidence) {
			e.Paths = []string{string(StageCommandEnqueue), string(StageCampaignFiring)}
		},
			ReadinessBlocker{Area: CommandDelivery, Code: "PATH_OBSERVATION_MISSING", Subject: string(StageCommandDispatch)}},
		{"missing campaign", CommandDelivery, func(e *ReadinessEvidence) {
			e.Paths = []string{string(StageCommandEnqueue), string(StageCommandDispatch)}
		},
			ReadinessBlocker{Area: CommandDelivery, Code: "PATH_OBSERVATION_MISSING", Subject: string(StageCampaignFiring)}},
		{"stale policy floor", DeviceManagement, func(e *ReadinessEvidence) { e.PolicyRevision = "2" },
			ReadinessBlocker{Area: DeviceManagement, Code: "POLICY_FLOOR_STALE"}},
		{"missing policy floor", CommandDelivery, func(e *ReadinessEvidence) { e.PolicyRevision = "" },
			ReadinessBlocker{Area: CommandDelivery, Code: "POLICY_FLOOR_STALE"}},
		{"stale claim floor", CommandDelivery, func(e *ReadinessEvidence) { e.FloorCurrent = false },
			ReadinessBlocker{Area: CommandDelivery, Code: "CLAIM_FLOOR_STALE"}},
		{"different claim floor", CommandDelivery, func(e *ReadinessEvidence) { e.Floor = "older generation" },
			ReadinessBlocker{Area: CommandDelivery, Code: "CLAIM_FLOOR_STALE"}},
		{"stale command verdict", CommandDelivery, func(e *ReadinessEvidence) { e.VerdictsCurrent = false },
			ReadinessBlocker{Area: CommandDelivery, Code: "COMMAND_VERDICT_STALE"}},
		{"device-management floor not raised", DeviceManagement, func(e *ReadinessEvidence) { e.WriterFloorRaised = false },
			ReadinessBlocker{Area: DeviceManagement, Code: "WRITER_FLOOR_NOT_RAISED"}},
		{"command-delivery floor not raised", CommandDelivery, func(e *ReadinessEvidence) { e.WriterFloorRaised = false },
			ReadinessBlocker{Area: CommandDelivery, Code: "WRITER_FLOOR_NOT_RAISED"}},
		{"wrong tenant", CommandDelivery, func(e *ReadinessEvidence) { e.Tenant = "another" },
			ReadinessBlocker{Area: CommandDelivery, Code: "STORE_EVIDENCE_UNAVAILABLE"}},
		{"missing DM evidence", DeviceManagement, nil, ReadinessBlocker{Area: DeviceManagement, Code: "STORE_EVIDENCE_UNAVAILABLE"}},
		{"missing CD evidence", CommandDelivery, nil, ReadinessBlocker{Area: CommandDelivery, Code: "STORE_EVIDENCE_UNAVAILABLE"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			evidence := map[string]ReadinessEvidence{
				DeviceManagement: {Tenant: "acme", Guard: GuardDormant, Paths: []string{SharedAttribute, BulkAttribute}, PolicyRevision: "3", WriterFloorRaised: true, Floor: "floor"},
				CommandDelivery: {Tenant: "acme", Guard: GuardDormant, PolicyRevision: "3", WriterFloorRaised: true, Floor: "floor",
					Paths:        []string{string(StageCommandEnqueue), string(StageCommandDispatch), string(StageCampaignFiring)},
					FloorCurrent: true, VerdictsCurrent: true},
			}
			want := []ReadinessBlocker{}
			if tc.change != nil {
				owner := evidence[tc.area]
				tc.change(&owner)
				evidence[tc.area] = owner
			} else if tc.area != "" {
				delete(evidence, tc.area)
			}
			if tc.want.Code != "" {
				want = append(want, tc.want)
			}
			require.Equal(t, want, AssessReadiness("acme", "3", evidence, nil))
			require.Equal(t, append([]ReadinessBlocker{ledger}, want...), assessReadiness("acme", "3", evidence, nil, false))
		})
	}
}

func TestReadinessPathRequiresCommittedTenantShadowObservation(t *testing.T) {
	db := putest.NewSQLiteDB(t, &Row{})
	now := time.Now().UTC()
	base := Row{TenantId: "acme", Stage: StageAttributeObservation, EffectID: "effect", Point: "shared",
		Kind: control.KindDirect, Mode: control.ModeShadow, Action: control.ActionContinue, Baseline: BaselineCommitted,
		Decision: control.Decision{Result: control.OutcomeWouldRefuse}, InsertedAt: &now}
	other, missing, old, refused := base, base, base, base
	other.TenantId = "other"
	missing.EffectID, missing.Decision.Result = "unknown", control.OutcomeUnknown
	at := now.Add(-retention - time.Second)
	old.EffectID, old.InsertedAt = "old", &at
	refused.EffectID, refused.Action = "refused", "REFUSE"
	require.NoError(t, db.WithContext(core.WithSystemContext(t.Context())).Create(&[]Row{other, missing, old, refused}).Error)
	tx := db.WithContext(core.WithTenant(t.Context(), "acme"))
	check := func(want bool) {
		found, err := ObservedPath(tx, "acme", now, StageAttributeObservation, control.KindDirect, BaselineCommitted)
		require.NoError(t, err)
		require.Equal(t, want, found)
	}
	check(false)
	ahead, beyond := base, base
	aheadAt, beyondAt := now.Add(ReadinessClockSkew/2), now.Add(2*ReadinessClockSkew)
	beyond.EffectID, beyond.InsertedAt = "beyond", &beyondAt
	require.NoError(t, tx.Create(&beyond).Error)
	check(false)
	// A row stamped by a pod clock slightly ahead of the store's still counts.
	ahead.EffectID, ahead.InsertedAt = "ahead", &aheadAt
	require.NoError(t, tx.Create(&ahead).Error)
	check(true)
	require.NoError(t, tx.Where("effect_id = ?", "ahead").Delete(&Row{}).Error)
	check(false)
	require.NoError(t, tx.Create(&base).Error)
	check(true)
}

// A lone command is sent before its verdict exists. The dispatch still passed the
// journalled boundary; one that read no floor proves nothing.
func TestReadinessPathCountsADispatchAheadOfItsVerdict(t *testing.T) {
	now, generation := time.Now().UTC(), int64(1)
	for _, tc := range []struct {
		name       string
		stage      Stage
		result     control.Outcome
		reason     control.Reason
		generation *int64
		want       bool
	}{
		{"verdict not computed yet", StageCommandDispatch, control.OutcomeWouldDefer, control.ReasonVerdictExpired, &generation, true},
		{"floor late", StageCommandDispatch, control.OutcomeWouldDefer, control.ReasonFloorStale, &generation, true},
		{"floor never read", StageCommandDispatch, control.OutcomeWouldDefer, control.ReasonFloorStale, nil, false},
		{"floor uninitialized", StageCommandDispatch, control.OutcomeWouldDefer, control.ReasonFloorUninitialized, &generation, false},
		{"unknown", StageCommandDispatch, control.OutcomeUnknown, control.ReasonVerdictExpired, &generation, false},
		{"another stage", StageCommandEnqueue, control.OutcomeWouldDefer, control.ReasonVerdictExpired, &generation, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := putest.NewSQLiteDB(t, &Row{}).WithContext(core.WithTenant(t.Context(), "acme"))
			require.NoError(t, tx.Create(&Row{TenantId: "acme", Stage: tc.stage, EffectID: "effect", Point: "reboot",
				Kind: control.KindDirect, Mode: control.ModeShadow, Action: control.ActionContinue, Baseline: BaselineCommitted,
				Decision: control.Decision{Result: tc.result, Reason: tc.reason, Generation: tc.generation}, InsertedAt: &now}).Error)
			found, err := ObservedPath(tx, "acme", now, tc.stage, "", BaselineCommitted)
			require.NoError(t, err)
			require.Equal(t, tc.want, found)
		})
	}
}

func TestReadinessReadsRunOneAtATimeAndSpaced(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var j Journal
		start := time.Now()
		release, err := j.admitReadiness(t.Context())
		require.NoError(t, err)
		require.Zero(t, time.Since(start), "the first read does not wait")
		var order []int
		for i := range 3 {
			go func() {
				release, err := j.admitReadiness(t.Context())
				require.NoError(t, err)
				order = append(order, i)
				require.Equal(t, time.Duration(i+1)*(ReadinessSpacing+100*time.Millisecond), time.Since(start))
				time.Sleep(100 * time.Millisecond)
				release()
			}()
			synctest.Wait()
		}
		time.Sleep(100 * time.Millisecond)
		release()
		time.Sleep(5 * time.Second)
		synctest.Wait()
		require.Equal(t, []int{0, 1, 2}, order, "in the order they came")
	})
}

// A read that gets no turn is refused in time, and does not keep the turn or a place.
func TestReadinessWaitIsBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var j Journal
		release, err := j.admitReadiness(t.Context())
		require.NoError(t, err)
		start := time.Now()
		var refused atomic.Int32
		for range readinessQueue {
			go func() {
				_, err := j.admitReadiness(t.Context())
				require.ErrorIs(t, err, ErrReadinessBusy)
				require.Equal(t, ReadinessWait, time.Since(start))
				refused.Add(1)
			}()
		}
		synctest.Wait()
		_, err = j.admitReadiness(t.Context())
		require.ErrorIs(t, err, ErrReadinessBusy)
		require.Zero(t, time.Since(start), "a full queue refuses at once")
		time.Sleep(ReadinessWait + time.Millisecond)
		require.EqualValues(t, readinessQueue, refused.Load())
		release()
		gone, cancel := context.WithTimeout(t.Context(), ReadinessSpacing/2)
		defer cancel()
		_, err = j.admitReadiness(gone)
		require.ErrorIs(t, err, ErrReadinessBusy, "the caller's own deadline ends the wait")
		release, err = j.admitReadiness(t.Context())
		require.NoError(t, err)
		release()
	})
}

type readinessTransactionBeginner struct {
	gorm.ConnPool
	options *sql.TxOptions
	err     error
}

func (p *readinessTransactionBeginner) BeginTx(_ context.Context, options *sql.TxOptions) (*sql.Tx, error) {
	p.options = options
	return nil, p.err
}

func TestReadReadinessRequestsReadOnlyTransaction(t *testing.T) {
	t.Setenv("DC_POD_UID", "writer-pod")
	pool := &readinessTransactionBeginner{err: errors.New("begin refused by test pool")}
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{DisableAutomaticPing: true})
	require.NoError(t, err)
	j := &Journal{db: &rdb.RdbManager{Database: db}}
	ctx := core.WithTenant(t.Context(), "acme")
	evidence, err := j.ReadReadiness(ctx, "acme", GuardContract{}, func(*gorm.DB, time.Time, *ReadinessEvidence) error {
		t.Fatal("readiness ran without a transaction")
		return nil
	})
	require.ErrorIs(t, err, pool.err)
	require.Equal(t, "writer-pod", evidence.WriterUID)
	require.Equal(t, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, pool.options)
}

func TestReadinessEvidenceRequiresUserManagementService(t *testing.T) {
	t.Setenv("DC_POD_UID", "writer-pod")
	for _, tc := range []struct {
		name, tokenType, subject string
		binding                  *auth.ReadinessBinding
		allowed                  bool
	}{
		{"local issuer", auth.TokenTypeService, auth.ReadinessCaller, &auth.ReadinessBinding{Tenant: "acme", Area: DeviceManagement, WriterUID: "writer-pod"}, true},
		{"spoofed subject", auth.TokenTypeService, auth.ReadinessCaller, nil, false},
		{"legacy subject", auth.TokenTypeService, "user-management", nil, false},
		{"wrong tenant", auth.TokenTypeService, auth.ReadinessCaller, &auth.ReadinessBinding{Tenant: "other", Area: DeviceManagement, WriterUID: "writer-pod"}, false},
		{"wrong area", auth.TokenTypeService, auth.ReadinessCaller, &auth.ReadinessBinding{Tenant: "acme", Area: CommandDelivery, WriterUID: "writer-pod"}, false},
		{"wrong pod", auth.TokenTypeService, auth.ReadinessCaller, &auth.ReadinessBinding{Tenant: "acme", Area: DeviceManagement, WriterUID: "other-pod"}, false},
		{"wrong tier", auth.TokenTypeIdentity, auth.ReadinessCaller, &auth.ReadinessBinding{Tenant: "acme", Area: DeviceManagement, WriterUID: "writer-pod"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claims := &auth.Claims{TokenType: tc.tokenType, Readiness: tc.binding}
			claims.Subject = tc.subject
			ctx := core.WithTenant(auth.WithClaims(t.Context(), claims), "acme")
			tenant, err := AuthorizeReadinessEvidence(ctx, DeviceManagement)
			if tc.allowed {
				require.NoError(t, err)
				require.Equal(t, "acme", tenant)
			} else {
				require.ErrorIs(t, err, auth.ErrForbidden)
			}
		})
	}
}

func TestReadinessEvidencePreservesScopedRefusal(t *testing.T) {
	claims := &auth.Claims{TokenType: auth.TokenTypeAccess, ScopeAnchors: []string{"customer:anchor"}}
	ctx := core.WithTenant(auth.WithClaims(t.Context(), claims), "acme")
	_, err := AuthorizeReadinessEvidence(ctx, DeviceManagement)
	require.ErrorIs(t, err, auth.ErrScopeUnsupported)
}

// Exercise the prepared-column predicate without a PostgreSQL server. Identity
// columns have no default expression, so atthasdef is false in all three cases.
func TestPreparedStampsRequireExplicitValues(t *testing.T) {
	db := putest.NewSQLiteDB(t, &Row{})
	dry := db.Session(&gorm.Session{DryRun: true, Initialized: true})
	_, err := GuardContract{}.Inspect(dry)
	require.ErrorIs(t, err, gorm.ErrDryRunModeUnsupported)
	_, predicate, ok := strings.Cut(dry.Statement.SQL.String(), "FROM prepared WHERE ")
	require.True(t, ok)
	predicate, _, ok = strings.Cut(predicate, ") = 2")
	require.True(t, ok)
	predicate = strings.ReplaceAll(predicate, "::regtype", "")
	for _, identity := range []string{"", "a", "d"} {
		var correct bool
		require.NoError(t, db.Raw("SELECT "+predicate+
			" FROM (SELECT 'bigint' AS atttypid, true AS attnotnull, false AS atthasdef, ? AS attidentity)", identity).
			Row().Scan(&correct))
		require.Equal(t, identity == "", correct, "attidentity = %q", identity)
	}
}

func TestReadinessGuardRequiresDormantCatalogContract(t *testing.T) {
	good := guardCatalog{TriggerPresent: true, TriggerCorrect: true, ConstraintPresent: true,
		ConstraintCorrect: true, EpochPresent: true, EpochCorrect: true, PreparedPresent: true,
		PreparedCorrect: true, PreparedKeyCorrect: true, PreparedCheckCorrect: true, StampsPresent: true, StampsCorrect: true}
	require.Equal(t, GuardDormant, good.status(true))
	armed := good
	armed.TriggerCorrect, armed.Armed = false, true
	require.Equal(t, GuardArmed, armed.status(true))
	for _, tc := range []struct {
		name, want string
		plant      func(*guardCatalog)
	}{
		{"marker default", GuardIncorrect, func(g *guardCatalog) { g.MarkerDefault = true }},
		{"missing trigger", GuardMissing, func(g *guardCatalog) { g.TriggerPresent = false }},
		{"wrong trigger", GuardIncorrect, func(g *guardCatalog) { g.TriggerCorrect = false }},
		{"missing shadow constraint", GuardMissing, func(g *guardCatalog) { g.ConstraintPresent = false }},
		{"wrong shadow constraint", GuardIncorrect, func(g *guardCatalog) { g.ConstraintCorrect = false }},
		{"missing activation epoch", GuardMissing, func(g *guardCatalog) { g.EpochPresent = false }},
		{"wrong activation epoch", GuardIncorrect, func(g *guardCatalog) { g.EpochCorrect = false }},
		{"missing prepared stamp", GuardMissing, func(g *guardCatalog) { g.PreparedPresent = false }},
		{"wrong prepared stamp", GuardIncorrect, func(g *guardCatalog) { g.PreparedCorrect = false }},
		{"wrong stage tenant key", GuardIncorrect, func(g *guardCatalog) { g.PreparedKeyCorrect = false }},
		{"wrong stage positivity check", GuardIncorrect, func(g *guardCatalog) { g.PreparedCheckCorrect = false }},
		{"missing dispatch stamps", GuardMissing, func(g *guardCatalog) { g.StampsPresent = false }},
		{"wrong dispatch stamps", GuardIncorrect, func(g *guardCatalog) { g.StampsCorrect = false }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			catalog := good
			tc.plant(&catalog)
			require.Equal(t, tc.want, catalog.status(true))
		})
	}
}

func TestReadinessPolicyFloorMustBeCurrentShadow(t *testing.T) {
	now := time.Now()
	good := Policy{Requested: control.ModeInherit, Effective: control.ModeShadow, Revision: 9, SyncedAt: now}
	require.Equal(t, "9", readinessPolicyRevision(good, now))
	require.Empty(t, readinessPolicyRevision(good, now.Add(2*policyRefreshInterval)))
	require.Empty(t, readinessPolicyRevision(good, now.Add(-time.Second)))
	// A sync stamped by a pod clock slightly ahead of the store's is still current.
	require.Equal(t, "9", readinessPolicyRevision(good, now.Add(-ReadinessClockSkew/2)))
	require.Empty(t, readinessPolicyRevision(Policy{}, now))
	good.Effective = "ENFORCE"
	require.Empty(t, readinessPolicyRevision(good, now))
}

// Exercise the catalog predicates the database evaluates even when this
// gate has no PostgreSQL. SQLite min over booleans is bool_and.
func TestArmCatalogRequiresEveryTriggerAndValidatedChecks(t *testing.T) {
	db := putest.NewSQLiteDB(t, &Row{})
	dry := db.Session(&gorm.Session{DryRun: true, Initialized: true})
	_, err := GuardContract{}.Inspect(dry)
	require.ErrorIs(t, err, gorm.ErrDryRunModeUnsupported)
	query := dry.Statement.SQL.String()
	_, tail, ok := strings.Cut(query, " AS trigger_correct,")
	require.True(t, ok)
	armed, _, ok := strings.Cut(tail, " AS armed,")
	require.True(t, ok)
	armed = strings.ReplaceAll(armed, "bool_and", "min")
	for _, mode := range []string{"A", "O", "D"} {
		for _, body := range []string{"current", "old"} {
			var result bool
			require.NoError(t, db.Raw(`WITH guard_trigger(correct, tgenabled, prosrc) AS
(VALUES (true,'A','current'), (true,?,?)) SELECT `+armed, mode, body, "current").Row().Scan(&result))
			require.Equal(t, mode == "A" && body == "current", result)
		}
	}
	for _, required := range []string{
		"s.relkind = 'r' AND s.relpersistence = 'p'",
		"t.tgtype = e.\"EventMask\"",
		"contype = 'c' AND convalidated AND pg_catalog.pg_get_expr",
		"WHEN 'control_guard_shadow_only' THEN '(activation_epoch IS NULL)'",
		"WHEN 'control_admission_policies_requested_check'",
		"WHEN 'control_admission_policies_effective_check'",
		"END) = 3 AS constraint_correct",
		"NOT p.prosecdef AND p.proconfig IS NULL",
		"pg_catalog.pg_db_role_setting",
	} {
		require.Contains(t, query, required)
	}
}

// The rule is on WriterFloorProtocol. previousReleaseProtocol is what the newest release that a rolling
// upgrade may start from speaks. Change it only when that release changes.
func TestWriterFloorNeverLocksOutThePreviousRelease(t *testing.T) {
	const previousReleaseProtocol = 3 // v2.0: its own upgrade stops every older pod
	require.LessOrEqual(t, WriterFloorProtocol, int64(previousReleaseProtocol))
	require.LessOrEqual(t, WriterFloorProtocol, int64(WriterProtocol), "a service must pass its own floor")
}
