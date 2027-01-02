// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/boardreport"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
)

// The board-report caller's credential and its tenant list reach notification-management, which
// hosts it, and user-management, which checks it, and nothing else. A profile without
// notification-management carries neither.
func TestBoardReportsReachTheirTwoServicesOnly(t *testing.T) {
	st := withComposeBasics(mintState(t))
	const subject, stamp = auth.BoardReportCaller, "credential-revision"
	for _, profile := range []string{"default", "full", "telemetry"} {
		t.Run(profile, func(t *testing.T) {
			st.Profile = profile
			vals := helmValues(st)
			withAreaMintCredentialStamps(vals, map[string]string{subject: stamp})
			setBoardReportTenants(vals, "acme", "west")
			seen := 0
			for _, doc := range renderChartDocsAndHooks(t, shippedChart(t), vals) {
				raw, err := json.Marshal(doc)
				require.NoError(t, err)
				if doc["kind"] != "Deployment" {
					require.NotContains(t, string(raw), areaMintSecretName(st.Instance, subject))
					require.NotContains(t, string(raw), boardreport.TenantsEnv)
					continue
				}
				var d appsv1.Deployment
				require.NoError(t, json.Unmarshal(raw, &d))
				if profile == "telemetry" || (d.Name != "notification-management" && d.Name != "user-management") {
					require.NotContains(t, string(raw), auth.AreaMintCredentialDir+"/"+subject, d.Name)
					require.NotContains(t, string(raw), boardreport.TenantsEnv, d.Name)
					continue
				}
				seen++
				require.Equal(t, stamp, d.Spec.Template.Annotations[areaMintStampAnnotationPrefix+subject])
				require.Equal(t, []string{"acme,west"}, envValues(d, boardreport.TenantsEnv), d.Name)
				mounts, volumes := mintVolumes(doc)
				var secret map[string]interface{}
				for i := range volumes {
					if volumes[i]["name"] == "mint-"+subject {
						secret = volumes[i]["secret"].(map[string]interface{})
						require.Equal(t, auth.AreaMintCredentialDir+"/"+subject, mounts[i]["mountPath"])
						require.Equal(t, true, mounts[i]["readOnly"])
					}
				}
				// Optional in both: without it alarm notifications must go on.
				require.Equal(t, map[string]interface{}{
					"secretName": areaMintSecretName(st.Instance, subject), "optional": true,
					"items": []interface{}{map[string]interface{}{"key": areaMintCredentialKey, "path": areaMintCredentialKey}},
				}, secret, d.Name)
			}
			if profile == "telemetry" {
				require.Zero(t, seen)
			} else {
				require.Equal(t, 2, seen)
			}
		})
	}
}

// Off by default, and the list has one home: an extraEnv entry could set it on one service alone.
func TestBoardReportTenantsAreOffByDefaultAndSetInOnePlace(t *testing.T) {
	st := withComposeBasics(mintState(t))
	st.Profile = "default"
	for _, doc := range renderChartDocs(t, shippedChart(t), helmValues(st)) {
		raw, err := json.Marshal(doc)
		require.NoError(t, err)
		require.NotContains(t, string(raw), boardreport.TenantsEnv)
	}
	for _, area := range []string{"notification-management", "user-management"} {
		vals := helmValues(st)
		areaValues(vals, area)["extraEnv"] = []interface{}{map[string]interface{}{"name": boardreport.TenantsEnv, "value": "acme"}}
		_, err := renderChartClientSide(t.Context(), shippedChart(t), vals)
		require.ErrorContains(t, err, "boardReports.tenants", area)
	}
	vals := helmValues(st)
	setBoardReportTenants(vals, "not a token")
	_, err := renderChartClientSide(t.Context(), shippedChart(t), vals)
	require.ErrorContains(t, err, "boardReports")
}

// The list is a values-file setting, so `dcctl` takes it.
func TestBoardReportTenantsAreATunableValue(t *testing.T) {
	require.Contains(t, strings.Join(tunableValues, "\n"), "functionalAreas.notification-management.boardReports.tenants")
}

func TestSMSPreviewChart(t *testing.T) {
	const setting = "DC_SMS_PREVIEW_TENANTS"
	require.Contains(t, tunableValues, "functionalAreas.notification-management.smsPreview.tenants")
	st := withComposeBasics(mintState(t))
	st.Profile = "default"
	vals := helmValues(st)
	for _, doc := range renderChartDocs(t, shippedChart(t), vals) {
		raw, err := json.Marshal(doc)
		require.NoError(t, err)
		require.NotContains(t, string(raw), setting)
	}
	tenant := map[string]any{"origin": "https://sms.example.com", "dailyLimit": 4}
	areaValues(vals, "notification-management")["smsPreview"] = map[string]any{"tenants": map[string]any{"acme": tenant}}
	seen := 0
	for _, doc := range renderChartDocs(t, shippedChart(t), vals) {
		raw, err := json.Marshal(doc)
		require.NoError(t, err)
		var d appsv1.Deployment
		if doc["kind"] == "Deployment" {
			require.NoError(t, json.Unmarshal(raw, &d))
		}
		if d.Name == "notification-management" {
			seen++
			require.Equal(t, []string{`{"acme":{"dailyLimit":4,"origin":"https://sms.example.com"}}`}, envValues(d, setting))
		} else {
			require.NotContains(t, string(raw), setting)
		}
	}
	require.Equal(t, 1, seen)
	tenant["extra"] = true
	_, err := renderChartClientSide(t.Context(), shippedChart(t), vals)
	require.ErrorContains(t, err, "smsPreview")
}

func areaValues(vals map[string]interface{}, area string) map[string]interface{} {
	areas, _ := vals["functionalAreas"].(map[string]interface{})
	if areas == nil {
		areas = map[string]interface{}{}
		vals["functionalAreas"] = areas
	}
	cfg, _ := areas[area].(map[string]interface{})
	if cfg == nil {
		cfg = map[string]interface{}{}
		areas[area] = cfg
	}
	return cfg
}

func setBoardReportTenants(vals map[string]interface{}, tenants ...interface{}) {
	areaValues(vals, "notification-management")["boardReports"] = map[string]interface{}{"tenants": tenants}
}

func envValues(d appsv1.Deployment, name string) (out []string) {
	for _, c := range d.Spec.Template.Spec.Containers {
		for _, env := range c.Env {
			if env.Name == name {
				out = append(out, env.Value)
			}
		}
	}
	return out
}
