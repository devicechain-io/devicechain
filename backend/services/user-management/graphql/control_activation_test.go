// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	putest "github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/identity"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/stretchr/testify/require"
)

func TestAdminActivationWire(t *testing.T) {
	db := putest.NewSQLiteDB(t, &iam.Tenant{}, &iam.ControlAdmissionPolicyRevision{})
	require.NoError(t, schema.NewControlActivationSchema().Migrate(db))
	require.NoError(t, db.Exec(`CREATE TABLE iam_control_activation_requests (
 tenant_id text,incarnation bigint,request_id text,request_hash blob,actor text,reason text,
 phase text,epoch bigint,revision bigint,expected_revision bigint,expected_effective_revision bigint,
 placement_group int,placement_epoch bigint,target text,proof_round bigint,lease_owner text,
 lease_until datetime,lease_generation bigint,created_at datetime,updated_at datetime,finished_at datetime,
 PRIMARY KEY(tenant_id,incarnation,request_id))`).Error)
	require.NoError(t, db.Exec("CREATE TABLE iam_control_activation_receipts(tenant_id text,incarnation bigint,epoch bigint,proof_round bigint,kind text)").Error)
	require.NoError(t, db.Exec("CREATE TABLE iam_control_shadow_receipts(tenant_id text,incarnation bigint,request_id text,request_hash blob,revision bigint)").Error)
	require.NoError(t, db.Exec("CREATE TABLE iam_control_activation_returns(tenant_id text,incarnation bigint,request_id text,request_hash blob,after_epoch bigint)").Error)
	manager := &rdb.RdbManager{Database: db}
	s := iam.NewStore(manager)
	for _, tenant := range []string{"acme", "peer"} {
		require.NoError(t, s.CreateTenant(t.Context(), &iam.Tenant{Token: tenant, Enabled: true}))
	}
	scans := 0
	c := s.Coordinator(func(context.Context, string, string) cr.Census {
		scans++
		return cr.Census{Blockers: []cj.ReadinessBlocker{{Area: cj.CommandDelivery, Code: "LIVE_OLD_WRITER"}}}
	}, nil, nil, "worker")
	ctx := context.WithValue(t.Context(), ContextControlCoordinatorKey, c)
	schema := gqlcore.MustParseSchema(AdminSchemaContent, &AdminResolver{})
	const input = `(request:{tenant:"acme",requestId:"change",expectedRevision:"0",expectedEffectiveRevision:"0",reason:"operator test"}) {requestId phase active epoch blockers{code}}}`
	const activate = "mutation {requestTenantControlEnforcement" + input
	const abort = `mutation {abortTenantControlActivation(request:{tenant:"acme",requestId:"change",expectedIncarnation:"1",expectedEpoch:"1",reason:"cancel"}){phase}}`
	const claims = `{tenantControlClaims(tenant:"acme"){generation live confirmed nextAfter claims{token}}}`
	const confirm = `mutation {confirmTenantControlClaims(request:{tenant:"acme",requestId:"change",expectedIncarnation:"1",expectedEpoch:"1",claimGeneration:"0",reason:"looked",incident:"INC-1"}){phase}}`
	const shadow = "mutation {returnTenantControlToShadow" + input
	const query = `{tenantControlActivation(tenant:"acme"){phase requestedMode active revision incarnation revisionProvisional}}`
	permissions := []string{string(auth.TenantRead), string(auth.TenantWrite)}
	for _, caller := range []*auth.Claims{
		{TokenType: auth.TokenTypeIdentity, Username: "reader"},
		{TokenType: auth.TokenTypeAccess, Username: "user", Authorities: permissions},
		{TokenType: auth.TokenTypeService, Username: "service", Authorities: permissions},
		{TokenType: auth.TokenTypeIdentity, Username: "agent", ClientId: "client", Authorities: permissions},
	} {
		for _, doc := range []string{activate, abort, shadow, query, claims, confirm} {
			result := schema.Exec(auth.WithClaims(ctx, caller), doc, "", nil)
			require.NotEmpty(t, result.Errors)
			if doc == abort || doc == claims || doc == confirm {
				require.Contains(t, result.Errors[0].Message, auth.ErrForbidden.Error())
			}
		}
	}
	// tenant:read lets an operator watch an activation but never start or return one.
	reader := auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeIdentity, Username: "watcher",
		Authorities: []string{string(auth.TenantRead)}})
	for _, doc := range []string{activate, abort, shadow, confirm} {
		result := schema.Exec(reader, doc, "", nil)
		require.NotEmpty(t, result.Errors)
		require.JSONEq(t, `null`, string(result.Data))
		if doc == abort || doc == confirm {
			require.Contains(t, result.Errors[0].Message, auth.ErrForbidden.Error())
		}
	}
	watched := schema.Exec(reader, query, "", nil)
	require.Empty(t, watched.Errors)
	require.JSONEq(t, `{"tenantControlActivation":null}`, string(watched.Data))
	require.Zero(t, scans)
	ctx = auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeIdentity, Username: "operator", Authorities: permissions})
	refused := schema.Exec(ctx, abort, "", nil)
	require.Len(t, refused.Errors, 1)
	require.Contains(t, refused.Errors[0].Message, "needs the owning services")
	require.NoError(t, db.Exec("CREATE TABLE iam_control_return_confirmations(tenant_id text,incarnation bigint,request_id text,claim_generation bigint,epoch bigint)").Error)
	for _, doc := range []string{claims, confirm} {
		refused := schema.Exec(ctx, doc, "", nil)
		require.Len(t, refused.Errors, 1)
		require.Contains(t, refused.Errors[0].Message, "needs the owning services")
	}
	for from, to := range map[string]string{`expectedIncarnation:"1"`: `expectedIncarnation:"0"`, `expectedEpoch:"1"`: `expectedEpoch:"0"`, `claimGeneration:"0"`: `claimGeneration:"-1"`} {
		invalid := schema.Exec(ctx, strings.Replace(confirm, from, to, 1), "", nil)
		require.Len(t, invalid.Errors, 1)
		require.Contains(t, invalid.Errors[0].Message, "invalid control return identity")
	}
	cursor := schema.Exec(ctx, strings.Replace(claims, `tenant:"acme"`, `tenant:"acme",after:"x"`, 1), "", nil)
	require.Len(t, cursor.Errors, 1)
	require.Contains(t, cursor.Errors[0].Message, "invalid control claims cursor")
	missing := schema.Exec(ctx, strings.Replace(abort, `expectedIncarnation:"1",`, "", 1), "", nil)
	require.NotEmpty(t, missing.Errors)
	for _, value := range []string{"0", "-1", "18446744073709551616"} {
		result := schema.Exec(ctx, strings.Replace(abort, `expectedIncarnation:"1"`, `expectedIncarnation:"`+value+`"`, 1), "", nil)
		require.Len(t, result.Errors, 1)
		require.Contains(t, result.Errors[0].Message, "invalid control activation incarnation")
	}
	invalid := schema.Exec(ctx, strings.Replace(abort, `expectedEpoch:"1"`, `expectedEpoch:"0"`, 1), "", nil)
	require.Len(t, invalid.Errors, 1)
	require.Contains(t, invalid.Errors[0].Message, "invalid control activation epoch")
	blocked := schema.Exec(ctx, activate, "", nil)
	require.Empty(t, blocked.Errors)
	require.Contains(t, string(blocked.Data), `"phase":"BLOCKED"`)
	require.Contains(t, string(blocked.Data), "ENFORCEMENT_UNAVAILABLE")
	require.Contains(t, string(blocked.Data), "LIVE_OLD_WRITER")
	for _, route := range []string{"MARK_COMMAND_SENT", "CONFIRM_COMMAND_DISPATCH", "HTTP_PULL", "LORAWAN", "LWM2M", "SPARKPLUG", "OTA", "MQTT5", "DESIRED_CONFIGURATION"} {
		require.Contains(t, string(blocked.Data), route+"_EXCLUSION_UNPROVEN")
	}
	before := schema.Exec(ctx, query, "", nil)
	require.Empty(t, before.Errors)
	require.JSONEq(t, `{"tenantControlActivation":null}`, string(before.Data))
	for range 2 {
		result := schema.Exec(ctx, shadow, "", nil)
		require.Empty(t, result.Errors)
		require.JSONEq(t, `{"returnTenantControlToShadow":{"requestId":"change","phase":"COMPLETE","active":false,"epoch":"1","blockers":[]}}`, string(result.Data))
	}
	require.Equal(t, 1, scans)
	result := schema.Exec(ctx, query, "", nil)
	require.Empty(t, result.Errors)
	require.JSONEq(t, `{"tenantControlActivation":{"phase":"COMPLETE","requestedMode":"SHADOW","active":false,"revision":"1","incarnation":"1","revisionProvisional":false}}`, string(result.Data))
	// Another build left this tenant enforcing. The wire names that, and nothing is scanned.
	require.NoError(t, s.CreateTenant(t.Context(), &iam.Tenant{Token: "armed", Enabled: true}))
	require.NoError(t, db.WithContext(core.WithSystemContext(t.Context())).Create(&iam.ControlAdmissionPolicyRevision{TenantId: "armed", Revision: 1, Requested: control.ModeEnforce, Actor: "other", Reason: "armed build"}).Error)
	const recovery = `"phase":"RECOVERY_REQUIRED","active":false,"epoch":null,"blockers":[{"code":"RECOVERY_REQUIRED"}]`
	for field, doc := range map[string]string{"requestTenantControlEnforcement": activate, "returnTenantControlToShadow": shadow} {
		result := schema.Exec(ctx, strings.Replace(doc, `"acme"`, `"armed"`, 1), "", nil)
		require.Empty(t, result.Errors)
		require.JSONEq(t, `{"`+field+`":{"requestId":"change",`+recovery+`}}`, string(result.Data))
	}
	ctx = context.WithValue(ctx, ContextAdminSsoKey, identity.NewManager(nil, manager, nil, nil, 0, 0, "", identity.BootstrapConfig{}, nil))
	result = schema.Exec(ctx, `{tenantControlActivation(tenant:"armed"){phase fenced requestedMode revision}
 tenantControlAdmissionReadiness(tenant:"armed"){prepared active effectiveMode blockers{code}}}`, "", nil)
	require.Empty(t, result.Errors)
	require.JSONEq(t, `{"tenantControlActivation":{"phase":"RECOVERY_REQUIRED","fenced":true,"requestedMode":"ENFORCE","revision":"1"},
 "tenantControlAdmissionReadiness":{"prepared":false,"active":false,"effectiveMode":"SHADOW","blockers":[{"code":"RECOVERY_REQUIRED"}]}}`, string(result.Data))
	require.Equal(t, 1, scans)
	for _, tenant := range []string{"acme", "peer"} {
		p, err := s.ControlAdmissionPolicy(ctx, tenant)
		require.NoError(t, err)
		if tenant == "acme" {
			require.Equal(t, "operator", p.Actor)
			require.EqualValues(t, 1, p.Revision)
			require.Equal(t, control.ModeShadow, p.Requested)
		} else {
			require.Zero(t, p.Revision)
		}
	}
}
