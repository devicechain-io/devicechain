// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/beevik/etree"
	"github.com/devicechain-io/dc-user-management/iam"
)

// Bounds on an answer from a provider. The reader's own bounds on XML (readBoundedXML) apply too.
const (
	maxSamlResponseForm = 400 << 10
	maxSamlNameID       = 256
	maxSamlAuthnContext = 256
	samlSkew            = time.Minute
	maxSamlAge          = 5 * time.Minute
	maxSamlConditions   = 24 * time.Hour
)

const (
	samlAssertionNS     = "urn:oasis:names:tc:SAML:2.0:assertion"
	xmlEncNS            = "http://www.w3.org/2001/04/xmlenc#"
	xmlNamespaceNS      = "http://www.w3.org/XML/1998/namespace"
	samlStatusSuccess   = "urn:oasis:names:tc:SAML:2.0:status:Success"
	samlBearer          = "urn:oasis:names:tc:SAML:2.0:cm:bearer"
	samlFormatEntity    = "urn:oasis:names:tc:SAML:2.0:nameid-format:entity"
	samlFormatPersisted = "urn:oasis:names:tc:SAML:2.0:nameid-format:persistent"
)

// ErrSamlResponse is every refusal of a provider's answer. The text after it names the check that
// failed, in our words only: nothing of the document is ever quoted, because it is a stranger's
// until the last check has passed. It is for the log and the metrics, not for the browser.
var ErrSamlResponse = errors.New("the SAML response was refused")

// errSamlDeclined is the refusal of an answer in which the provider says that it did not sign the
// person in. Nobody has to have signed it, so it means no more than that.
var errSamlDeclined = errors.New("the provider did not sign the person in")

func samlRefused(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrSamlResponse, fmt.Sprintf(format, args...))
}

// samlExpected is the sign-in this instance began and the trust it has now. Every field is
// required: an answer that nothing was expected of is refused.
type samlExpected struct {
	Issuer    string // the provider's entity ID
	Audience  string // our own entity ID for this connection
	AcsURL    string // where the answer must have been sent
	RequestID string // the ID of the request it answers
	// Trusted is SamlDetail.Trusted, read at Now, which is the database's time.
	Trusted []iam.SamlCertificate
	Now     time.Time
	// MaxAuthnAge is how long ago the person may have authenticated at the provider.
	MaxAuthnAge time.Duration
}

func (w *samlExpected) complete() bool {
	return w.Issuer != "" && w.Audience != "" && w.AcsURL != "" && w.RequestID != "" &&
		len(w.Trusted) > 0 && len(w.Trusted) <= maxSamlCertificates && !w.Now.IsZero() && w.MaxAuthnAge > 0
}

// samlAssertion is what a verified answer says, all of it from the signed assertion. Nothing here has been looked up: that the ID was
// not used before, and whom the subject is linked to, are the caller's to decide.
type samlAssertion struct {
	ID string
	// Subject is the persistent NameID.
	Subject      string
	AuthnContext string
	AuthnInstant time.Time
	// SessionEnds is when the provider ends its session, or zero if it does not say.
	SessionEnds time.Time
	// KeyDigest names the confirmed key that signed the assertion.
	KeyDigest string
	// ReplayUntil is the moment after which these checks refuse the assertion by themselves. Its
	// ID has to be remembered until then.
	ReplayUntil time.Time
}

// verifySamlResponse checks a provider's answer, as the form field carries it, and returns what
// it says.
//
// 🔴 THE ORDER IS THE PROTECTION. The bounds come before any XML tree is built. The shape of the
// whole document comes before any cryptography, so there is exactly one assertion and a signature
// can only be where it must be, name the element it sits in, and use the one allowed algorithm of
// each kind. Then every claim is read from the element the signature check RETURNS, which is
// parsed again from the bytes that were signed, never from the document that arrived.
func verifySamlResponse(form string, want samlExpected) (*samlAssertion, error) {
	if !want.complete() {
		return nil, samlRefused("there is nothing to check it against")
	}
	if len(form) > maxSamlResponseForm {
		return nil, samlRefused("it is too large")
	}
	doc, err := base64.StdEncoding.Strict().DecodeString(form)
	if err != nil {
		return nil, samlRefused("it is not base64")
	}
	if _, err := readBoundedXML(doc); err != nil {
		return nil, samlRefused("it %v", err)
	}
	// The shape is judged on the tree the signature check works on, not on another reading of
	// the same bytes.
	parsed := etree.NewDocument()
	if err := parsed.ReadFromBytes(bytes.TrimPrefix(doc, []byte(utf8BOM))); err != nil || parsed.Root() == nil {
		return nil, samlRefused("it is not well-formed")
	}
	response, err := samlTree(parsed.Root())
	if err != nil {
		return nil, err
	}
	assertion, err := checkSamlDocument(response)
	if err != nil {
		return nil, err
	}
	signed, key, err := verifySamlSignature(assertion, &want)
	if err != nil {
		return nil, err
	}
	// Signing the response as well is the provider's choice, but then it must hold.
	if len(response.all(xmlDsigNS, "Signature")) > 0 {
		if response, _, err = verifySamlSignature(response, &want); err != nil {
			return nil, err
		}
	}
	if err := checkSamlEnvelope(response, &want); err != nil {
		return nil, err
	}
	said, err := readSamlAssertion(signed, &want)
	if err != nil {
		return nil, err
	}
	said.KeyDigest = key
	return said, nil
}

// samlReservedPrefixes are no names for a namespace prefix here. The signature library and its
// XML tree look attributes up by their local name, so they take xmlns:Algorithm for Algorithm;
// and a declaration nothing uses is not part of what was signed, so anybody can add one.
var samlReservedPrefixes = []string{"Algorithm", "URI", "PrefixList", "Type", "ID"}

// samlTree is an element with its names resolved. Text is everything between the tags with the
// comments left out, which is what an exclusive canonicalization without comments signs: a comment
// cannot cut a value short.
func samlTree(el *etree.Element) (*xmlNode, error) {
	n := &xmlNode{name: xml.Name{Space: el.NamespaceURI(), Local: el.Tag}, el: el}
	if el.Space != "" && n.name.Space == "" {
		return nil, samlRefused("it uses an undeclared namespace prefix")
	}
	for _, a := range el.Attr {
		name := xml.Name{Local: a.Key}
		switch a.Space {
		case "":
			if a.Key == "xmlns" {
				continue
			}
		case "xmlns":
			for _, reserved := range samlReservedPrefixes {
				if strings.EqualFold(a.Key, reserved) {
					return nil, samlRefused("it declares a namespace prefix with the name of an attribute")
				}
			}
			continue
		case "xml":
			name.Space = xmlNamespaceNS
		default:
			if name.Space = a.NamespaceURI(); name.Space == "" {
				return nil, samlRefused("it uses an undeclared namespace prefix")
			}
		}
		n.attrs = append(n.attrs, xml.Attr{Name: name, Value: a.Value})
	}
	for _, c := range el.Child {
		switch c := c.(type) {
		case *etree.Element:
			child, err := samlTree(c)
			if err != nil {
				return nil, err
			}
			n.children = append(n.children, child)
		case *etree.CharData:
			n.text.WriteString(c.Data)
		}
	}
	return n, nil
}

func (n *xmlNode) walk(visit func(*xmlNode) error) error {
	if err := visit(n); err != nil {
		return err
	}
	for _, c := range n.children {
		if err := c.walk(visit); err != nil {
			return err
		}
	}
	return nil
}

// childRule is how often an element may stand directly under another.
type childRule struct {
	space, local string
	min, max     int
}

// expect refuses an element whose children are not exactly what the rules allow. What this
// reader does not know it does not skip.
func (n *xmlNode) expect(rules ...childRule) error {
	known := 0
	for _, r := range rules {
		found := len(n.all(r.space, r.local))
		if found < r.min || found > r.max {
			return samlRefused("a %s has %d %s elements", n.name.Local, found, r.local)
		}
		known += found
	}
	if known != len(n.children) {
		return samlRefused("a %s has an element that is not expected there", n.name.Local)
	}
	return nil
}

func (n *xmlNode) first(space, local string) *xmlNode { return n.all(space, local)[0] }

// leaf is the text of an element that has nothing but text.
func (n *xmlNode) leaf() (string, error) {
	return n.text.String(), n.expect()
}

var xmlID = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,255}$`)

// checkSamlDocument judges the whole document before anything in it is verified, and returns its
// one assertion.
func checkSamlDocument(response *xmlNode) (*xmlNode, error) {
	if response.name != (xml.Name{Space: samlProtocolNS, Local: "Response"}) {
		return nil, samlRefused("it is not a Response")
	}
	ids := map[string]bool{}
	assertions, signatures := 0, 0
	err := response.walk(func(n *xmlNode) error {
		// Any spelling and any namespace: what one reader takes for an ID, another must not find
		// twice.
		own := 0
		for _, a := range n.attrs {
			if !strings.EqualFold(a.Name.Local, "ID") {
				continue
			}
			if own++; own > 1 || ids[a.Value] || !xmlID.MatchString(a.Value) {
				return samlRefused("an ID is repeated or malformed")
			}
			ids[a.Value] = true
		}
		switch {
		case n.name.Space == xmlEncNS || n.name.Space == samlAssertionNS && strings.HasPrefix(n.name.Local, "Encrypted"):
			return samlRefused("it has encrypted content, which is not supported")
		case n.name == xml.Name{Space: samlAssertionNS, Local: "Assertion"}:
			assertions++
		case n.name == xml.Name{Space: xmlDsigNS, Local: "Signature"}:
			signatures++
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := response.checkStatus(); err != nil {
		return nil, err
	}
	if err := response.expect(childRule{samlAssertionNS, "Issuer", 0, 1}, childRule{xmlDsigNS, "Signature", 0, 1},
		childRule{samlProtocolNS, "Status", 1, 1}, childRule{samlAssertionNS, "Assertion", 1, 1}); err != nil {
		return nil, err
	}
	assertion := response.first(samlAssertionNS, "Assertion")
	if len(assertion.all(xmlDsigNS, "Signature")) != 1 {
		return nil, samlRefused("the assertion is not signed exactly once")
	}
	for _, n := range []*xmlNode{response, assertion} {
		id, ok := n.attr("ID")
		if !ok {
			return nil, samlRefused("a %s has no ID", n.name.Local)
		}
		for _, sig := range n.all(xmlDsigNS, "Signature") {
			signatures--
			if err := checkSamlSignature(sig, id); err != nil {
				return nil, err
			}
		}
	}
	if assertions != 1 || signatures != 0 {
		return nil, samlRefused("it has an assertion or a signature in another place")
	}
	return assertion, nil
}

// checkStatus comes before the other children are counted, because a provider that refuses a
// sign-in sends no assertion.
func (n *xmlNode) checkStatus() error {
	status := n.all(samlProtocolNS, "Status")
	if len(status) != 1 {
		return samlRefused("it does not have one Status")
	}
	codes := status[0].all(samlProtocolNS, "StatusCode")
	if len(codes) != 1 {
		return samlRefused("it does not have one StatusCode")
	}
	if code, _ := codes[0].attr("Value"); code != samlStatusSuccess {
		return fmt.Errorf("%w: %w", ErrSamlResponse, errSamlDeclined)
	}
	if err := codes[0].expect(); err != nil {
		return err
	}
	return status[0].expect(childRule{samlProtocolNS, "StatusCode", 1, 1}, childRule{samlProtocolNS, "StatusMessage", 0, 1})
}

// checkSamlEnvelope checks the response around the assertion. Without a signature of its own
// nothing here is proved, so it can only refuse: what the assertion says is checked in it again.
func checkSamlEnvelope(response *xmlNode, want *samlExpected) error {
	if err := checkSamlHeader(response, want); err != nil {
		return err
	}
	if to, _ := response.attr("Destination"); to != want.AcsURL {
		return samlRefused("it was sent to another address")
	}
	if err := response.answers(want); err != nil {
		return err
	}
	for _, issuer := range response.all(samlAssertionNS, "Issuer") {
		if err := issuer.isIssuer(want); err != nil {
			return err
		}
	}
	return nil
}

// checkSamlHeader checks what a response and an assertion have in common.
func checkSamlHeader(n *xmlNode, want *samlExpected) error {
	if v, _ := n.attr("Version"); v != "2.0" {
		return samlRefused("a %s is not of version 2.0", n.name.Local)
	}
	issued, _, err := n.time("IssueInstant", true)
	if err != nil {
		return err
	}
	if issued.After(want.Now.Add(samlSkew)) || want.Now.Sub(issued) > maxSamlAge+samlSkew {
		return samlRefused("a %s was not issued just now", n.name.Local)
	}
	return nil
}

func (n *xmlNode) answers(want *samlExpected) error {
	// Not a secret: the browser carried it to the provider. The signature is what proves it.
	if id, _ := n.attr("InResponseTo"); id != want.RequestID {
		return samlRefused("a %s does not answer the request of this sign-in", n.name.Local)
	}
	return nil
}

func (n *xmlNode) isIssuer(want *samlExpected) error {
	issuer, err := n.leaf()
	if err != nil {
		return err
	}
	if format, ok := n.attr("Format"); issuer != want.Issuer || ok && format != samlFormatEntity {
		return samlRefused("the issuer is another one than the connection's")
	}
	return nil
}

// time reads a time in UTC, which is the only zone SAML writes.
func (n *xmlNode) time(attr string, required bool) (time.Time, bool, error) {
	raw, ok := n.attr(attr)
	if !ok && !required {
		return time.Time{}, false, nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil || !strings.HasSuffix(raw, "Z") {
		return time.Time{}, false, samlRefused("%s is not a time in UTC", attr)
	}
	return t, true, nil
}

// within checks the window an element states. The end is required.
func (n *xmlNode) within(now time.Time, startRequired bool) (from, until time.Time, err error) {
	from, _, err = n.time("NotBefore", startRequired)
	if err != nil {
		return
	}
	if until, _, err = n.time("NotOnOrAfter", true); err != nil {
		return
	}
	if now.Add(samlSkew).Before(from) || !now.Before(until.Add(samlSkew)) {
		err = samlRefused("the %s is not valid now", n.name.Local)
	}
	return
}

// readSamlAssertion reads the assertion the signature covers. The signature itself is gone from
// it, so one that is still there is a second one.
func readSamlAssertion(a *xmlNode, want *samlExpected) (*samlAssertion, error) {
	if err := a.expect(childRule{samlAssertionNS, "Issuer", 1, 1}, childRule{samlAssertionNS, "Subject", 1, 1},
		childRule{samlAssertionNS, "Conditions", 1, 1}, childRule{samlAssertionNS, "AuthnStatement", 1, 1},
		childRule{samlAssertionNS, "AttributeStatement", 0, 1}); err != nil {
		return nil, err
	}
	if err := checkSamlHeader(a, want); err != nil {
		return nil, err
	}
	if err := a.first(samlAssertionNS, "Issuer").isIssuer(want); err != nil {
		return nil, err
	}
	out := &samlAssertion{}
	out.ID, _ = a.attr("ID")
	confirmed, err := out.readSubject(a.first(samlAssertionNS, "Subject"), want)
	if err != nil {
		return nil, err
	}
	conditions, err := checkSamlConditions(a.first(samlAssertionNS, "Conditions"), want)
	if err != nil {
		return nil, err
	}
	// Both have to hold, so the assertion is over with the first that ends. Up to a whole second,
	// so that no column it is stored in can cut it short.
	ends := conditions
	if confirmed.Before(ends) {
		ends = confirmed
	}
	out.ReplayUntil = ends.Add(samlSkew + time.Second - time.Nanosecond).Truncate(time.Second)
	if err := out.readAuthn(a.first(samlAssertionNS, "AuthnStatement"), want); err != nil {
		return nil, err
	}
	return out, nil
}

// readSubject reads who it is about and checks that the answer was meant for this sign-in. It
// returns when that confirmation ends.
func (out *samlAssertion) readSubject(s *xmlNode, want *samlExpected) (time.Time, error) {
	var none time.Time
	if err := s.expect(childRule{samlAssertionNS, "NameID", 1, 1}, childRule{samlAssertionNS, "SubjectConfirmation", 1, 1}); err != nil {
		return none, err
	}
	id := s.first(samlAssertionNS, "NameID")
	name, err := id.leaf()
	if err != nil {
		return none, err
	}
	if format, _ := id.attr("Format"); format != samlFormatPersisted {
		return none, samlRefused("the subject is not a persistent identifier")
	}
	if !validSamlSubject(name) {
		return none, samlRefused("the subject is empty, too long or has spaces")
	}
	for qualifier, ours := range map[string]string{"NameQualifier": want.Issuer, "SPNameQualifier": want.Audience} {
		if q, ok := id.attr(qualifier); ok && q != ours {
			return none, samlRefused("the subject belongs to another provider or service")
		}
	}
	if _, ok := id.attr("SPProvidedID"); ok {
		return none, samlRefused("the subject carries an identifier this instance never gave it")
	}
	out.Subject = name

	c := s.first(samlAssertionNS, "SubjectConfirmation")
	if err := c.expect(childRule{samlAssertionNS, "SubjectConfirmationData", 1, 1}); err != nil {
		return none, err
	}
	if method, _ := c.attr("Method"); method != samlBearer {
		return none, samlRefused("the subject is not confirmed as a bearer")
	}
	data := c.first(samlAssertionNS, "SubjectConfirmationData")
	if err := data.expect(); err != nil {
		return none, err
	}
	if to, _ := data.attr("Recipient"); to != want.AcsURL {
		return none, samlRefused("the subject is confirmed to another address")
	}
	if err := data.answers(want); err != nil {
		return none, err
	}
	// The bearer profile forbids a start here.
	if _, ok := data.attr("NotBefore"); ok {
		return none, samlRefused("the subject's confirmation has a NotBefore")
	}
	_, until, err := data.within(want.Now, false)
	return until, err
}

func checkSamlConditions(c *xmlNode, want *samlExpected) (time.Time, error) {
	var none time.Time
	// OneTimeUse asks for what is done with every assertion.
	if err := c.expect(childRule{samlAssertionNS, "AudienceRestriction", 1, 10}, childRule{samlAssertionNS, "OneTimeUse", 0, 1}); err != nil {
		return none, err
	}
	from, until, err := c.within(want.Now, true)
	if err != nil {
		return none, err
	}
	if !from.Before(until) || until.Sub(from) > maxSamlConditions {
		return none, samlRefused("the Conditions are valid for no time or for too long")
	}
	for _, r := range c.all(samlAssertionNS, "AudienceRestriction") {
		if err := r.expect(childRule{samlAssertionNS, "Audience", 1, 50}); err != nil {
			return none, err
		}
		found := false
		for _, a := range r.children {
			audience, err := a.leaf()
			if err != nil {
				return none, err
			}
			found = found || audience == want.Audience
		}
		if !found {
			return none, samlRefused("the assertion is meant for another service")
		}
	}
	return until, nil
}

func (out *samlAssertion) readAuthn(s *xmlNode, want *samlExpected) (err error) {
	if err := s.expect(childRule{samlAssertionNS, "SubjectLocality", 0, 1}, childRule{samlAssertionNS, "AuthnContext", 1, 1}); err != nil {
		return err
	}
	if out.AuthnInstant, _, err = s.time("AuthnInstant", true); err != nil {
		return err
	}
	if out.AuthnInstant.After(want.Now.Add(samlSkew)) || want.Now.Sub(out.AuthnInstant) > want.MaxAuthnAge+samlSkew {
		return samlRefused("the person authenticated too long ago, or not yet")
	}
	ends, stated, err := s.time("SessionNotOnOrAfter", false)
	if err != nil {
		return err
	}
	if stated && !want.Now.Before(ends) {
		return samlRefused("the provider's session has ended")
	}
	out.SessionEnds = ends
	c := s.first(samlAssertionNS, "AuthnContext")
	if err := c.expect(childRule{samlAssertionNS, "AuthnContextClassRef", 1, 1}, childRule{samlAssertionNS, "AuthenticatingAuthority", 0, 10}); err != nil {
		return err
	}
	if out.AuthnContext, err = c.first(samlAssertionNS, "AuthnContextClassRef").leaf(); err != nil {
		return err
	}
	if out.AuthnContext == "" || len(out.AuthnContext) > maxSamlAuthnContext || strings.ContainsFunc(out.AuthnContext, notInIdentifier) {
		return samlRefused("the way the person authenticated is empty, too long or has spaces")
	}
	return nil
}

// validSamlSubject is whether a persistent NameID is one an account can be linked by.
func validSamlSubject(name string) bool {
	return name != "" && len(name) <= maxSamlNameID && !strings.ContainsFunc(name, notInIdentifier)
}
