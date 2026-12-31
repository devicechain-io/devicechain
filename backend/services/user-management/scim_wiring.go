// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"

	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/identity"
	"github.com/devicechain-io/dc-user-management/scimhttp"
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
	handler := scimhttp.New(scimStore{store: newIAMStore(), keys: keys}, Configuration.Auth.IssuerUrl, trusted)
	// The bare address too: the mux would answer it with a redirect, which says SCIM is here.
	Microservice.Mux().Handle(identity.ScimPath, handler)
	Microservice.Mux().Handle(identity.ScimPath+"/", handler)
	return nil
}

// scimStore admits SCIM requests from the identity store.
type scimStore struct {
	store *iam.Store
	keys  secrets.SecretStore
}

// Authenticate turns the store's refusal, and nothing else, into the handler's: any other error
// is an outage, which must never look like "not found" to a provider.
func (s scimStore) Authenticate(ctx context.Context, raw string) (uint, error) {
	d, err := s.store.AuthenticateScim(ctx, s.keys, raw)
	if errors.Is(err, iam.ErrScimDenied) {
		return 0, scimhttp.ErrDenied
	}
	if err != nil {
		return 0, err
	}
	return d.ID, nil
}
