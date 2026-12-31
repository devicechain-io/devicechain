// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"compress/flate"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/stretchr/testify/require"
)

const samlTestDomain = "saml.acme.com"

// open makes the connection one people can sign in through: trusted, reached by an e-mail domain
// and switched on. No operation does the last two yet, so the store is written directly.
func (e *samlEnv) open() {
	e.t.Helper()
	e.approve()
	require.NoError(e.t, e.confirm(e.idp.Certs[0]))
	_, err := e.store.AddIdpDomain(e.ctx, e.detail().Connection.ID, samlTestDomain, "admin")
	require.NoError(e.t, err)
	e.exec("UPDATE iam_saml_connections SET enabled = true")
}

func (e *samlEnv) exec(sql string, args ...any) {
	e.t.Helper()
	require.NoError(e.t, e.db().Exec(sql, args...).Error)
}

func (e *samlEnv) begin(in BeginSsoInput) (*SsoBegin, string, error) {
	verifier, challenge := verifierPair()
	in.ReturnTo, in.CodeChallenge = ssoTestReturnTo, challenge
	b, err := e.m.BeginSso(e.ctx, in, e.source())
	return b, verifier, err
}

// states is every record in the state bucket, by its key.
func (e *samlEnv) begun() map[string]samlState {
	e.t.Helper()
	out := map[string]samlState{}
	keys, _ := e.m.ssoStateKV.Keys()
	for _, k := range keys {
		entry, err := e.m.ssoStateKV.Get(k)
		require.NoError(e.t, err)
		var st samlState
		require.NoError(e.t, json.Unmarshal(entry.Value(), &st))
		out[k] = st
	}
	return out
}

// ourCert is the certificate our metadata document gives the provider.
func (e *samlEnv) ourCert(connection string) *x509.Certificate {
	e.t.Helper()
	sp, err := e.m.SamlServiceProvider(e.ctx, connection)
	require.NoError(e.t, err)
	root, err := readBoundedXML([]byte(sp.Metadata))
	require.NoError(e.t, err)
	id, _ := root.attr("entityID")
	require.Equal(e.t, sp.EntityID, id)
	role := root.first(samlMetadataNS, "SPSSODescriptor")
	acs, _ := role.first(samlMetadataNS, "AssertionConsumerService").attr("Location")
	require.Equal(e.t, sp.AcsURL, acs)
	for _, flag := range []string{"AuthnRequestsSigned", "WantAssertionsSigned"} {
		v, _ := role.attr(flag)
		require.Equal(e.t, "true", v, flag)
	}
	text := role.first(samlMetadataNS, "KeyDescriptor").first(xmlDsigNS, "KeyInfo").first(xmlDsigNS, "X509Data").first(xmlDsigNS, "X509Certificate").text.String()
	der, err := base64.StdEncoding.DecodeString(text)
	require.NoError(e.t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(e.t, err)
	return cert
}

// received is what the provider makes of the address the browser brings: it checks the signature
// over the query as it arrived, with the certificate from our metadata, and opens the request.
func (e *samlEnv) received(address string) (request *xmlNode, relayState string) {
	e.t.Helper()
	own, sent, ok := strings.Cut(address, "&SAMLRequest=")
	require.True(e.t, ok, address)
	require.Equal(e.t, e.idp.SsoURL, own, "the browser goes to the approved address")
	signed, signature, ok := strings.Cut("SAMLRequest="+sent, "&Signature=")
	require.True(e.t, ok)
	signature, err := url.QueryUnescape(signature)
	require.NoError(e.t, err)
	raw, err := base64.StdEncoding.DecodeString(signature)
	require.NoError(e.t, err)
	digest := sha256.Sum256([]byte(signed))
	require.NoError(e.t, rsa.VerifyPKCS1v15(e.ourCert("acme-saml").PublicKey.(*rsa.PublicKey), crypto.SHA256, digest[:], raw))
	q, err := url.ParseQuery(signed)
	require.NoError(e.t, err)
	require.Equal(e.t, xmlRsaSha256, q.Get("SigAlg"))
	deflated, err := base64.StdEncoding.DecodeString(q.Get("SAMLRequest"))
	require.NoError(e.t, err)
	doc, err := io.ReadAll(flate.NewReader(strings.NewReader(string(deflated))))
	require.NoError(e.t, err)
	request, err = readBoundedXML(doc)
	require.NoError(e.t, err)
	return request, q.Get("RelayState")
}

func TestASamlSignInBeginsWithASignedRequest(t *testing.T) {
	e := newSamlEnv(t)
	e.open()
	seen := map[string]bool{}
	for name, in := range map[string]BeginSsoInput{"by its token": {Connection: "acme-saml"}, "by an address": {Email: "ada@" + samlTestDomain}} {
		b, verifier, err := e.begin(in)
		require.NoError(t, err, name)
		request, relayState := e.received(b.AuthorizationURL)
		require.Equal(t, "AuthnRequest", request.name.Local)
		st, ok := e.begun()[relayState]
		require.True(t, ok, "the RelayState is the key of the record")
		for attr, want := range map[string]string{
			"ID": st.RequestID, "Version": "2.0", "Destination": e.idp.SsoURL, "ProtocolBinding": samlPostBinding,
			"AssertionConsumerServiceURL": ssoTestIssuerURL + "/sso/saml/acme-saml/acs",
		} {
			got, _ := request.attr(attr)
			require.Equal(t, want, got, attr)
		}
		_, _, err = request.time("IssueInstant", true)
		require.NoError(t, err)
		require.Equal(t, ssoTestIssuerURL+"/sso/saml/acme-saml", request.first(samlAssertionNS, "Issuer").text.String())
		format, _ := request.first(samlProtocolNS, "NameIDPolicy").attr("Format")
		require.Equal(t, samlFormatPersisted, format)

		// What the answer will be held to, none of which the browser saw but the two names.
		require.Equal(t, ssoKindSaml, st.Kind)
		require.Equal(t, ssoKindLogin, st.Purpose)
		require.Equal(t, e.detail().Connection.ID, st.ConnectionID)
		require.Equal(t, e.detail().Settings.TenantIncarnation, st.TenantIncarnation)
		require.Equal(t, e.revision(), st.TrustRevision)
		require.Equal(t, ssoTestReturnTo, st.ReturnTo)
		require.True(t, verifyPKCE(verifier, st.CodeChallenge))
		require.WithinDuration(t, time.Now(), st.BeganAt, time.Minute)
		require.Regexp(t, xmlID, st.RequestID)
		require.NotContains(t, st.RequestID, relayState, "the request's ID can be worked out from the RelayState")
		for _, random := range []string{relayState, st.RequestID} {
			require.GreaterOrEqual(t, len(random), 43)
			require.False(t, seen[random], "used twice")
			seen[random] = true
		}
	}
}

// Everything a connection needs is asked for at the moment somebody signs in, and what is
// refused leaves no record behind.
func TestASamlSignInDoesNotBeginUnlessEverythingStands(t *testing.T) {
	for name, spoil := range map[string]func(e *samlEnv){
		"the Preview is off":      func(e *samlEnv) { e.m.SetSamlPreview(false) },
		"it is switched off":      func(e *samlEnv) { e.exec("UPDATE iam_saml_connections SET enabled = false") },
		"its certificate retired": func(e *samlEnv) { e.retire(e.idp.Certs[0]) },
		"its certificate ran out": func(e *samlEnv) { e.exec("UPDATE iam_saml_certificates SET not_after = ?", time.Now().Add(-time.Hour)) },
		"the tenant is disabled":  func(e *samlEnv) { e.exec("UPDATE iam_tenants SET enabled = false") },
		"the tenant is going":     func(e *samlEnv) { e.exec("UPDATE iam_tenants SET purge_state = 'purging'") },
		"the tenant is a new one": func(e *samlEnv) {
			e.exec("UPDATE iam_saml_connections SET tenant_incarnation = tenant_incarnation + 1")
		},
		"its trust is gone":       func(e *samlEnv) { e.exec("DELETE FROM iam_saml_connections") },
		"its signing key is gone": func(e *samlEnv) { e.exec("DELETE FROM secrets WHERE name = 'sso/connection/2'") },
		"its key is another thing": func(e *samlEnv) {
			require.NoError(e.t, e.m.secrets.Put(e.ctx, iam.IdpConnectionSecretRef(2), []byte("x")))
		},
		"its key is not RSA": func(e *samlEnv) {
			key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			require.NoError(e.t, err)
			der, err := x509.MarshalPKCS8PrivateKey(key)
			require.NoError(e.t, err)
			text := append(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE" + " KEY", Bytes: der}),
				pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: NewSamlCert(e.t, key).Cert.Raw})...)
			require.NoError(e.t, e.m.secrets.Put(e.ctx, iam.IdpConnectionSecretRef(2), text))
		},
	} {
		e := newSamlEnv(t)
		e.open()
		require.EqualValues(t, 2, e.detail().Connection.ID)
		_, _, err := e.begin(BeginSsoInput{Connection: "acme-saml"})
		require.NoError(t, err, "the control")
		require.Len(t, e.begun(), 1)
		spoil(e)
		b, _, err := e.begin(BeginSsoInput{Connection: "acme-saml"})
		require.ErrorIs(t, err, ErrSsoUnavailable, name)
		require.Nil(t, b, name)
		// To somebody who gives an address it is as if there were no connection.
		b, _, err = e.begin(BeginSsoInput{Email: "ada@" + samlTestDomain})
		require.Nil(t, b, name)
		if !strings.Contains(name, "key") {
			require.NoError(t, err, name)
		}
		require.Len(t, e.begun(), 1, name)
	}
}

func TestASamlSignInBeginsOnlyForWhatItCanFinish(t *testing.T) {
	e := newSamlEnv(t)
	e.open()
	conn := e.detail().Connection
	for kind, ok := range map[string]bool{ssoKindLogin: true, ssoKindAuthorize: true, ssoKindBoundLink: false, ssoKindSaml: false, "": false} {
		_, _, err := e.m.beginWithState(e.ctx, &conn, ssoState{Kind: kind})
		if ok {
			require.NoError(t, err, kind)
		} else {
			require.ErrorIs(t, err, ErrSsoUnavailable, kind)
		}
	}
	require.Len(t, e.begun(), 2)
	_, challenge := verifierPair()
	for _, to := range []string{"https://evil.example/login/sso/complete", ssoTestIssuerURL + "/elsewhere", ""} {
		_, err := e.m.BeginSso(e.ctx, BeginSsoInput{Connection: "acme-saml", ReturnTo: to, CodeChallenge: challenge}, e.source())
		require.ErrorIs(t, err, ErrSsoInvalidRequest, to)
	}
}

// The callback for the other protocol does nothing with a SAML sign-in's record.
func TestTheOidcCallbackRefusesASamlSignIn(t *testing.T) {
	e := newSamlEnv(t)
	e.open()
	b, _, err := e.begin(BeginSsoInput{Connection: "acme-saml"})
	require.NoError(t, err)
	_, relayState := e.received(b.AuthorizationURL)
	l := e.callback(t, "acme-saml", url.Values{"state": {relayState}, "code": {"x"}})
	require.Nil(t, l.Location)
	require.Equal(t, 1, e.metrics.count("unknown", SsoOutcomeStateInvalid))
	require.Contains(t, e.begun(), relayState, "the other protocol's sign-in is not the callback's to spend")

	// Not when it is out of date either.
	st := e.begun()[relayState]
	st.BeganAt = time.Now().Add(-SsoStateTTL - time.Second)
	e.rewrite(relayState, st)
	e.callback(t, "acme-idp", url.Values{"state": {relayState}, "code": {"x"}})
	require.Contains(t, e.begun(), relayState)
}

// Each connection signs with a key of its own, which is sealed, and goes when it goes.
func TestASamlConnectionHasItsOwnSigningKey(t *testing.T) {
	e := newSamlEnv(t)
	ctx := context.Background()
	_, err := e.m.CreateSamlConnection(ctx, SamlConnectionInput{Token: "other", Name: "O", Tenant: "acme", Metadata: e.idp.Metadata()})
	require.NoError(t, err)
	first, second := e.ourCert("acme-saml"), e.ourCert("other")
	require.False(t, first.PublicKey.(*rsa.PublicKey).Equal(second.PublicKey))
	require.Equal(t, first.Raw, e.ourCert("acme-saml").Raw, "it stays the same")
	require.Greater(t, time.Until(first.NotAfter), 9*365*24*time.Hour)

	ref := iam.IdpConnectionSecretRef(e.detail().Connection.ID)
	var stored string
	require.NoError(t, e.db().Raw("SELECT ciphertext FROM secrets WHERE name = ?", ref.Name).Scan(&stored).Error)
	require.NotEmpty(t, stored)
	require.NotContains(t, stored, "PRIVATE KEY")
	removed, err := e.m.DeleteSamlConnection(ctx, "acme-saml")
	require.NoError(t, err)
	require.True(t, removed)
	_, err = e.m.secrets.Resolve(ctx, ref)
	require.ErrorIs(t, err, secrets.ErrSecretNotFound)
	_, err = e.m.SamlServiceProvider(ctx, "acme-saml")
	require.ErrorIs(t, err, ErrIdpNotFound)
	_, err = e.m.SamlServiceProvider(ctx, "acme-idp")
	require.ErrorIs(t, err, ErrIdpNotFound, "an OpenID Connect connection's secret is not a key")
}
