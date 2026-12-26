// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"crypto/rsa"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/devicechain-io/dc-fleet/internal/provideridentitytest"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

// identityContractBrowser is an executable specification for the later callback
// slice. The caller selects the issuer and keys before the credential is read.
// It uses the same client and nonce for both fixtures to isolate the trust root.
type identityContractBrowser struct {
	fixtures provideridentitytest.Fixtures
}

func (b identityContractBrowser) verify(raw, issuer string, keys map[string]*rsa.PublicKey, claims jwt.Claims) error {
	_, err := jwt.ParseWithClaims(raw, claims, func(token *jwt.Token) (any, error) {
		kid, _ := token.Header["kid"].(string)
		if keys[kid] == nil {
			return nil, errors.New("unknown fixture verification key")
		}
		return keys[kid], nil
	}, jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer(issuer),
		jwt.WithAudience(provideridentitytest.ClientID), jwt.WithExpirationRequired(),
		jwt.WithTimeFunc(func() time.Time { return b.fixtures.Now }))
	return err
}

func (b identityContractBrowser) actor(raw string, mode IdentityIssuerMode) (Actor, error) {
	switch mode {
	case IdentityIssuerBuiltin:
		var c BuiltinIDTokenClaims
		if err := b.verify(raw, provideridentitytest.BuiltinIssuer, b.fixtures.BuiltinKeys, &c); err != nil {
			return Actor{}, err
		}
		if len(c.Audience) != 1 || c.Nonce != provideridentitytest.Nonce || c.Subject == "" ||
			c.Principal == "" || c.SessionEpoch == "" || c.SessionID == "" {
			return Actor{}, errors.New("incomplete first-party fixture claims")
		}
		return Actor{Issuer: c.Issuer, Subject: c.Principal, Incarnation: auth.IdentityIncarnation(c.SessionEpoch), Sid: string(c.SessionID)}, nil
	case IdentityIssuerExternal:
		var c struct {
			jwt.RegisteredClaims
			Nonce string `json:"nonce"`
		}
		if err := b.verify(raw, provideridentitytest.ExternalIssuer, b.fixtures.ExternalKeys, &c); err != nil {
			return Actor{}, err
		}
		if len(c.Audience) != 1 || c.Nonce != provideridentitytest.Nonce || c.Subject == "" {
			return Actor{}, errors.New("incomplete external fixture claims")
		}
		return Actor{Issuer: c.Issuer, Subject: c.Subject, Incarnation: ExternalIdentityIncarnationPrefix + provideridentitytest.ClientID, Sid: "local-browser-session"}, nil
	default:
		return Actor{}, errors.New("unknown fixture issuer mode")
	}
}

func TestProviderIdentityContractRejectsCrossIssuerTokens(t *testing.T) {
	f := provideridentitytest.New(t)
	b := identityContractBrowser{f}
	// Trust the managed key here to isolate exact issuer matching from signature checking.
	var managed BuiltinIDTokenClaims
	require.NoError(t, b.verify(f.ManagedIDToken, provideridentitytest.ManagedIssuer, f.ManagedKeys, &managed))
	require.ErrorIs(t, b.verify(f.ManagedIDToken, provideridentitytest.BuiltinIssuer, f.ManagedKeys, &managed), jwt.ErrTokenInvalidIssuer)
	_, err := b.actor(f.ManagedIDToken, IdentityIssuerBuiltin)
	require.Error(t, err)

	// The second managed token passes the same issuer and audience checks as the
	// genuine ID token when verified with the managed key. Only the signature
	// distinguishes it when the callback selects the built-in trust root.
	var collision BuiltinIDTokenClaims
	require.NoError(t, b.verify(f.WrongKeyIDToken, provideridentitytest.BuiltinIssuer, f.ManagedKeys, &collision))
	_, err = b.actor(f.WrongKeyIDToken, IdentityIssuerBuiltin)
	require.ErrorIs(t, err, jwt.ErrTokenSignatureInvalid)

	_, err = b.actor(f.ExternalIDToken, IdentityIssuerBuiltin)
	require.Error(t, err)
	_, err = b.actor(f.BuiltinIDToken, IdentityIssuerExternal)
	require.Error(t, err)
}

func TestProviderIdentityContractMapsBrowserAndBearerGrants(t *testing.T) {
	f := provideridentitytest.New(t)
	b := identityContractBrowser{f}
	validator := auth.NewValidatorFromKeys(f.BuiltinKeys)
	bearerClaims, err := validator.ValidateIdentity(f.BuiltinBearer)
	require.NoError(t, err)
	bearer, err := ActorFromIdentity(bearerClaims, provideridentitytest.BuiltinIssuer)
	require.NoError(t, err)
	browser, err := b.actor(f.BuiltinIDToken, IdentityIssuerBuiltin)
	require.NoError(t, err)
	require.Equal(t, bearer, browser)

	var signed BuiltinIDTokenClaims
	require.NoError(t, b.verify(f.BuiltinIDToken, provideridentitytest.BuiltinIssuer, f.BuiltinKeys, &signed))
	require.Equal(t, provideridentitytest.BuiltinSub, signed.Subject)
	require.Equal(t, provideridentitytest.Principal, signed.Principal)
	require.Equal(t, auth.AmrPasswordOTP(), signed.Amr)
	require.NotNil(t, signed.AuthTime)
	require.NotNil(t, signed.MfaTime)
	require.Equal(t, f.Now.Add(-3*time.Minute).Unix(), signed.AuthTime.Unix())
	require.Equal(t, f.Now.Add(-2*time.Minute).Unix(), signed.MfaTime.Unix())
	var externalClaims jwt.MapClaims
	require.NoError(t, b.verify(f.ExternalIDToken, provideridentitytest.ExternalIssuer, f.ExternalKeys, &externalClaims))
	require.Equal(t, signed.Principal, externalClaims["email"])

	store := contractGrantStore{oneInstanceStore: oneInstanceStore{observedInstance(f.Now)}, grantee: bearer}
	for _, tc := range []struct {
		name, token string
		mode        IdentityIssuerMode
		want        Actor
		allowed     bool
	}{
		{"built-in", f.BuiltinIDToken, IdentityIssuerBuiltin, bearer, true},
		{"re-created", f.RecreatedIDToken, IdentityIssuerBuiltin, Actor{
			Issuer: provideridentitytest.BuiltinIssuer, Subject: provideridentitytest.Principal,
			Incarnation: auth.IdentityIncarnation(provideridentitytest.RecreatedEpoch), Sid: string(provideridentitytest.RecreatedSID),
		}, false},
		{"external same email", f.ExternalIDToken, IdentityIssuerExternal, Actor{
			Issuer: provideridentitytest.ExternalIssuer, Subject: provideridentitytest.ExternalSub,
			Incarnation: "oidc1.fleet-console", Sid: "local-browser-session",
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			actor, err := b.actor(tc.token, tc.mode)
			require.NoError(t, err)
			allowed, err := store.Authorized(t.Context(), "project-a", actor, PermissionRead)
			require.NoError(t, err)
			require.Equal(t, tc.allowed, allowed)
			require.Equal(t, tc.want, actor)
		})
	}
}

// contractGrantStore gives exactly one project the built-in incarnation grant.
// Session ID never enters grant matching.
type contractGrantStore struct {
	oneInstanceStore
	grantee Actor
	err     error
	asked   bool
	all     bool // every permission, not only reading and planning
}

func (s *contractGrantStore) Authorized(_ context.Context, project string, actor Actor, permission string) (bool, error) {
	s.asked = true
	allowed := project == s.record.Project && actor.Issuer == s.grantee.Issuer &&
		actor.Subject == s.grantee.Subject && actor.Incarnation == s.grantee.Incarnation &&
		(s.all || permission == PermissionRead || permission == PermissionPlan)
	return allowed, s.err
}

func TestProviderIdentityContractBearerRefusals(t *testing.T) {
	f := provideridentitytest.New(t)
	store := &contractGrantStore{oneInstanceStore: oneInstanceStore{observedInstance(f.Now)}, grantee: Actor{
		Issuer: provideridentitytest.BuiltinIssuer, Subject: provideridentitytest.Principal,
		Incarnation: auth.IdentityIncarnation(provideridentitytest.Epoch),
	}}
	h, err := NewStockHandler(store, auth.NewValidatorFromKeys(f.BuiltinKeys).ValidateIdentity,
		provideridentitytest.BuiltinIssuer, "v1.15.0", time.Minute)
	require.NoError(t, err)
	const instances = "/provider/v1/projects/project-a/instances"
	for _, tc := range []struct {
		name, method, path, token, code string
		status                          int
		lookup, storeUnavailable        bool
	}{
		{"original bearer", "GET", instances, f.BuiltinBearer, "", 200, true, false},
		{"ID token on bearer path", "GET", instances, f.BuiltinIDToken, "Unauthorized", 401, false, false},
		{"managed-instance issuer", "GET", instances, f.ManagedBearer, "Unauthorized", 401, false, false},
		{"managed-instance key", "GET", instances, f.WrongKeyBearer, "Unauthorized", 401, false, false},
		{"re-created bearer", "GET", instances, f.RecreatedBearer, "NotFound", 404, true, false},
		{"different project", "GET", "/provider/v1/projects/project-b/instances", f.BuiltinBearer, "NotFound", 404, true, false},
		{"adoption requires accept grant", "POST", "/provider/v1/projects/project-a/instance-adoptions", f.BuiltinBearer, "NotFound", 404, true, false},
		{"grant lookup unavailable", "GET", instances, f.BuiltinBearer, "InventoryUnavailable", 503, true, true},
		{"launch disabled", "POST", instances, f.BuiltinBearer, "NotExecutableInThisBuild", 501, true, false},
		{"change requires request grant", "POST", instances + "/instance-1/operations", f.BuiltinBearer, "NotFound", 404, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store.asked, store.err = false, nil
			if tc.storeUnavailable {
				store.err = errors.New("grant store unavailable")
			}
			r := httptest.NewRequest(tc.method, tc.path, nil)
			r.Header.Set("Authorization", "Bearer "+tc.token)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			require.Equal(t, tc.status, w.Code, w.Body.String())
			require.Equal(t, tc.lookup, store.asked)
			if tc.code != "" {
				require.JSONEq(t, `{"code":"`+tc.code+`"}`, w.Body.String())
			}
			if tc.status == http.StatusUnauthorized {
				require.Equal(t, "Bearer", w.Header().Get("WWW-Authenticate"))
			}
		})
	}
}
