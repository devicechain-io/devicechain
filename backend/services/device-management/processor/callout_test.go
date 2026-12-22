// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	dmtest "github.com/devicechain-io/dc-device-management/test"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/credential"
	"github.com/devicechain-io/dc-microservice/credential/credentialtest"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/nats-io/jwt/v2"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"
)

// fakeAuthApi implements just the two credential methods of the API interface the
// responder calls; the embedded (nil) interface satisfies the rest. authFn drives the
// outcome and captures what was presented.
//
// A password connect goes through ResolveDeviceCredential and the responder's
// credential.Checker, so the fake has to say what the credential STORES. That is
// secret when it is set. When it is not, the stored secret is whatever was presented,
// so a fixture that grants keeps granting for any password, as it did before the
// compare moved into the Checker; a test about the compare sets secret.
type fakeAuthApi struct {
	model.DeviceManagementApi
	authFn func(ctx context.Context, p *model.PresentedCredential) (*model.Device, error)
	secret string
	// resolves counts ResolveDeviceCredential calls, when set: a call is the proof the
	// Checker ADMITTED an attempt, since it looks the credential up only then.
	resolves *atomic.Int32
	// replacements counts ConnectReplacement calls, when set: the read a grant makes.
	replacements *atomic.Int32
}

func (f fakeAuthApi) CheckConnectUnit(context.Context, *model.Device) error { return nil }

// ConnectReplacement answers no replacement, and counts the call.
func (f fakeAuthApi) ConnectReplacement(context.Context, *model.Device) uint {
	if f.replacements != nil {
		f.replacements.Add(1)
	}
	return 0
}

// AuthenticateDeviceConnect is the only token check the fake answers: a responder that
// called AuthenticateDevice instead would reach the embedded nil interface and panic.
func (f fakeAuthApi) AuthenticateDeviceConnect(ctx context.Context, p *model.PresentedCredential, _ time.Time) (*model.Device, error) {
	return f.authFn(ctx, p)
}

func (f fakeAuthApi) ResolveDeviceCredential(ctx context.Context, p *model.PresentedCredential, _ time.Time) (*model.Device, string, error) {
	if f.resolves != nil {
		f.resolves.Add(1)
	}
	d, err := f.authFn(ctx, p)
	if err != nil {
		return nil, "", err
	}
	// What a real lookup returns is the stored DIGEST, so the fake digests too.
	tenant, _ := core.TenantFromContext(ctx)
	if f.secret != "" {
		return d, dmtest.SecretDigest(tenant, f.secret), nil
	}
	if *p.Secret == "" {
		return d, "", nil
	}
	return d, dmtest.SecretDigest(tenant, *p.Secret), nil
}

// testChecker is a real credential.Checker with the production device policy over an
// in-memory attempt store.
func testChecker(t *testing.T, store credential.Store, opts ...credential.Option) *credential.Checker {
	t.Helper()
	c, err := credential.NewChecker(store, DeviceCredentialPolicies,
		append([]credential.Option{credential.WithDeviceSecretKey(dmtest.DeviceSecretKey())}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// mustResponder is NewCalloutResponder for a test that has no reason to see it refuse.
func mustResponder(t *testing.T, conn *nats.Conn, api model.DeviceManagementApi, creds *credential.Checker, seed string, gate func(string) bool) *CalloutResponder {
	t.Helper()
	r, err := NewCalloutResponder(conn, api, creds, seed, "inst-1", gate, noFence)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestParseDeviceCredential(t *testing.T) {
	cases := []struct {
		name, user, pass string
		wantTenant       string
		wantType         string
		wantSecret       bool // whether Secret should be set
		wantOK           bool
	}{
		{"mqtt basic", "acme-corp:dev1", "s3cret", "acme-corp", string(model.CredentialMqttBasic), true, true},
		{"access token (no password)", "plant_07:tok-abc", "", "plant_07", string(model.CredentialAccessToken), false, true},
		{"no colon", "acme-corp", "x", "", "", false, false},
		{"empty tenant", ":dev1", "x", "", "", false, false},
		{"empty credential", "acme-corp:", "x", "", "", false, false},
		{"empty username", "", "x", "", "", false, false},
		{"credential id may not be split further", "acme:a:b", "", "acme", string(model.CredentialAccessToken), false, true},
		{"certificate connect", "acme-corp:@x509", "", "acme-corp", string(model.CredentialX509Certificate), false, true},
		{"certificate connect with a password is still the certificate path", "acme-corp:@x509", "s3cret", "acme-corp", string(model.CredentialX509Certificate), true, true},
		{"@x509 is exact: another case is a token", "acme-corp:@X509", "", "acme-corp", string(model.CredentialAccessToken), false, true},
		{"@x509 is exact: a suffix is a token", "acme-corp:@x509x", "", "acme-corp", string(model.CredentialAccessToken), false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tenant, cred, ok := parseDeviceCredential(tc.user, tc.pass)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOK)
			}
			if !ok {
				return
			}
			if tenant != tc.wantTenant {
				t.Errorf("tenant = %q, want %q", tenant, tc.wantTenant)
			}
			if cred.CredentialType != tc.wantType {
				t.Errorf("type = %q, want %q", cred.CredentialType, tc.wantType)
			}
			if (cred.Secret != nil) != tc.wantSecret {
				t.Errorf("secret set = %v, want %v", cred.Secret != nil, tc.wantSecret)
			}
			// the "a:b" case: credential id keeps everything after the first colon
			if tc.name == "credential id may not be split further" && cred.CredentialId != "a:b" {
				t.Errorf("credential id = %q, want a:b", cred.CredentialId)
			}
		})
	}
}

// newResponder builds a responder with a fresh issuer over a fake API. Returns the
// issuer public key so tests can verify signatures.
func newTestResponder(t *testing.T, authFn func(context.Context, *model.PresentedCredential) (*model.Device, error)) (*CalloutResponder, string) {
	t.Helper()
	creds, err := natsauth.GenerateCredentials()
	if err != nil {
		t.Fatal(err)
	}
	// nil lifecycle gate: every tenant reads live, which is the shape every test here
	// but the ADR-077 ones wants. TestAuthorizeRefusesADeletedTenant passes a real one.
	r := mustResponder(t, nil, fakeAuthApi{authFn: authFn}, testChecker(t, credentialtest.NewStore()), creds.IssuerSeed, nil)
	r.now = func() time.Time { return time.Unix(1_780_000_000, 0) }
	return r, creds.IssuerPublic
}

// testClientID is the MQTT client id every fixture in this file connects with. It
// pairs with the "inst-1" instance every responder here is built for, the
// "acme-corp" tenant in the usernames below, and the "sensor-001" device token the
// fakes resolve to — change any of the three and the requests stop being grantable,
// which is the coupling the responder now enforces.
//
// 🔑 IT IS A LITERAL, NOT messaging.DeviceClientID(...). A helper that builds the
// request with the same function the responder compares against would grant no
// matter what that function produced: the two would agree on a wrong separator as
// happily as on the right one, and the suite would stay green while every device
// in the field was locked out. The composed shape is pinned against literals in
// core/messaging; here it is stated independently so the two have to match.
const testClientID = "inst-1:acme-corp:sensor-001"

func testRequest(t *testing.T, user, pass string) jwt.AuthorizationRequest {
	t.Helper()
	return testRequestFromClient(t, user, pass, testClientID)
}

// testRequestFromClient is testRequest with the presented MQTT client id spelled
// out, for the cases that are about that value.
func testRequestFromClient(t *testing.T, user, pass, clientID string) jwt.AuthorizationRequest {
	t.Helper()
	ukp, _ := nkeys.CreateUser()
	userNkey, _ := ukp.PublicKey()
	var req jwt.AuthorizationRequest
	req.UserNkey = userNkey
	req.Server.ID = "NTESTSERVER"
	req.ConnectOptions.Username = user
	req.ConnectOptions.Password = pass
	req.ClientInformation.MQTT = clientID
	return req
}

// A valid device connect is granted a JWT bound to its own tenant, signed by the
// issuer, with the request's user nkey as subject.
func TestAuthorizeGrant(t *testing.T) {
	var gotCred *model.PresentedCredential
	r, issuerPub := newTestResponder(t, func(_ context.Context, p *model.PresentedCredential) (*model.Device, error) {
		gotCred = p
		// A real authenticated device always has a token — the grant is now built
		// from it, so a fixture returning a tokenless device would be a device that
		// cannot exist, and would test a path production never takes.
		d := &model.Device{}
		d.Token = "sensor-001"
		return d, nil
	})

	req := testRequest(t, "acme-corp:dev1", "s3cret")
	userJWT, errMsg := r.authorize(req)
	if errMsg != "" {
		t.Fatalf("expected grant, got denial %q", errMsg)
	}
	if gotCred == nil || gotCred.CredentialType != string(model.CredentialMqttBasic) {
		t.Fatalf("expected MQTT_BASIC presented, got %+v", gotCred)
	}

	uc, err := jwt.DecodeUserClaims(userJWT)
	if err != nil {
		t.Fatalf("decode granted jwt: %v", err)
	}
	if uc.Subject != req.UserNkey {
		t.Errorf("subject = %q, want the request user nkey %q", uc.Subject, req.UserNkey)
	}
	if uc.Issuer != issuerPub {
		t.Errorf("issuer = %q, want %q", uc.Issuer, issuerPub)
	}
	if uc.Audience != natsauth.AppAccount {
		t.Errorf("audience = %q, want %q", uc.Audience, natsauth.AppAccount)
	}
	// The grant is per-device, not tenant-wide: the device may publish its own events
	// command responses and reports, and nothing else.
	want := []string{
		"inst-1.acme-corp.devices.sensor-001.events",
		"inst-1.acme-corp.command-responses.sensor-001",
		"inst-1.acme-corp.device-reports.sensor-001",
		// ...and the same three leaves under its OWN gateway namespace, a wildcard over the
		// child token only (TestAuthorizeGrantNamespaceIsItsOwn pins that it names this device).
		"inst-1.acme-corp.gateways.sensor-001.devices.*.events",
		"inst-1.acme-corp.gateways.sensor-001.devices.*.responses",
		"inst-1.acme-corp.gateways.sensor-001.devices.*.reports",
	}
	if got := []string(uc.Permissions.Pub.Allow); !slices.Equal(got, want) {
		t.Errorf("pub allow = %v, want %v", got, want)
	}
}

// The operator's opt-in (infrastructure.nats.mqttDeviceUplinks) adds exactly the device's OWN raw-payload
// topic to its grant, and off mints the grant every earlier build minted.
func TestAuthorizeGrantsTheDevicesOwnUplinkTopicOnlyWhenOptedIn(t *testing.T) {
	const own = "inst-1.acme-corp.devices.sensor-001.uplink"
	grant := func(on bool) []string {
		r, _ := newTestResponder(t, func(_ context.Context, _ *model.PresentedCredential) (*model.Device, error) {
			d := &model.Device{}
			d.Token = "sensor-001"
			return d, nil
		})
		r.UseDeviceUplinks(on)
		userJWT, errMsg := r.authorize(testRequest(t, "acme-corp:dev1", "s3cret"))
		if errMsg != "" {
			t.Fatalf("expected grant, got denial %q", errMsg)
		}
		uc, err := jwt.DecodeUserClaims(userJWT)
		if err != nil {
			t.Fatalf("decode user claims: %v", err)
		}
		return []string(uc.Permissions.Pub.Allow)
	}
	if off := grant(false); slices.Contains(off, own) {
		t.Errorf("the default grant %v names the uplink topic", off)
	}
	on := grant(true)
	if !slices.Contains(on, own) {
		t.Errorf("the opted-in grant %v is missing this device's own uplink topic", on)
	}
	for _, g := range on {
		if strings.Contains(g, "uplink") && g != own {
			t.Errorf("grant %q reaches an uplink topic that is not this device's", g)
		}
	}
}

// The granted JWT is confined to the AUTHENTICATED DEVICE, not its tenant: it may
// subscribe to its own command subject and nothing that reaches another device's.
func TestAuthorizeGrantIsPerDevice(t *testing.T) {
	r, _ := newTestResponder(t, func(_ context.Context, _ *model.PresentedCredential) (*model.Device, error) {
		d := &model.Device{}
		d.Token = "sensor-001"
		return d, nil
	})

	userJWT, errMsg := r.authorize(testRequest(t, "acme-corp:dev1", "s3cret"))
	if errMsg != "" {
		t.Fatalf("expected grant, got denial %q", errMsg)
	}
	uc, err := jwt.DecodeUserClaims(userJWT)
	if err != nil {
		t.Fatalf("decode user claims: %v", err)
	}

	var ownCommands bool
	for _, granted := range uc.Permissions.Sub.Allow {
		if granted == "inst-1.acme-corp.device-commands.sensor-001" {
			ownCommands = true
		}
		// A grant that reaches another device by wildcard is the failure that
		// matters; comparing literals alone would not see it.
		if strings.HasSuffix(granted, ">") && strings.HasPrefix(granted, "inst-1.acme-corp") {
			t.Errorf("sub grant %q is a tenant-wide wildcard; it reaches other devices", granted)
		}
	}
	if !ownCommands {
		t.Errorf("sub allow %v is missing this device's own command subject",
			[]string(uc.Permissions.Sub.Allow))
	}

	// 🔴 AND THE PUBLISH SIDE, WHICH IS WHERE THE ASYMMETRY WAS. Confining SUB while
	// leaving PUB tenant-wide is exactly the shape this grant used to have: the device
	// could not SEE another device's command, but it could ANSWER one, which settled the
	// command just as effectively. Checked here, on the issuing path, because this is the
	// grant a real device is actually handed.
	var ownResponses bool
	for _, granted := range uc.Permissions.Pub.Allow {
		if granted == "inst-1.acme-corp.command-responses.sensor-001" {
			ownResponses = true
		}
		if granted == "inst-1.acme-corp.command-responses" {
			t.Errorf("pub grant %q is the tenant-wide response subject; this device can answer "+
				"for every other device in the tenant", granted)
		}
		if strings.HasSuffix(granted, ">") && strings.HasPrefix(granted, "inst-1.acme-corp") {
			t.Errorf("pub grant %q is a tenant-wide wildcard; it reaches other devices", granted)
		}
	}
	if !ownResponses {
		t.Errorf("pub allow %v is missing this device's own command-response subject",
			[]string(uc.Permissions.Pub.Allow))
	}
}

// A credential that authenticates but resolves to no device token cannot be given a
// grant at all: the only grant expressible without a device would be the tenant-wide
// one this change removes, so it fails closed instead.
func TestAuthorizeDeniesDeviceWithoutToken(t *testing.T) {
	r, _ := newTestResponder(t, func(_ context.Context, _ *model.PresentedCredential) (*model.Device, error) {
		return &model.Device{}, nil
	})

	userJWT, errMsg := r.authorize(testRequest(t, "acme-corp:dev1", "s3cret"))
	if errMsg == "" {
		t.Fatalf("a tokenless device must be denied, got a grant: %q", userJWT)
	}
}

// Malformed usernames and failed authentication both deny with the same generic
// message (no oracle), and a malformed username never reaches AuthenticateDeviceConnect.
func TestAuthorizeDeny(t *testing.T) {
	t.Run("malformed username short-circuits", func(t *testing.T) {
		called := false
		r, _ := newTestResponder(t, func(context.Context, *model.PresentedCredential) (*model.Device, error) {
			called = true
			return &model.Device{}, nil
		})
		jwt, errMsg := r.authorize(testRequest(t, "no-colon", "x"))
		if jwt != "" || errMsg != genericAuthFailure {
			t.Errorf("expected generic denial, got jwt=%q err=%q", jwt, errMsg)
		}
		if called {
			t.Error("AuthenticateDeviceConnect should not be called for a malformed username")
		}
	})

	t.Run("auth failure denies generically", func(t *testing.T) {
		r, _ := newTestResponder(t, func(context.Context, *model.PresentedCredential) (*model.Device, error) {
			return nil, errors.New("credential did not resolve")
		})
		token, errMsg := r.authorize(testRequest(t, "acme-corp:dev1", "s3cret"))
		if token != "" || errMsg != genericAuthFailure {
			t.Errorf("expected generic denial, got jwt=%q err=%q", token, errMsg)
		}
	})
}

// 🔴 ADR-077: a deleted tenant's fleet must stop connecting.
//
// Nothing cascades a tenant delete to the credential store, so every credential a
// deleted tenant's devices hold still resolves. Without this gate the fleet reconnects
// on its normal backoff and keeps writing into data being reclaimed underneath it —
// and, once the token is released and reused, into a SUCCESSOR tenant's subject tree.
//
// The assertions are three, and the second two are the ones worth having:
//   - the connect is refused,
//   - it is refused with the SAME generic message as every other failure, so the
//     callout does not become an oracle for which tenants exist or what is happening
//     to them,
//   - the credential store is never touched, which is what makes a deleted tenant's
//     reconnect storm cheap instead of a load source on the DB.
func TestAuthorizeRefusesADeletedTenant(t *testing.T) {
	creds, err := natsauth.GenerateCredentials()
	if err != nil {
		t.Fatal(err)
	}
	authenticated := false
	api := fakeAuthApi{authFn: func(context.Context, *model.PresentedCredential) (*model.Device, error) {
		authenticated = true
		d := &model.Device{}
		d.Token = "sensor-001"
		return d, nil
	}}
	var asked string
	r := mustResponder(t, nil, api, testChecker(t, credentialtest.NewStore()), creds.IssuerSeed, func(tenant string) bool {
		asked = tenant
		return tenant == "acme-corp"
	})

	userJWT, errMsg := r.authorize(testRequest(t, "acme-corp:dev1", "s3cret"))
	if userJWT != "" || errMsg != genericAuthFailure {
		t.Errorf("a deleted tenant must be denied generically, got jwt=%q err=%q", userJWT, errMsg)
	}
	if asked != "acme-corp" {
		t.Errorf("the gate was asked about %q, want the connecting tenant", asked)
	}
	if authenticated {
		t.Error("the credential store must not be touched for a deleted tenant")
	}
}

// The negative control for the test above: with the gate wired and answering "not
// deleted", a connect still succeeds. Without this, a gate that refused every tenant
// would pass the test above and take the whole device plane down.
func TestAuthorizeStillGrantsWhenTheGateIsWiredAndSaysLive(t *testing.T) {
	creds, err := natsauth.GenerateCredentials()
	if err != nil {
		t.Fatal(err)
	}
	api := fakeAuthApi{authFn: func(context.Context, *model.PresentedCredential) (*model.Device, error) {
		d := &model.Device{}
		d.Token = "sensor-001"
		return d, nil
	}}
	r := mustResponder(t, nil, api, testChecker(t, credentialtest.NewStore()), creds.IssuerSeed, func(string) bool { return false })
	r.now = func() time.Time { return time.Unix(1_780_000_000, 0) }

	userJWT, errMsg := r.authorize(testRequest(t, "acme-corp:dev1", "s3cret"))
	if errMsg != "" || userJWT == "" {
		t.Errorf("a live tenant must still be granted, got jwt=%q err=%q", userJWT, errMsg)
	}
}

// What THIS layer owns: a mismatched client id mints no JWT, and denies with
// genericAuthFailure — the same message a bad password gets, so the callout is not
// an oracle for which devices exist and what they are called.
//
// It deliberately does NOT re-prove the admission rule. The full truth table lives
// on messaging.DeviceClientIDMatches, where a case costs nothing; re-asserting it
// here would pay a responder round trip per row to learn the same thing.
func TestAuthorizeRefusesAMismatchedMqttClientID(t *testing.T) {
	cases := []struct{ name, clientID string }{
		// The one shape that is genuinely callout-local: the connect username is the
		// value this function already holds, and it is the plausible confusion.
		{"the connect username", "acme-corp:dev1"},
		// One representative mismatch, standing in for the whole table.
		{"another tenant's device", "other-corp:sensor-001"},
		// Callout-local too: no MQTT connection reports this, a raw NATS one does,
		// and the claim that such a connect is refused HERE lives nowhere else.
		{"empty, as a raw NATS connect reports", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := newTestResponder(t, func(context.Context, *model.PresentedCredential) (*model.Device, error) {
				d := &model.Device{}
				d.Token = "sensor-001"
				return d, nil
			})
			userJWT, errMsg := r.authorize(testRequestFromClient(t, "acme-corp:dev1", "s3cret", tc.clientID))
			if userJWT != "" {
				t.Errorf("client id %q was granted a JWT; it must be refused", tc.clientID)
			}
			if errMsg != genericAuthFailure {
				t.Errorf("client id %q denied with %q, want the generic failure — a distinct "+
					"message makes the callout an oracle for device names", tc.clientID, errMsg)
			}
		})
	}
}

// The negative control for the test above, and the reason it can fail. Without
// it, a responder that refused EVERY connect would pass the mismatch cases
// perfectly while taking the whole device plane down.
//
// The suffixed forms are here rather than in a separate test because they are the
// same claim: a device MAY hold more than one session, as long as every one of
// them is under its own name. Refusing them would break firmware that publishes
// on one connection and subscribes for commands on another — which is what a
// reader following the docs does the moment they run mosquitto_sub and
// mosquitto_pub side by side.
func TestAuthorizeGrantsTheDevicesOwnMqttClientIDs(t *testing.T) {
	for _, clientID := range []string{
		"inst-1:acme-corp:sensor-001",
		"inst-1:acme-corp:sensor-001:pub",
	} {
		t.Run(clientID, func(t *testing.T) {
			r, _ := newTestResponder(t, func(context.Context, *model.PresentedCredential) (*model.Device, error) {
				d := &model.Device{}
				d.Token = "sensor-001"
				return d, nil
			})
			userJWT, errMsg := r.authorize(testRequestFromClient(t, "acme-corp:dev1", "s3cret", clientID))
			if errMsg != "" || userJWT == "" {
				t.Fatalf("client id %q is the device's own and must be granted, got jwt=%q err=%q",
					clientID, userJWT, errMsg)
			}
		})
	}
}

// The check cannot move earlier than it sits, and this pins the reason: the
// required id is derived from the DEVICE TOKEN, which only AuthenticateDeviceConnect can
// produce. A future reordering that refuses a bad client id before touching the
// credential store — tempting, because that is exactly what the ADR-077 deleted-
// tenant gate does one step above — would have to compare against something it
// does not yet know, and would refuse every connect.
func TestAuthorizeResolvesTheDeviceBeforeCheckingTheClientID(t *testing.T) {
	authenticated := false
	r, _ := newTestResponder(t, func(context.Context, *model.PresentedCredential) (*model.Device, error) {
		authenticated = true
		d := &model.Device{}
		d.Token = "sensor-001"
		return d, nil
	})
	if _, errMsg := r.authorize(testRequestFromClient(t, "acme-corp:dev1", "s3cret", "wrong-id")); errMsg == "" {
		t.Fatal("a wrong client id must be denied")
	}
	if !authenticated {
		t.Error("the device was never resolved, so the required client id could not have been " +
			"derived — the comparison was made against something other than the device token")
	}
}

// A disabled device is refused a session on both connect paths, with the generic answer,
// while the same device enabled is granted — the counterweight that shows the refusal is
// the disabled flag's and not some other property of the fixture.
func TestAuthorizeRefusesADisabledDevice(t *testing.T) {
	for _, tc := range []struct{ name, user, pass string }{
		{"password", "acme-corp:dev1", "s3cret"},
		{"access token", "acme-corp:tok-abc", ""},
	} {
		for _, disabled := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/disabled=%v", tc.name, disabled), func(t *testing.T) {
				r, _ := newTestResponder(t, func(context.Context, *model.PresentedCredential) (*model.Device, error) {
					d := &model.Device{}
					d.Token = "sensor-001"
					d.DisabledAt.Valid = disabled
					return d, nil
				})
				userJWT, errMsg := r.authorize(testRequest(t, tc.user, tc.pass))
				if disabled && (userJWT != "" || errMsg != genericAuthFailure) {
					t.Fatalf("a disabled device was not refused generically: jwt=%q err=%q", userJWT, errMsg)
				}
				if !disabled && (userJWT == "" || errMsg != "") {
					t.Fatalf("an enabled device was refused: err=%q", errMsg)
				}
			})
		}
	}
}

// noFence is the erasure-fence read for a tenant this area has not fenced.
func noFence(context.Context, string) error { return nil }

// A tenant whose data this area is erasing must not be minted a broker credential, even
// while the lifecycle gate still reads it as live (it caches and fails open) and its
// credential rows have not been swept yet. A credential minted then stays valid for its
// whole lifetime, long after the rows it was minted from are gone.
//
// An UNREADABLE fence refuses too: "could not ask" is not "no fence stands".
func TestAuthorizeRefusesATenantWhoseErasureFenceStands(t *testing.T) {
	for name, fenceErr := range map[string]error{
		"fence stands":     rdb.ErrTenantPurged,
		"fence unreadable": errors.New("relation purged_tenants does not exist"),
	} {
		t.Run(name, func(t *testing.T) {
			creds, err := natsauth.GenerateCredentials()
			if err != nil {
				t.Fatal(err)
			}
			api := fakeAuthApi{authFn: func(context.Context, *model.PresentedCredential) (*model.Device, error) {
				d := &model.Device{}
				d.Token = "sensor-001"
				return d, nil
			}}
			var asked string
			r, err := NewCalloutResponder(nil, api, testChecker(t, credentialtest.NewStore()), creds.IssuerSeed, "inst-1",
				func(string) bool { return false },
				func(ctx context.Context, tenant string) error {
					asked = tenant
					if got, ok := core.TenantFromContext(ctx); !ok || got != tenant {
						t.Errorf("the fence must be read under the connecting tenant's context, got %q", got)
					}
					return fenceErr
				})
			if err != nil {
				t.Fatal(err)
			}
			r.now = func() time.Time { return time.Unix(1_780_000_000, 0) }

			userJWT, errMsg := r.authorize(testRequest(t, "acme-corp:dev1", "s3cret"))
			if userJWT != "" || errMsg != genericAuthFailure {
				t.Errorf("a fenced tenant must be denied generically, got jwt=%q err=%q", userJWT, errMsg)
			}
			if asked != "acme-corp" {
				t.Errorf("the fence was asked about %q, want the connecting tenant", asked)
			}
		})
	}
}

// A responder with no fence read is refused, never built to mint without consulting it.
func TestNewCalloutResponderRequiresTheFenceRead(t *testing.T) {
	creds, err := natsauth.GenerateCredentials()
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewCalloutResponder(nil, fakeAuthApi{}, testChecker(t, credentialtest.NewStore()), creds.IssuerSeed, "inst-1", nil, nil)
	if !errors.Is(err, errNoTenantFence) || r != nil {
		t.Fatalf("got (%v, %v), want (nil, errNoTenantFence)", r, err)
	}
}

// A session must not outlive the credential that opened it: the granted JWT expires when the
// credential does, and a credential with no expiry gets the full lifetime.
//
// Negative control: with the clamp removed the JWT in the "expires in 2 minutes" row lives 12h.
func TestAuthorizeClampsTheSessionToTheCredentialsExpiry(t *testing.T) {
	now := time.Unix(1_780_000_000, 0)
	cases := []struct {
		name    string
		expires sql.NullTime
		want    time.Duration // 0: refused
	}{
		{"no expiry gets the full lifetime", sql.NullTime{}, natsauth.DefaultUserJWTTTL},
		{"expiring in 2 minutes", sql.NullTime{Time: now.Add(2 * time.Minute), Valid: true}, 2 * time.Minute},
		{"expiring beyond the lifetime is not extended", sql.NullTime{Time: now.Add(48 * time.Hour), Valid: true}, natsauth.DefaultUserJWTTTL},
		{"expiring in under a second is refused, not minted already dead", sql.NullTime{Time: now.Add(500 * time.Millisecond), Valid: true}, 0},
		{"already expired is refused", sql.NullTime{Time: now.Add(-time.Minute), Valid: true}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := newTestResponder(t, func(context.Context, *model.PresentedCredential) (*model.Device, error) {
				d := &model.Device{}
				d.Token = "sensor-001"
				d.ConnectCredentialExpiresAt = tc.expires
				return d, nil
			})
			userJWT, errMsg := r.authorize(testRequest(t, "acme-corp:dev1", "s3cret"))
			if tc.want == 0 {
				if userJWT != "" || errMsg != genericAuthFailure {
					t.Fatalf("expected a generic refusal, got jwt=%q err=%q", userJWT, errMsg)
				}
				return
			}
			if errMsg != "" {
				t.Fatalf("expected a grant, got %q", errMsg)
			}
			uc, err := jwt.DecodeUserClaims(userJWT)
			if err != nil {
				t.Fatal(err)
			}
			if got, want := uc.Expires, now.Add(tc.want).Unix(); got != want {
				t.Errorf("JWT expires at %d, want %d (now+%s)", got, want, tc.want)
			}
		})
	}
}

// The gateway namespace a device is granted is ITS OWN. The grant is minted from the token of
// the device the credential authenticated, so a wildcard appears only where the CHILD token
// goes: nothing in the signed grant names another gateway, however the request is shaped.
func TestAuthorizeGrantNamespaceIsItsOwn(t *testing.T) {
	r, _ := newTestResponder(t, func(_ context.Context, _ *model.PresentedCredential) (*model.Device, error) {
		d := &model.Device{}
		d.Token = "sensor-001"
		return d, nil
	})
	userJWT, errMsg := r.authorize(testRequest(t, "acme-corp:dev1", "s3cret"))
	if errMsg != "" {
		t.Fatalf("expected grant, got denial %q", errMsg)
	}
	uc, err := jwt.DecodeUserClaims(userJWT)
	if err != nil {
		t.Fatalf("decode user claims: %v", err)
	}
	var seen int
	for _, list := range [][]string{uc.Permissions.Pub.Allow, uc.Permissions.Sub.Allow} {
		for _, granted := range list {
			parts := strings.Split(granted, ".")
			if len(parts) < 4 || parts[2] != "gateways" {
				continue
			}
			seen++
			if parts[1] != "acme-corp" || parts[3] != "sensor-001" {
				t.Errorf("grant %q reaches a gateway namespace that is not this device's own", granted)
			}
			for _, tok := range parts[:4] {
				if strings.ContainsAny(tok, "*>") {
					t.Errorf("grant %q wildcards the instance, tenant or gateway token", granted)
				}
			}
		}
	}
	if seen == 0 {
		t.Fatal("the device was granted no gateway namespace at all; the check above proved nothing")
	}
}
