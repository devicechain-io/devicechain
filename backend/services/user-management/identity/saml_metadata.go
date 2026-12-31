// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"bytes"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/beevik/etree"
	"github.com/devicechain-io/dc-microservice/x509trust"
	"github.com/devicechain-io/dc-user-management/iam"
)

// Bounds on a metadata document. A real one describes one provider in some tens of KiB.
const (
	maxSamlMetadataBytes = 256 << 10
	maxSamlMetadataDepth = 32
	maxSamlMetadataNodes = 5000 // elements and attributes
	maxSamlCertificates  = iam.MaxSamlCertificates
	maxSamlEntityID      = 512
	maxSamlSsoURL        = 2048
	minSamlRsaBits       = 2048
	maxSamlRsaBits       = 8192
)

const (
	samlMetadataNS      = "urn:oasis:names:tc:SAML:2.0:metadata"
	samlProtocolNS      = "urn:oasis:names:tc:SAML:2.0:protocol"
	samlRedirectBinding = "urn:oasis:names:tc:SAML:2.0:bindings:HTTP-Redirect"
	xmlDsigNS           = "http://www.w3.org/2000/09/xmldsig#"
)

const utf8BOM = "\xef\xbb\xbf"

// xmlNode is an element of a small document that was read whole under the bounds above.
type xmlNode struct {
	name     xml.Name
	attrs    []xml.Attr
	children []*xmlNode
	text     strings.Builder
	// el is the element it was made from, where samlTree made it.
	el *etree.Element
}

// attr returns an attribute that has no namespace, which is how SAML declares all of its own.
func (n *xmlNode) attr(name string) (string, bool) {
	for _, a := range n.attrs {
		if a.Name.Space == "" && a.Name.Local == name {
			return a.Value, true
		}
	}
	return "", false
}

// all returns the direct children with exactly this name. Nothing here searches deeper: an
// element counts only where the schema puts it.
func (n *xmlNode) all(space, local string) []*xmlNode {
	var out []*xmlNode
	for _, c := range n.children {
		if c.name.Space == space && c.name.Local == local {
			out = append(out, c)
		}
	}
	return out
}

// readBoundedXML reads one document. It refuses what a SAML document never needs and a
// hostile one uses: a DTD (and so every entity but the five predefined ones), processing
// instructions, another encoding than UTF-8, deep nesting, repeated attributes, and anything
// but space and comments outside the one root element.
//
// Its errors go on after the name of the document, and quote nothing of it.
func readBoundedXML(doc []byte) (*xmlNode, error) {
	if len(doc) > maxSamlMetadataBytes {
		return nil, fmt.Errorf("is larger than %d KiB", maxSamlMetadataBytes>>10)
	}
	// The decoder checks this in text only, not in a comment or a name.
	if !utf8.Valid(doc) {
		return nil, errors.New("is not well-formed XML in UTF-8")
	}
	d := xml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(doc, []byte(utf8BOM))))
	var root *xmlNode
	var open []*xmlNode
	nodes := 0
	for first := true; ; first = false {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			// The parser's message can quote the document.
			return nil, errors.New("is not well-formed XML in UTF-8")
		}
		switch tok := tok.(type) {
		case xml.Directive:
			return nil, errors.New("must not contain a document type declaration")
		case xml.ProcInst:
			if !first || tok.Target != "xml" {
				return nil, errors.New("must not contain processing instructions")
			}
		case xml.StartElement:
			if nodes += 1 + len(tok.Attr); nodes > maxSamlMetadataNodes || len(open) >= maxSamlMetadataDepth {
				return nil, errors.New("has too many or too deeply nested elements")
			}
			seen := make(map[xml.Name]bool, len(tok.Attr))
			for _, a := range tok.Attr {
				if seen[a.Name] {
					return nil, errors.New("repeats an attribute on one element")
				}
				seen[a.Name] = true
			}
			n := &xmlNode{name: tok.Name, attrs: tok.Copy().Attr}
			switch {
			case len(open) > 0:
				parent := open[len(open)-1]
				parent.children = append(parent.children, n)
			case root != nil:
				return nil, errors.New("has more than one root element")
			default:
				root = n
			}
			open = append(open, n)
		case xml.EndElement:
			open = open[:len(open)-1]
		case xml.CharData:
			if len(open) > 0 {
				open[len(open)-1].text.Write(tok)
			} else if len(bytes.TrimSpace(tok)) > 0 {
				return nil, errors.New("has text outside its root element")
			}
		}
	}
	if root == nil {
		return nil, errors.New("is empty")
	}
	return root, nil
}

// parseSamlMetadata reads what one identity provider's metadata proposes: its entity ID, its
// sign-in address and its signing certificates.
//
// 🔴 NOTHING IT RETURNS IS TRUSTED. A signature on the document is not looked at, because there
// is nothing yet to check it against; trust comes from a person comparing each fingerprint
// with one the provider gave them another way. So whatever is ambiguous is refused, never
// chosen from: more than one entity, role or sign-in address.
func parseSamlMetadata(doc string, now time.Time) (*iam.SamlProposal, error) {
	root, err := readBoundedXML([]byte(doc))
	if err != nil {
		return nil, invalid("the metadata %v", err)
	}
	if root.name != (xml.Name{Space: samlMetadataNS, Local: "EntityDescriptor"}) {
		return nil, invalid("the metadata must be one EntityDescriptor, the description of one identity provider")
	}
	entityID, _ := root.attr("entityID")
	if entityID == "" || len(entityID) > maxSamlEntityID || strings.ContainsFunc(entityID, notInIdentifier) {
		return nil, invalid("the metadata needs an entityID of up to %d characters without spaces", maxSamlEntityID)
	}
	roles := root.all(samlMetadataNS, "IDPSSODescriptor")
	if len(roles) != 1 {
		return nil, invalid("the metadata must describe exactly one identity provider role (it has %d)", len(roles))
	}
	role := roles[0]
	if protocols, _ := role.attr("protocolSupportEnumeration"); !containsField(protocols, samlProtocolNS) {
		return nil, invalid("the identity provider does not support SAML 2.0")
	}
	for _, n := range []*xmlNode{root, role} {
		if err := samlStillValid(n, now); err != nil {
			return nil, err
		}
	}
	p := &iam.SamlProposal{EntityID: entityID}
	if p.SsoURL, err = samlSsoURL(role); err != nil {
		return nil, err
	}
	if p.Certificates, err = samlSigningCertificates(role); err != nil {
		return nil, err
	}
	return p, nil
}

func notInIdentifier(r rune) bool { return unicode.IsSpace(r) || !unicode.IsPrint(r) }

func containsField(list, want string) bool {
	for _, f := range strings.Fields(list) {
		if f == want {
			return true
		}
	}
	return false
}

func samlStillValid(n *xmlNode, now time.Time) error {
	raw, ok := n.attr("validUntil")
	if !ok {
		return nil
	}
	until, err := time.Parse(time.RFC3339, strings.TrimSpace(raw))
	if err != nil {
		return invalid("the metadata's validUntil is not a date and time with a time zone")
	}
	if !now.Before(until) {
		return invalid("the metadata expired at %s; download it from the provider again", until.UTC().Format(time.RFC3339))
	}
	return nil
}

// samlQueryFields are the fields of the HTTP-Redirect binding.
var samlQueryFields = []string{"SAMLRequest", "SAMLResponse", "SAMLEncoding", "RelayState", "SigAlg", "Signature"}

func samlSsoURL(role *xmlNode) (string, error) {
	var found []string
	for _, s := range role.all(samlMetadataNS, "SingleSignOnService") {
		if binding, _ := s.attr("Binding"); binding == samlRedirectBinding {
			location, _ := s.attr("Location")
			found = append(found, location)
		}
	}
	if len(found) != 1 {
		return "", invalid("the metadata must name exactly one sign-in address for the HTTP-Redirect binding (it has %d)", len(found))
	}
	u, err := url.Parse(found[0])
	if err != nil || len(found[0]) > maxSamlSsoURL || u.Hostname() == "" || u.Opaque != "" || u.User != nil ||
		strings.Contains(found[0], "#") || strings.ContainsFunc(found[0], notInIdentifier) {
		return "", invalid("the sign-in address in the metadata is not a plain absolute URL")
	}
	if err := checkScheme(u); err != nil {
		return "", invalid("the sign-in address in the metadata %v", err)
	}
	// The request is added to the query, and of two fields of one name the provider would read
	// one or the other.
	fields, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return "", invalid("the query of the sign-in address in the metadata cannot be read")
	}
	for field := range fields {
		if slices.ContainsFunc(samlQueryFields, func(ours string) bool { return strings.EqualFold(ours, field) }) {
			return "", invalid("the sign-in address in the metadata already carries the field %s, which belongs to the request", field)
		}
	}
	return found[0], nil
}

// samlSigningCertificates returns the certificates the provider signs with. A key without a
// stated use serves for signing too.
func samlSigningCertificates(role *xmlNode) ([]iam.SamlCertificate, error) {
	var out []iam.SamlCertificate
	seen := map[string]bool{}
	for _, k := range role.all(samlMetadataNS, "KeyDescriptor") {
		if use, ok := k.attr("use"); ok && use != "signing" {
			if use != "encryption" {
				return nil, invalid("the metadata has a key with an unknown use")
			}
			continue
		}
		c, err := samlCertificate(k)
		if err != nil {
			return nil, err
		}
		if seen[c.Fingerprint] {
			continue
		}
		seen[c.Fingerprint] = true
		if len(out) >= maxSamlCertificates {
			return nil, invalid("the metadata has more than %d signing certificates", maxSamlCertificates)
		}
		out = append(out, *c)
	}
	if len(out) == 0 {
		return nil, invalid("the metadata has no signing certificate")
	}
	return out, nil
}

func samlCertificate(key *xmlNode) (*iam.SamlCertificate, error) {
	var texts []*xmlNode
	for _, info := range key.all(xmlDsigNS, "KeyInfo") {
		for _, data := range info.all(xmlDsigNS, "X509Data") {
			texts = append(texts, data.all(xmlDsigNS, "X509Certificate")...)
		}
	}
	if len(texts) != 1 {
		return nil, invalid("each signing key in the metadata must carry exactly one certificate (one has %d)", len(texts))
	}
	der, err := base64.StdEncoding.Strict().DecodeString(strings.Join(strings.Fields(texts[0].text.String()), ""))
	if err != nil {
		return nil, invalid("a signing certificate in the metadata is not base64")
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, invalid("a signing certificate in the metadata is not a valid X.509 certificate")
	}
	pub, ok := cert.PublicKey.(*rsa.PublicKey)
	if !ok || pub.N.BitLen() < minSamlRsaBits || pub.N.BitLen() > maxSamlRsaBits {
		return nil, invalid("a signing certificate in the metadata does not have an RSA key of %d to %d bits", minSamlRsaBits, maxSamlRsaBits)
	}
	if cert.NotAfter.Before(cert.NotBefore) {
		return nil, invalid("a signing certificate in the metadata ends before it starts")
	}
	// Encoded again rather than taken from the certificate, so one key has one digest.
	spki, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return nil, invalid("a signing certificate in the metadata has an unusable key")
	}
	return &iam.SamlCertificate{
		Fingerprint: x509trust.Fingerprint(cert),
		KeyDigest:   x509trust.FingerprintDER(spki),
		Certificate: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})),
		NotBefore:   cert.NotBefore.UTC(), NotAfter: cert.NotAfter.UTC(),
	}, nil
}
