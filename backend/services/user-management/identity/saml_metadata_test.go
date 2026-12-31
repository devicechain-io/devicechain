// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSamlMetadataIsReadAsProvidersPublishIt(t *testing.T) {
	idp := NewSamlIdp(t, "https://idp.example/entity")
	next := idp.AddCert(t)
	idp.SsoURL = "https://idp.example/sso?a=1&b=2"
	doc := idp.Metadata()
	p, err := parseSamlMetadata(doc, time.Now())
	require.NoError(t, err)
	require.Equal(t, idp.EntityID, p.EntityID)
	require.Equal(t, idp.SsoURL, p.SsoURL)
	require.Len(t, p.Certificates, 2)
	require.Equal(t, next.Fingerprint(), p.Certificates[0].Fingerprint)
	require.NotEqual(t, p.Certificates[0].KeyDigest, p.Certificates[1].KeyDigest)

	replace := func(old, new string) string {
		require.Contains(t, doc, old)
		return strings.Replace(doc, old, new, 1)
	}
	for name, same := range map[string]string{
		"byte order mark":   "\ufeff" + doc,
		"default prefix":    strings.NewReplacer("<md:", "<", "</md:", "</", "xmlns:md=", "xmlns=").Replace(doc),
		"key for every use": replace(`<md:KeyDescriptor use="signing">`, `<md:KeyDescriptor>`),
		"an encryption key": replace(`<md:KeyDescriptor use="signing">`, samlKeyDescriptor(` use="encryption"`, NewSamlCert(t, nil))+`<md:KeyDescriptor use="signing">`),
		"a repeated key":    replace(`<md:KeyDescriptor use="signing">`, samlKeyDescriptor(` use="signing"`, next)+`<md:KeyDescriptor use="signing">`),
		"another role":      replace(`<md:IDPSSODescriptor`, `<md:RoleDescriptor protocolSupportEnumeration="x">`+samlKeyDescriptor(` use="signing"`, NewSamlCert(t, nil))+`</md:RoleDescriptor><md:IDPSSODescriptor`),
		"still valid":       replace(`entityID=`, `validUntil="2999-01-01T00:00:00.5Z" entityID=`),
		"elements of the same name in another namespace": replace(`<md:SingleSignOnService`, `<x:SingleSignOnService xmlns:x="urn:x" Binding="`+samlRedirectBinding+`" Location="https://evil.example/sso"/>`+
			samlKeyDescriptor(` xmlns:md="urn:x" use="signing"`, NewSamlCert(t, nil))+`<md:SingleSignOnService`),
		"entity ID in a comment": replace(`<md:IDPSSODescriptor`, `<!-- entityID="https://evil.example" --><md:IDPSSODescriptor`),
	} {
		got, err := parseSamlMetadata(same, time.Now())
		require.NoError(t, err, name)
		require.Equal(t, p, got, name)
	}
}

func TestSamlMetadataRefusesWhatIsHostileOrAmbiguous(t *testing.T) {
	idp := NewSamlIdp(t, "https://idp.example/entity")
	doc := idp.Metadata()
	_, err := parseSamlMetadata(doc, time.Now())
	require.NoError(t, err, "the control: only the change below is at fault")

	small, err := rsa.GenerateKey(rand.Reader, 1024)
	require.NoError(t, err)
	curve, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	// Only the certificate is needed, so its number need not be a product of primes.
	huge := samlCertAround(t, &rsa.PublicKey{N: new(big.Int).SetBit(big.NewInt(1), maxSamlRsaBits, 1), E: 65537}, idp.Certs[0].Key)
	key := samlKeyDescriptor(` use="signing"`, idp.Certs[0])
	b64 := base64.StdEncoding.EncodeToString(idp.Certs[0].Cert.Raw)
	role := doc[strings.Index(doc, "<md:IDPSSODescriptor") : strings.Index(doc, "</md:IDPSSODescriptor>")+len("</md:IDPSSODescriptor>")]
	redirect := `<md:SingleSignOnService Binding="urn:oasis:names:tc:SAML:2.0:bindings:HTTP-Redirect" Location="` + idp.SsoURL + `"/>`
	entity := doc[strings.Index(doc, "<md:EntityDescriptor"):]
	replace := func(old, new string) string {
		require.Contains(t, doc, old)
		return strings.Replace(doc, old, new, 1)
	}
	location := func(u string) string { return replace(idp.SsoURL, u) }

	for name, c := range map[string]struct{ doc, reason string }{
		"empty":                      {"", "empty"},
		"not XML":                    {"entityID", "outside its root"},
		"too large":                  {doc + strings.Repeat(" ", maxSamlMetadataBytes), "larger than"},
		"DTD":                        {replace("<!-- published", `<!DOCTYPE x [<!ENTITY e "https://evil.example">]><!-- published`), "document type"},
		"external DTD":               {replace("<!-- published", `<!DOCTYPE x SYSTEM "file:///etc/passwd"><!-- published`), "document type"},
		"undefined entity":           {replace(idp.EntityID, "&e;"), "well-formed"},
		"processing instruction":     {replace("<!-- published", `<?xml-stylesheet href="x"?><!-- published`), "processing instructions"},
		"other encoding":             {replace("UTF-8", "ISO-8859-1"), "well-formed"},
		"invalid UTF-8":              {replace("published by", "published \xff by"), "well-formed"},
		"nested too deep":            {replace("<md:IDPSSODescriptor", strings.Repeat("<x>", 40)+strings.Repeat("</x>", 40)+"<md:IDPSSODescriptor"), "deeply nested"},
		"too many elements":          {replace("<md:IDPSSODescriptor", strings.Repeat("<x/>", maxSamlMetadataNodes)+"<md:IDPSSODescriptor"), "too many"},
		"repeated attribute":         {replace("entityID=", `entityID="https://evil.example" entityID=`), "repeats an attribute"},
		"second root":                {doc + entity, "more than one root"},
		"text after the root":        {doc + "x", "outside its root"},
		"unclosed":                   {strings.TrimSuffix(strings.TrimSpace(doc), "</md:EntityDescriptor>"), "well-formed"},
		"several entities":           {`<md:EntitiesDescriptor xmlns:md="` + samlMetadataNS + `">` + entity + `</md:EntitiesDescriptor>`, "one EntityDescriptor"},
		"foreign namespace":          {replace(`xmlns:md="`+samlMetadataNS, `xmlns:md="urn:other`), "one EntityDescriptor"},
		"no entity ID":               {replace("entityID=", "entityid="), "entityID"},
		"qualified entity ID":        {replace("entityID=", `xmlns:x="urn:x" x:entityID=`), "entityID"},
		"entity ID with a space":     {replace(idp.EntityID, idp.EntityID+" x"), "entityID"},
		"entity ID too long":         {replace(idp.EntityID, strings.Repeat("e", maxSamlEntityID+1)), "entityID"},
		"no role":                    {replace(role, ""), "exactly one identity provider role"},
		"two roles":                  {replace(role, role+role), "exactly one identity provider role"},
		"SAML 1.1 only":              {replace(samlProtocolNS, "urn:oasis:names:tc:SAML:1.1:protocol"), "SAML 2.0"},
		"expired":                    {replace("entityID=", `validUntil="2020-01-01T00:00:00Z" entityID=`), "expired"},
		"expired role":               {replace("WantAuthnRequestsSigned=", `validUntil="2020-01-01T00:00:00Z" WantAuthnRequestsSigned=`), "expired"},
		"unreadable expiry":          {replace("entityID=", `validUntil="soon" entityID=`), "validUntil"},
		"no redirect address":        {replace(redirect, ""), "exactly one sign-in address"},
		"two redirect addresses":     {replace(redirect, redirect+redirect), "exactly one sign-in address"},
		"address elsewhere":          {replace(redirect, "<x>"+redirect+"</x>"), "exactly one sign-in address"},
		"plain http":                 {location("http://idp.example/sso"), "https"},
		"script address":             {location("javascript://idp.example/%0Aalert(1)"), "not allowed"},
		"relative address":           {location("/sso"), "plain absolute URL"},
		"address with a port only":   {location("https://:443/sso"), "plain absolute URL"},
		"address with a user":        {location("https://user@idp.example/sso"), "plain absolute URL"},
		"address with our field":     {location("https://idp.example/sso?a=1&amp;RelayState=x"), "RelayState, which belongs to the request"},
		"the field in small letters": {location("https://idp.example/sso?samlrequest"), "belongs to the request"},
		"the field encoded":          {location("https://idp.example/sso?Sig%41lg=x"), "belongs to the request"},
		"address with a bad query":   {location("https://idp.example/sso?a;Signature=x"), "cannot be read"},
		"address with fragment":      {location("https://idp.example/sso#"), "plain absolute URL"},
		"address with a space":       {location("https://idp.example/s so"), "plain absolute URL"},
		"no signing key":             {replace(key, ""), "no signing certificate"},
		"key elsewhere":              {replace(key, "<x>"+key+"</x>"), "no signing certificate"},
		"key without a cert":         {replace(key, samlKeyDescriptor(` use="signing"`)), "exactly one certificate"},
		"key with two certs":         {replace(key, samlKeyDescriptor(` use="signing"`, idp.Certs[0], NewSamlCert(t, nil))), "exactly one certificate"},
		"key of unknown use":         {replace(`use="signing"`, `use="Signing"`), "unknown use"},
		"not base64":                 {replace(b64[:64], "!"+b64[1:64]), "base64"},
		"not a certificate":          {replace(b64[:64], "AAAA"+b64[4:64]), "valid X.509"},
		"short RSA key":              {replace(key, samlKeyDescriptor("", NewSamlCert(t, small))), "RSA key"},
		"huge RSA key":               {replace(key, samlKeyDescriptor("", huge)), "2048 to 8192 bits"},
		"cert ends before it starts": {replace(key, samlKeyDescriptor("", newSamlCertBetween(t, nil, time.Now(), time.Now().Add(-time.Hour)))), "ends before it starts"},
		"elliptic key":               {replace(key, samlKeyDescriptor("", NewSamlCert(t, curve))), "RSA key"},
	} {
		p, err := parseSamlMetadata(c.doc, time.Now())
		require.Nil(t, p, name)
		require.ErrorIs(t, err, ErrIdpInvalid, name)
		require.ErrorContains(t, err, c.reason, name)
	}

	many := NewSamlIdp(t, "https://idp.example/entity")
	for len(many.Certs) <= maxSamlCertificates {
		many.Certs = append(many.Certs, NewSamlCert(t, idp.Certs[0].Key))
	}
	_, err = parseSamlMetadata(many.Metadata(), time.Now())
	require.ErrorContains(t, err, "more than 10 signing certificates")
}
