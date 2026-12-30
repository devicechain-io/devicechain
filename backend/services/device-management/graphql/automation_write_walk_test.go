// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/test/isolationsweep"
	"github.com/stretchr/testify/require"
)

// automationAuthorities is what the automation area's service token carries: it reads
// devices and the tenant, and changes nothing here. It is written out, as the reviewed
// value this walk was judged against, and TestTheWalkUsesAutomationsActualCeiling holds it
// equal to auth.ServiceCeiling("automation"), the table user-management mints from: a
// ceiling that grows is a token this walk has not judged.
var automationAuthorities = []auth.Authority{auth.DeviceRead, auth.TenantRead}

// automationReachableWrites is every device-management mutation a service token holding
// automationAuthorities gets past. Three are the service plane of inbound
// integrations, gated AuthorizeService(device:read) on purpose: the ingest path's token
// must not hold device:write. They check an integration's secret and stamp observation
// markers; none changes a device. Two store or revoke inert outcome offers. Three belong to acting intents: one stores terms a
// person must start, one is judged on the permission that person gave, and one only closes such
// permissions. Anything else
// appearing here is a write the automation area can make, and needs a decision before it is
// accepted.
var automationReachableWrites = []string{
	"confirmOutcomePermit", // Renews or closes a permit a person started. Cannot supply a setting.
	"offerIntentExecution",
	"offerOutcomeExecution",
	"recordIntegrationAuthFailure",
	"recordIntegrationUndecoded",
	"resolveIntegrationDevice",
	"revokeOutcomeOffer",
	"runIntentWave",
	"withdrawIntentPermits",
}

// automationRefusalCodes are the codes, beyond FORBIDDEN, with which device-management
// turns a service token away by what it is.
var automationRefusalCodes = map[string]string{
	model.FleetCodeAgentNotPermitted: "a bulk change is made by a person under their own access token; every service token is refused before its authorities are read",
}

// walkWindow is the suppression window the hand-written documents aim at.
const walkWindow = "walk-window"

// automationWalkDocuments replaces the generated documents of the suppression writes. Each
// looks its window up, or validates the whole declaration, before it asks for alarm:write,
// so a generated value never reaches the gate and would read as a reachable write. These
// are well formed and aimed at a window that exists, so the gate is what answers.
func automationWalkDocuments() map[string]string {
	now := time.Now().UTC()
	return map[string]string{
		"createAlarmSuppressionWindow": fmt.Sprintf(`mutation { createAlarmSuppressionWindow(request: {token: "walk-new-window", reason: "walk", kind: ONE_SHOT, `+
			`targets: [{type: "DEVICE", token: "globex-pump"}], startTime: %q, endTime: %q}) { token } }`,
			now.Add(-time.Hour).Format(time.RFC3339Nano), now.Add(time.Hour).Format(time.RFC3339Nano)),
		"updateAlarmSuppressionWindow": `mutation { updateAlarmSuppressionWindow(token: "` + walkWindow + `", request: {reason: "walk again"}) { token } }`,
		"endAlarmSuppressionWindow":    `mutation { endAlarmSuppressionWindow(token: "` + walkWindow + `") { token } }`,
		"deleteAlarmSuppressionWindow": `mutation { deleteAlarmSuppressionWindow(token: "` + walkWindow + `") }`,
	}
}

func serviceCaller(f scopeFixture, subject string, authorities ...auth.Authority) context.Context {
	held := make([]string, 0, len(authorities))
	for _, a := range authorities {
		held = append(held, string(a))
	}
	claims := &auth.Claims{TokenType: auth.TokenTypeService, Tenant: scopeTenant, Username: subject, Authorities: held}
	claims.Subject = subject
	return f.withClaims(claims)
}

// walkDeviceManagement walks every mutation device-management serves as caller, aimed at a
// device and a suppression window that exist, so a resolver that looks its target up before
// its gate reaches the gate rather than stopping at a miss.
func walkDeviceManagement(t *testing.T, caller func(scopeFixture) context.Context) []string {
	t.Helper()
	f := newSweepScopeFixture(t)
	suppressionSQLiteOverlap(t, f.db)
	require.NoError(t, f.db.AutoMigrate(&model.AlarmSuppressionWindow{}, &model.AlarmCycleSuppression{}, &model.AlarmDisposition{}))
	f.seedSweep(t, "globex-pump")
	suppressionCreate(t, f.operator(), suppressionWireInput(walkWindow, "DEVICE", "globex-pump"))
	return isolationsweep.MutationWalk(t, isolationsweep.WalkConfig{
		Schema:       gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{}),
		Caller:       caller(f),
		Probe:        "globex-pump",
		Literals:     map[string]string{"originatorType": `"device"`, "state": `"ACTIVE"`, "severity": `"WARNING"`},
		Documents:    automationWalkDocuments(),
		RefusalCodes: automationRefusalCodes,
	})
}

// The automation area's token reaches exactly the three integration-plane writes in
// device-management, and is refused every other mutation the schema serves.
func TestAutomationTokenReachesOnlyTheIntegrationPlaneWrites(t *testing.T) {
	got := walkDeviceManagement(t, func(f scopeFixture) context.Context {
		return serviceCaller(f, "automation", automationAuthorities...)
	})
	require.Equal(t, automationReachableWrites, got,
		"the writes a service token holding %v reaches in device-management", automationAuthorities)
}

// The negative control: the same walk, as a service token that also holds device:write and
// alarm:write, reaches writes the automation token is refused — setEntityAttribute and the
// suppression writes the hand-written documents aim at among them. So the short list above
// is the gates answering, not the walk being unable to reach a write.
func TestAWiderServiceTokenReachesMoreWrites(t *testing.T) {
	got := walkDeviceManagement(t, func(f scopeFixture) context.Context {
		return serviceCaller(f, "automation", append([]auth.Authority{auth.DeviceWrite, auth.AlarmWrite}, automationAuthorities...)...)
	})
	require.Subset(t, got, append([]string{"setEntityAttribute", "createAlarmSuppressionWindow", "updateAlarmSuppressionWindow",
		"endAlarmSuppressionWindow"}, automationReachableWrites...))
}

// The walk is only evidence about the automation area while it walks the area's real
// token. The ceiling grows by an edit to auth's table; this holds that edit to a re-walk.
func TestTheWalkUsesAutomationsActualCeiling(t *testing.T) {
	ceiling, ok := auth.ServiceCeiling("automation")
	require.True(t, ok, "automation has a service ceiling")
	require.ElementsMatch(t, ceiling, automationAuthorities)
}
