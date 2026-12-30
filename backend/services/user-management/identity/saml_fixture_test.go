// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/x509trust"
	"github.com/stretchr/testify/require"
)

// SamlCert is a self-signed signing certificate made for one test, with its key.
type SamlCert struct {
	Cert *x509.Certificate
	Key  crypto.Signer
}

func (c SamlCert) Fingerprint() string { return x509trust.Fingerprint(c.Cert) }

// NewSamlCert makes a certificate valid now, around key or a new RSA key.
func NewSamlCert(t *testing.T, key crypto.Signer) SamlCert {
	t.Helper()
	return newSamlCertBetween(t, key, time.Now().Add(-time.Hour), time.Now().Add(24*time.Hour))
}

func newSamlCertBetween(t *testing.T, key crypto.Signer, from, to time.Time) SamlCert {
	t.Helper()
	if key == nil {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		require.NoError(t, err)
		key = k
	}
	return SamlCert{Cert: samlCertBetween(t, key.Public(), key, from, to), Key: key}
}

// samlCertAround is a certificate for pub that somebody else's key signed.
func samlCertAround(t *testing.T, pub crypto.PublicKey, by crypto.Signer) SamlCert {
	t.Helper()
	return SamlCert{Cert: samlCertBetween(t, pub, by, time.Now().Add(-time.Hour), time.Now().Add(time.Hour))}
}

func samlCertBetween(t *testing.T, pub crypto.PublicKey, by crypto.Signer, from, to time.Time) *x509.Certificate {
	t.Helper()
	serial, err := rand.Int(rand.Reader, big.NewInt(1<<62))
	require.NoError(t, err)
	tmpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "idp signing"}, NotBefore: from, NotAfter: to}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, by)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return cert
}

// SamlIdp is a provider as its metadata describes it.
type SamlIdp struct {
	EntityID string
	SsoURL   string
	Certs    []SamlCert
}

func NewSamlIdp(t *testing.T, entityID string) *SamlIdp {
	t.Helper()
	return &SamlIdp{EntityID: entityID, SsoURL: "https://idp.example/sso?app=1", Certs: []SamlCert{NewSamlCert(t, nil)}}
}

// AddCert makes the certificate the provider signs with next, and publishes it first.
func (p *SamlIdp) AddCert(t *testing.T) SamlCert {
	t.Helper()
	c := NewSamlCert(t, nil)
	p.Certs = append([]SamlCert{c}, p.Certs...)
	return c
}

func samlKeyDescriptor(use string, certs ...SamlCert) string {
	var b strings.Builder
	b.WriteString("<md:KeyDescriptor" + use + "><ds:KeyInfo><ds:X509Data>")
	for _, c := range certs {
		// Wrapped, as providers write it.
		text := base64.StdEncoding.EncodeToString(c.Cert.Raw)
		b.WriteString("<ds:X509Certificate>\n" + text[:64] + "\n" + text[64:] + "\n</ds:X509Certificate>")
	}
	b.WriteString("</ds:X509Data></ds:KeyInfo></md:KeyDescriptor>")
	return b.String()
}

// Metadata is the document, in the shape providers publish.
func (p *SamlIdp) Metadata() string {
	var keys strings.Builder
	for _, c := range p.Certs {
		keys.WriteString(samlKeyDescriptor(` use="signing"`, c))
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<!-- published by the provider -->
<md:EntityDescriptor xmlns:md="urn:oasis:names:tc:SAML:2.0:metadata" xmlns:ds="http://www.w3.org/2000/09/xmldsig#" entityID="` + p.EntityID + `">
<md:IDPSSODescriptor WantAuthnRequestsSigned="true" protocolSupportEnumeration="urn:oasis:names:tc:SAML:2.0:protocol">` + keys.String() + `
<md:SingleSignOnService Binding="urn:oasis:names:tc:SAML:2.0:bindings:HTTP-POST" Location="https://idp.example/post"/>
<md:SingleSignOnService Binding="urn:oasis:names:tc:SAML:2.0:bindings:HTTP-Redirect" Location="` + strings.ReplaceAll(p.SsoURL, "&", "&amp;") + `"/>
</md:IDPSSODescriptor>
</md:EntityDescriptor>
`
}
