// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"crypto/x509"

	"github.com/devicechain-io/dc-microservice/x509trust"
	"github.com/devicechain-io/dc-user-management/iam"
	dsig "github.com/russellhaering/goxmldsig"
	"github.com/russellhaering/goxmldsig/etreeutils"
)

// The one algorithm of each kind that is accepted.
const (
	xmlExcC14N   = "http://www.w3.org/2001/10/xml-exc-c14n#"
	xmlEnveloped = "http://www.w3.org/2000/09/xmldsig#enveloped-signature"
	xmlRsaSha256 = "http://www.w3.org/2001/04/xmldsig-more#rsa-sha256"
	xmlSha256    = "http://www.w3.org/2001/04/xmlenc#sha256"
)

// checkSamlSignature judges a signature before its cryptography. The library accepts far more
// than this: SHA-1, a reference to the whole document, several references of which it checks one,
// other canonicalizations, an attribute of the same name from any namespace.
func checkSamlSignature(sig *xmlNode, id string) error {
	one := func(local string) childRule { return childRule{xmlDsigNS, local, 1, 1} }
	if err := sig.expect(one("SignedInfo"), one("SignatureValue"), childRule{xmlDsigNS, "KeyInfo", 0, 1}); err != nil {
		return err
	}
	if _, err := sig.first(xmlDsigNS, "SignatureValue").leaf(); err != nil {
		return err
	}
	info := sig.first(xmlDsigNS, "SignedInfo")
	if err := info.walk(func(n *xmlNode) error {
		for _, a := range n.attrs {
			if a.Name.Space != "" {
				return samlRefused("the signature has a foreign attribute")
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if err := info.expect(one("CanonicalizationMethod"), one("SignatureMethod"), one("Reference")); err != nil {
		return err
	}
	ref := info.first(xmlDsigNS, "Reference")
	if err := ref.expect(one("Transforms"), one("DigestMethod"), one("DigestValue")); err != nil {
		return err
	}
	if _, err := ref.first(xmlDsigNS, "DigestValue").leaf(); err != nil {
		return err
	}
	if uri, _ := ref.attr("URI"); uri != "#"+id {
		return samlRefused("the signature is about another element than the one it stands in")
	}
	transforms := ref.first(xmlDsigNS, "Transforms")
	if err := transforms.expect(childRule{xmlDsigNS, "Transform", 2, 2}); err != nil {
		return err
	}
	for _, m := range []struct {
		n    *xmlNode
		want string
	}{
		{info.first(xmlDsigNS, "CanonicalizationMethod"), xmlExcC14N},
		{info.first(xmlDsigNS, "SignatureMethod"), xmlRsaSha256},
		{transforms.children[0], xmlEnveloped},
		{transforms.children[1], xmlExcC14N},
		{ref.first(xmlDsigNS, "DigestMethod"), xmlSha256},
	} {
		if algorithm, _ := m.n.attr("Algorithm"); algorithm != m.want {
			return samlRefused("the signature uses an algorithm that is not accepted")
		}
		// Only the reference's canonicalization takes a parameter: prefixes to keep.
		allowed := 0
		if m.n == transforms.children[1] {
			allowed = 1
		}
		if err := m.n.expect(childRule{xmlExcC14N, "InclusiveNamespaces", 0, allowed}); err != nil {
			return err
		}
		for _, prefixes := range m.n.children {
			if _, err := prefixes.leaf(); err != nil {
				return err
			}
		}
	}
	return nil
}

// verifySamlSignature checks the signature that stands in n, whose shape checkSamlSignature has
// accepted, and returns n as it was signed and the digest of the key that signed it.
//
// A certificate inside the document is not even read: it says who claims to have signed. The
// confirmed ones are tried instead, one after the other.
func verifySamlSignature(n *xmlNode, want *samlExpected) (*xmlNode, string, error) {
	bad := samlRefused("the signature on the %s is not one of a confirmed certificate", n.name.Local)
	scope, err := etreeutils.NSBuildParentContext(n.el)
	if err != nil {
		return nil, "", bad
	}
	el, err := etreeutils.NSDetatch(scope, n.el)
	if err != nil {
		return nil, "", bad
	}
	for _, sig := range el.SelectElements("Signature") {
		for _, key := range sig.SelectElements("KeyInfo") {
			sig.RemoveChild(key)
		}
	}
	for _, c := range want.Trusted {
		// Trusted holds nothing else, unless a caller takes the wrong list.
		if c.State != iam.SamlCertificateActive {
			continue
		}
		_, certs, err := x509trust.ParseCertificates(c.Certificate)
		if err != nil || len(certs) != 1 {
			continue
		}
		v := dsig.NewDefaultValidationContext(&dsig.MemoryX509CertificateStore{Roots: []*x509.Certificate{certs[0]}})
		v.Clock = dsig.NewFakeClockAt(want.Now)
		verified, err := v.Validate(el)
		if err != nil || verified == nil {
			continue
		}
		out, err := samlTree(verified)
		if err != nil {
			return nil, "", err
		}
		was, _ := n.attr("ID")
		if is, _ := out.attr("ID"); out.name != n.name || is != was {
			return nil, "", bad
		}
		return out, c.KeyDigest, nil
	}
	return nil, "", bad
}
