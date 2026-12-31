// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"net/http"
	"testing"

	"github.com/devicechain-io/dc-user-management/identity"
	"github.com/stretchr/testify/require"
)

type samlWire struct {
	Token, EntityId                    string
	Tenant, SsoUrl, PendingSsoUrl      *string
	SsoUrlApprovedBy, SsoUrlApprovedAt *string
	TrustRevision                      int
	Enabled                            bool
	AuthnContexts                      []string
	Domains                            []struct{ Domain, VerifiedBy string }
	RoleMappings                       []struct{ Tenant, Group, Role string }
	Certificates                       []struct {
		FingerprintSha256, Subject, State, StagedBy string
		Trusted                                     bool
		ConfirmedBy, ConfirmedAt, RetiredBy         *string
	}
}

const samlFields = `{token entityId tenant ssoUrl pendingSsoUrl ssoUrlApprovedBy ssoUrlApprovedAt trustRevision enabled authnContexts domains{domain verifiedBy} roleMappings{tenant group role} createdAt
	certificates{fingerprintSha256 subject notBefore notAfter state trusted stagedBy stagedAt confirmedBy confirmedAt retiredBy retiredAt}}`

// The whole of a SAML connection's life over the admin wire, and who may take each step.
func TestSamlConnectionsOverTheWire(t *testing.T) {
	s := newSsoServed(t)
	s.s.Manager.SetSamlPreview(true)
	s.s.EnsureRole("system", "user-reader", "user:read")
	s.s.CreateIdentity("reader@example.com", "reader-pass")
	s.s.GrantSystemRole("reader@example.com", "user-reader")
	signIn := func(email, password string) string {
		var out struct{ IdentityToken string }
		post(t, s.pub, loginSu, map[string]any{"e": email, "p": password}, "", "", "").field(t, "login", &out)
		return out.IdentityToken
	}
	su, reader := signIn(s.s.SuperuserEmail, s.s.SuperuserPassword), signIn("reader@example.com", "reader-pass")
	idp := identity.NewSamlIdp(t, "https://idp.example/entity")
	fp := idp.Certs[0].Fingerprint()

	const create = `mutation($m:String!){createSamlConnection(request:{token:"acme-saml",name:"Acme",tenant:"acme",metadata:$m})` + samlFields + `}`
	docs := map[string]string{
		"createSamlConnection":   create,
		"importSamlMetadata":     `mutation($m:String!){importSamlMetadata(token:"acme-saml",metadata:$m)` + samlFields + `}`,
		"approveSamlEndpoint":    `mutation($u:String!,$r:Int!){approveSamlEndpoint(token:"acme-saml",ssoUrl:$u,trustRevision:$r)` + samlFields + `}`,
		"confirmSamlCertificate": `mutation($f:String!,$r:Int!){confirmSamlCertificate(token:"acme-saml",fingerprintSha256:$f,trustRevision:$r)` + samlFields + `}`,
		"retireSamlCertificate":  `mutation($f:String!){retireSamlCertificate(token:"acme-saml",fingerprintSha256:$f)` + samlFields + `}`,
		"setSamlAuthnContexts":   `mutation($r:Int!){setSamlAuthnContexts(token:"acme-saml",authnContexts:["urn:mfa"],trustRevision:$r)` + samlFields + `}`,
		"enableSamlConnection":   `mutation($r:Int!){enableSamlConnection(token:"acme-saml",trustRevision:$r)` + samlFields + `}`,
		"disableSamlConnection":  `mutation{disableSamlConnection(token:"acme-saml")` + samlFields + `}`,
		"addSamlDomain":          `mutation{addSamlDomain(token:"acme-saml",domain:"crew.example")` + samlFields + `}`,
		"removeSamlDomain":       `mutation{removeSamlDomain(token:"acme-saml",domain:"crew.example")` + samlFields + `}`,
		"setSamlRoleMappings":    `mutation{setSamlRoleMappings(token:"acme-saml",mappings:[{group:"ops",role:"boss"}],expectedMappings:[])` + samlFields + `}`,
		"deleteSamlConnection":   `mutation{deleteSamlConnection(token:"acme-saml")}`,
	}
	vars := map[string]any{"m": idp.Metadata(), "u": idp.SsoURL, "r": 1, "f": fp}
	for name, doc := range docs {
		require.Equal(t, http.StatusUnauthorized, post(t, s.admin, doc, vars, "", "", "").Status, name)
		require.Contains(t, post(t, s.admin, doc, vars, reader, "", "").failed(t), "missing required authority", name)
	}

	var c samlWire
	post(t, s.admin, create, vars, su, "", "").field(t, "createSamlConnection", &c)
	require.Equal(t, "acme", *c.Tenant)
	require.Equal(t, idp.EntityID, c.EntityId)
	require.Nil(t, c.SsoUrl)
	require.Equal(t, idp.SsoURL, *c.PendingSsoUrl)
	require.Len(t, c.Certificates, 1)
	require.Equal(t, fp, c.Certificates[0].FingerprintSha256)
	require.Equal(t, "CN=idp signing", c.Certificates[0].Subject)
	require.Equal(t, "staged", c.Certificates[0].State)
	require.Equal(t, s.s.SuperuserEmail, c.Certificates[0].StagedBy)
	require.Nil(t, c.Certificates[0].ConfirmedBy)
	require.False(t, c.Certificates[0].Trusted)
	require.Equal(t, []string{}, c.AuthnContexts)

	step := func(name string) {
		vars["r"] = c.TrustRevision
		post(t, s.admin, docs[name], vars, su, "", "").field(t, name, &c)
	}
	step("approveSamlEndpoint")
	require.Equal(t, idp.SsoURL, *c.SsoUrl)
	require.Nil(t, c.PendingSsoUrl)
	require.Equal(t, s.s.SuperuserEmail, *c.SsoUrlApprovedBy)
	require.NotNil(t, c.SsoUrlApprovedAt)
	// The revision before that approval is stale now, and says so by its code.
	vars["r"] = c.TrustRevision - 1
	require.Equal(t, "STALE_WRITE", post(t, s.admin, docs["confirmSamlCertificate"], vars, su, "", "").code(t))
	step("confirmSamlCertificate")
	require.True(t, c.Certificates[0].Trusted)
	require.Equal(t, s.s.SuperuserEmail, *c.Certificates[0].ConfirmedBy)
	vars["r"] = c.TrustRevision
	require.Contains(t, post(t, s.admin, docs["enableSamlConnection"], vars, su, "", "").failed(t), "not ready")
	step("setSamlAuthnContexts")
	require.Equal(t, []string{"urn:mfa"}, c.AuthnContexts)
	require.False(t, c.Enabled)
	step("enableSamlConnection")
	require.True(t, c.Enabled)
	step("disableSamlConnection")
	require.False(t, c.Enabled)

	// Whoever does not hold what the connection grants does not decide whom it trusts.
	s.s.EnsureRole("system", "user-writer", "user:read", "user:write")
	s.s.EnsureRole("tenant", "boss", "device:read", "device:write")
	s.s.CreateIdentity("writer@example.com", "writer-pass")
	s.s.GrantSystemRole("writer@example.com", "user-writer")
	writer := signIn("writer@example.com", "writer-pass")
	require.Equal(t, "ESCALATION", post(t, s.admin, docs["setSamlRoleMappings"], vars, writer, "", "").code(t))
	step("setSamlRoleMappings")
	require.Equal(t, []struct{ Tenant, Group, Role string }{{"acme", "ops", "boss"}}, c.RoleMappings)
	require.Equal(t, "STALE_WRITE", post(t, s.admin, docs["setSamlRoleMappings"], vars, su, "", "").code(t), "from a page that has not seen the first")
	require.Equal(t, "ESCALATION", post(t, s.admin, `mutation{setSamlRoleMappings(token:"acme-saml",mappings:[],expectedMappings:[{group:"ops",role:"boss"}]){token}}`, nil, writer, "", "").code(t), "taking it away")
	step("addSamlDomain")
	require.Equal(t, []struct{ Domain, VerifiedBy string }{{"crew.example", s.s.SuperuserEmail}}, c.Domains)
	step("removeSamlDomain")
	require.Empty(t, c.Domains)
	vars["r"] = c.TrustRevision
	for _, name := range []string{"approveSamlEndpoint", "confirmSamlCertificate", "setSamlAuthnContexts", "enableSamlConnection"} {
		require.Equal(t, "ESCALATION", post(t, s.admin, docs[name], vars, writer, "", "").code(t), name)
	}
	step("importSamlMetadata")
	require.Equal(t, "active", c.Certificates[0].State)
	step("retireSamlCertificate")
	require.Equal(t, "retired", c.Certificates[0].State)
	require.False(t, c.Certificates[0].Trusted)
	require.Equal(t, s.s.SuperuserEmail, *c.Certificates[0].RetiredBy)

	// Readable with user:read, and each protocol's list has its own connections only.
	var all []samlWire
	post(t, s.admin, `{samlConnections`+samlFields+`}`, nil, reader, "", "").field(t, "samlConnections", &all)
	require.Equal(t, []samlWire{c}, all)
	var oidc []struct{ Token string }
	post(t, s.admin, `{idpConnections{token}}`, nil, reader, "", "").field(t, "idpConnections", &oidc)
	require.Equal(t, []struct{ Token string }{{"acme-idp"}}, oidc)
	const provider = `{samlServiceProvider(token:"acme-saml"){entityId acsUrl metadata}}`
	require.Equal(t, http.StatusUnauthorized, post(t, s.admin, provider, nil, "", "", "").Status)
	var sp struct{ EntityId, AcsUrl, Metadata string }
	post(t, s.admin, provider, nil, reader, "", "").field(t, "samlServiceProvider", &sp)
	require.Equal(t, sp.EntityId+"/acs", sp.AcsUrl)
	require.Contains(t, sp.Metadata, sp.AcsUrl)
	require.NotContains(t, sp.Metadata, "PRIVATE")
	for field, doc := range map[string]string{
		"samlServiceProvider": `{samlServiceProvider(token:"acme-idp"){metadata}}`,
		"samlConnection":      `{samlConnection(token:"acme-idp"){token}}`, "idpConnection": `{idpConnection(token:"acme-saml"){token}}`,
	} {
		r := post(t, s.admin, doc, nil, reader, "", "")
		require.Empty(t, r.Errors)
		require.JSONEq(t, `null`, string(r.Data[field]))
	}

	for _, want := range []bool{true, false} {
		var removed bool
		post(t, s.admin, docs["deleteSamlConnection"], nil, su, "", "").field(t, "deleteSamlConnection", &removed)
		require.Equal(t, want, removed)
	}
}

// A refusal explains itself without repeating what was pasted.
func TestARefusedSamlDocumentIsNotEchoed(t *testing.T) {
	s := newSsoServed(t)
	s.s.Manager.SetSamlPreview(true)
	var su struct{ IdentityToken string }
	post(t, s.pub, loginSu, map[string]any{"e": s.s.SuperuserEmail, "p": s.s.SuperuserPassword}, "", "", "").field(t, "login", &su)
	r := post(t, s.admin, `mutation($m:String!){createSamlConnection(request:{token:"x",name:"x",tenant:"acme",metadata:$m}){token}}`,
		map[string]any{"m": "<private-marker"}, su.IdentityToken, "", "")
	require.Contains(t, r.failed(t), "well-formed")
	require.NotContains(t, r.Body, "private-marker")
}
