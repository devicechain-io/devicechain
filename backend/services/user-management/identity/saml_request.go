// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"bytes"
	"compress/flate"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"encoding/xml"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// This instance as a SAML service provider. Every connection has an entity ID, a return address
// and a signing key of its own, so what is said to or by one provider means nothing on another
// connection.

const (
	// samlPathPrefix, with the connection's token after it, is the connection's entity ID on the
	// issuer's origin; samlAcsSuffix makes it the address the provider answers at.
	samlPathPrefix = "/sso/saml/"
	samlAcsSuffix  = "/acs"

	samlPostBinding = "urn:oasis:names:tc:SAML:2.0:bindings:HTTP-POST"
	samlTimeLayout  = "2006-01-02T15:04:05Z"

	// samlKeyYears is long because nothing here renews the certificate: a provider that has it
	// pins the key, and another key is another connection.
	samlKeyYears = 10
)

func (m *Manager) samlEntityID(connection string) string {
	return strings.TrimSuffix(m.issuerUrl, "/") + samlPathPrefix + connection
}

func (m *Manager) samlAcsURL(connection string) string {
	return m.samlEntityID(connection) + samlAcsSuffix
}

// newSamlSigningKey makes a connection's own signing key and the certificate its provider knows
// it by, as one PEM text. It is sealed in the secret store like any other credential of ours.
func newSamlSigningKey(connection string, now time.Time) ([]byte, error) {
	key, err := auth.GenerateKeyPair()
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, err
	}
	// The token does not have to fit a common name, which holds 64 characters.
	template := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "DeviceChain SAML", SerialNumber: connection},
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(samlKeyYears, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		return nil, err
	}
	text, err := auth.EncodePrivateKeyPEM(key)
	if err != nil {
		return nil, err
	}
	return append(text, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})...), nil
}

// samlSigningKey opens a connection's signing key.
func (m *Manager) samlSigningKey(ctx context.Context, conn *iam.IdpConnection) (*tls.Certificate, error) {
	if m.secrets == nil {
		return nil, errors.New("no secret store is configured")
	}
	text, err := m.secrets.Resolve(ctx, iam.IdpConnectionSecretRef(conn.ID))
	if err != nil {
		return nil, err
	}
	pair, err := tls.X509KeyPair(text, text)
	if err != nil {
		return nil, errors.New("the connection's signing key could not be read")
	}
	// Everything that names the algorithm of our signature says RSA.
	if _, ok := pair.PrivateKey.(*rsa.PrivateKey); !ok {
		return nil, errors.New("the connection's signing key is not an RSA key")
	}
	return &pair, nil
}

// SamlServiceProvider is what an administrator enters at the provider.
type SamlServiceProvider struct {
	EntityID string
	AcsURL   string
	// Metadata says the same, and our signing certificate, as a SAML metadata document.
	Metadata string
}

// SamlServiceProvider describes this instance to one connection's provider, or ErrIdpNotFound.
func (m *Manager) SamlServiceProvider(ctx context.Context, token string) (*SamlServiceProvider, error) {
	if m.issuerUrl == "" {
		return nil, ErrSsoNoPublicIssuer
	}
	d, err := m.SamlConnection(ctx, token)
	if err != nil {
		return nil, err
	}
	key, err := m.samlSigningKey(ctx, &d.Connection)
	if err != nil {
		return nil, err
	}
	sp := &SamlServiceProvider{EntityID: m.samlEntityID(token), AcsURL: m.samlAcsURL(token)}
	sp.Metadata = fmt.Sprintf(`<md:EntityDescriptor xmlns:md="%s" xmlns:ds="%s" entityID="%s">`+
		`<md:SPSSODescriptor AuthnRequestsSigned="true" WantAssertionsSigned="true" protocolSupportEnumeration="%s">`+
		`<md:KeyDescriptor use="signing"><ds:KeyInfo><ds:X509Data><ds:X509Certificate>%s</ds:X509Certificate></ds:X509Data></ds:KeyInfo></md:KeyDescriptor>`+
		`<md:NameIDFormat>%s</md:NameIDFormat>`+
		`<md:AssertionConsumerService Binding="%s" Location="%s" index="0" isDefault="true"/>`+
		`</md:SPSSODescriptor></md:EntityDescriptor>`,
		samlMetadataNS, xmlDsigNS, xmlText(sp.EntityID), samlProtocolNS, base64.StdEncoding.EncodeToString(key.Certificate[0]),
		samlFormatPersisted, samlPostBinding, xmlText(sp.AcsURL))
	return sp, nil
}

func xmlText(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s)) // a buffer takes every write
	return b.String()
}

// ssoKindSaml is a sign-in begun through a SAML connection. It is a kind of its own in the state
// bucket, so the OpenID Connect callback, of this release or an earlier one, refuses the record.
const ssoKindSaml = "saml"

// samlState is the record a SAML sign-in begins with. RelayState is its key and nothing more:
// everything the answer is held to stands here, where the browser cannot reach it.
type samlState struct {
	// ssoState's Kind is ssoKindSaml. What it was begun for is Purpose.
	ssoState
	Purpose string `json:"purpose"`
	// RequestID is random too and never derived from the RelayState, which travels beside the
	// answer outside its signature.
	RequestID string `json:"request_id"`
	// The tenant and the trust the sign-in was begun under. It does not continue under others.
	TenantIncarnation uint  `json:"tenant_incarnation"`
	TrustRevision     int64 `json:"trust_revision"`
}

// samlForSignIn is a connection people may sign in through right now, or gorm.ErrRecordNotFound.
// It is asked at the begin, at the answer, at the completion and for as long as a session lives.
func (m *Manager) samlForSignIn(ctx context.Context, connectionID uint) (*iam.SamlDetail, error) {
	if !m.samlPreview {
		return nil, gorm.ErrRecordNotFound
	}
	return m.iam.SamlForSignIn(ctx, connectionID)
}

// canBegin is whether a sign-in can begin through conn, in the protocol it speaks.
func (m *Manager) canBegin(ctx context.Context, conn *iam.IdpConnection) bool {
	if conn.Protocol != iam.IdpProtocolSaml {
		return usableConnection(conn)
	}
	_, err := m.samlForSignIn(ctx, conn.ID)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		log.Error().Err(err).Str("connection", conn.Token).Msg("A SAML connection could not be read.")
	}
	return err == nil
}

// beginSaml is beginWithState for a SAML connection: it writes the record and returns the
// provider's address with a signed request in it.
func (m *Manager) beginSaml(ctx context.Context, conn *iam.IdpConnection, st ssoState) (*SsoBegin, string, error) {
	// Linking one's own account is not offered through SAML: an operator approves every link.
	if st.Kind != ssoKindLogin && st.Kind != ssoKindAuthorize {
		return nil, "", ErrSsoUnavailable
	}
	d, err := m.samlForSignIn(ctx, conn.ID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		m.countSso(conn.Token, SsoOutcomeRefusedConnectionUnusable)
		return nil, "", ErrSsoUnavailable
	}
	fail := func(err error, what string) (*SsoBegin, string, error) {
		log.Error().Err(err).Str("connection", conn.Token).Msg(what)
		return nil, "", ErrSsoUnavailable
	}
	if err != nil {
		return fail(err, "A SAML connection could not be read.")
	}
	relayState, err := randomKey()
	if err != nil {
		return nil, "", ErrSsoUnavailable
	}
	id, err := randomKey()
	if err != nil {
		return nil, "", ErrSsoUnavailable
	}
	rec := samlState{ssoState: st, Purpose: st.Kind, RequestID: "_" + id,
		TenantIncarnation: d.Settings.TenantIncarnation, TrustRevision: d.Settings.TrustRevision}
	rec.Kind, rec.ConnectionID, rec.BeganAt = ssoKindSaml, conn.ID, m.clock().UTC()
	key, err := m.samlSigningKey(ctx, conn)
	if err != nil {
		return fail(err, "A SAML connection's signing key could not be opened.")
	}
	address, err := m.samlRequestURL(d, key, rec.RequestID, relayState)
	if err != nil {
		return fail(err, "A SAML request could not be signed.")
	}
	if err := m.putSsoState(conn, relayState, rec); err != nil {
		return nil, "", err
	}
	return &SsoBegin{AuthorizationURL: address}, relayState, nil
}

// samlRequestURL is the approved sign-in address with a request for this connection, signed the
// way the HTTP-Redirect binding says: over the query exactly as it is sent.
func (m *Manager) samlRequestURL(d *iam.SamlDetail, key *tls.Certificate, id, relayState string) (string, error) {
	request := fmt.Sprintf(`<samlp:AuthnRequest xmlns:samlp="%s" xmlns:saml="%s" ID="%s" Version="2.0" IssueInstant="%s"`+
		` Destination="%s" ProtocolBinding="%s" AssertionConsumerServiceURL="%s"><saml:Issuer>%s</saml:Issuer>`+
		`<samlp:NameIDPolicy Format="%s" AllowCreate="true"/></samlp:AuthnRequest>`,
		samlProtocolNS, samlAssertionNS, id, d.ReadAt.UTC().Format(samlTimeLayout), xmlText(d.Settings.SsoURL),
		samlPostBinding, xmlText(m.samlAcsURL(d.Connection.Token)), xmlText(m.samlEntityID(d.Connection.Token)), samlFormatPersisted)
	var deflated bytes.Buffer
	w, err := flate.NewWriter(&deflated, flate.DefaultCompression)
	if err != nil {
		return "", err
	}
	if _, err := w.Write([]byte(request)); err != nil {
		return "", err
	}
	if err := w.Close(); err != nil {
		return "", err
	}
	query := "SAMLRequest=" + url.QueryEscape(base64.StdEncoding.EncodeToString(deflated.Bytes())) +
		"&RelayState=" + url.QueryEscape(relayState) + "&SigAlg=" + url.QueryEscape(xmlRsaSha256)
	signer, ok := key.PrivateKey.(crypto.Signer)
	if !ok {
		return "", errors.New("the connection's signing key cannot sign")
	}
	digest := sha256.Sum256([]byte(query))
	signature, err := signer.Sign(rand.Reader, digest[:], crypto.SHA256)
	if err != nil {
		return "", err
	}
	separator := "?"
	if strings.Contains(d.Settings.SsoURL, "?") {
		separator = "&"
	}
	return d.Settings.SsoURL + separator + query + "&Signature=" + url.QueryEscape(base64.StdEncoding.EncodeToString(signature)), nil
}
