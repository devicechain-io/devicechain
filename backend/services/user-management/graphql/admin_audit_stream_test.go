// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-microservice/test"
	"github.com/devicechain-io/dc-user-management/auditstream"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/require"
)

var auditLogs *test.LogSink

func TestMain(m *testing.M) {
	auditLogs = test.InstallLogSink()
	m.Run()
}

const streamRead = `{ auditStream { destination addresses includeActors revision testedRevision generation incarnation state
	pendingCount oldestPendingSeconds coverage { startedAt stoppedAt } acceptedAt lastFailure retryAt } }`
const streamSet = `mutation { key: setAuditStreamDestination(revision:"0",destination:"https://receiver.invalid/feed",addresses:["10.1.2.3/32"],includeActors:false) }`
const streamRotate = `mutation { key: rotateAuditStreamKey(revision:"1") }`

func TestAuditStreamDisabled(t *testing.T) {
	e := newAdminEscalationEnv(t)
	counter := rdbtest.NewStatementCounter(" ")
	e.db.Config.Logger = counter
	for _, doc := range []string{streamRead, streamSet, streamRotate,
		`mutation { testAuditStream(revision:"1") }`, `mutation { revokePreviousAuditStreamKey(revision:"1") }`,
		`mutation { startAuditStream(revision:"1") }`, `mutation { pauseAuditStream(generation:"1") }`,
		`mutation { resumeAuditStream(revision:"1") }`, `mutation { discardAuditStream(generation:"1", confirmation:"") }`,
		`mutation { restoreAuditStream(generation:"1", confirmation:"") }`} {
		resp := e.schema.Exec(e.ctx("root"), doc, "", nil)
		require.Len(t, resp.Errors, 1)
		require.Equal(t, "AUDIT_STREAM_DISABLED", resp.Errors[0].Extensions["code"], doc)
	}
	total, _ := counter.Counts()
	require.Zero(t, total)
}

func TestAuditStreamCurrentOperator(t *testing.T) {
	e := newAdminEscalationEnv(t)
	root := context.WithValue(e.ctx("root"), ContextAuditStreamKey, auditstream.Manager{DB: e.db})
	require.NoError(t, schema.PrepareAuditDelivery(e.db.WithContext(root)))
	require.Empty(t, e.schema.Exec(root, streamRead, "", nil).Errors)
	for name, ctx := range map[string]context.Context{
		"delegate": auth.WithClaims(root, &auth.Claims{TokenType: auth.TokenTypeIdentity, Username: "helen@example.com", Authorities: []string{"settings:read", "settings:write"}}),
		"reader":   auth.WithClaims(root, &auth.Claims{TokenType: auth.TokenTypeIdentity, Username: "plain@example.com", Authorities: []string{"audit:read"}}),
		"tenant":   auth.WithClaims(root, &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "acme", Username: "root@example.com", Authorities: []string{"*"}}),
	} {
		t.Run(name, func(t *testing.T) { refuseStream(t, e, ctx) })
	}
	_, err := e.svc.SetSystemRoles(t.Context(), "root@example.com", []string{"helpdesk"})
	require.NoError(t, err)
	t.Run("demoted", func(t *testing.T) { refuseStream(t, e, root) })
}

func refuseStream(t *testing.T, e *adminEscalationEnv, ctx context.Context) {
	for _, doc := range []string{streamRead, streamSet} {
		resp := e.schema.Exec(ctx, doc, "", nil)
		require.Len(t, resp.Errors, 1)
		require.ErrorIs(t, resp.Errors[0].ResolverError, auth.ErrForbidden)
	}
}

func TestAuditStreamKeyOnce(t *testing.T) {
	e := newAdminEscalationEnv(t)
	db := e.db.WithContext(e.ctx("root"))
	require.NoError(t, schema.PrepareAuditDelivery(db))
	require.NoError(t, secrets.NewSecretStoreSchema().Migrate(db))
	kp, err := secrets.NewInstanceKeyProvider(make([]byte, 32))
	require.NoError(t, err)
	ctx := context.WithValue(core.WithoutSystemContext(e.ctx("root")), ContextAuditStreamKey, auditstream.Manager{DB: db, Store: secrets.NewStore(db, kp)})
	logs := auditLogs.Capture(t)
	log.Info().Msg("fixture log witness")
	sql := rdbtest.NewStatementCounter(" ")
	sql.Record(true)
	db.Config.Logger = sql
	var answers string
	run := func(doc string) string {
		resp := e.schema.Exec(ctx, doc, "", nil)
		require.Empty(t, resp.Errors)
		answers += string(resp.Data)
		return string(resp.Data)
	}
	var keys []string
	for _, doc := range []string{streamSet, streamRotate} {
		var result struct{ Key string }
		require.NoError(t, json.Unmarshal([]byte(run(doc)), &result))
		require.NotEmpty(t, result.Key)
		keys = append(keys, result.Key)
		require.True(t, strings.Contains(run(streamRead), "receiver.invalid/feed"))
	}
	require.NoError(t, db.Exec("UPDATE audit_stream_state SET started_at = CURRENT_TIMESTAMP, stopped_at = CURRENT_TIMESTAMP").Error)
	require.NoError(t, db.Exec("INSERT INTO audit_stream_pending (event_id, admitted_at) VALUES (1, CURRENT_TIMESTAMP)").Error)
	for _, doc := range []string{streamRotate, `mutation { discardAuditStream(generation:"1", confirmation:"DISCARD 1") }`} {
		resp := e.schema.Exec(ctx, doc, "", nil)
		require.Len(t, resp.Errors, 1)
		require.Equal(t, "STALE_WRITE", resp.Errors[0].Extensions["code"])
	}
	run(`mutation { discardAuditStream(generation:"2", confirmation:"DISCARD 1") }`)
	var incarnation string
	require.NoError(t, db.Raw("SELECT incarnation FROM audit_stream_state").Row().Scan(&incarnation))
	run(`mutation { restoreAuditStream(generation:"3", confirmation:"RESET ` + incarnation + `") }`)
	var events []rdb.AuditEvent
	require.NoError(t, db.Where("operation LIKE 'audit_stream_%'").Order("id").Find(&events).Error)
	require.Len(t, events, 4)
	require.Equal(t, "root@example.com", events[0].Actor)
	journal, err := json.Marshal(events)
	require.NoError(t, err)
	trace := strings.Join(sql.MarkedSQL(), " ") + logs.String() + string(journal)
	require.Contains(t, trace, "fixture log witness")
	require.Contains(t, trace, "audit_stream_state")
	require.NotContains(t, trace, "DISCARD 1")
	require.NotContains(t, trace, "RESET "+incarnation)
	for _, key := range keys {
		require.True(t, strings.Count(answers, key) == 1 && !strings.Contains(trace, key), "key repeated or logged")
	}
}
