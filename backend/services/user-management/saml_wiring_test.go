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

// The address a provider answers at is built and served by nothing, whatever is switched on.
func TestTheSamlAnswerAddressIsNotServedYet(t *testing.T) {
	ms := newUserManagementForRoutes(t, "https://iot.example.com/api/user-management")
	IdentityManager.SetSamlPreview(true)
	registerKeyHandlers()
	registerServiceTokenHandler(identity.ServiceTokenCeilingObserve)
	registerOAuthHandlersIfEnabled()
	registerSsoHandlersIfEnabled()
	registerAdminHandler()
	registerSettingsHandler()
	for _, mux := range []*http.ServeMux{ms.Mux(), internalAuthMux()} {
		_, pattern := mux.Handler(httptest.NewRequest(http.MethodPost, "/sso/saml/acme-saml/acs", nil))
		require.Empty(t, pattern)
	}
	// With the handler registered, the same question is answered.
	ms.Mux().Handle(identity.SamlAcsPattern, identity.SamlAcsHandler(IdentityManager))
	_, pattern := ms.Mux().Handler(httptest.NewRequest(http.MethodPost, "/sso/saml/acme-saml/acs", nil))
	require.Equal(t, identity.SamlAcsPattern, pattern)
}
