// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/messaging"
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
			st.Values["natsMQTT5PreviewListenerPasswordBcrypt"] = "$2a$10$listenerlistenerlistenABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
			st.Values["natsMQTT5PreviewWorkerPasswordBcrypt"] = "$2a$10$workerworkerworkerworkABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
			st.Values["natsMQTT5PreviewOpsPasswordBcrypt"] = "$2a$10$opsopsopsopsopsopsopsoABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
			onVars, on := read()
			require.Contains(t, onVars, "nats_mqtt5_preview")
			require.Len(t, on["MQTT5_PREVIEW"], 2)
			require.Len(t, on["MQTT5_OPS"], 1)
			dm := natsauth.LoginUser("device-management")
			before, after := off[natsauth.AppAccount], on[natsauth.AppAccount]
			require.Len(t, after, len(before))
			for user, permissions := range before {
				if user != dm && user != natsauth.ServiceUser {
					require.Equal(t, permissions, after[user], user)
				}
			}
			require.NotContains(t, before[dm].Subscribe.Allow, natsauth.MQTT5StampedAuthorizeSubject(st.Instance))
			require.Contains(t, after[dm].Subscribe.Allow, natsauth.MQTT5StampedAuthorizeSubject(st.Instance))
			require.Equal(t, off[natsauth.SystemAccount], on[natsauth.SystemAccount])
			// The retained shared login is deny-only: it must deny the policy route both ways, or
			// it could ask or overhear what only the listener and the responder may.
			// That deny is the shared login's ONLY change on activation, and a Preview-off render
			// does not name the subject at all.
			if shared, ok := after[natsauth.ServiceUser]; ok {
				policy := messaging.MQTT5PolicySubject(st.Instance)
				offShared := before[natsauth.ServiceUser]
				require.NotContains(t, offShared.Publish.Deny, policy)
				require.NotNil(t, offShared.Subscribe)
				require.NotContains(t, offShared.Subscribe.Deny, policy)
				require.Equal(t, append(slices.Clone(offShared.Publish.Deny), policy), shared.Publish.Deny)
				require.NotNil(t, shared.Subscribe)
				require.Equal(t, append(slices.Clone(offShared.Subscribe.Deny), policy), shared.Subscribe.Deny)
				require.Equal(t, offShared.Publish.Allow, shared.Publish.Allow)
				require.Equal(t, offShared.Subscribe.Allow, shared.Subscribe.Allow)
			} else {
				require.Empty(t, sharedPassword, "premise: the upgrade render retains the shared login")
			}
		})
	}
}

// 🔴 nats-server takes a configured password as a bcrypt hash only in the shape ^\$2[abxy]\$NN\$ and
// compares anything else as PLAINTEXT. A "$2..." value of any other shape must be refused before the
// broker render, never handed over to become a literal password.
func TestMQTT5BrokerActivationRefusesWhatTheBrokerWouldReadAsPlaintext(t *testing.T) {
	good := "$2a$10$listenerlistenerlistenABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
	for _, bad := range []string{"$2a$listener", "$2a$10$tooshort", "$2z$10$listenerlistenerlistenABCDEFGHIJKLMNOPQRSTUVWXYZ01234",
		"$2x$10$listenerlistenerlistenABCDEFGHIJKLMNOPQRSTUVWXYZ01234",
		"$2a$1$listenerlistenerlistenABCDEFGHIJKLMNOPQRSTUVWXYZ012345", good + "x", "", "listener"} {
		st := &State{Instance: "acme", Values: map[string]string{
			"natsMQTT5PreviewGeneration":             "1",
			"natsMQTT5PreviewListenerPasswordBcrypt": bad,
			"natsMQTT5PreviewWorkerPasswordBcrypt":   "$2a$10$workerworkerworkerworkABCDEFGHIJKLMNOPQRSTUVWXYZ01234",
			"natsMQTT5PreviewOpsPasswordBcrypt":      "$2a$10$opsopsopsopsopsopsopsoABCDEFGHIJKLMNOPQRSTUVWXYZ01234",
		}}
		_, err := mqtt5PreviewBroker(st, map[string]map[string]natsauth.Permissions{})
		require.ErrorContains(t, err, "bcrypt", "%q was accepted as a broker hash", bad)
		st.Values["natsMQTT5PreviewListenerPasswordBcrypt"] = good
		_, err = mqtt5PreviewBroker(st, map[string]map[string]natsauth.Permissions{})
		require.NoError(t, err, "premise: the same state with a complete hash renders")
	}
}
