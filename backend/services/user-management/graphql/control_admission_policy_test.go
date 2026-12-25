// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	putest "github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/identity"
	"github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/stretchr/testify/require"
)

func TestControlAdmissionPolicyWire(t *testing.T) {
	db := putest.NewSQLiteDB(t, &iam.Tenant{}, &iam.ControlAdmissionPolicyRevision{})
	require.NoError(t, db.Exec("CREATE TABLE iam_control_activation_requests(tenant_id text, finished_at datetime)").Error)
	mgrDB := &rdb.RdbManager{Database: db}
	store := iam.NewStore(mgrDB)
	mgr := identity.NewManager(nil, mgrDB, nil, nil, 0, 0, "", identity.BootstrapConfig{}, nil)
	require.NoError(t, store.CreateTenant(context.Background(), &iam.Tenant{Token: "acme", Enabled: true}))
	adminSchema := gqlcore.MustParseSchema(AdminSchemaContent, &AdminResolver{})
	caller := &auth.Claims{TokenType: auth.TokenTypeIdentity, Username: "operator", Authorities: []string{string(auth.TenantWrite)}}
	operator := context.WithValue(auth.WithClaims(context.Background(), caller), ContextAdminSsoKey, mgr)
	const mutation = `mutation($mode: String!) {
		setTenantControlAdmissionPolicy(tenant: "acme", requestedMode: $mode, expectedRevision: "0", reason: "test policy") {
			requestedMode effectiveMode activationRevision
		}
	}`
	refused := adminSchema.Exec(operator, mutation, "", map[string]any{"mode": "ENFORCE"})
	require.NotEmpty(t, refused.Errors)
	changed := adminSchema.Exec(operator, mutation, "", map[string]any{"mode": "SHADOW"})
	require.Empty(t, changed.Errors)
	require.JSONEq(t, `{"setTenantControlAdmissionPolicy":{"requestedMode":"SHADOW","effectiveMode":"SHADOW","activationRevision":"1"}}`, string(changed.Data))

	const instanceQuery = `{ instanceControlAdmissionPolicy { requestedMode effectiveMode activationRevision } }`
	const instanceMutation = `mutation($mode: String!) {
		setInstanceControlAdmissionPolicy(requestedMode: $mode, expectedRevision: "0", reason: "instance review") {
			requestedMode effectiveMode activationRevision
		}
	}`
	platform := &auth.Claims{TokenType: auth.TokenTypeIdentity, Username: "operator", Authorities: []string{string(auth.SettingsRead), string(auth.SettingsWrite)}}
	platformCtx := context.WithValue(auth.WithClaims(context.Background(), platform), ContextAdminSsoKey, mgr)
	before := adminSchema.Exec(platformCtx, instanceQuery, "", nil)
	require.Empty(t, before.Errors)
	require.JSONEq(t, `{"instanceControlAdmissionPolicy":{"requestedMode":"SHADOW","effectiveMode":"SHADOW","activationRevision":"0"}}`, string(before.Data))
	require.NotEmpty(t, adminSchema.Exec(platformCtx, instanceMutation, "", map[string]any{"mode": "ENFORCE"}).Errors)
	require.NotEmpty(t, adminSchema.Exec(operator, instanceMutation, "", map[string]any{"mode": "SHADOW"}).Errors)
	saved := adminSchema.Exec(platformCtx, instanceMutation, "", map[string]any{"mode": "SHADOW"})
	require.Empty(t, saved.Errors)
	require.NotEmpty(t, adminSchema.Exec(platformCtx, instanceMutation, "", map[string]any{"mode": "SHADOW"}).Errors)
	audit, err := store.InstanceControlAdmissionPolicy(context.Background())
	require.NoError(t, err)
	require.EqualValues(t, 1, audit.Revision)
	require.Equal(t, "operator", audit.Actor)
	require.Equal(t, "instance review", audit.Reason)

	serviceSchema := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{})
	const query = `{ tenantControlAdmissionPolicy { tenant requestedMode effectiveMode activationRevision effectiveRevision } }`
	for _, subject := range []string{"event-processing", "device-management", "command-delivery", "update-management"} {
		claims := principalStandingServiceClaims()
		claims.Subject = subject
		ctx := context.WithValue(core.WithTenant(auth.WithClaims(context.Background(), claims), "acme"), ContextIdentityKey, mgr)
		got := serviceSchema.Exec(ctx, query, "", nil)
		if subject == "event-processing" {
			require.NotEmpty(t, got.Errors)
			continue
		}
		require.Empty(t, got.Errors)
		require.JSONEq(t, `{"tenantControlAdmissionPolicy":{"tenant":"acme","requestedMode":"SHADOW","effectiveMode":"SHADOW","activationRevision":"1","effectiveRevision":"2"}}`, string(got.Data))
	}
}

func TestNewerInstanceControlAdmissionPolicyFailsClosed(t *testing.T) {
	ctx := context.Background()
	db := putest.NewSQLiteDB(t, &iam.Tenant{}, &iam.ControlAdmissionPolicyRevision{})
	mgrDB := &rdb.RdbManager{Database: db}
	store := iam.NewStore(mgrDB)
	mgr := identity.NewManager(nil, mgrDB, nil, nil, 0, 0, "", identity.BootstrapConfig{}, nil)
	require.NoError(t, store.CreateTenant(ctx, &iam.Tenant{Token: "acme", Enabled: true}))
	require.NoError(t, db.WithContext(core.WithSystemContext(ctx)).
		Create(&iam.ControlAdmissionPolicyRevision{Revision: 1, Requested: "FUTURE_MODE"}).Error)

	admin := gqlcore.MustParseSchema(AdminSchemaContent, &AdminResolver{})
	operator := &auth.Claims{TokenType: auth.TokenTypeIdentity, Username: "operator",
		Authorities: []string{string(auth.SettingsRead), string(auth.TenantRead)}}
	adminCtx := context.WithValue(auth.WithClaims(ctx, operator), ContextAdminSsoKey, mgr)
	for _, query := range []string{
		`{ instanceControlAdmissionPolicy { effectiveMode } }`,
		`{ tenantControlAdmissionPolicy(tenant: "acme") { effectiveMode } }`,
	} {
		got := admin.Exec(adminCtx, query, "", nil)
		require.Len(t, got.Errors, 1)
		require.Contains(t, got.Errors[0].Message, control.ErrInvalidPolicyMode.Error())
		require.Contains(t, got.Errors[0].Message, "FUTURE_MODE")
		require.NotContains(t, string(got.Data), "SHADOW")
	}

	service := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{})
	claims := principalStandingServiceClaims()
	claims.Subject = "command-delivery"
	serviceCtx := context.WithValue(core.WithTenant(auth.WithClaims(ctx, claims), "acme"), ContextIdentityKey, mgr)
	got := service.Exec(serviceCtx, `{ tenantControlAdmissionPolicy { requestedMode effectiveMode } }`, "", nil)
	require.Len(t, got.Errors, 1)
	require.Contains(t, got.Errors[0].Message, control.ErrInvalidPolicyMode.Error())
	require.NotContains(t, string(got.Data), "SHADOW")
}

func TestControlAdmissionReadinessWire(t *testing.T) {
	db := putest.NewSQLiteDB(t, &iam.Tenant{}, &iam.ControlAdmissionPolicyRevision{})
	rdbManager := &rdb.RdbManager{Database: db}
	store := iam.NewStore(rdbManager)
	mgr := identity.NewManager(nil, rdbManager, nil, nil, 0, 0, "", identity.BootstrapConfig{}, nil)
	require.NoError(t, store.CreateTenant(t.Context(), &iam.Tenant{Token: "acme", Enabled: true}))
	schema := gqlcore.MustParseSchema(AdminSchemaContent, &AdminResolver{})
	ctx := context.WithValue(t.Context(), ContextAdminSsoKey, mgr)
	query := `query($tenant: String!) {
		tenantControlAdmissionReadiness(tenant: $tenant) { tenant effectiveMode ready prepared active blockers { area code subject } }
	}`
	vars := map[string]any{"tenant": "acme"}
	require.NotEmpty(t, schema.Exec(auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeIdentity}), query, "", vars).Errors)
	caller := &auth.Claims{TokenType: auth.TokenTypeIdentity, Authorities: []string{string(auth.TenantRead)}}
	ctx = auth.WithClaims(ctx, caller)
	before, err := store.ControlAdmissionPolicy(ctx, "acme")
	require.NoError(t, err)
	result := schema.Exec(ctx, query, "", vars)
	require.Empty(t, result.Errors)
	require.JSONEq(t, `{"tenantControlAdmissionReadiness":{"tenant":"acme","effectiveMode":"SHADOW","ready":false,"prepared":false,"active":false,
		"blockers":[{"area":"user-management","code":"READINESS_EVIDENCE_UNAVAILABLE","subject":""},
		{"area":"device-management","code":"STORE_EVIDENCE_UNAVAILABLE","subject":""},
		{"area":"command-delivery","code":"STORE_EVIDENCE_UNAVAILABLE","subject":""},
		{"area":"command-delivery","code":"MARK_COMMAND_SENT_EXCLUSION_UNPROVEN","subject":"command:claim (markCommandSent)"},
		{"area":"command-delivery","code":"CONFIRM_COMMAND_DISPATCH_EXCLUSION_UNPROVEN","subject":"command:claim (confirmCommandDispatch)"},
		{"area":"command-delivery","code":"HTTP_PULL_EXCLUSION_UNPROVEN","subject":"device type commandChannel HTTP_PULL and pullCommands claims"},
		{"area":"command-delivery","code":"LORAWAN_EXCLUSION_UNPROVEN","subject":"LoRaWAN integration downlink connector"},
		{"area":"command-delivery","code":"LWM2M_EXCLUSION_UNPROVEN","subject":"LwM2M security.identities tenant binding"},
		{"area":"command-delivery","code":"SPARKPLUG_EXCLUSION_UNPROVEN","subject":"Sparkplug source commands for the tenant"},
		{"area":"update-management","code":"OTA_EXCLUSION_UNPROVEN","subject":"update assignments and outstanding download grants"},
		{"area":"event-sources","code":"MQTT5_EXCLUSION_UNPROVEN","subject":"MQTT 5 device sessions and queued downlinks"},
		{"area":"device-management","code":"DESIRED_CONFIGURATION_EXCLUSION_UNPROVEN","subject":"profile configuration and stored desired revisions"}]}}`, string(result.Data))
	called := false
	observed := []controljournal.ReadinessBlocker{}
	withCheck := context.WithValue(ctx, ContextClaimsReadinessKey, claimreadiness.Check(func(_ context.Context, tenant, revision string) []controljournal.ReadinessBlocker {
		called = true
		require.Equal(t, "acme", tenant)
		require.Equal(t, "0", revision)
		return observed
	}))
	denied := schema.Exec(auth.WithClaims(withCheck, &auth.Claims{TokenType: auth.TokenTypeIdentity}), query, "", vars)
	require.NotEmpty(t, denied.Errors)
	require.False(t, called)
	result = schema.Exec(withCheck, query, "", vars)
	require.Empty(t, result.Errors)
	require.JSONEq(t, `{"tenantControlAdmissionReadiness":{"tenant":"acme","effectiveMode":"SHADOW","ready":true,"prepared":true,"active":false,"blockers":[]}}`, string(result.Data))
	observed = []controljournal.ReadinessBlocker{{Area: controljournal.CommandDelivery, Code: "PATH_OBSERVATION_MISSING", Subject: "command_dispatch"}}
	result = schema.Exec(withCheck, query, "", vars)
	require.Empty(t, result.Errors)
	require.JSONEq(t, `{"tenantControlAdmissionReadiness":{"tenant":"acme","effectiveMode":"SHADOW","ready":false,"prepared":false,"active":false,
		"blockers":[{"area":"command-delivery","code":"PATH_OBSERVATION_MISSING","subject":"command_dispatch"}]}}`, string(result.Data))
	observed = nil
	result = schema.Exec(withCheck, query, "", vars)
	require.Empty(t, result.Errors)
	require.Contains(t, string(result.Data), `"ready":false`)
	require.Contains(t, string(result.Data), `"code":"READINESS_EVIDENCE_UNAVAILABLE"`)
	require.NotEmpty(t, schema.Exec(ctx, query, "", map[string]any{"tenant": "absent"}).Errors)
	after, err := store.ControlAdmissionPolicy(ctx, "acme")
	require.NoError(t, err)
	require.Equal(t, before, after)
}
