// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"crypto"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/pem"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/stretchr/testify/require"
)

// samlAnswer writes a provider's answer and signs it WITHOUT the library that checks it: every
// element is written in its exclusive canonical form, so what is hashed is the text itself.
type samlAnswer struct {
	t    *testing.T
	want samlExpected
	by   SamlCert
	// id is the assertion's.
	id string

	// Changes made before signing, as pairs of old and new text.
	assertion, signedInfo, response []string
	// signResponse signs the response as well as the assertion.
	signResponse bool
	// keyInfo is put into every signature as it is.
	keyInfo string
}

func newSamlAnswer(t *testing.T) *samlAnswer {
	t.Helper()
	by := NewSamlCert(t, nil)
	return &samlAnswer{t: t, by: by, id: "_assertion-1", want: samlExpected{
		Issuer: "https://idp.example/entity", Audience: "https://dc.example/saml/acme", AcsURL: "https://dc.example/saml/acme/acs",
		RequestID: "_request-1", Now: time.Now().UTC().Truncate(time.Second), MaxAuthnAge: 12 * time.Hour,
		Trusted: []iam.SamlCertificate{samlTrusted(by)},
	}}
}

func samlTrusted(c SamlCert) iam.SamlCertificate {
	return iam.SamlCertificate{State: iam.SamlCertificateActive, Certificate: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Cert.Raw}))}
}

func (a *samlAnswer) at(offset time.Duration) string {
	return a.want.Now.Add(offset).Format("2006-01-02T15:04:05Z")
}

// edit replaces text that must be there exactly once.
func edit(t *testing.T, s string, pairs []string) string {
	t.Helper()
	for i := 0; i < len(pairs); i += 2 {
		require.Equal(t, 1, strings.Count(s, pairs[i]), "%q", pairs[i])
		s = strings.Replace(s, pairs[i], pairs[i+1], 1)
	}
	return s
}

const samlSignatureMark = "<!--signature-->"

func (a *samlAnswer) assertionText() string {
	w := a.want
	return `<saml:Assertion xmlns:saml="` + samlAssertionNS + `" ID="` + a.id + `" IssueInstant="` + a.at(0) + `" Version="2.0">` +
		`<saml:Issuer>` + w.Issuer + `</saml:Issuer>` + samlSignatureMark +
		`<saml:Subject><saml:NameID Format="` + samlFormatPersisted + `" NameQualifier="` + w.Issuer + `" SPNameQualifier="` + w.Audience + `">person-1</saml:NameID>` +
		`<saml:SubjectConfirmation Method="` + samlBearer + `"><saml:SubjectConfirmationData InResponseTo="` + w.RequestID + `" NotOnOrAfter="` + a.at(5*time.Minute) + `" Recipient="` + w.AcsURL + `"></saml:SubjectConfirmationData></saml:SubjectConfirmation></saml:Subject>` +
		`<saml:Conditions NotBefore="` + a.at(-5*time.Minute) + `" NotOnOrAfter="` + a.at(time.Hour) + `"><saml:AudienceRestriction><saml:Audience>` + w.Audience + `</saml:Audience></saml:AudienceRestriction></saml:Conditions>` +
		`<saml:AttributeStatement><saml:Attribute Name="email"><saml:AttributeValue>ada@acme.com</saml:AttributeValue></saml:Attribute></saml:AttributeStatement>` +
		`<saml:AuthnStatement AuthnInstant="` + a.at(-time.Hour) + `" SessionNotOnOrAfter="` + a.at(8*time.Hour) + `"><saml:AuthnContext><saml:AuthnContextClassRef>urn:mfa</saml:AuthnContextClassRef></saml:AuthnContext></saml:AuthnStatement>` +
		`</saml:Assertion>`
}

// sign signs an element written canonically, with its signature's place marked.
func (a *samlAnswer) sign(element, id string) string {
	a.t.Helper()
	digest := sha256.Sum256([]byte(strings.Replace(element, samlSignatureMark, "", 1)))
	info := `<ds:SignedInfo xmlns:ds="` + xmlDsigNS + `"><ds:CanonicalizationMethod Algorithm="` + xmlExcC14N + `"></ds:CanonicalizationMethod>` +
		`<ds:SignatureMethod Algorithm="` + xmlRsaSha256 + `"></ds:SignatureMethod><ds:Reference URI="#` + id + `"><ds:Transforms>` +
		`<ds:Transform Algorithm="` + xmlEnveloped + `"></ds:Transform><ds:Transform Algorithm="` + xmlExcC14N + `"></ds:Transform></ds:Transforms>` +
		`<ds:DigestMethod Algorithm="` + xmlSha256 + `"></ds:DigestMethod><ds:DigestValue>` + base64.StdEncoding.EncodeToString(digest[:]) + `</ds:DigestValue></ds:Reference></ds:SignedInfo>`
	info = edit(a.t, info, a.signedInfo)
	hashed := sha256.Sum256([]byte(info))
	value, err := a.by.Key.Sign(rand.Reader, hashed[:], crypto.SHA256)
	require.NoError(a.t, err)
	// In the document the declaration stands on the Signature only.
	info = strings.Replace(info, ` xmlns:ds="`+xmlDsigNS+`"`, "", 1)
	signature := `<ds:Signature xmlns:ds="` + xmlDsigNS + `">` + info +
		`<ds:SignatureValue>` + base64.StdEncoding.EncodeToString(value) + `</ds:SignatureValue>` + a.keyInfo + `</ds:Signature>`
	return strings.Replace(element, samlSignatureMark, signature, 1)
}

// doc is the whole answer as XML.
func (a *samlAnswer) doc() string {
	a.t.Helper()
	assertion := a.sign(edit(a.t, a.assertionText(), a.assertion), a.id)
	response := `<samlp:Response xmlns:samlp="` + samlProtocolNS + `" Destination="` + a.want.AcsURL + `" ID="_response-1" InResponseTo="` + a.want.RequestID + `" IssueInstant="` + a.at(0) + `" Version="2.0">` +
		`<saml:Issuer xmlns:saml="` + samlAssertionNS + `">` + a.want.Issuer + `</saml:Issuer>` + samlSignatureMark +
		`<samlp:Status><samlp:StatusCode Value="` + samlStatusSuccess + `"></samlp:StatusCode></samlp:Status>`
	response = edit(a.t, response, a.response)
	if !a.signResponse {
		response = strings.Replace(response, samlSignatureMark, "", 1)
	}
	response += assertion + `</samlp:Response>`
	if a.signResponse {
		saved := a.signedInfo
		a.signedInfo = nil
		response = a.sign(response, "_response-1")
		a.signedInfo = saved
	}
	return response
}

func (a *samlAnswer) check(doc string) (*samlAssertion, error) {
	return verifySamlResponse(base64.StdEncoding.EncodeToString([]byte(doc)), a.want)
}

func (a *samlAnswer) refused(doc, reason, name string) {
	a.t.Helper()
	got, err := a.check(doc)
	require.Nil(a.t, got, name)
	require.ErrorIs(a.t, err, ErrSamlResponse, name)
	require.ErrorContains(a.t, err, reason, name)
}

// samlKeyInfo carries a certificate, the way most providers send theirs.
func samlKeyInfo(c SamlCert) string {
	return `<ds:KeyInfo><ds:X509Data><ds:X509Certificate>` + base64.StdEncoding.EncodeToString(c.Cert.Raw) + `</ds:X509Certificate></ds:X509Data></ds:KeyInfo>`
}
