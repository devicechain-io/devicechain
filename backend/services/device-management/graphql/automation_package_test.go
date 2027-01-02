// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-device-management/packageclient"
	"github.com/devicechain-io/dc-microservice/auth"
	w "github.com/devicechain-io/dc-microservice/solutionwire"
	"github.com/stretchr/testify/require"
)

const packageBindings = `{profileToken:"profile", metrics:[{packageKey:"m", metricKey:"temp"}], rules:[{alarmKey:"hot",ruleToken:"new"}]}`
const packagePlanQuery = `{ planAutomationPackage(packageJson:"file", bindings:` + packageBindings + `) { refusal alarms { reviewedDigest proposedDefinition refusals } } }`
const packageApply = `mutation($d:String!){ applyAutomationPackageRule(requestId:"one", packageJson:"file", bindings:` + packageBindings + `, alarmKey:"hot", reviewedDigest:$d) { profileToken ruleToken replayed drifted } }`
const packageExport = `{ exportAutomationPackage(profileToken:"profile",version:2,ruleTokens:[],label:"sample",revision:1) { rules { ruleToken exportable reason } fileJson refusal } }`

// Off, a caller with the rights is told so; one without them is refused for the rights, as when on.
func TestPackagePreviewOff(t *testing.T) {
	ctx, _, schema := automationWireRig(t)
	scoped := automationWireClaims("reader")
	scoped.ScopeAnchors = []string{"customer:mine"}
	reader := automationWireClaims("reader")
	reader.Authorities = []string{string(auth.DeviceRead)}
	code := func(ctx context.Context, doc string) any {
		res := schema.Exec(ctx, doc, "", map[string]any{"d": "digest"})
		require.Len(t, res.Errors, 1)
		return res.Errors[0].Extensions["code"]
	}
	for _, doc := range []string{packageExport, packagePlanQuery, packageApply} {
		require.Equal(t, "FEATURE_SWITCHED_OFF", code(ctx, doc), doc)
		require.Equal(t, "SCOPED_GRANT_NOT_SUPPORTED", code(auth.WithClaims(ctx, scoped), doc), doc)
	}
	require.Equal(t, "FORBIDDEN", code(auth.WithClaims(ctx, reader), packageApply))
	require.Equal(t, "FEATURE_SWITCHED_OFF", code(auth.WithClaims(ctx, reader), packageExport))
}

type packagePeer struct {
	t     *testing.T
	plans int
}

func (p *packagePeer) Query(_ context.Context, _, tenant, query string, vars map[string]any, out any) error {
	require.Equal(p.t, "acme", tenant)
	var answer any
	raw := vars["request"].(string)
	if strings.Contains(query, "exportPackageSnapshot") {
		req, refusal := w.DecodePackage[w.ExportRequest](raw)
		require.Empty(p.t, refusal)
		require.True(p.t, len(req.Rules) <= w.MaxRules)
		out := w.ExportAnswer{Reasons: make([]w.ExportReason, len(req.Rules))}
		if !req.VerdictsOnly {
			require.Equal(p.t, "Too warm", req.Rules[0].Name, "the file is built from the rule's name")
			out.FileJSON = "file"
		} else {
			require.True(p.t, req.Label == "" && req.Revision == 0)
		}
		answer = out
	} else {
		p.plans++
		req, refusal := w.DecodePackage[w.PlanRequest](raw)
		require.Empty(p.t, refusal)
		require.True(p.t, req.Target.Protected && req.Target.RaiseAlarm)
		require.Equal(p.t, "temp", req.Target.Metrics[0].Metric.Key)
		alarm := w.RulePlan{Alarm: w.Alarm{Key: "hot", Metric: "m", Threshold: new(5.0)}, Measurement: req.Bindings.Metrics["m"],
			Checks: []w.Check{{Passed: true}}, Create: &w.Rule{Token: req.Bindings.Tokens["hot"], Name: "Hot", Definition: json.RawMessage(`{"when":{"metric":"temp"}}`)}}
		if !req.Target.Clean {
			alarm.Create, alarm.Refusals = nil, []w.RuleRefusal{"DRAFT_NOT_CLEAN"}
		}
		answer = w.PlanAnswer{Metrics: []w.Reading{{Key: "m", DataType: "DOUBLE"}}, Alarms: []w.RulePlan{alarm}}
	}
	b, err := json.Marshal(answer)
	*out.(*map[string]string) = map[string]string{"answer": string(b)}
	return err
}

func TestPackageReceiptFirst(t *testing.T) {
	ctx, api, schema := automationWireRig(t)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.AutoMigrate(&model.PackageReceipt{}))
	var profile model.DeviceProfile
	require.NoError(t, db.First(&profile).Error)
	m := &model.MetricDefinition{DeviceProfileId: profile.ID, MetricKey: "temp", DataType: "DOUBLE"}
	m.Token = "temperature"
	require.NoError(t, db.Create(m).Error)
	require.NoError(t, db.Model(&model.DetectionRule{}).Where("token = ?", "r1").Update("name", "Too warm").Error)
	_, err := api.PublishDeviceProfile(ctx, "profile", nil, nil, "creator")
	require.NoError(t, err)
	policy := model.DefaultReviewPolicySettings()
	policy.Required = true
	_, _, err = api.SetAutomationReviewPolicy(ctx, "profile", policy)
	require.NoError(t, err)
	peer := &packagePeer{t: t}
	api.AutomationPackages = true
	api.PackageClient = &packageclient.Client{Peer: peer}
	scoped := automationWireClaims("reader")
	scoped.ScopeAnchors = []string{"customer:mine"}
	denied := schema.Exec(auth.WithClaims(ctx, scoped), packageExport, "", nil)
	require.Len(t, denied.Errors, 1)
	require.ErrorIs(t, denied.Errors[0].ResolverError, auth.ErrForbidden)
	res := schema.Exec(ctx, packageExport, "", nil)
	require.Empty(t, res.Errors)
	require.JSONEq(t, `{"exportAutomationPackage":{"rules":[{"ruleToken":"r1","exportable":true,"reason":null}],"fileJson":null,"refusal":null}}`, string(res.Data))
	named := schema.Exec(ctx, strings.Replace(packageExport, "ruleTokens:[]", `ruleTokens:["r1"]`, 1), "", nil)
	require.Empty(t, named.Errors)
	require.Equal(t, "file", automationWireData(t, named.Data, "exportAutomationPackage")["fileJson"])
	// Refused before the profile is looked up, but not before the rights are checked.
	unknown := strings.Replace(packagePlanQuery, `"profile"`, `"none"`, 1)
	many := `{packageKey:"m", metricKey:"temp"}`
	for doc, code := range map[string]string{
		strings.Replace(unknown, `"file"`, `"`+strings.Repeat("x", 32<<10+1)+`"`, 1):                        "TOO_LARGE",
		strings.Replace(unknown, many, strings.Repeat(many, 9), 1):                                          "TOO_MANY",
		strings.Replace(unknown, `rules:[`, `rules:[`+strings.Repeat(`{alarmKey:"a",ruleToken:"b"}`, 8), 1): "TOO_MANY",
		unknown: "PROFILE_UNAVAILABLE",
	} {
		res = schema.Exec(ctx, doc, "", nil)
		require.Empty(t, res.Errors)
		require.Equal(t, code, automationWireData(t, res.Data, "planAutomationPackage")["refusal"])
		res = schema.Exec(auth.WithClaims(ctx, scoped), doc, "", nil)
		require.Len(t, res.Errors, 1)
		require.ErrorIs(t, res.Errors[0].ResolverError, auth.ErrForbidden)
	}
	res = schema.Exec(ctx, packagePlanQuery, "", nil)
	require.Empty(t, res.Errors)
	alarm := automationWireData(t, res.Data, "planAutomationPackage")["alarms"].([]any)[0].(map[string]any)
	require.NotEmpty(t, alarm["reviewedDigest"])
	vars := map[string]any{"d": alarm["reviewedDigest"]}
	for _, replay := range []bool{false, true} {
		res = schema.Exec(ctx, packageApply, "", vars)
		require.Empty(t, res.Errors)
		require.Equal(t, map[string]any{"profileToken": "profile", "ruleToken": "new", "replayed": replay, "drifted": false}, automationWireData(t, res.Data, "applyAutomationPackageRule"))
	}
	vars["d"] = "other"
	res = schema.Exec(ctx, packageApply, "", vars)
	require.Len(t, res.Errors, 1)
	require.Equal(t, "CONFLICT", res.Errors[0].Extensions["code"])
	require.Equal(t, 2, peer.plans)
}
