// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/stretchr/testify/require"
)

func TestASamlAnswerIsReadFromItsSignedAssertion(t *testing.T) {
	a := newSamlAnswer(t)
	want := &samlAssertion{ID: "_assertion-1", Subject: "person-1", AuthnContext: "urn:mfa", KeyDigest: a.want.Trusted[0].KeyDigest,
		AuthnInstant: a.want.Now.Add(-time.Hour), SessionEnds: a.want.Now.Add(8 * time.Hour), ReplayUntil: a.want.Now.Add(5*time.Minute + samlSkew)}
	accept := func(name, doc string) {
		t.Helper()
		got, err := a.check(doc)
		require.NoError(t, err, name)
		require.Equal(t, want, got, name)
	}
	accept("assertion signed", a.doc())
	a.keyInfo = samlKeyInfo(a.by)
	accept("with its certificate", a.doc())
	a.keyInfo = `<ds:KeyInfo><ds:KeyName>k</ds:KeyName></ds:KeyInfo>`
	accept("with the name of its key", a.doc())
	a.signResponse = true
	accept("both signed", a.doc())
	a.signResponse, a.keyInfo = false, ""

	// Declared once at the top, as some providers write it. What was signed is the same.
	inherited := edit(t, a.doc(), []string{`<saml:Assertion xmlns:saml="` + samlAssertionNS + `"`, `<saml:Assertion`,
		`<samlp:Response `, `<samlp:Response xmlns:saml="` + samlAssertionNS + `" `})
	accept("inherited namespace", inherited)
	accept("XML declaration", "\xef\xbb\xbf<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n"+a.doc()+"\n")
	accept("a comment in the subject", edit(t, a.doc(), []string{"person-1<", "person<!-- x -->-1<"}))
	a.response = []string{`<saml:Issuer xmlns:saml="` + samlAssertionNS + `">` + a.want.Issuer + `</saml:Issuer>`, ""}
	accept("no issuer around it", a.doc())
	a.response = nil

	// While the provider changes its key both are trusted, in either order.
	other := samlTrusted(NewSamlCert(t, nil))
	mine := a.want.Trusted[0]
	for _, trusted := range [][]iam.SamlCertificate{{other, mine}, {mine, other}} {
		a.want.Trusted = trusted
		accept("two confirmed certificates", a.doc())
	}
}

// Only a confirmed certificate counts, whatever the document says about itself.
func TestASamlSignatureCountsOnlyFromAConfirmedCertificate(t *testing.T) {
	a := newSamlAnswer(t)
	good := a.doc()
	stranger := NewSamlCert(t, nil)
	confirmed := a.by
	a.by = stranger
	a.refused(a.doc(), "confirmed certificate", "signed by a stranger")
	a.keyInfo = samlKeyInfo(stranger)
	a.refused(a.doc(), "confirmed certificate", "signed by a stranger who brings the certificate")
	a.keyInfo = samlKeyInfo(confirmed)
	a.refused(a.doc(), "confirmed certificate", "signed by a stranger who shows the confirmed certificate")
	a.keyInfo = ""

	for name, trusted := range map[string][]iam.SamlCertificate{
		"nothing confirmed": nil, "unreadable": {{State: iam.SamlCertificateActive, Certificate: "x"}}, "another": {samlTrusted(NewSamlCert(t, nil))},
	} {
		b := *a
		b.want.Trusted = trusted
		_, err := b.check(good)
		require.ErrorIs(t, err, ErrSamlResponse, name)
	}
	expired := newSamlCertBetween(t, confirmed.Key, time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour))
	b := *a
	b.want.Trusted = []iam.SamlCertificate{samlTrusted(expired)}
	_, err := b.check(good)
	require.ErrorIs(t, err, ErrSamlResponse, "a certificate that ran out")

	// A response signature is not asked for, but one that does not hold is not overlooked.
	a.by, a.signResponse = confirmed, true
	both := a.doc()
	a.refused(edit(t, both, []string{`StatusCode Value="` + samlStatusSuccess + `"></samlp:StatusCode>`, `StatusCode Value="` + samlStatusSuccess + `"></samlp:StatusCode><samlp:StatusMessage>x</samlp:StatusMessage>`}),
		"signature on the Response", "response changed after signing")
}

// The known ways to put a claim of one's own beside a genuine signature.
func TestASamlSignatureCannotBeWrapped(t *testing.T) {
	a := newSamlAnswer(t)
	good := a.doc()
	_, err := a.check(good)
	require.NoError(t, err, "the control")
	start, end := strings.Index(good, "<saml:Assertion"), strings.Index(good, "</samlp:Response>")
	head, signed, tail := good[:start], good[start:end], good[end:]
	unsigned := strings.Replace(a.assertionText(), samlSignatureMark, "", 1)
	evil := strings.NewReplacer("person-1", "admin", "_assertion-1", "_evil").Replace(unsigned)
	sig := signed[strings.Index(signed, "<ds:Signature ") : strings.Index(signed, "</ds:Signature>")+len("</ds:Signature>")]
	inEvil := func(s string) string { return strings.Replace(evil, "</saml:Issuer>", "</saml:Issuer>"+s, 1) }

	for name, c := range map[string]struct{ doc, reason string }{
		"unsigned sibling first":           {head + evil + signed + tail, "2 Assertion"},
		"unsigned sibling last":            {head + signed + evil + tail, "2 Assertion"},
		"not signed at all":                {head + unsigned + tail, "not signed exactly once"},
		"evil with the signature moved in": {head + inEvil(sig) + tail, "another element"},
		"original inside the signature":    {head + inEvil(strings.Replace(sig, "</ds:Signature>", "<ds:Object>"+strings.Replace(signed, sig, "", 1)+"</ds:Object></ds:Signature>", 1)) + tail, "not expected there"},
		"original inside the evil one":     {head + strings.Replace(evil, "</saml:Assertion>", "<saml:Advice>"+signed+"</saml:Advice></saml:Assertion>", 1) + tail, "not signed exactly once"},
		"original in an extension":         {head + "<samlp:Extensions>" + signed + "</samlp:Extensions>" + evil + tail, "not expected there"},
		"original inside the status":       {strings.Replace(head, "</samlp:Status>", "<samlp:StatusDetail>"+signed+"</samlp:StatusDetail></samlp:Status>", 1) + inEvil(strings.ReplaceAll(sig, "#_assertion-1", "#_evil")) + tail, "Status has an element"},
		"original inside the key info":     {head + inEvil(strings.NewReplacer("#_assertion-1", "#_evil", "</ds:Signature>", "<ds:KeyInfo>"+strings.Replace(signed, sig, "", 1)+"</ds:KeyInfo></ds:Signature>").Replace(sig)) + tail, "another place"},
		"the same ID twice":                {head + inEvil(sig)[:0] + strings.Replace(inEvil(sig), `"_evil"`, `"_assertion-1"`, 1) + strings.Replace(signed, sig, "", 1) + tail, "ID is repeated"},
		"a second ID in a namespace":       {head + strings.Replace(signed, ` ID="_assertion-1"`, ` xmlns:x="urn:x" x:ID="_assertion-1" ID="_evil"`, 1) + tail, "ID is repeated"},
		"an ID in lower case":              {strings.Replace(head, `<samlp:Status>`, `<samlp:Status id="_assertion-1">`, 1) + signed + tail, "ID is repeated"},
		"two signatures":                   {head + strings.Replace(signed, sig, sig+sig, 1) + tail, "not signed exactly once"},
		"signature deeper":                 {head + strings.Replace(strings.Replace(signed, sig, "", 1), "<saml:Subject>", "<saml:Subject>"+sig, 1) + tail, "not signed exactly once"},
		"assertion of another namespace":   {head + strings.Replace(signed, samlAssertionNS, "urn:other", 1) + tail, "0 Assertion"},
		"claim changed":                    {strings.Replace(good, "person-1", "person-2", 1), "confirmed certificate"},
		"claim added":                      {strings.Replace(good, "</saml:AttributeStatement>", `<saml:Attribute Name="x"></saml:Attribute></saml:AttributeStatement>`, 1), "confirmed certificate"},
		"response as the root of another":  {`<x>` + good + `</x>`, "not a Response"},
		"encrypted assertion":              {head + `<saml:EncryptedAssertion xmlns:saml="` + samlAssertionNS + `"></saml:EncryptedAssertion>` + tail, "encrypted"},
		"encrypted data":                   {head + `<e:EncryptedData xmlns:e="` + xmlEncNS + `"></e:EncryptedData>` + tail, "encrypted"},
		"more in the signature's value":    {strings.Replace(good, "</ds:SignatureValue>", "<x></x></ds:SignatureValue>", 1), "SignatureValue has an element"},
		"undeclared prefix":                {strings.Replace(good, "<samlp:Status>", "<samlp:Status y:a=\"b\">", 1), "undeclared"},
	} {
		a.refused(c.doc, c.reason, name)
	}
}

// A signature is held to one algorithm of each kind and one reference, to its own element. Each
// of these is signed with the confirmed key, so only the rule refuses it.
func TestASamlSignatureOfAnotherKindIsRefused(t *testing.T) {
	const sha1 = "http://www.w3.org/2000/09/xmldsig#sha1"
	transform := func(algorithm string) string { return `<ds:Transform Algorithm="` + algorithm + `"></ds:Transform>` }
	digest := `<ds:DigestMethod Algorithm="` + xmlSha256 + `">`
	for name, c := range map[string]struct {
		edits  []string
		reason string
	}{
		"SHA-1 signature":        {[]string{xmlRsaSha256, xmlDsigNS + "rsa-sha1"}, "algorithm"},
		"HMAC":                   {[]string{xmlRsaSha256, "http://www.w3.org/2001/04/xmldsig-more#hmac-sha256"}, "algorithm"},
		"SHA-1 digest":           {[]string{digest, `<ds:DigestMethod Algorithm="` + sha1 + `">`}, "algorithm"},
		"inclusive C14N":         {[]string{`CanonicalizationMethod Algorithm="` + xmlExcC14N, `CanonicalizationMethod Algorithm="http://www.w3.org/2006/12/xml-c14n11`}, "algorithm"},
		"C14N with comments":     {[]string{transform(xmlExcC14N), transform(xmlExcC14N + "WithComments")}, "algorithm"},
		"XSLT":                   {[]string{transform(xmlExcC14N), transform("http://www.w3.org/TR/1999/REC-xslt-19991116")}, "algorithm"},
		"a third transform":      {[]string{transform(xmlExcC14N), transform(xmlExcC14N) + transform(xmlExcC14N)}, "3 Transform"},
		"no canonicalization":    {[]string{transform(xmlExcC14N), ""}, "1 Transform"},
		"the whole document":     {[]string{`URI="#_assertion-1"`, `URI=""`}, "another element"},
		"no address":             {[]string{` URI="#_assertion-1"`, ``}, "another element"},
		"the response":           {[]string{`URI="#_assertion-1"`, `URI="#_response-1"`}, "another element"},
		"an outside document":    {[]string{`URI="#_assertion-1"`, `URI="https://evil.example/#_assertion-1"`}, "another element"},
		"an XPointer":            {[]string{`URI="#_assertion-1"`, `URI="#xpointer(id('_assertion-1'))"`}, "another element"},
		"a second reference":     {[]string{`</ds:Reference>`, `</ds:Reference><ds:Reference URI="#_response-1"></ds:Reference>`}, "2 Reference"},
		"a namespaced algorithm": {[]string{`<ds:SignatureMethod Algorithm`, `<ds:SignatureMethod xmlns:x="urn:x" x:Algorithm="` + sha1 + `" Algorithm`}, "foreign attribute"},
		"a truncated output":     {[]string{`<ds:SignatureMethod Algorithm="` + xmlRsaSha256 + `">`, `<ds:SignatureMethod Algorithm="` + xmlRsaSha256 + `"><ds:HMACOutputLength>1</ds:HMACOutputLength>`}, "not expected there"},
		"prefixes on SignedInfo": {[]string{`<ds:CanonicalizationMethod Algorithm="` + xmlExcC14N + `">`, `<ds:CanonicalizationMethod Algorithm="` + xmlExcC14N + `"><ec:InclusiveNamespaces xmlns:ec="` + xmlExcC14N + `" PrefixList="x"></ec:InclusiveNamespaces>`}, "InclusiveNamespaces"},
		"more in the digest":     {[]string{`</ds:DigestValue>`, `<x></x></ds:DigestValue>`}, "DigestValue has an element"},
		"more in the prefixes":   {[]string{transform(xmlExcC14N), `<ds:Transform Algorithm="` + xmlExcC14N + `"><ec:InclusiveNamespaces xmlns:ec="` + xmlExcC14N + `" PrefixList="xs"><x></x></ec:InclusiveNamespaces></ds:Transform>`}, "InclusiveNamespaces has an element"},
	} {
		a := newSamlAnswer(t)
		a.signedInfo = c.edits
		a.refused(a.doc(), c.reason, name)
	}
	// The one parameter that is accepted, which common providers send.
	a := newSamlAnswer(t)
	a.signedInfo = []string{transform(xmlExcC14N), `<ds:Transform Algorithm="` + xmlExcC14N + `"><ec:InclusiveNamespaces xmlns:ec="` + xmlExcC14N + `" PrefixList="xs"></ec:InclusiveNamespaces></ds:Transform>`}
	_, err := a.check(a.doc())
	require.NoError(t, err)
}

// A namespace declaration nothing uses is not signed, so anybody can add one to a genuine answer,
// and the library would read one of these names as the attribute.
func TestASamlAnswerDeclaresNoPrefixWithTheNameOfAnAttribute(t *testing.T) {
	a := newSamlAnswer(t)
	good := a.doc()
	add := func(at, name string) string { return edit(t, good, []string{at, at + " xmlns:" + name + `="urn:x"`}) }
	_, err := a.check(add("<ds:Reference", "harmless"))
	require.NoError(t, err, "the control: the signature does not cover it")
	for at, names := range map[string][]string{
		"<ds:SignatureMethod": {"Algorithm", "algorithm"}, "<ds:Reference": {"URI", "Type"}, "<ds:Transforms": {"PrefixList"},
		"<saml:Assertion": {"ID", "Id", "id", "iD"}, "<samlp:Response": {"ID"},
	} {
		for _, name := range names {
			a.refused(add(at, name), "namespace prefix", at+" "+name)
		}
	}
}

// What is staged or retired does not count, even if a caller passes every certificate there is.
func TestASamlSignatureCountsOnlyFromAnActiveCertificate(t *testing.T) {
	a := newSamlAnswer(t)
	good := a.doc()
	for _, state := range []iam.SamlCertificateState{iam.SamlCertificateStaged, iam.SamlCertificateRetired, ""} {
		a.want.Trusted[0].State = state
		a.refused(good, "confirmed certificate", string(state))
	}
	a.want.Trusted[0].State = iam.SamlCertificateActive
	_, err := a.check(good)
	require.NoError(t, err)
	for len(a.want.Trusted) < maxSamlCertificates {
		a.want.Trusted = append(a.want.Trusted, a.want.Trusted[0])
	}
	_, err = a.check(good)
	require.NoError(t, err)
	a.want.Trusted = append(a.want.Trusted, a.want.Trusted[0])
	a.refused(good, "nothing to check it against", "too many")
}

// The ID is remembered until the first of the two ends has passed, never a moment less.
func TestASamlAssertionIsRememberedUntilItEnds(t *testing.T) {
	a := newSamlAnswer(t)
	for name, c := range map[string]struct {
		edits []string
		want  time.Duration
	}{
		"the confirmation ends first": {nil, 5 * time.Minute},
		"the conditions end first":    {[]string{a.at(5 * time.Minute), "9999-12-31T23:59:59Z", a.at(time.Hour), a.at(2 * time.Minute)}, 2 * time.Minute},
		"within a second":             {[]string{a.at(5 * time.Minute), strings.Replace(a.at(5*time.Minute), "Z", ".000000001Z", 1)}, 5*time.Minute + time.Second},
	} {
		b := *a
		b.assertion = c.edits
		got, err := b.check(b.doc())
		require.NoError(t, err, name)
		require.Equal(t, a.want.Now.Add(c.want+samlSkew), got.ReplayUntil, name)
	}
}

// Every statement around the assertion must fit the sign-in, signed or not.
func TestASamlResponseMustAnswerThisSignIn(t *testing.T) {
	for _, signed := range []bool{false, true} {
		a := newSamlAnswer(t)
		a.signResponse = signed
		for name, c := range map[string]struct {
			edits  []string
			reason string
		}{
			"another address":            {[]string{`Destination="` + a.want.AcsURL, `Destination="` + a.want.AcsURL + "/"}, "another address"},
			"no address":                 {[]string{` Destination="` + a.want.AcsURL + `"`, ""}, "another address"},
			"another request":            {[]string{`InResponseTo="_request-1`, `InResponseTo="_request-2`}, "does not answer"},
			"nobody asked":               {[]string{` InResponseTo="_request-1"`, ""}, "does not answer"},
			"another issuer":             {[]string{">" + a.want.Issuer + "<", ">https://evil.example<"}, "issuer"},
			"another issuer format":      {[]string{`<saml:Issuer xmlns:saml="` + samlAssertionNS + `">`, `<saml:Issuer xmlns:saml="` + samlAssertionNS + `" Format="urn:x">`}, "issuer"},
			"another version":            {[]string{`Version="2.0"`, `Version="1.1"`}, "version"},
			"old":                        {[]string{`IssueInstant="` + a.at(0), `IssueInstant="` + a.at(-maxSamlAge-samlSkew-time.Second)}, "just now"},
			"from the future":            {[]string{`IssueInstant="` + a.at(0), `IssueInstant="` + a.at(samlSkew+time.Second)}, "just now"},
			"no time":                    {[]string{` IssueInstant="` + a.at(0) + `"`, ""}, "not a time"},
			"no ID":                      {[]string{` ID="_response-1"`, ""}, "no ID"},
			"an ID that is no name":      {[]string{`ID="_response-1"`, `ID="1 2"`}, "malformed"},
			"refused by the provider":    {[]string{"status:Success", "status:Responder"}, "did not sign the person in"},
			"success under a refusal":    {[]string{`<samlp:StatusCode Value="` + samlStatusSuccess + `">`, `<samlp:StatusCode Value="urn:oasis:names:tc:SAML:2.0:status:Responder"><samlp:StatusCode Value="` + samlStatusSuccess + `"></samlp:StatusCode>`}, "did not sign the person in"},
			"success with more under it": {[]string{`"></samlp:StatusCode>`, `"><samlp:StatusCode Value="x"></samlp:StatusCode></samlp:StatusCode>`}, "StatusCode has an element"},
			"more in the status":         {[]string{`</samlp:Status>`, `<samlp:StatusDetail></samlp:StatusDetail></samlp:Status>`}, "Status has an element"},
			"no status":                  {[]string{`<samlp:Status><samlp:StatusCode Value="` + samlStatusSuccess + `"></samlp:StatusCode></samlp:Status>`, ""}, "one Status"},
			"another protocol version":   {[]string{samlProtocolNS, "urn:oasis:names:tc:SAML:1.0:protocol"}, "not a Response"},
		} {
			if signed && name == "no ID" || signed && name == "an ID that is no name" {
				continue // its signature would have nothing to name
			}
			b := *a
			b.response = c.edits
			b.refused(b.doc(), c.reason, name)
		}
	}
}

// What the assertion itself says must fit too. Each of these is signed as it stands.
func TestASamlAssertionMustBeForThisServiceAndThisMoment(t *testing.T) {
	a := newSamlAnswer(t)
	restriction := `<saml:AudienceRestriction><saml:Audience>` + a.want.Audience + `</saml:Audience></saml:AudienceRestriction>`
	confirmation := `<saml:SubjectConfirmation Method="` + samlBearer + `">`
	for name, c := range map[string]struct {
		edits  []string
		reason string
	}{
		"another version":            {[]string{`Version="2.0"`, `Version="2.1"`}, "version"},
		"old":                        {[]string{`IssueInstant="` + a.at(0), `IssueInstant="` + a.at(-maxSamlAge-samlSkew-time.Second)}, "just now"},
		"a local time":               {[]string{`IssueInstant="` + a.at(0), `IssueInstant="` + strings.TrimSuffix(a.at(0), "Z") + "+00:00"}, "not a time in UTC"},
		"another issuer":             {[]string{"<saml:Issuer>" + a.want.Issuer, "<saml:Issuer>https://evil.example"}, "issuer"},
		"issuer with a space":        {[]string{"<saml:Issuer>" + a.want.Issuer, "<saml:Issuer>" + a.want.Issuer + " "}, "issuer"},
		"no audience restriction":    {[]string{restriction, ""}, "0 AudienceRestriction"},
		"another audience":           {[]string{"<saml:Audience>" + a.want.Audience, "<saml:Audience>" + a.want.Audience + "2"}, "another service"},
		"one restriction not ours":   {[]string{restriction, restriction + `<saml:AudienceRestriction><saml:Audience>urn:x</saml:Audience></saml:AudienceRestriction>`}, "another service"},
		"an unknown condition":       {[]string{restriction, restriction + `<saml:Condition></saml:Condition>`}, "not expected there"},
		"not valid yet":              {[]string{`NotBefore="` + a.at(-5*time.Minute), `NotBefore="` + a.at(samlSkew+time.Second)}, "Conditions is not valid now"},
		"no start":                   {[]string{` NotBefore="` + a.at(-5*time.Minute) + `"`, ""}, "NotBefore is not a time"},
		"over":                       {[]string{`NotBefore="` + a.at(-5*time.Minute) + `" NotOnOrAfter="` + a.at(time.Hour), `NotBefore="` + a.at(-5*time.Minute) + `" NotOnOrAfter="` + a.at(-samlSkew)}, "Conditions is not valid now"},
		"no end":                     {[]string{` NotOnOrAfter="` + a.at(time.Hour) + `"`, ""}, "NotOnOrAfter is not a time"},
		"valid for days":             {[]string{a.at(time.Hour), a.at(48 * time.Hour)}, "too long"},
		"valid for no time":          {[]string{a.at(-5 * time.Minute), a.at(30 * time.Second), a.at(time.Hour), a.at(20 * time.Second)}, "no time"},
		"confirmed elsewhere":        {[]string{`Recipient="` + a.want.AcsURL, `Recipient="https://other.example/acs`}, "another address"},
		"confirmed nowhere":          {[]string{` Recipient="` + a.want.AcsURL + `"`, ""}, "another address"},
		"confirmed for another":      {[]string{`InResponseTo="_request-1`, `InResponseTo="_request-2`}, "does not answer"},
		"confirmed for nobody":       {[]string{` InResponseTo="_request-1"`, ""}, "does not answer"},
		"confirmation over":          {[]string{a.at(5 * time.Minute), a.at(-samlSkew)}, "SubjectConfirmationData is not valid now"},
		"confirmation without end":   {[]string{` NotOnOrAfter="` + a.at(5*time.Minute) + `"`, ""}, "NotOnOrAfter is not a time"},
		"confirmation with a start":  {[]string{`<saml:SubjectConfirmationData InResponseTo="_request-1"`, `<saml:SubjectConfirmationData InResponseTo="_request-1" NotBefore="` + a.at(-time.Minute) + `"`}, "has a NotBefore"},
		"holder of key":              {[]string{samlBearer, "urn:oasis:names:tc:SAML:2.0:cm:holder-of-key"}, "bearer"},
		"two confirmations":          {[]string{confirmation, `<saml:SubjectConfirmation Method="x"></saml:SubjectConfirmation>` + confirmation}, "2 SubjectConfirmation"},
		"a transient subject":        {[]string{"nameid-format:persistent", "nameid-format:transient"}, "persistent"},
		"an e-mail address":          {[]string{samlFormatPersisted, "urn:oasis:names:tc:SAML:1.1:nameid-format:emailAddress"}, "persistent"},
		"no format":                  {[]string{`<saml:NameID Format="` + samlFormatPersisted + `" `, `<saml:NameID `}, "persistent"},
		"no subject":                 {[]string{">person-1<", "><"}, "empty"},
		"a subject with a space":     {[]string{">person-1<", ">person 1<"}, "spaces"},
		"a long subject":             {[]string{">person-1<", ">" + strings.Repeat("p", maxSamlNameID+1) + "<"}, "too long"},
		"a subject with an element":  {[]string{">person-1<", "><saml:b>admin</saml:b>person-1<"}, "not expected there"},
		"another provider's subject": {[]string{`" NameQualifier="` + a.want.Issuer, `" NameQualifier="https://evil.example`}, "another provider"},
		"another service's subject":  {[]string{`SPNameQualifier="` + a.want.Audience, `SPNameQualifier="urn:x`}, "another provider or service"},
		"an identifier not given":    {[]string{` SPNameQualifier="` + a.want.Audience + `"`, ` SPNameQualifier="` + a.want.Audience + `" SPProvidedID="x"`}, "never gave"},
		"authenticated long ago":     {[]string{`AuthnInstant="` + a.at(-time.Hour), `AuthnInstant="` + a.at(-12*time.Hour-samlSkew-time.Second)}, "too long ago"},
		"authenticated tomorrow":     {[]string{`AuthnInstant="` + a.at(-time.Hour), `AuthnInstant="` + a.at(samlSkew+time.Second)}, "not yet"},
		"the session ended":          {[]string{a.at(8 * time.Hour), a.at(0)}, "session has ended"},
		"no authentication":          {[]string{`<saml:AuthnContext><saml:AuthnContextClassRef>urn:mfa</saml:AuthnContextClassRef></saml:AuthnContext>`, ""}, "0 AuthnContext"},
		"an unnamed way":             {[]string{">urn:mfa<", "><"}, "way the person authenticated"},
		"a way with a space":         {[]string{">urn:mfa<", ">urn:mfa urn:x<"}, "way the person authenticated"},
		"a long way":                 {[]string{">urn:mfa<", ">" + strings.Repeat("m", maxSamlAuthnContext+1) + "<"}, "way the person authenticated"},
		"an unknown statement":       {[]string{`<saml:AttributeStatement>`, `<saml:AuthzDecisionStatement></saml:AuthzDecisionStatement><saml:AttributeStatement>`}, "not expected there"},
	} {
		b := *a
		b.assertion = c.edits
		b.refused(b.doc(), c.reason, name)
	}

	// The edges on the other side: a clock that is a minute off is not a reason to refuse.
	for name, edits := range map[string][]string{
		"issued a minute ahead":  {`IssueInstant="` + a.at(0), `IssueInstant="` + a.at(samlSkew)},
		"issued six minutes ago": {`IssueInstant="` + a.at(0), `IssueInstant="` + a.at(-maxSamlAge-samlSkew)},
		"over a moment ago":      {a.at(5 * time.Minute), a.at(-samlSkew + time.Second)},
		"used once":              {restriction, restriction + `<saml:OneTimeUse></saml:OneTimeUse>`},
		"for others as well":     {restriction, strings.Replace(restriction, "<saml:Audience>", "<saml:Audience>urn:x</saml:Audience><saml:Audience>", 1)},
	} {
		b := *a
		b.assertion = edits
		_, err := b.check(b.doc())
		require.NoError(t, err, name)
	}
}

func TestASamlAnswerIsBoundedBeforeItIsParsed(t *testing.T) {
	a := newSamlAnswer(t)
	good := a.doc()
	for name, c := range map[string]struct{ form, reason string }{
		"empty":       {"", "empty"},
		"not base64":  {"%", "base64"},
		"loose bits":  {"QUJDRB==", "base64"},
		"a huge form": {strings.Repeat("QUFB", maxSamlResponseForm/4+1), "too large"},
	} {
		_, err := verifySamlResponse(c.form, a.want)
		require.ErrorContains(t, err, c.reason, name)
	}
	for name, c := range map[string]struct{ doc, reason string }{
		"huge document":      {good + strings.Repeat(" ", maxSamlMetadataBytes), "larger than"},
		"DTD":                {`<!DOCTYPE r [<!ENTITY e "x">]>` + good, "document type"},
		"instruction":        {strings.Replace(good, "person-1<", "person<?x y?>-1<", 1), "processing instructions"},
		"too deep":           {strings.Replace(good, "<samlp:Status>", "<samlp:Status>"+strings.Repeat("<x>", 40)+strings.Repeat("</x>", 40), 1), "deeply nested"},
		"too many":           {strings.Replace(good, "<samlp:Status>", "<samlp:Status>"+strings.Repeat("<x/>", maxSamlMetadataNodes), 1), "too many"},
		"too many of theirs": {strings.Replace(good, "<samlp:Status>", "<samlp:Status>"+strings.Repeat(`<x a="" b="" c="" d=""/>`, maxSamlMetadataNodes/5), 1), "too many"},
		"text after":         {good + "x", "outside its root"},
		"two roots":          {good + good, "more than one root"},
	} {
		a.refused(c.doc, c.reason, name)
	}
	for name, drop := range map[string]func(w *samlExpected){
		"issuer": func(w *samlExpected) { w.Issuer = "" }, "audience": func(w *samlExpected) { w.Audience = "" },
		"address": func(w *samlExpected) { w.AcsURL = "" }, "request": func(w *samlExpected) { w.RequestID = "" },
		"trust": func(w *samlExpected) { w.Trusted = nil }, "time": func(w *samlExpected) { w.Now = time.Time{} },
		"age": func(w *samlExpected) { w.MaxAuthnAge = 0 },
	} {
		b := *a
		drop(&b.want)
		b.refused(good, "nothing to check it against", name)
	}
}

// No single changed byte gets anything past the checks but what the provider said: the answer
// is refused, or it says the same.
func TestNoChangedByteChangesWhatASamlAnswerSays(t *testing.T) {
	a := newSamlAnswer(t)
	good := []byte(a.doc())
	want, err := a.check(string(good))
	require.NoError(t, err)
	accepted := 0
	for i := range good {
		for _, to := range []byte{'x', '<', '"', ' ', good[i] ^ 0x20, good[i] + 1} {
			if to == good[i] {
				continue
			}
			doc := append([]byte(nil), good...)
			doc[i] = to
			got, err := verifySamlResponse(base64.StdEncoding.EncodeToString(doc), a.want)
			if err != nil {
				require.ErrorIs(t, err, ErrSamlResponse)
				continue
			}
			accepted++
			require.Equal(t, want, got, "byte %d as %q", i, to)
		}
	}
	require.NotZero(t, accepted, "the sweep never got past the outer checks")
}
