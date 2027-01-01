// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package natsauth

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/jwt/v2"
	"github.com/nats-io/nkeys"
	"golang.org/x/crypto/bcrypt"
)

// GenerateCredentials mints a usable account issuer keypair (public A..., seed
// SA... that round-trips) and a non-empty service password, all distinct per call.
func TestGenerateCredentials(t *testing.T) {
	c, err := GenerateCredentials()
	if err != nil {
		t.Fatalf("GenerateCredentials: %v", err)
	}
	if c.IssuerPublic == "" || c.IssuerPublic[0] != 'A' {
		t.Errorf("issuer public should be an account key (A...), got %q", c.IssuerPublic)
	}
	kp, err := nkeys.FromSeed([]byte(c.IssuerSeed))
	if err != nil {
		t.Fatalf("issuer seed does not load: %v", err)
	}
	pub, _ := kp.PublicKey()
	if pub != c.IssuerPublic {
		t.Errorf("seed public %q != IssuerPublic %q", pub, c.IssuerPublic)
	}
	if len(c.ServicePassword) < 32 {
		t.Errorf("service password too short: %d chars", len(c.ServicePassword))
	}

	// The bcrypt hash placed in the broker config must verify against the plaintext
	// the services present — the whole point of the split. This also pins that we
	// hash the plaintext (not something else) and that the two never drift.
	if err := bcrypt.CompareHashAndPassword([]byte(c.ServicePasswordBcrypt), []byte(c.ServicePassword)); err != nil {
		t.Errorf("bcrypt hash does not verify against the plaintext service password: %v", err)
	}
	// It is a hash, not the plaintext, and carries the bcrypt identifier.
	if c.ServicePasswordBcrypt == c.ServicePassword {
		t.Error("bcrypt field must not equal the plaintext password")
	}
	if len(c.ServicePasswordBcrypt) < 4 || c.ServicePasswordBcrypt[:4] != "$2a$" {
		t.Errorf("bcrypt hash should start with $2a$, got %q", c.ServicePasswordBcrypt)
	}

	c2, _ := GenerateCredentials()
	if c2.IssuerSeed == c.IssuerSeed || c2.ServicePassword == c.ServicePassword {
		t.Error("two generations should not collide")
	}
}

// DevicePermissions confines a device to ITS OWN subjects — not its tenant's. The
// grant is the only place these properties can be enforced against a device that
// misbehaves on purpose, so each is asserted as a capability, not as a string shape.
func TestDevicePermissions(t *testing.T) {
	p, err := DevicePermissions("inst-1", "acme-corp", "sensor-001")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	pub := map[string]bool{}
	for _, s := range p.Pub.Allow {
		pub[s] = true
	}
	sub := map[string]bool{}
	for _, s := range p.Sub.Allow {
		sub[s] = true
	}

	// What the device MUST be able to do.
	for _, want := range []string{
		"inst-1.acme-corp.devices.sensor-001.events",
		"inst-1.acme-corp.command-responses.sensor-001",
		"inst-1.acme-corp.device-reports.sensor-001",
	} {
		if !pub[want] {
			t.Errorf("pub allow %v missing %q", []string(p.Pub.Allow), want)
		}
	}
	for _, want := range []string{
		"inst-1.acme-corp.device-commands.sensor-001",
		"inst-1.acme-corp.device-desired.sensor-001",
		MqttDeliverySubject,
	} {
		if !sub[want] {
			t.Errorf("sub allow %v missing %q", []string(p.Sub.Allow), want)
		}
	}

	// The point of the change: another device's commands are unreachable. Asserting
	// the absence of a literal is not enough — a surviving wildcard would still
	// cover it — so check that NOTHING granted matches the other device's subject.
	other := "inst-1.acme-corp.device-commands.sensor-002"
	for _, granted := range p.Sub.Allow {
		if natsSubjectMatches(granted, other) {
			t.Errorf("sub grant %q reaches another device's commands (%q)", granted, other)
		}
	}

	// Likewise the device must not be able to publish as another device, or onto an
	// arbitrary platform topic. `inbound-events` is called out explicitly: the
	// transport-auth marker's whole safety rests on a device being unable to publish a
	// resolver-bound inbound event (only the dc_service account can), so if a future
	// grant widening ever let a device reach inbound-events this must fail loudly.
	//
	// 🔴 THE RESPONSE SUBJECTS ARE THE B1 CASE, AND BOTH ARE LOAD-BEARING. The tenant-wide
	// one is what the grant used to be, so a surviving copy of it would leave the hole
	// exactly as it was; the other device's is what that grant REACHED, and it is the
	// property a reader actually cares about — one device cannot answer for another.
	for _, forbidden := range []string{
		"inst-1.acme-corp.devices.sensor-002.events",
		"inst-1.acme-corp.device-commands.sensor-001",
		"inst-1.acme-corp.command-responses",
		"inst-1.acme-corp.command-responses.sensor-002",
		"inst-1.acme-corp.inbound-events",
		"inst-1.acme-corp.anything-else",
	} {
		for _, granted := range p.Pub.Allow {
			if natsSubjectMatches(granted, forbidden) {
				t.Errorf("pub grant %q reaches %q", granted, forbidden)
			}
		}
	}

	// Cross-tenant and cross-instance stay closed (ADR-025 / ADR-048).
	for _, forbidden := range []string{
		"inst-1.other-tenant.device-commands.sensor-001",
		"inst-2.acme-corp.device-commands.sensor-001",
	} {
		for _, granted := range append(append([]string{}, p.Sub.Allow...), p.Pub.Allow...) {
			if natsSubjectMatches(granted, forbidden) {
				t.Errorf("grant %q crosses a boundary to %q", granted, forbidden)
			}
		}
	}

	if len(p.Pub.Deny) != 0 || len(p.Sub.Deny) != 0 {
		t.Error("no deny rules expected")
	}
}

// natsSubjectMatches implements NATS subject matching ("*" = one token, ">" = one
// or more trailing tokens) so the assertions above test REACHABILITY rather than
// string equality — a grant that reaches a subject by wildcard is the failure mode
// that matters, and comparing literals would miss it entirely.
func natsSubjectMatches(pattern, subject string) bool {
	p := strings.Split(pattern, ".")
	sub := strings.Split(subject, ".")
	for i, tok := range p {
		if tok == ">" {
			return i < len(sub)
		}
		if i >= len(sub) {
			return false
		}
		if tok != "*" && tok != sub[i] {
			return false
		}
	}
	return len(p) == len(sub)
}

// A signed device user JWT decodes, verifies against the issuer, and carries the
// right subject, target account, tenant-scoped permissions, and expiry.
func TestSignDeviceUserJWT(t *testing.T) {
	c, _ := GenerateCredentials()
	// The server generates the user nkey; simulate it.
	ukp, _ := nkeys.CreateUser()
	userNkey, _ := ukp.PublicKey()
	now := time.Unix(1_780_000_000, 0)

	token, err := SignDeviceUserJWT(c.IssuerSeed, userNkey, "inst-1", "plant_07", "sensor-001", now, DefaultUserJWTTTL)
	if err != nil {
		t.Fatalf("SignDeviceUserJWT: %v", err)
	}

	uc, err := jwt.DecodeUserClaims(token)
	if err != nil {
		t.Fatalf("decode user claims: %v", err)
	}
	if uc.Subject != userNkey {
		t.Errorf("subject = %q, want the server user nkey %q", uc.Subject, userNkey)
	}
	if uc.Issuer != c.IssuerPublic {
		t.Errorf("issuer = %q, want %q", uc.Issuer, c.IssuerPublic)
	}
	if uc.Audience != AppAccount {
		t.Errorf("audience = %q, want %q", uc.Audience, AppAccount)
	}
	// The signed claim must carry the SAME per-device grant DevicePermissions builds,
	// so a device's JWT cannot be broader than the policy. Checked by reachability:
	// nothing in the signed grant may reach another device's command subject.
	if got := []string(uc.Permissions.Pub.Allow); len(got) != 6 {
		t.Errorf("pub allow = %v, want the device's events topic, its own command-responses and its own device-reports, and the same three leaves under its own gateway namespace", got)
	}
	if !slices.Contains(uc.Permissions.Sub.Allow, "inst-1.plant_07.device-desired.sensor-001") {
		t.Errorf("sub allow = %v, missing this device's own desired subject",
			[]string(uc.Permissions.Sub.Allow))
	}
	for _, granted := range uc.Permissions.Sub.Allow {
		if natsSubjectMatches(granted, "inst-1.plant_07.device-commands.other-device") {
			t.Errorf("signed sub grant %q reaches another device's commands", granted)
		}
	}
	// The same reachability check on the PUB side, against the signed claim rather than
	// the policy: a device's JWT must not let it answer for another device.
	for _, granted := range uc.Permissions.Pub.Allow {
		if natsSubjectMatches(granted, "inst-1.plant_07.command-responses.other-device") {
			t.Errorf("signed pub grant %q reaches another device's command responses", granted)
		}
	}
	if !slices.Contains(uc.Permissions.Sub.Allow, "inst-1.plant_07.device-commands.sensor-001") {
		t.Errorf("sub allow = %v, missing this device's own command subject",
			[]string(uc.Permissions.Sub.Allow))
	}
	if got := []string(uc.AllowedConnectionTypes); !slices.Equal(got, []string{jwt.ConnectionTypeMqtt, jwt.ConnectionTypeMqttWS}) {
		t.Errorf("allowed connection types = %v, want only MQTT and MQTT_WS", got)
	}
	if uc.Expires != now.Add(DefaultUserJWTTTL).Unix() {
		t.Errorf("expiry = %d, want %d", uc.Expires, now.Add(DefaultUserJWTTTL).Unix())
	}
	// DecodeUserClaims already verified the signature; check the claim is
	// structurally valid too (IsBlocking(false) skips time checks — the fixed test
	// clock is in the past relative to real now).
	vr := new(jwt.ValidationResults)
	uc.Validate(vr)
	if vr.IsBlocking(false) {
		t.Errorf("user claims failed validation: %v", vr.Errors())
	}
}

// The auth response carries the server id as audience (the server rejects it
// otherwise), the user nkey as subject, and the minted JWT on success / the error
// string on denial — signed by the issuer.
func TestEncodeAuthResponse(t *testing.T) {
	c, _ := GenerateCredentials()
	ukp, _ := nkeys.CreateUser()
	userNkey, _ := ukp.PublicKey()
	const serverID = "NDHEXAMPLESERVERID"

	// success carries the jwt
	resp, err := EncodeAuthResponse(c.IssuerSeed, serverID, userNkey, "the.user.jwt", "")
	if err != nil {
		t.Fatalf("EncodeAuthResponse: %v", err)
	}
	rc, err := jwt.DecodeAuthorizationResponseClaims(resp)
	if err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if rc.Subject != userNkey {
		t.Errorf("subject = %q, want %q", rc.Subject, userNkey)
	}
	if rc.Audience != serverID {
		t.Errorf("audience = %q, want the server id %q", rc.Audience, serverID)
	}
	if rc.Jwt != "the.user.jwt" || rc.Error != "" {
		t.Errorf("expected jwt set / error empty, got jwt=%q error=%q", rc.Jwt, rc.Error)
	}
	if rc.Issuer != c.IssuerPublic {
		t.Errorf("response issuer = %q, want %q", rc.Issuer, c.IssuerPublic)
	}

	// denial carries the error, no jwt
	den, _ := EncodeAuthResponse(c.IssuerSeed, serverID, userNkey, "", "invalid credentials")
	drc, _ := jwt.DecodeAuthorizationResponseClaims(den)
	if drc.Error != "invalid credentials" || drc.Jwt != "" {
		t.Errorf("expected error set / jwt empty, got jwt=%q error=%q", drc.Jwt, drc.Error)
	}
}

// A device token carrying subject metacharacters would mint live wildcards inside a
// device's own signed grant — "x.*" yields SUB "…device-commands.x.*", reaching every
// device whose token starts with "x.". The DB grammar guard should make such a token
// unreachable, but the grant is the higher-blast-radius splice and gets its own check.
func TestDevicePermissionsRejectsUnsafeDeviceToken(t *testing.T) {
	for _, bad := range []string{"x.*", "x.>", "*", ">", "a.b", ""} {
		if _, err := DevicePermissions("inst-1", "acme-corp", bad); err == nil {
			t.Errorf("device token %q must be refused, not spliced into a grant", bad)
		}
	}
}

// CredentialsFromDeployed is the re-run path: an instance that already exists keeps
// the credentials it is already authenticating with, rather than having fresh ones
// rotated in underneath it (ADR-020/028 A8). The seed and the plaintext password are
// the only two the instance config stores; the other half of each pair is rebuilt
// here, and this is where "rebuilt" has to mean "identical to what the broker holds".
func TestCredentialsFromDeployedRebuildsTheSamePair(t *testing.T) {
	deployed, err := GenerateCredentials()
	if err != nil {
		t.Fatal(err)
	}

	got, err := CredentialsFromDeployed(deployed.IssuerSeed, deployed.ServicePassword, deployed.SysPassword, DeployedHashes{})
	if err != nil {
		t.Fatalf("CredentialsFromDeployed: %v", err)
	}

	// The issuer public key must come back byte-identical: it is what the broker's
	// auth_callout config already carries, so a different one means the responder is
	// signing device JWTs the broker will not trust.
	if got.IssuerPublic != deployed.IssuerPublic {
		t.Errorf("issuer public = %q, want the deployed %q", got.IssuerPublic, deployed.IssuerPublic)
	}
	if got.IssuerSeed != deployed.IssuerSeed {
		t.Errorf("issuer seed = %q, want it passed through unchanged", got.IssuerSeed)
	}
	if got.ServicePassword != deployed.ServicePassword {
		t.Errorf("service password = %q, want it passed through unchanged", got.ServicePassword)
	}

	// The hash is deliberately NOT identical — bcrypt salts. What has to hold is that
	// it verifies the same password, because that is the entire reason re-hashing is
	// safe: the old hash and the new one accept the same plaintext, so there is no
	// instant at which the broker and the services disagree.
	if err := bcrypt.CompareHashAndPassword([]byte(got.ServicePasswordBcrypt), []byte(deployed.ServicePassword)); err != nil {
		t.Errorf("the rebuilt hash does not verify the deployed password: %v", err)
	}

	// The system-account login is reused on exactly the same terms. A re-run that
	// rotated it would leave the running presence tap authenticating with a password
	// the broker no longer accepts, and the tap fails by going quiet.
	if got.SysPassword != deployed.SysPassword {
		t.Errorf("system-account password = %q, want it passed through unchanged", got.SysPassword)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(got.SysPasswordBcrypt), []byte(deployed.SysPassword)); err != nil {
		t.Errorf("the rebuilt system-account hash does not verify the deployed password: %v", err)
	}
}

// An instance deployed BEFORE the system account had a login carries no system
// password, and that one input is minted rather than refused — there is nothing
// running to rotate. This is the single documented exception to the fail-closed rule
// above, so it gets its own test rather than riding along in the table.
func TestADeployedInstanceWithNoSystemPasswordGetsOneMinted(t *testing.T) {
	deployed, err := GenerateCredentials()
	if err != nil {
		t.Fatal(err)
	}

	got, err := CredentialsFromDeployed(deployed.IssuerSeed, deployed.ServicePassword, "", DeployedHashes{})
	if err != nil {
		t.Fatalf("an instance predating the system-account login must still re-run: %v", err)
	}
	if got.SysPassword == "" {
		t.Fatal("no system-account password was minted, so the tap can never turn on")
	}
	// Minted, not left half-written: the hash the broker will be given must verify
	// the plaintext the services will be given. A mint that produced only one half
	// would deploy a broker the tap cannot authenticate against.
	if err := bcrypt.CompareHashAndPassword([]byte(got.SysPasswordBcrypt), []byte(got.SysPassword)); err != nil {
		t.Errorf("the minted system-account hash does not verify its own password: %v", err)
	}
	// The counterweight: minting the missing one must not disturb the two that ARE
	// running. This is the assertion that separates "mint what is absent" from
	// "re-mint everything", which is the rotation bug this whole path exists to avoid.
	if got.ServicePassword != deployed.ServicePassword {
		t.Errorf("service password was rotated to %q while minting the system one", got.ServicePassword)
	}
	if got.IssuerSeed != deployed.IssuerSeed {
		t.Errorf("issuer seed was rotated while minting the system one")
	}
}

// It must FAIL rather than fall back to minting, because falling back is exactly the
// rotation it exists to prevent — and it would happen on the instance least able to
// absorb it, one whose config is already incomplete.
func TestCredentialsFromDeployedFailsClosed(t *testing.T) {
	good, err := GenerateCredentials()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, seed, password string
	}{
		{"no seed", "", good.ServicePassword},
		{"no password", good.IssuerSeed, ""},
		{"neither", "", ""},
		{"seed that is not an nkey", "not-an-nkey-seed", good.ServicePassword},
		{"a public key where the seed should be", good.IssuerPublic, good.ServicePassword},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := CredentialsFromDeployed(tc.seed, tc.password, good.SysPassword, DeployedHashes{})
			if err == nil {
				t.Fatalf("accepted unusable deployed credentials, returning %+v", got)
			}
			if !reflect.DeepEqual(got, Credentials{}) {
				t.Errorf("credentials were returned alongside the error: %+v", got)
			}
		})
	}
}

// deviceChannelViolations lists every way a grant reaches beyond device `own`'s two
// OTA/configuration channels: another device's, another tenant's or instance's, the
// tenant-wide prefix, or the wrong direction (publishing to the downlink, subscribing
// to the uplink). Empty means confined.
func deviceChannelViolations(p jwt.Permissions, own, other string) []string {
	var out []string
	check := func(dir string, allow []string, subject string) {
		for _, g := range allow {
			if natsSubjectMatches(g, subject) {
				out = append(out, dir+" "+g+" reaches "+subject)
			}
		}
	}
	for _, sfx := range []string{"device-desired", "device-reports"} {
		for _, subj := range []string{
			"inst-1.acme-corp." + sfx + "." + other,
			"inst-1.other-tenant." + sfx + "." + own,
			"inst-2.acme-corp." + sfx + "." + own,
			"inst-1.acme-corp." + sfx,
		} {
			check("pub", p.Pub.Allow, subj)
			check("sub", p.Sub.Allow, subj)
		}
	}
	// Direction: the own downlink is subscribe-only, the own uplink publish-only.
	check("pub", p.Pub.Allow, "inst-1.acme-corp.device-desired."+own)
	check("sub", p.Sub.Allow, "inst-1.acme-corp.device-reports."+own)
	return out
}

// A device may publish ONLY to its own reports subject and subscribe ONLY to its own
// desired subject. The second half runs the same check against deliberately wrong grants
// and requires it to name them, so the check is shown to fail by value rather than
// assumed to.
func TestDeviceChannelGrantIsConfinedToTheDevice(t *testing.T) {
	p, err := DevicePermissions("inst-1", "acme-corp", "sensor-001")
	if err != nil {
		t.Fatal(err)
	}
	if v := deviceChannelViolations(p, "sensor-001", "sensor-002"); len(v) != 0 {
		t.Fatalf("the real grant escapes its device's channels: %v", v)
	}

	wrong := map[string]func(*jwt.Permissions){
		"wildcard device segment on reports": func(p *jwt.Permissions) {
			p.Pub.Allow.Add("inst-1.acme-corp.device-reports.*")
		},
		"another device's desired subject": func(p *jwt.Permissions) {
			p.Sub.Allow.Add("inst-1.acme-corp.device-desired.sensor-002")
		},
		"publish to own downlink": func(p *jwt.Permissions) {
			p.Pub.Allow.Add("inst-1.acme-corp.device-desired.sensor-001")
		},
		"subscribe to own uplink": func(p *jwt.Permissions) {
			p.Sub.Allow.Add("inst-1.acme-corp.device-reports.sensor-001")
		},
		"another tenant's reports": func(p *jwt.Permissions) {
			p.Pub.Allow.Add("inst-1.other-tenant.device-reports.sensor-001")
		},
	}
	for name, mutate := range wrong {
		t.Run(name, func(t *testing.T) {
			bad, err := DevicePermissions("inst-1", "acme-corp", "sensor-001")
			if err != nil {
				t.Fatal(err)
			}
			mutate(&bad)
			if v := deviceChannelViolations(bad, "sensor-001", "sensor-002"); len(v) == 0 {
				t.Errorf("the confinement check accepted a deliberately wrong grant (%s)", name)
			}
		})
	}
}

// An instance with no shared login rebuilds its credentials with none: the issuer and the system
// login come across unchanged and nothing for the shared login is invented. The ordinary rebuild
// still refuses an empty shared password, so a caller cannot reach the first by accident.
func TestCredentialsFromDeployedWithoutSharedLoginInventsNone(t *testing.T) {
	deployed, err := GenerateCredentials()
	if err != nil {
		t.Fatal(err)
	}
	got, err := CredentialsFromDeployedWithoutSharedLogin(deployed.IssuerSeed, deployed.SysPassword,
		DeployedHashes{Sys: deployed.SysPasswordBcrypt})
	if err != nil {
		t.Fatal(err)
	}
	if got.ServicePassword != "" || got.ServicePasswordBcrypt != "" {
		t.Fatalf("a shared login was invented: %q / %q", got.ServicePassword, got.ServicePasswordBcrypt)
	}
	if got.IssuerPublic != deployed.IssuerPublic || got.SysPassword != deployed.SysPassword {
		t.Fatal("the issuer or the system login did not come across")
	}
	if got.SysPasswordBcrypt != deployed.SysPasswordBcrypt {
		t.Fatal("the system login's hash was re-salted, which would roll the broker")
	}
	if _, err := CredentialsFromDeployed(deployed.IssuerSeed, "", deployed.SysPassword, DeployedHashes{}); err == nil {
		t.Fatal("the ordinary rebuild accepted an empty shared password")
	}
	if _, err := CredentialsFromDeployedWithoutSharedLogin("", "", DeployedHashes{}); err == nil {
		t.Fatal("a rebuild with no issuer seed was accepted")
	}
}
