// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/natsauth"
)

func TestMQTT5BrokerPermissionRender(t *testing.T) {
	for _, sharedPassword := range []string{"", "legacy-password"} {
		name := "fresh"
		if sharedPassword != "" {
			name = "v1.12 upgrade"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			st := &State{Instance: "acme", Values: map[string]string{
				"natsCalloutIssuerPublic": "AISSUER",
				"natsServicePassword":     sharedPassword,
			}}
			read := func() (map[string]json.RawMessage, map[string]map[string]natsauth.Permissions) {
				t.Helper()
				require.NoError(t, writeBrokerPermissionsVarFile(dir, st))
				raw, err := os.ReadFile(filepath.Join(dir, brokerPermissionsVarFile))
				require.NoError(t, err)
				var vars map[string]json.RawMessage
				require.NoError(t, json.Unmarshal(raw, &vars))
				var encoded string
				require.NoError(t, json.Unmarshal(vars["nats_service_users"], &encoded))
				var accounts map[string]map[string]natsauth.Permissions
				require.NoError(t, json.Unmarshal([]byte(encoded), &accounts))
				return vars, accounts
			}
			offVars, off := read()
			require.NotContains(t, offVars, "nats_mqtt5_preview")
			require.NotContains(t, off, "MQTT5_PREVIEW")
			require.NotContains(t, off, "MQTT5_OPS")

			st.Values["natsMQTT5PreviewGeneration"] = "1"
			st.Values["natsMQTT5PreviewListenerPasswordBcrypt"] = "$2a$listener"
			st.Values["natsMQTT5PreviewWorkerPasswordBcrypt"] = "$2a$worker"
			st.Values["natsMQTT5PreviewOpsPasswordBcrypt"] = "$2a$ops"
			onVars, on := read()
			require.Contains(t, onVars, "nats_mqtt5_preview")
			require.Len(t, on["MQTT5_PREVIEW"], 2)
			require.Len(t, on["MQTT5_OPS"], 1)
			require.Equal(t, off[natsauth.AppAccount], on[natsauth.AppAccount])
			require.Equal(t, off[natsauth.SystemAccount], on[natsauth.SystemAccount])
		})
	}
}
