// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
)

// The tokens a request can carry, one per arm of control.FromClaims that a command can meet.
func personClaims() *auth.Claims {
	return &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "A", Username: "alice"}
}
func agentClaims() *auth.Claims {
	return &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "A", Username: "alice", ClientId: "mcp-client"}
}
func serviceAccountClaims() *auth.Claims {
	return &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "A",
		Username: auth.ServiceAccountSubjectPrefix + "robot", ClientId: "robot"}
}
func serviceClaims() *auth.Claims {
	return &auth.Claims{TokenType: auth.TokenTypeService, Tenant: "A", Username: "event-processing"}
}

func as(ctx context.Context, c *auth.Claims) context.Context {
	if c == nil {
		return ctx
	}
	return auth.WithClaims(ctx, c)
}

func ruleCause() *CommandCauseInput {
	return &CommandCauseInput{Kind: CauseKindRule, RuleId: "A/profile@1/overheat",
		DetectionKind: "threshold", DetectedAt: "2026-11-20T10:00:00.123456789Z"}
}

func requireClass(t *testing.T, want control.Class, stored sql.NullString, what string) {
	t.Helper()
	got, recorded := control.Parse(stored)
	require.Truef(t, recorded, "%s: origin class not recorded (%+v)", what, stored)
	require.Equalf(t, want, got, "%s", what)
}

// TestCreateCommandStampsTheClassOfTheTokenThatSentIt is the P1/P2 table: the class comes from
// the verified token and the presence of a cause, and a cause raises only a service.
func TestCreateCommandStampsTheClassOfTheTokenThatSentIt(t *testing.T) {
	for _, tc := range []struct {
		name   string
		claims *auth.Claims
		cause  bool
		want   control.Class
	}{
		{"a person", personClaims(), false, control.ClassManual},
		{"an agent", agentClaims(), false, control.ClassOptimization},
		{"a service account", serviceAccountClaims(), false, control.ClassOptimization},
		{"a rule reacting with a cause", serviceClaims(), true, control.ClassSchedule},
		{"REACT's resend without a cause", serviceClaims(), false, control.ClassOptimization},
		// The resolver refuses a person's cause; a person's request that reached the model with
		// one anyway still records MANUAL, because FromClaims checks the token type itself.
		{"a person's cause set at the model", personClaims(), true, control.ClassManual},
		{"no token at all", nil, false, control.ClassOptimization},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newTestApi(t)
			ctx := as(core.WithTenant(context.Background(), "A"), tc.claims)
			req := &CommandCreateRequest{Token: "cmd-1", DeviceToken: "dev-1", Name: "reboot"}
			if tc.cause {
				req.Cause = ruleCause()
			}
			created, err := api.CreateCommand(ctx, req)
			require.NoError(t, err)
			requireClass(t, tc.want, created.OriginClass, "returned row")
			requireClass(t, tc.want, loadOrFail(t, api, ctx, created.ID).OriginClass, "stored row")
		})
	}
}

// TestAReplayedCommandKeepsItsFirstClass: the token is the identity, so a replay by a different
// caller returns the first row and its class, on the lookup branch and on the conflict branch.
func TestAReplayedCommandKeepsItsFirstClass(t *testing.T) {
	t.Run("lookup", func(t *testing.T) {
		api := newTestApi(t)
		tenant := core.WithTenant(context.Background(), "A")
		_, err := api.CreateCommand(as(tenant, personClaims()), &CommandCreateRequest{Token: "cmd-1", DeviceToken: "dev-1", Name: "reboot"})
		require.NoError(t, err)
		again, err := api.CreateCommand(as(tenant, agentClaims()), &CommandCreateRequest{Token: "cmd-1", DeviceToken: "dev-1", Name: "reboot"})
		require.NoError(t, err)
		requireClass(t, control.ClassManual, again.OriginClass, "replay")
	})
	t.Run("conflict", func(t *testing.T) {
		api := newTestApi(t)
		tenant := core.WithTenant(context.Background(), "A")
		db := api.RDB.Database
		planted := false
		// A person's create lands between this call's replay lookup and its insert.
		steal := func(tx *gorm.DB) {
			if planted || tx.Statement.Table != "commands" {
				return
			}
			planted = true
			winner := &Command{DeviceToken: "dev-1", Name: "reboot", Status: CommandQueued.String(),
				QueuedTime: time.Now(), OriginClass: originClassOf(control.ClassManual)}
			winner.Token = "cmd-1"
			winner.TenantId = "A"
			require.NoError(t, tx.Session(&gorm.Session{NewDB: true}).Create(winner).Error)
		}
		require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:origin-steal", steal))
		t.Cleanup(func() { _ = db.Callback().Create().Remove("test:origin-steal") })
		got, err := api.CreateCommand(as(tenant, agentClaims()), &CommandCreateRequest{Token: "cmd-1", DeviceToken: "dev-1", Name: "reboot"})
		require.NoError(t, err)
		require.True(t, planted, "the conflict branch was not exercised")
		requireClass(t, control.ClassManual, got.OriginClass, "conflicted replay")
	})
}

// TestABatchStampsItsClassOnTheBatchAndEveryCommand is P3b: the batch's class is the caller's,
// and every command it fans out carries it.
func TestABatchStampsItsClassOnTheBatchAndEveryCommand(t *testing.T) {
	for _, tc := range []struct {
		name   string
		claims *auth.Claims
		want   control.Class
	}{
		{"a person", personClaims(), control.ClassManual},
		{"a service account", serviceAccountClaims(), control.ClassOptimization},
		{"an agent", agentClaims(), control.ClassOptimization},
		{"a service, which cannot give a batch a cause", serviceClaims(), control.ClassOptimization},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newBatchTestApi(t)
			ctx := as(core.WithTenant(context.Background(), "A"), tc.claims)
			batch, err := api.CreateCommandBatch(ctx, batchRequest("push", deviceTokens(3)))
			require.NoError(t, err)
			requireClass(t, tc.want, batch.OriginClass, "batch")
			rows := commandsOf(t, api, ctx, "push")
			require.Len(t, rows, 3)
			for _, c := range rows {
				requireClass(t, tc.want, c.OriginClass, "command "+c.DeviceToken)
			}
			// A replay by somebody else returns the first batch, class and all.
			again, err := api.CreateCommandBatch(as(core.WithTenant(context.Background(), "A"), agentClaims()),
				batchRequest("push", deviceTokens(3)))
			require.NoError(t, err)
			requireClass(t, tc.want, again.OriginClass, "replayed batch")
		})
	}
}

// TestARetryRecordsTheRetryingCallersClass is the retry ruling: the retrying caller's class,
// uncapped by the original's. A person retrying an agent's batch records MANUAL; an agent
// retrying a person's records OPTIMIZATION.
func TestARetryRecordsTheRetryingCallersClass(t *testing.T) {
	f := newRetryFixture(t) // the original was created with no token: OPTIMIZATION
	requireClass(t, control.ClassOptimization, f.original.OriginClass, "original")

	f.ctx = as(core.WithTenant(context.Background(), "A"), personClaims())
	byPerson, err := f.retry("retry-person", false, true, "pump-0001")
	require.NoError(t, err)
	requireClass(t, control.ClassManual, byPerson.OriginClass, "a person's retry")
	for _, c := range commandsOf(t, f.api, f.ctx, "retry-person") {
		requireClass(t, control.ClassManual, c.OriginClass, "a person's retried command")
	}

	f.ctx = as(core.WithTenant(context.Background(), "A"), agentClaims())
	byAgent, err := f.retry("retry-agent", false, true, "pump-0002")
	require.NoError(t, err)
	requireClass(t, control.ClassOptimization, byAgent.OriginClass, "an agent's retry")
}

// TestACampaignCycleIsScheduleWhoeverTicks is P3: element, batch and commands are SCHEDULE, never
// a class taken from the context of the pass that claimed them or of the person who created the
// campaign.
func TestACampaignCycleIsScheduleWhoeverTicks(t *testing.T) {
	api := newCampaignTestApi(t)
	person := as(tenantCtx(), &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "acme", Username: "alice"})
	api.GroupTargetResolver = &pagingResolver{members: []string{"a", "b"}}
	_, err := api.CreateCampaign(person, cronRequest("nightly", "0 20 * * *"))
	require.NoError(t, err)
	for _, step := range []struct {
		at   string
		pass string
	}{{"2026-06-21T22:00:00Z", "plan"}, {"2026-06-22T00:00:30Z", "fire"}} {
		now := at(step.at)
		api.campaignNow = func() time.Time { return now }
		// The pass runs under a person's token on purpose: the class must not follow it.
		require.NoError(t, api.TickCampaigns(as(context.Background(), personClaims()), now, step.pass))
	}
	ctx := tenantCtx()
	var elements []CampaignElement
	require.NoError(t, api.RDB.DB(ctx).Find(&elements).Error)
	require.NotEmpty(t, elements)
	for _, e := range elements {
		requireClass(t, control.ClassSchedule, e.OriginClass, "element "+e.DeviceToken)
	}
	var batches []CommandBatch
	require.NoError(t, api.RDB.DB(ctx).Find(&batches).Error)
	require.NotEmpty(t, batches)
	for _, b := range batches {
		requireClass(t, control.ClassSchedule, b.OriginClass, "campaign batch")
	}
	var commands []Command
	require.NoError(t, api.RDB.DB(ctx).Find(&commands).Error)
	require.Len(t, commands, 2)
	for _, c := range commands {
		requireClass(t, control.ClassSchedule, c.OriginClass, "campaign command "+c.DeviceToken)
	}
}

// TestAnApprovedProposalIsOptimization is P6: the effect is the agent's, whoever approved it.
func TestAnApprovedProposalIsOptimization(t *testing.T) {
	r := newCommandRig(t)
	p := r.propose(t, commandReq("one")).Proposal
	_, err := r.approve(p) // approved by "boss", a person under an access token
	require.NoError(t, err)
	rows := r.commands(t)
	require.Len(t, rows, 1)
	requireClass(t, control.ClassOptimization, rows[0].OriginClass, "proposal command")
}

// TestTheCreateHooksRefuseARowWithoutAClass: each of the three models refuses an insert that
// carries no class, or one this build does not know, with an internal (uncoded) error.
func TestTheCreateHooksRefuseARowWithoutAClass(t *testing.T) {
	api := newCampaignTestApi(t)
	ctx := tenantCtx()
	for _, stored := range []sql.NullString{{}, {String: "", Valid: true}, {String: "manual", Valid: true}} {
		cmd := &Command{DeviceToken: "d", Name: "reboot", Status: CommandQueued.String(), OriginClass: stored}
		cmd.Token = "c"
		batch := &CommandBatch{Name: "reboot", TargetKind: "DEVICES", OriginClass: stored}
		batch.Token = "b"
		element := &CampaignElement{CampaignId: 1, CycleId: 1, DeviceToken: "d", Status: string(ElementPending), OriginClass: stored}
		for name, row := range map[string]any{"commands": cmd, "command_batches": batch, "campaign_elements": element} {
			err := api.RDB.DB(ctx).Create(row).Error
			require.Errorf(t, err, "%s inserted with origin class %+v", name, stored)
			require.Truef(t, errors.Is(err, errMissingOriginClass), "%s: %v", name, err)
			_, coded := rejectionCodeOf(err)
			require.Falsef(t, coded, "%s: a missing class is a defect, not a rejection", name)
		}
	}
	var n int64
	require.NoError(t, api.RDB.DB(ctx).Model(&Command{}).Count(&n).Error)
	require.Zero(t, n)
}

// originClassStampSites is the closed list of functions that build a Command, CommandBatch or
// CampaignElement literal with fields in this package's non-test code — each is a stamp site
// documented in origin_class.go. A new one must stamp a class (the create hooks refuse it
// otherwise) and be added here and there.
var originClassStampSites = map[string]bool{
	"Command@CreateCommand":                      true,
	"CommandBatch@decideCommandBatch":            true,
	"Command@insertBatchCommands":                true,
	"CampaignElement@materializeCycle":           true,
	"Command@executeCommandProposalAttempt.func": true,
}

// TestOriginClassWriteSites is the write-site inventory: a source scan that fails when a
// non-empty literal of one of the three stamped types appears outside the list above. Literals
// handed to .Model(...) are query targets, not rows, and are skipped.
func TestOriginClassWriteSites(t *testing.T) {
	found := scanOriginClassLiterals(t, ".")
	var unexpected, missing []string
	for site := range found {
		if !originClassStampSites[site] {
			unexpected = append(unexpected, site)
		}
	}
	for site := range originClassStampSites {
		if !found[site] {
			missing = append(missing, site)
		}
	}
	sort.Strings(unexpected)
	sort.Strings(missing)
	require.Emptyf(t, unexpected, "new row literals of a stamped type; give each an origin class "+
		"and list it in originClassStampSites and origin_class.go")
	require.Emptyf(t, missing, "stamp sites no longer found; update originClassStampSites")
}

func scanOriginClassLiterals(t *testing.T, dir string) map[string]bool {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	require.NoError(t, err)
	stamped := map[string]bool{"Command": true, "CommandBatch": true, "CampaignElement": true}
	found := map[string]bool{}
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
			skip := map[ast.Expr]bool{}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if call, ok := n.(*ast.CallExpr); ok {
					if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Model" {
						for _, a := range call.Args {
							skip[a] = true
							if u, ok := a.(*ast.UnaryExpr); ok {
								skip[u.X] = true
							}
						}
					}
				}
				return true
			})
			var inFuncLit int
			var visit func(n ast.Node)
			visit = func(n ast.Node) {
				ast.Inspect(n, func(m ast.Node) bool {
					switch x := m.(type) {
					case *ast.FuncLit:
						if x != n {
							inFuncLit++
							visit(x.Body)
							inFuncLit--
							return false
						}
					case *ast.CompositeLit:
						id, ok := x.Type.(*ast.Ident)
						if ok && stamped[id.Name] && len(x.Elts) > 0 && !skip[x] {
							site := id.Name + "@" + fn.Name.Name
							if inFuncLit > 0 {
								site += ".func"
							}
							found[site] = true
						}
					}
					return true
				})
			}
			visit(fn.Body)
		}
	}
	return found
}
