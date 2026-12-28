// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"github.com/devicechain-io/dc-microservice/controljournal/controltest"
	"math/big"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	dmtest "github.com/devicechain-io/dc-device-management/test"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const wireCreateCredential = `mutation ($request: DeviceCredentialCreateRequest) {
  createDeviceCredential(request: $request) { token } }`

// The trust-anchor and certificate-credential surface, served end to end.

const (
	wireCreateAnchor = `mutation ($request: DeviceTrustAnchorCreateRequest!) {
  createDeviceTrustAnchor(request: $request) { token fingerprintSha256 subject enabled credentialCount profileCount } }`
	wireUpdateAnchor = `mutation ($t: String!, $request: DeviceTrustAnchorUpdateRequest!) {
  updateDeviceTrustAnchor(token: $t, request: $request) { token enabled } }`
	wireDeleteAnchor = `mutation ($t: String!) { deleteDeviceTrustAnchor(token: $t) }`
	wireReadAnchors  = `query { deviceTrustAnchors(criteria: {pageNumber: 1, pageSize: 10}) {
  results { token enabled credentialCount profileCount } pagination { totalRecords } } }`
	wireReadAnchorByToken = `query ($t: [String!]!) { deviceTrustAnchorsByToken(tokens: $t) { token } }`
	wireReadCert          = `query ($t: [String!]!) { deviceCredentialsByToken(tokens: $t) {
  token credentialType credentialId expiresAt
  certificate { fingerprintSha256 subjectCn serialHex notAfter trustAnchor { token } } } }`
)

type wirePki struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func (p wirePki) pem() string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: p.cert.Raw}))
}

func newWirePki(t *testing.T, parent *wirePki, cn string, ca bool) wirePki {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: cn},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
	}
	if ca {
		tmpl.IsCA, tmpl.BasicConstraintsValid, tmpl.MaxPathLen = true, true, -1
		tmpl.KeyUsage = x509.KeyUsageCertSign | x509.KeyUsageCRLSign
	} else {
		tmpl.KeyUsage = x509.KeyUsageDigitalSignature
		tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	}
	issuer, signer := tmpl, key
	if parent != nil {
		issuer, signer = parent.cert, parent.key
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, issuer, &key.PublicKey, signer)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return wirePki{cert: cert, key: key}
}

func newTrustAnchorWireFixture(t *testing.T) scopeFixture {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	controltest.Tables(t, db)
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	if err := rdb.RegisterTenantScoping(db); err != nil {
		t.Fatal(err)
	}
	return seedScopeFixture(t, db, &model.ProvisioningProfile{}, &model.DeviceCredential{}, &model.DeviceReplacement{},
		&model.DeviceTrustAnchor{}, &model.PendingSessionKick{}, &model.PendingRevocationKick{}, &model.PendingCertificateRetirementKick{}, &model.PendingRevocationExpansion{}, &model.PendingRevocationExpansionSerial{}, &model.DeviceRevocationIssuer{},
		&model.DeviceRevocationList{}, &model.DeviceRevocationListSource{}, &model.DeviceRevokedCertificate{}, &model.DevicePastRevokedSerial{}, &model.DeviceCredentialChainLink{}, &model.DeviceCertificateRenewal{})
}

func errCode(t *testing.T, s served) any {
	t.Helper()
	if len(s.errs) != 1 {
		t.Fatalf("want exactly one error, got %v", s.errs)
	}
	return s.errs[0].Extensions["code"]
}

func TestCertificateRenewalSettingsAndHistoryOverTheWire(t *testing.T) {
	f := newTrustAnchorWireFixture(t)
	ctx := f.operator()
	ca := newWirePki(t, nil, "Renewal Root", true)
	anchor := serve(t, ctx, wireCreateAnchor, map[string]any{"request": map[string]any{
		"token": "renewal-root", "certificatePem": ca.pem(),
	}})
	if len(anchor.errs) != 0 {
		t.Fatal(anchor.errs)
	}
	const create = `mutation ($r: ProvisioningProfileCreateRequest!) {
	  createProvisioningProfile(request: $r) { profile { x509RenewalEnabled x509RenewalGraceSeconds x509RetireOnFirstUse } }
	}`
	created := serve(t, ctx, create, map[string]any{"r": map[string]any{
		"token": "renewal-profile", "provisionKey": "renewal-key", "strategy": "ALLOW_NEW", "enabled": true,
		"deviceTypeToken": "pump", "trustAnchorToken": "renewal-root",
	}})
	if len(created.errs) != 0 {
		t.Fatal(created.errs)
	}
	fields := created.data["createProvisioningProfile"].(map[string]any)["profile"].(map[string]any)
	if fields["x509RenewalEnabled"] != false || fields["x509RenewalGraceSeconds"] != float64(0) || fields["x509RetireOnFirstUse"] != false {
		t.Fatalf("create settings = %v", fields)
	}
	const update = `mutation ($token: String!, $input: X509RenewalPolicyInput!) {
	  setProvisioningProfileRenewal(token: $token, input: $input) { x509RenewalEnabled x509RenewalGraceSeconds x509RetireOnFirstUse }
	}`
	setPolicy := func(c context.Context, token string, input map[string]any) served {
		return serve(t, c, update, map[string]any{"token": token, "input": input})
	}
	viewer := f.withClaims(&auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: scopeTenant, Authorities: []string{string(auth.DeviceRead)}})
	writer := f.withClaims(&auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: scopeTenant, Authorities: []string{string(auth.DeviceWrite)}})
	updated := setPolicy(writer, "renewal-profile", map[string]any{"enabled": true, "graceSeconds": 120, "retireOnFirstUse": true})
	if len(updated.errs) != 0 {
		t.Fatal(updated.errs)
	}
	fields = updated.data["setProvisioningProfileRenewal"].(map[string]any)
	if fields["x509RenewalEnabled"] != true || fields["x509RenewalGraceSeconds"] != float64(120) || fields["x509RetireOnFirstUse"] != true {
		t.Fatalf("update settings = %v", fields)
	}
	refused := setPolicy(viewer, "renewal-profile", map[string]any{"enabled": false})
	if code := errCode(t, refused); code != "FORBIDDEN" {
		t.Fatalf("device:read changed renewal settings, errors = %v", refused.errs)
	}
	for _, input := range []map[string]any{
		{"graceSeconds": -1}, {"graceSeconds": 604801}, {"graceSeconds": nil},
		{"enabled": nil}, {"retireOnFirstUse": nil},
	} {
		if bad := setPolicy(ctx, "renewal-profile", input); len(bad.errs) != 1 {
			t.Fatalf("invalid renewal settings %v, errors = %v", input, bad.errs)
		}
	}
	f.api.EnrollmentKeys = dmtest.EnrollmentKeys()
	secretProfile := serve(t, ctx, create, map[string]any{"r": map[string]any{
		"token": "secret-profile", "provisionKey": "secret-key", "strategy": "ALLOW_NEW", "enabled": true,
		"deviceTypeToken": "pump",
	}})
	if len(secretProfile.errs) != 0 {
		t.Fatal(secretProfile.errs)
	}
	if bad := setPolicy(ctx, "secret-profile", map[string]any{"enabled": true}); len(bad.errs) != 1 {
		t.Fatalf("renewal was accepted on a secret profile, errors = %v", bad.errs)
	}
	const rename = `mutation {
	  updateProvisioningProfile(token: "renewal-profile", request: {name: "Renamed"}) { name x509RenewalEnabled x509RenewalGraceSeconds x509RetireOnFirstUse }
	}`
	renamed := serve(t, ctx, rename, nil)
	if len(renamed.errs) != 0 {
		t.Fatal(renamed.errs)
	}
	fields = renamed.data["updateProvisioningProfile"].(map[string]any)
	if fields["name"] != "Renamed" || fields["x509RenewalEnabled"] != true || fields["x509RenewalGraceSeconds"] != float64(120) || fields["x509RetireOnFirstUse"] != true {
		t.Fatalf("settings after rename = %v", fields)
	}
	updated = setPolicy(ctx, "renewal-profile", map[string]any{"graceSeconds": 0, "retireOnFirstUse": false})
	if len(updated.errs) != 0 {
		t.Fatal(updated.errs)
	}
	fields = updated.data["setProvisioningProfileRenewal"].(map[string]any)
	if fields["x509RenewalEnabled"] != true || fields["x509RenewalGraceSeconds"] != float64(0) || fields["x509RetireOnFirstUse"] != false {
		t.Fatalf("partial renewal update = %v", fields)
	}

	devices, err := f.api.DevicesByToken(ctx, []string{"acme-pump"})
	if err != nil || len(devices) != 1 {
		t.Fatalf("test device = %v, %v", devices, err)
	}
	row := model.DeviceCertificateRenewal{ID: 10, DeviceId: devices[0].ID, PredecessorToken: "old", ReplacementToken: "new", PredecessorExpiresAt: time.Now()}
	if err := f.api.RDB.DB(ctx).Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	const query = `{ deviceCertificateRenewals(deviceToken: "acme-pump") { id predecessorToken replacementToken firstUsedAt retiredAt supersededAt } }`
	history := serve(t, ctx, query, nil)
	if len(history.errs) != 0 {
		t.Fatal(history.errs)
	}
	rows := history.data["deviceCertificateRenewals"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["replacementToken"] != "new" {
		t.Fatalf("history = %v", rows)
	}
	if refused := serve(t, viewer, query, nil); len(refused.errs) == 0 {
		t.Fatal("a viewer read credential renewal history")
	}
}

func TestTrustAnchorAndCertificateCredentialOverTheWire(t *testing.T) {
	f := newTrustAnchorWireFixture(t)
	ctx := f.operator()
	ca := newWirePki(t, nil, "Maker Root", true)

	created := serve(t, ctx, wireCreateAnchor, map[string]any{"request": map[string]any{"token": "maker", "certificatePem": ca.pem()}})
	if len(created.errs) > 0 {
		t.Fatalf("create anchor: %v", created.errs[0].Message)
	}
	anchor := created.data["createDeviceTrustAnchor"].(map[string]any)
	if anchor["enabled"] != true || anchor["subject"] != "CN=Maker Root" || anchor["credentialCount"] != float64(0) {
		t.Fatalf("anchor = %v", anchor)
	}

	// A device certificate credential is created with the id left empty (it is computed).
	leaf := newWirePki(t, &ca, "SN-0001", false)
	made := serve(t, ctx, wireCreateCredential, map[string]any{"request": map[string]any{
		"token": "c1", "deviceToken": "acme-pump", "credentialType": "X509_CERTIFICATE", "credentialId": "",
		"enabled": true, "certificatePem": leaf.pem(), "trustAnchorToken": "maker"}})
	if len(made.errs) > 0 {
		t.Fatalf("create credential: %v", made.errs[0].Message)
	}
	read := serve(t, ctx, wireReadCert, map[string]any{"t": []any{"c1"}})
	if len(read.errs) > 0 {
		t.Fatalf("read credential: %v", read.errs[0].Message)
	}
	cred := read.data["deviceCredentialsByToken"].([]any)[0].(map[string]any)
	cert := cred["certificate"].(map[string]any)
	if cert["subjectCn"] != "SN-0001" || cert["fingerprintSha256"] != cred["credentialId"] ||
		cert["trustAnchor"].(map[string]any)["token"] != "maker" {
		t.Fatalf("certificate = %v", cert)
	}

	// The anchor now reports what relies on it, and refuses to be deleted.
	list := serve(t, ctx, wireReadAnchors, nil)
	if len(list.errs) > 0 {
		t.Fatalf("list: %v", list.errs[0].Message)
	}
	row := list.data["deviceTrustAnchors"].(map[string]any)["results"].([]any)[0].(map[string]any)
	if row["credentialCount"] != float64(1) {
		t.Fatalf("anchor row = %v", row)
	}
	if got := errCode(t, serve(t, ctx, wireDeleteAnchor, map[string]any{"t": "maker"})); got != "REFERENCE_VIOLATION" {
		t.Fatalf("deleting an anchor in use: extensions.code = %v", got)
	}

	// A chain that does not reach the anchor is INVALID_VALUE, and stores nothing.
	other := newWirePki(t, nil, "Other Root", true)
	bad := serve(t, ctx, wireCreateCredential, map[string]any{"request": map[string]any{
		"token": "c2", "deviceToken": "acme-pump", "credentialType": "X509_CERTIFICATE", "credentialId": "",
		"enabled": true, "certificatePem": newWirePki(t, &other, "SN-0002", false).pem(), "trustAnchorToken": "maker"}})
	if got := errCode(t, bad); got != "INVALID_VALUE" {
		t.Fatalf("a foreign chain: extensions.code = %v", got)
	}

	// A certificate profile has no secret on the wire.
	prof := serve(t, ctx, `mutation ($request: ProvisioningProfileCreateRequest) { createProvisioningProfile(request: $request) {
	  issuedSecret profile { token secretIssued credentialType trustAnchor { token } } } }`,
		createProfileVars("pp-x", map[string]any{"trustAnchorToken": "maker"}))
	if len(prof.errs) > 0 {
		t.Fatalf("create certificate profile: %v", prof.errs[0].Message)
	}
	res := prof.data["createProvisioningProfile"].(map[string]any)
	p := res["profile"].(map[string]any)
	if res["issuedSecret"] != nil || p["secretIssued"] != false || p["credentialType"] != "X509_CERTIFICATE" ||
		p["trustAnchor"].(map[string]any)["token"] != "maker" {
		t.Fatalf("certificate profile = %v", res)
	}

	// Disabling the anchor is a plain update on the wire.
	off := serve(t, ctx, wireUpdateAnchor, map[string]any{"t": "maker", "request": map[string]any{"enabled": false}})
	if len(off.errs) > 0 || off.data["updateDeviceTrustAnchor"].(map[string]any)["enabled"] != false {
		t.Fatalf("disable: %v %v", off.errs, off.data)
	}
}

// Every write needs device:write UNSCOPED, and every read needs device:read UNSCOPED: a viewer
// is refused the writes, and a customer-scoped member is refused all of them, whatever
// authorities it holds.
func TestTrustAnchorOperationsNeedUnscopedDeviceAuthority(t *testing.T) {
	f := newTrustAnchorWireFixture(t)
	admin := f.operator()
	ca := newWirePki(t, nil, "Maker Root", true)
	serve(t, admin, wireCreateAnchor, map[string]any{"request": map[string]any{"token": "maker", "certificatePem": ca.pem()}})

	scopedWriter := f.withClaims(&auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: scopeTenant,
		Authorities: []string{string(auth.DeviceRead), string(auth.DeviceWrite)}, ScopeAnchors: []string{"customer:acme"}})
	viewer := f.withClaims(&auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: scopeTenant,
		Authorities: []string{string(auth.DeviceRead)}})

	other := newWirePki(t, nil, "Other Root", true)
	writes := map[string]struct {
		query string
		vars  map[string]any
	}{
		"create": {wireCreateAnchor, map[string]any{"request": map[string]any{"token": "x", "certificatePem": other.pem()}}},
		"update": {wireUpdateAnchor, map[string]any{"t": "maker", "request": map[string]any{"enabled": false}}},
		"delete": {wireDeleteAnchor, map[string]any{"t": "maker"}},
	}
	for name, call := range writes {
		for who, ctx := range map[string]context.Context{"viewer": viewer, "scoped writer": scopedWriter} {
			if got := serve(t, ctx, call.query, call.vars); len(got.errs) == 0 {
				t.Errorf("%s was admitted for a %s", name, who)
			}
		}
	}
	if rows, err := f.api.DeviceTrustAnchorsByToken(admin, []string{"x"}); err != nil || len(rows) != 0 {
		t.Fatalf("a refused create stored an anchor: %v %v", rows, err)
	}
	if rows, _ := f.api.DeviceTrustAnchorsByToken(admin, []string{"maker"}); len(rows) != 1 || !rows[0].Enabled {
		t.Fatal("a refused update or delete changed the anchor")
	}

	reads := map[string]struct {
		query string
		vars  map[string]any
	}{
		"list":    {wireReadAnchors, nil},
		"byToken": {wireReadAnchorByToken, map[string]any{"t": []any{"maker"}}},
	}
	for name, call := range reads {
		if got := serve(t, scopedWriter, call.query, call.vars); len(got.errs) == 0 {
			t.Errorf("read %s was admitted for a scoped member", name)
		}
		if got := serve(t, viewer, call.query, call.vars); len(got.errs) > 0 {
			t.Errorf("the control: read %s was refused for a viewer: %v", name, got.errs[0].Message)
		}
	}
}

// A misnamed input field is a request error, not a half-configured anchor.
func TestTrustAnchorInputRejectsUnknownFields(t *testing.T) {
	f := newTrustAnchorWireFixture(t)
	ctx := f.operator()
	ca := newWirePki(t, nil, "Maker Root", true)
	bad := serve(t, ctx, wireCreateAnchor, map[string]any{"request": map[string]any{
		"token": "maker", "certificate": ca.pem()}})
	if len(bad.errs) == 0 {
		t.Fatal("createDeviceTrustAnchor accepted a misnamed certificate field")
	}
}
