// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-user-management/identity"
	"github.com/devicechain-io/dc-user-management/scimhttp"
	"github.com/rs/zerolog/log"
)

// registerScimHandlerIfEnabled serves the SCIM address when the operator opted in
// (configureScim) and the instance has a public address, and registers nothing otherwise.
func registerScimHandlerIfEnabled(keys secrets.SecretStore) error {
	if !IdentityManager.ScimPreview() || !Configuration.OAuthEnabled() {
		return nil
	}
	trusted, err := Microservice.InstanceConfiguration.Infrastructure.Http.TrustedProxyPrefixes()
	if err != nil {
		return err
	}
	if len(trusted) == 0 {
		log.Warn().Msg("SCIM is on and no trusted proxy is configured (infrastructure.http.trustedProxies): " +
			"behind an ingress every caller shares one request limit, so one caller can make all identity providers wait")
	}
	handler := scimhttp.New(&scimhttp.StoreService{Store: newIAMStore(), Keys: keys}, Configuration.Auth.IssuerUrl, trusted)
	// The bare address too: the mux would answer it with a redirect, which says SCIM is here.
	Microservice.Mux().Handle(identity.ScimPath, handler)
	Microservice.Mux().Handle(identity.ScimPath+"/", handler)
	return nil
}
