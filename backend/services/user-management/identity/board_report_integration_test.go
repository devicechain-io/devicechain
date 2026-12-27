// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package identity

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/boardreport"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// pgReport records a permission for one member of agentTenant on the migrated Postgres schema.
func pgReport(t *testing.T) (*execEnv, *iam.Membership, string) {
	t.Helper()
	ctx := context.Background()
	x := newExecEnvOn(t, newIdentityPgDB(t))
	id, err := x.store.IdentityByEmail(ctx, "boss@example.invalid")
	require.NoError(t, err)
	mem := findMembership(id.Memberships, agentTenant)
	require.NotNil(t, mem)
	role := &iam.Role{Scope: iam.ScopeTenant, Token: "reporters", Authorities: []string{string(auth.ReportWrite)}}
	require.NoError(t, x.store.CreateRole(ctx, role))
	require.NoError(t, x.store.ReplaceMembershipRoles(ctx, mem, []iam.Role{*role}))
	sid, err := x.m.startSession(id.Email, id.SessionEpoch, auth.AmrPasswordOnly())
	require.NoError(t, err)
	p, err := x.m.CreateReportPermission(ctx, agentTenant, &auth.Claims{Tenant: agentTenant, Username: id.Email, Email: id.Email,
		TokenType: auth.TokenTypeAccess, SessionID: sid, Authorities: []string{string(auth.ReportWrite)}})
	require.NoError(t, err)
	require.Empty(t, p.Refusal)
	return x, mem, p.ID
}

func TestReportPermissionGoesWithItsMembershipPg(t *testing.T) {
	ctx := context.Background()
	x, mem, id := pgReport(t)
	got, err := x.m.IssueReportToken(ctx, agentTenant, id, nil)
	require.NoError(t, err)
	require.NotEmpty(t, got.Token, "control: %s", got.Refusal)

	// The delete a pod of the previous release runs: it does not know the table.
	require.NoError(t, x.store.RemoveMembership(ctx, mem))
	var n int64
	require.NoError(t, x.m.db.Database.Raw(`SELECT count(*) FROM "user-management".iam_report_permissions`).Scan(&n).Error)
	require.Zero(t, n)
	got, err = x.m.IssueReportToken(ctx, agentTenant, id, nil)
	require.NoError(t, err)
	require.Equal(t, boardreport.Token{Refusal: boardreport.RefusalNotFound}, got)
}

// A change committed between two of the decision's reads must not mix with what was read before
// it. The owner loses the right in the middle: that token is judged on the old state as a whole,
// and the next request refuses.
func TestReportTokenReadsOneSnapshotPg(t *testing.T) {
	ctx := context.Background()
	x, mem, id := pgReport(t)
	var armed, fired atomic.Bool
	const name = "test:report-hook"
	db := x.m.db.Database
	require.NoError(t, db.Callback().Query().After("gorm:query").Register(name, func(q *gorm.DB) {
		if armed.Load() && q.Statement.Table == (iam.ReportPermission{}).TableName() && fired.CompareAndSwap(false, true) {
			if err := x.store.SetMembershipEnabled(context.Background(), mem, false); err != nil {
				_ = q.AddError(err)
			}
		}
	}))
	t.Cleanup(func() { require.NoError(t, db.Callback().Query().Remove(name)) })
	armed.Store(true)
	got, err := x.m.IssueReportToken(ctx, agentTenant, id, nil)
	require.NoError(t, err)
	require.True(t, fired.Load())
	require.NotEmpty(t, got.Token, "the decision mixed two states: %s", got.Refusal)
	got, err = x.m.IssueReportToken(ctx, agentTenant, id, nil)
	require.NoError(t, err)
	require.Equal(t, boardreport.RefusalOwner, got.Refusal)
}

func TestReportPermissionsMigrationIsRerunnablePg(t *testing.T) {
	x, _, id := pgReport(t)
	// The migration chain runs under the system context.
	db := x.m.db.Database.WithContext(core.WithSystemContext(context.Background()))
	require.NoError(t, schema.NewReportPermissionsMigration().Migrate(db))
	got, err := x.m.IssueReportToken(context.Background(), agentTenant, id, nil)
	require.NoError(t, err)
	require.NotEmpty(t, got.Token)
}
