// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/devicechain-io/dc-user-management/config"
	"github.com/devicechain-io/dc-user-management/identity"
	"github.com/stretchr/testify/require"
)

// SAML is on only for the one exact word, and a value nobody can have meant stops the service.
func TestInitializerEnablesSamlOnlyOnExplicitOptIn(t *testing.T) {
	for value, want := range map[string]error{"": identity.ErrSamlOff, "false": identity.ErrSamlOff, "true": identity.ErrSsoNoPublicIssuer} {
		var m identity.Manager
		m.SetSamlPreview(value != "true")
		require.NoError(t, configureSaml(&m, func(name string) string {
			require.Equal(t, config.SamlPreviewEnv, name)
			return value
		}))
		// Switched on, a Manager with no public address refuses for THAT reason instead.
		_, err := m.CreateSamlConnection(t.Context(), identity.SamlConnectionInput{})
		require.ErrorIs(t, err, want, value)
	}
	for _, bad := range []string{"TRUE", "1", "yes"} {
		require.Error(t, configureSaml(&identity.Manager{}, func(string) string { return bad }), bad)
	}
}

// The address a provider answers at is served on an instance that has a public address and opted
// in to SAML, on the public side only, and to a post only.
func TestTheSamlAnswerAddressIsServedOnlyWhereSamlIsOn(t *testing.T) {
	const address = "/sso/saml/acme-saml/acs"
	for _, c := range []struct {
		issuer string
		on     bool
		want   string
	}{
		{"https://iot.example.com/api/user-management", true, identity.SamlAcsPattern},
		{"https://iot.example.com/api/user-management", false, ""},
		{"", true, ""},
	} {
		ms := newUserManagementForRoutes(t, c.issuer)
		IdentityManager.SetSamlPreview(c.on)
		registerKeyHandlers()
		registerServiceTokenHandler(identity.ServiceTokenCeilingObserve)
		registerOAuthHandlersIfEnabled()
		registerSsoHandlersIfEnabled()
		registerAdminHandler()
		registerSettingsHandler()
		served := func(mux *http.ServeMux, method string) string {
			_, pattern := mux.Handler(httptest.NewRequest(method, address, nil))
			return pattern
		}
		require.Equal(t, c.want, served(ms.Mux(), http.MethodPost), "%+v", c)
		require.Empty(t, served(ms.Mux(), http.MethodGet), "%+v", c)
		require.Empty(t, served(internalAuthMux(), http.MethodPost), "%+v", c)
		if c.want == "" {
			continue
		}
		// What stands there is the handler. This Manager was built with no allowance for anybody.
		w := httptest.NewRecorder()
		ms.Mux().ServeHTTP(w, httptest.NewRequest(http.MethodPost, address, nil))
		require.Equal(t, http.StatusTooManyRequests, w.Code)
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	}
}
