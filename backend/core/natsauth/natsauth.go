// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package natsauth holds the broker-authentication primitives shared across the
// platform (ADR-025): minting the NATS auth-callout credentials, and signing the
// per-device user JWTs the callout responder returns.
//
// The device plane runs NATS auth callout in config mode (server 2.10+). A single
// `APP` account holds both the internal services (a static shared credential,
// exempt from the callout) and the devices (placed in APP by callout-minted JWTs
// with tenant-scoped permissions). The callout's trust anchor is an account nkey:
// its public key is the server-config `issuer`, and its seed — held only by the
// responder — signs the user JWTs. See ADR-025.
package natsauth

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"time"

	"github.com/nats-io/jwt/v2"
	"github.com/nats-io/nkeys"
	"golang.org/x/crypto/bcrypt"
)

// AppAccount is the single NATS account every connection lands in — services
// (static, exempt) and devices (callout-minted) alike. Isolation is by per-user
// permission, not by account (ADR-025). It is the `aud` set on device user JWTs
// and the account name in the server config.
const AppAccount = "APP"

// ServiceUser is the shared static username every internal service presents to
// the broker. It is listed in the callout's auth_users, so service connections
// bypass the device callout and get the account's full permissions.
const ServiceUser = "dc_service"

// ServicePublishDeny is the publish DENY the broker holds the shared service login to: the
// device-events namespace, "{instance}.{tenant}.devices.{device}.events" and its raw-payload sibling
// "{instance}.{tenant}.devices.{device}.uplink", the gateway namespace's
// "{instance}.{tenant}.gateways.{gateway}.devices.{child}.events", and the MQTT gateway's
// "$MQTT.msgs." form of each. Only a device writes there, through the grant DevicePermissions
// mints, so a subject in this namespace is what makes an event broker-asserted. Without the
// deny, one `nats pub` or MQTT publish as the service login forges an event for any device.
//
// 🔴 THIS IS NOT A BOUNDARY AGAINST A HOLDER OF THE LOGIN, ONLY AGAINST ITS PUBLISHES. The
// login also administers JetStream, and the server writes into a stream on its own account's
// behalf, past every user permission: a stream whose RePublish destination is a device-events
// subject, or a capture source with a subject transform, lands a forged event in capture with
// this deny in force (TestServicePublishDenyDoesNotCoverJetStreamAdministration pins both). The
// services create and reconcile their own streams over their logins, so the JetStream API
// cannot be denied to them; closing this takes moving stream administration to one dedicated
// login. The shared login this deny is held on is the one an upgraded instance keeps until it is
// retired: every area now has a login of its own, held to an allow-list (AreaPermissions), and
// that list carries this same deny as a backstop. Until stream creation moves, the deny removes
// the casual forgery (a plain or MQTT publish), not the deliberate one.
//
// It is the one namespace the platform never writes: the messaging writer refuses the
// device-events shape outright. The device-scoped streams a service DOES publish to
// (command-responses and device-reports forwarded out of the MQTT store, desired state,
// device commands) are deliberately not here.
//
// The instance and tenant tokens are wildcards, so the deny covers every instance and tenant
// on the broker: a deny that missed one would be a hole with a name on it. The deny reaches the
// broker through the generated permissions document (ServicePermissions and every area's
// AreaPermissions), which the infrastructure module renders verbatim.
func ServicePublishDeny() []string {
	events := messaging.DeviceEventsWildcard("*")
	gatewayEvents := messaging.GatewayEventsWildcard("*")
	uplink := messaging.DeviceUplinkWildcard("*")
	return []string{events, messaging.MqttMsgsSubject(events), gatewayEvents, messaging.MqttMsgsSubject(gatewayEvents),
		uplink, messaging.MqttMsgsSubject(uplink)}
}

// SystemAccount is the NATS system account — where the broker publishes its own
// connection advisories ($SYS.ACCOUNT.<acct>.CONNECT / .DISCONNECT) and serves its
// monitoring requests ($SYS.REQ.SERVER.PING.CONNZ). It is set as `system_account`
// in the broker config, which is also the only thing needed to turn the advisories
// on.
const SystemAccount = "SYS"

// SysUser is the username services present to read the system account: the event-sources
// broker-presence tap and session kicks, and device-management's callout issuer pin. It is a SEPARATE credential from ServiceUser, and the separation is the
// point rather than tidiness: a connection in SYS observes every account's
// connection lifecycle and can drive the server's monitoring endpoints, which is a
// strictly wider grant than the data-plane one every service holds. Handing that
// to the shared service login would widen twenty services' blast radius to buy one
// consumer a subscription.
const SysUser = "dc_sys"

// IdentityAccount is the NATS account that holds user-management's sign-in state: the refresh
// tokens, OAuth authorization codes, single sign-on records and sign-in backoff counters. It
// exists because those buckets hold bearer secrets, and a deny list cannot protect them: any login
// in AppAccount that can create a stream can capture a subject, or source or mirror a bucket, into
// a stream of its own and read the copy. Accounts are the one boundary a stream cannot cross, and
// nothing outside user-management needs these buckets, so nothing is imported or exported.
const IdentityAccount = messaging.IdentityAccountName

// IdentityUser is the static login that places a connection in IdentityAccount. It is a separate
// credential from ServiceUser, and its password is held by user-management alone (a Secret only
// that Deployment mounts), so no other pod can open the account WITH A LOGIN.
//
// 🔴 ONE OTHER WAY IN, AND IT IS NOT A LOGIN: THE DEVICE CALLOUT'S SIGNER. In config mode
// nats-server places a callout-authorized connection in whichever account the response JWT's
// audience names (server/auth_callout.go, assignAccountAndPermissions), and auth_callout has no
// setting that limits placement (allowed_accounts selects which accounts' users are DELEGATED to
// the callout, not where it may put them). So whoever holds the callout issuer seed can mint a
// connection into IDENTITY. This code only ever names AppAccount (SignDeviceUserJWT;
// natsauth_test pins it), and since #1822 the seed is in device-management's
// Secret alone, so the residual is "a compromised device-management", not "any service login".
const IdentityUser = messaging.IdentityLoginUser

// MqttGatewayPort is the port nats-server's MQTT gateway listens on, and the port the
// broker-presence canary opens its probe connection to. It is fixed by the chart's
// broker configuration rather than negotiated, so a constant is the honest shape.
const MqttGatewayPort = 1883

// SysConnectSubject and SysDisconnectSubject are the broker advisories the presence
// tap reads, for connections landing in AppAccount — which is where both services
// and devices live (see AppAccount).
//
// 🔴 THE ADVISORY AND THE MONITORING REPLY SPELL THE MQTT CLIENT ID DIFFERENTLY.
// An advisory carries it as `client.client_id`; a CONNZ reply carries it as
// `connections[].mqtt_client`. Both are filled from the same server-side call so
// the VALUES always agree, but a decoder written for one key reads "" from the
// other — and "" is not an error, it is a client id that matches no device. The
// path with the wrong key therefore reports an empty fleet, which is
// indistinguishable from a genuinely idle one. Measured against nats-server
// v2.14.4, not read off a struct.
const (
	SysConnectSubject    = "$SYS.ACCOUNT." + AppAccount + ".CONNECT"
	SysDisconnectSubject = "$SYS.ACCOUNT." + AppAccount + ".DISCONNECT"
	// SysConnzSubject is the fan-out monitoring request every server in the cluster
	// answers — one reply each, describing only its OWN connections.
	SysConnzSubject = "$SYS.REQ.SERVER.PING.CONNZ"
)

// SysPublishAllow and SysSubscribeAllow are the ONLY subjects the SysUser login may use.
//
// 🔴 A SYSTEM-ACCOUNT LOGIN WITH NO PERMISSIONS BLOCK CAN DRIVE THE WHOLE BROKER, not just
// read it: put a server into lame-duck mode ($SYS.REQ.SERVER.{id}.LDM), make it reload its
// configuration (.RELOAD), and read every account's subscriptions, routes and JetStream state
// (SUBSZ, ROUTEZ, JSZ, ACCOUNTZ). Its consumers need three requests: the cluster ping that names
// the servers (event-sources' presence tap and session kicks, and device-management's callout, which
// pins certificate requests to the live server ids it returns), one server's connection list, and
// one server's kick
// (which ends a device's session when its credential is revoked or the device disabled); plus
// the connect/disconnect advisories and the inboxes replies come back on. Everything else is
// refused at the broker, so a holder of the login can list connections and end them, and
// nothing more. Ending any connection on the broker is inherent to the kick (its body names a
// connection id, which no subject permission can scope), so the kick logs every session it ends.
//
// The "*" in the CONNZ entry also admits "$SYS.REQ.SERVER.PING.CONNZ", the same lists fanned
// out, which grants nothing a per-server request does not.
//
// The lists reach the broker through the generated permissions document (SysPermissions, rendered
// verbatim by the infrastructure module), so there is no second copy to keep in step.
func SysPublishAllow() []string {
	return []string{
		"$SYS.REQ.SERVER.PING",    // the statsz fan-out: which servers the cluster has
		"$SYS.REQ.SERVER.*.CONNZ", // one server's connection list, paged
		"$SYS.REQ.SERVER.*.KICK",  // end one connection on one server
	}
}

// SysSubscribeAllow is the subscribe half of SysPublishAllow.
func SysSubscribeAllow() []string {
	return []string{SysConnectSubject, SysDisconnectSubject, "_INBOX.>"}
}

// DefaultUserJWTTTL bounds how long a callout-minted device user JWT is valid.
//
// 🔴 device-management decides from it when no session of a replaced unit can be open any more
// (outgoingSessionLimit), and it was 12h in every release. A pod of the previous release keeps
// minting under ITS value during a rollout, so lowering this must not lower that bound at once.
//
// The NATS server arms a timer at the JWT's expiry that force-closes the device's
// connection, after which the reconnect re-runs the callout (an enabled-only
// credential lookup). So this is the maximum time a credential disabled/deleted
// mid-session keeps its LIVE connection: revocation takes effect immediately for
// new connects, and within one TTL for an already-connected device. 12h trades a
// bounded revocation window against reconnect churn; a shorter TTL (or a $SYS kick
// for prompt revocation) is a later refinement if a tenant needs it.
const DefaultUserJWTTTL = 12 * time.Hour

// servicePasswordBcryptCost is the bcrypt cost the service-password hash is minted
// at — matching `nats server passwd`'s default (11), a balance of brute-force
// resistance against the one-time per-connect verification cost on the broker.
const servicePasswordBcryptCost = 11

// Credentials is the set of broker-auth secrets minted once at bootstrap. The
// public issuer key + the BCRYPT service-password hash go into the NATS server
// config (a plain ConfigMap — so the hash, never the plaintext, is what a
// configmap-reader sees); the issuer seed + the PLAINTEXT service password go into
// the services' instance config (a Secret) — services present the plaintext and
// the broker bcrypt-compares it. The seed is used only by the device-management
// callout responder. See ADR-025 provisioning.
type Credentials struct {
	// IssuerPublic is the account nkey public key (A...) placed in the server
	// config's auth_callout.issuer — the trust anchor for callout-minted JWTs.
	IssuerPublic string
	// IssuerSeed is the account nkey seed (SA...) the callout responder signs
	// device user JWTs with. Secret.
	IssuerSeed string
	// XKeyPublic / XKeySeed are the callout's curve key pair. The public key goes in the
	// server config's auth_callout.xkey, so the broker encrypts every authorization request
	// (it carries the device's CONNECT password) to it; the seed is held only by the callout
	// responder and opens them. See xkey.go.
	XKeyPublic string
	XKeySeed   string
	// ServicePassword is the plaintext password for the shared ServiceUser static
	// login, presented by every internal service. Secret — goes into the instance
	// config Secret, NOT the broker ConfigMap.
	ServicePassword string
	// ServicePasswordBcrypt is the bcrypt hash of ServicePassword, placed verbatim
	// in the broker's auth_users password field. nats-server detects the $2a$
	// prefix and bcrypt-compares the presented plaintext, so the broker config
	// carries no recoverable secret.
	ServicePasswordBcrypt string
	// SysPassword / SysPasswordBcrypt are the same pair for the SysUser login in the
	// system account, minted and stored the same way and for the same reasons. They
	// are a second credential rather than a second use of the first because SYS is a
	// wider grant — see SysUser.
	SysPassword       string
	SysPasswordBcrypt string
	// IdentityPassword / IdentityPasswordBcrypt are the same pair for IdentityUser in
	// IdentityAccount, held by user-management alone. See WithIdentity.
	IdentityPassword       string
	IdentityPasswordBcrypt string
	// Logins are the per-principal logins (an area, or the broker administrator), keyed by
	// principal. See WithLogins.
	Logins map[string]Login
}

// GenerateCredentials mints a fresh set of broker-auth credentials: an account
// nkey (the callout issuer) and a random service password (plus its bcrypt hash
// for the broker config). Uses crypto/rand throughout so nothing is predictable.
// The plaintext and its hash are minted together here so they can never drift.
//
// It does NOT mint the per-principal Logins: each is a bcrypt hash at the production cost, so
// minting one for every area is ~15 hashes that a caller wanting only the shared set should not
// pay. A caller that gives the broker per-area logins asks for them with WithLogins, and one that
// does not leaves Logins empty, which the instance document and the broker render both treat as
// "no per-area logins" (see bootstrap's areaLoginsEnabledFor).
func GenerateCredentials() (Credentials, error) {
	akp, err := nkeys.CreateAccount()
	if err != nil {
		return Credentials{}, fmt.Errorf("creating issuer account key: %w", err)
	}
	pub, err := akp.PublicKey()
	if err != nil {
		return Credentials{}, fmt.Errorf("reading issuer public key: %w", err)
	}
	seed, err := akp.Seed()
	if err != nil {
		return Credentials{}, fmt.Errorf("reading issuer seed: %w", err)
	}
	pw, err := randomHex(24)
	if err != nil {
		return Credentials{}, fmt.Errorf("generating service password: %w", err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(pw), servicePasswordBcryptCost)
	if err != nil {
		return Credentials{}, fmt.Errorf("hashing service password: %w", err)
	}
	sysPw, sysHash, err := generateSysPassword()
	if err != nil {
		return Credentials{}, err
	}
	withXKey, err := Credentials{
		IssuerPublic:          pub,
		IssuerSeed:            string(seed),
		ServicePassword:       pw,
		ServicePasswordBcrypt: string(hash),
		SysPassword:           sysPw,
		SysPasswordBcrypt:     sysHash,
	}.WithXKey("")
	if err != nil {
		return Credentials{}, err
	}
	withIdentity, err := withXKey.WithIdentity("", "")
	if err != nil {
		return Credentials{}, err
	}
	return withIdentity, nil
}

// generateSysPassword mints the system-account login and its hash together, the
// same way and at the same strength as the service one. Split out so the mint path
// and the reuse path below cannot drift into producing different-shaped secrets.
func generateSysPassword() (string, string, error) {
	pw, err := randomHex(24)
	if err != nil {
		return "", "", fmt.Errorf("generating system-account password: %w", err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(pw), servicePasswordBcryptCost)
	if err != nil {
		return "", "", fmt.Errorf("hashing system-account password: %w", err)
	}
	return pw, string(hash), nil
}

// CredentialsFromDeployed rebuilds the full credential set from the two secrets an
// already-running instance carries in its config: the callout issuer SEED and the
// PLAINTEXT service password. It is what a bootstrap RE-RUN uses instead of minting,
// so an instance keeps the broker credentials it is already authenticating with.
//
// Only those two are stored, because only those two are secret — the other half of
// each pair is derivable, and deriving it here is what keeps the "one mint, both
// sides" invariant true on the re-run path as well:
//
//   - the issuer public key is derived from the seed, so it is byte-identical to
//     what the broker config already holds. The broker's ConfigMap does not change
//     and nothing reloads.
//
//   - the password hash is REUSED when the caller can supply the one the broker is
//     already configured with, and re-hashed otherwise. bcrypt salts, so hashing the
//     same password twice yields different strings — and this function used to always
//     re-hash, on the reasoning that the churn was one harmless line per re-run
//     because the two hashes verify the same plaintext.
//
//     🔴 THAT REASONING WAS CORRECT UNTIL THE BROKER STARTED ADOPTING ITS CONFIG. The
//     module now stamps a checksum of the rendered ConfigMap onto the pod template
//     (podTemplate.configChecksumAnnotation) so that a config change actually reaches
//     the running server instead of being refused by a reload nats-server does not
//     support. One churned line is no longer inert: it rolls the broker. An idempotent
//     re-run would cost a full restart — MQTT devices dropped, ingest down — for a
//     credential that did not change. Measured on a live cluster: two identical
//     applies in a row, differing only in the salt, produced two different checksums.
//
//     The old objection to reading the hash back was that it gives an ordinary re-run
//     a new way to fail. That is answered by construction rather than argued with: a
//     supplied hash is used ONLY if it verifies against the plaintext being reused, so
//     a hash that is absent, unparseable, stale or simply wrong falls through to a
//     fresh one. The worst case is exactly the old behaviour, and the invariant the
//     mint path exists to hold — that the hash shipped to the broker verifies the
//     plaintext shipped to the services — is checked here rather than assumed.
//
// It FAILS CLOSED on either input being absent or unusable rather than falling back
// to a mint, because a fallback would be the exact rotation this exists to prevent.
//
// sysPassword is the one input treated differently, and deliberately: an instance
// deployed before the system-account login existed carries none, so an absent one is
// MINTED rather than refused. That is not the rotation the rule above guards
// against — there is no running credential to rotate, and the same apply writes the
// matching hash into the broker config, so the two halves are still minted together.
// A PRESENT one is reused, so an ordinary re-run of an instance that already has the
// tap does not rotate it.
// DeployedHashes carries the bcrypt hashes the RUNNING broker is configured with,
// so a re-run can keep them instead of minting salt-different ones. Both fields are
// best-effort: an empty or wrong value costs a re-hash, never a failure.
type DeployedHashes struct {
	Service  string
	Sys      string
	Identity string
	// Logins are the hashes of the per-principal logins, keyed by USERNAME (dc-<principal>-g<n>).
	Logins map[string]string
}

// reuseOrRehash returns the FIRST of candidates that is a bcrypt hash of plaintext, and a
// fresh hash when none is. Callers pass the hashes they would rather keep in order of
// preference (the running broker's before a recorded one); an empty candidate is skipped.
//
// 🔑 THE VERIFY IS THE WHOLE SAFETY ARGUMENT, not a sanity check. It is what lets the
// caller hand over a value scraped out of a live cluster without that scrape becoming
// a way to break an instance: a hash that does not verify is indistinguishable, here,
// from one that was never supplied, and both take the mint path. So the function can
// only ever ship a hash that provably matches the plaintext going to the services.
func reuseOrRehash(plaintext string, candidates ...string) (string, error) {
	for _, existing := range candidates {
		if existing != "" && bcrypt.CompareHashAndPassword([]byte(existing), []byte(plaintext)) == nil {
			return existing, nil
		}
	}
	h, err := bcrypt.GenerateFromPassword([]byte(plaintext), servicePasswordBcryptCost)
	if err != nil {
		return "", err
	}
	return string(h), nil
}

func CredentialsFromDeployed(issuerSeed, servicePassword, sysPassword string, deployed DeployedHashes) (Credentials, error) {
	if issuerSeed == "" {
		return Credentials{}, fmt.Errorf("the running instance carries no callout issuer seed")
	}
	if servicePassword == "" {
		return Credentials{}, fmt.Errorf("the running instance carries no service password")
	}
	creds, err := credentialsFromDeployed(issuerSeed, sysPassword, deployed)
	if err != nil {
		return Credentials{}, err
	}
	hash, err := reuseOrRehash(servicePassword, deployed.Service)
	if err != nil {
		return Credentials{}, fmt.Errorf("hashing the running instance's service password: %w", err)
	}
	creds.ServicePassword, creds.ServicePasswordBcrypt = servicePassword, hash
	return creds, nil
}

// CredentialsFromDeployedWithoutSharedLogin is CredentialsFromDeployed for an instance whose broker
// has no shared login: a fresh install, which never had one, or an instance an upgrade has retired it
// from. The result has no ServicePassword and no ServicePasswordBcrypt, and a broker rendered from it
// has no ServiceUser.
//
// 🔴 IT IS A SEPARATE FUNCTION, NOT A RELAXED CHECK. CredentialsFromDeployed refuses an empty
// service password because an instance that is still running on the shared login and loses it is
// locked out; a caller that wants no shared login says so by calling this one, and so owns having
// established that every service has a login of its own (dcctl's brokerCredentialsFromRunning does).
func CredentialsFromDeployedWithoutSharedLogin(issuerSeed, sysPassword string, deployed DeployedHashes) (Credentials, error) {
	return credentialsFromDeployed(issuerSeed, sysPassword, deployed)
}

// credentialsFromDeployed is the part of the rebuild that does not involve the shared login.
func credentialsFromDeployed(issuerSeed, sysPassword string, deployed DeployedHashes) (Credentials, error) {
	if issuerSeed == "" {
		return Credentials{}, fmt.Errorf("the running instance carries no callout issuer seed")
	}
	akp, err := nkeys.FromSeed([]byte(issuerSeed))
	if err != nil {
		return Credentials{}, fmt.Errorf("loading the running instance's issuer seed: %w", err)
	}
	pub, err := akp.PublicKey()
	if err != nil {
		return Credentials{}, fmt.Errorf("deriving the issuer public key from the running instance's seed: %w", err)
	}
	sysPw, sysHash := sysPassword, ""
	if sysPw == "" {
		sysPw, sysHash, err = generateSysPassword()
		if err != nil {
			return Credentials{}, err
		}
	} else {
		sysHash, err = reuseOrRehash(sysPw, deployed.Sys)
		if err != nil {
			return Credentials{}, fmt.Errorf("hashing the running instance's system-account password: %w", err)
		}
	}
	return Credentials{
		IssuerPublic:      pub,
		IssuerSeed:        issuerSeed,
		SysPassword:       sysPw,
		SysPasswordBcrypt: sysHash,
	}, nil
}

// MqttDeliverySubject is the internal JetStream delivery subject the NATS MQTT
// gateway subscribes a device to for QoS-1+ message delivery. A device's user
// permission allow-list must include it or QoS-1 SUBSCRIBE (e.g. command
// delivery) fails with a permission violation. The `<nuid>` suffixes are
// per-session and unguessable, and the gateway blocks devices from subscribing to
// `$MQTT.*` topics directly (mqttSubPrefix filter) — and device JWTs are pinned
// to the MQTT connection type (see SignDeviceUserJWT) so the credential can't open
// a raw NATS connection to abuse this subject — so granting it does not widen
// cross-tenant exposure.
const MqttDeliverySubject = "$MQTT.sub.>"

// DevicePermissions returns the pub/sub subject allow-list for one device bound to
// tenant within instanceId.
//
// The grant is PER-DEVICE, not per-tenant. It previously allowed pub and sub across
// the whole `{instanceId}.{tenant}.>` tree, which had two consequences that were
// enforced by convention rather than by the broker:
//
//   - every device received every command issued to every device in its tenant, and
//     isolation rested on each device choosing to filter on the envelope's
//     deviceToken. A device that did not filter, or a compromised one, read them all.
//   - a device could publish anywhere under the tenant tree, including onto topics
//     the platform gives meaning to.
//
// Both are now closed at the authorization layer, which is the only place they can
// be closed against a device that misbehaves on purpose:
//
//   - SUB is the device's OWN command subject, plus the MQTT delivery subject.
//   - PUB is the device's own events topic and its own command-responses subject.
//
// 🔴 THE RESPONSE GRANT USED TO BE TENANT-WIDE, AND THAT WAS THE HOLE. Downlink was
// confined to the device while uplink was not, so any authenticated device could
// publish a response naming any command token in its tenant — and the response carried
// no identity, so command-delivery stamped whatever it was handed. Batch command tokens
// are enumerable, which made a whole fleet write markable as complete with no device
// acting. Both directions are device-scoped now, and the symmetry is the fix: the token
// in the subject is spliced HERE, into the signed grant, so the broker rejects a publish
// to anyone else's subject before our code sees the message.
//
// The instance-id prefix still closes the cross-instance hole on a shared broker
// (ADR-048): two instances' devices never share a subject tree even for
// identically-named tenants.
// It returns an error rather than a permission set when the device token is not
// token-grammar-safe. The token is spliced into three subjects, so one carrying
// "." / "*" / ">" would mint live wildcards INSIDE a device's own JWT — e.g. a token
// of `x.*` yields SUB "…device-commands.x.*". The DB grammar guard (ADR-042) should
// make that unreachable, but the tenant in this same flow gets a local check for
// exactly this reason rather than resting on a distant invariant, and the signed
// grant is the higher-blast-radius splice of the two.
func DevicePermissions(instanceId, tenant, deviceToken string, opts ...GrantOption) (jwt.Permissions, error) {
	var g grantOptions
	for _, o := range opts {
		o(&g)
	}
	if err := core.ValidateToken(deviceToken); err != nil {
		return jwt.Permissions{}, fmt.Errorf("refusing to build a grant for an invalid device token: %w", err)
	}
	// Built from the shared declaration, not a literal: the gateway subscribes to
	// the matching wildcard, so a shape written twice could let the grant and the
	// subscription drift apart — which is exactly how internal subjects ended up
	// inside the ingest subscription. See messaging.DeviceEventsWildcard.
	events := messaging.DeviceEventsSubject(instanceId, tenant, deviceToken)
	responses := messaging.DeviceScopedSubject(instanceId, tenant, messaging.SubjectCommandResponses, deviceToken)
	commands := messaging.DeviceScopedSubject(instanceId, tenant, messaging.SubjectDeviceCommands, deviceToken)

	// The reserved configuration/update channels: the device reports on its own subject
	// and reads desired state from its own, and from nothing else.
	reports := messaging.DeviceScopedSubject(instanceId, tenant, messaging.SubjectDeviceReports, deviceToken)
	desired := messaging.DeviceScopedSubject(instanceId, tenant, messaging.SubjectDeviceDesired, deviceToken)

	// 🔑 THE GATEWAY NAMESPACE, GRANTED TO EVERY DEVICE AND CONFINED TO ITS OWN TOKEN. A device
	// that fronts other devices publishes for each of them under
	// "{i}.{t}.gateways.{this device}.devices.*.{leaf}" and hears the platform on its own
	// "…notices" and each child's "…commands"/"…desired". The wildcard stands in only for the
	// CHILD token, never for the gateway token, so the grant is constant-size however many
	// children a gateway has and a device can never publish into another gateway's namespace
	// (the broker refuses it). WHO may be spoken for is not decided here at all: it is the
	// child's gateway_id, checked by the resolver, so assigning the first child needs no
	// reconnect, and a device that is nobody's gateway holds a grant that authorizes nothing.
	// The downlink and response/report leaves are granted from v1 although only events are
	// captured today, so routing them later changes no grant.
	var p jwt.Permissions
	p.Pub.Allow.Add(events, responses, reports,
		messaging.GatewayLeafWildcard(instanceId, tenant, deviceToken, messaging.SegmentEvents),
		messaging.GatewayLeafWildcard(instanceId, tenant, deviceToken, messaging.SegmentResponses),
		messaging.GatewayLeafWildcard(instanceId, tenant, deviceToken, messaging.SegmentReports))
	// After a hardware replacement, the eSIM report subject of THIS session's unit (WithReplacement).
	if g.replacementID != 0 {
		p.Pub.Allow.Add(messaging.DeviceScopedSubject(instanceId, tenant, messaging.SubjectDeviceReports,
			messaging.DeviceReportSegment(deviceToken, g.replacementID)))
	}
	// 🔴 THE RAW-PAYLOAD SUBJECT IS GRANTED ONLY ON THE OPERATOR'S OPT-IN, and only the device's OWN:
	// the token is spliced here, into the signed grant, so a device can never publish a payload to
	// be decoded as another device. Off, the grant is byte-for-byte the one every earlier build minted.
	if g.deviceUplink {
		p.Pub.Allow.Add(messaging.DeviceUplinkSubject(instanceId, tenant, deviceToken))
	}
	p.Sub.Allow.Add(commands, desired, MqttDeliverySubject,
		messaging.GatewayLeafWildcard(instanceId, tenant, deviceToken, messaging.SegmentCommands),
		messaging.GatewayLeafWildcard(instanceId, tenant, deviceToken, messaging.SegmentUnusedCommands),
		messaging.GatewayLeafWildcard(instanceId, tenant, deviceToken, messaging.SegmentDesired),
		messaging.GatewayNoticesSubject(instanceId, tenant, deviceToken),
		messaging.GatewayAcceptsSubject(instanceId, tenant, deviceToken))
	return p, nil
}

// GrantOption varies the grant DevicePermissions mints. The zero set is the grant every earlier
// build minted, so a caller that passes none is unchanged.
type GrantOption func(*grantOptions)

type grantOptions struct {
	deviceUplink      bool
	replacementID     uint
	x509Credential    uint
	tenantIncarnation time.Time
}

// X509CredentialTag identifies the database generation that authorized a broker session.
func X509CredentialTag(id uint) string { return fmt.Sprintf("dc-x509-credential-%d", id) }

// WithX509Credential labels a grant for credential-scoped retirement.
func WithX509Credential(id uint) GrantOption { return func(g *grantOptions) { g.x509Credential = id } }

// WithReplacement permits eSIM reports for this session's physical unit.
// The suffix is one literal in the existing device-reports wildcard. A tilde
// cannot occur in a device token, so no ordinary grant can name this subject.
func WithReplacement(id uint) GrantOption { return func(g *grantOptions) { g.replacementID = id } }

// WithDeviceUplink adds the device's own raw-payload subject
// ("{instance}.{tenant}.devices.{device}.uplink") to what it may publish. The operator's opt-in
// (infrastructure.nats.mqttDeviceUplinks); see messaging.DeviceUplinkSubject.
func WithDeviceUplink(on bool) GrantOption { return func(g *grantOptions) { g.deviceUplink = on } }

// SignDeviceUserJWT builds and signs the user JWT the callout returns for an
// authenticated device. subject MUST be the server-supplied user nkey from the
// authorization request (req.UserNkey); the JWT places the user in AppAccount
// (via aud) with instance-and-tenant-scoped permissions (ADR-048), signed by the
// issuer account seed.
func SignDeviceUserJWT(issuerSeed, userNkey, instanceId, tenant, deviceToken string, now time.Time, ttl time.Duration, opts ...GrantOption) (string, error) {
	akp, err := nkeys.FromSeed([]byte(issuerSeed))
	if err != nil {
		return "", fmt.Errorf("loading issuer seed: %w", err)
	}
	uc := jwt.NewUserClaims(userNkey)
	uc.Name = tenant
	uc.Audience = AppAccount
	var grant grantOptions
	for _, option := range opts {
		option(&grant)
	}
	if grant.x509Credential != 0 {
		uc.Tags.Add(X509CredentialTag(grant.x509Credential))
	}
	if !grant.tenantIncarnation.IsZero() {
		uc.Tags.Add(fmt.Sprintf("%s%d", tenantIncarnationTag, grant.tenantIncarnation.UnixNano()))
	}
	perms, err := DevicePermissions(instanceId, tenant, deviceToken, opts...)
	if err != nil {
		return "", err
	}
	uc.Permissions = perms
	// Pin the credential to the MQTT connection type: the device plane is MQTT, so
	// a device credential must not be usable to open a raw NATS connection (which
	// would let it subscribe to the shared MqttDeliverySubject and read other
	// tenants' QoS-1 deliveries). The MQTT gateway path is unaffected.
	uc.AllowedConnectionTypes.Add(jwt.ConnectionTypeMqtt)
	// Only Expires honors the injected clock; jwt.Encode stamps IssuedAt itself.
	uc.Expires = now.Add(ttl).Unix()
	return uc.Encode(akp)
}

// EncodeAuthResponse builds and signs the AuthorizationResponseClaims the callout
// publishes back to the server. userNkey MUST be the request's user nkey (the
// server rejects a response whose Subject is not the expected user), and
// serverID MUST be the requesting server's id from req.Server.ID (the server
// checks the response Audience equals its own id). Exactly one of userJWT /
// errMsg is set: userJWT authorizes the connection, errMsg denies it (and is
// logged by the server). Signed by the issuer account seed.
func EncodeAuthResponse(issuerSeed, serverID, userNkey, userJWT, errMsg string) (string, error) {
	akp, err := nkeys.FromSeed([]byte(issuerSeed))
	if err != nil {
		return "", fmt.Errorf("loading issuer seed: %w", err)
	}
	rc := jwt.NewAuthorizationResponseClaims(userNkey)
	rc.Audience = serverID
	if errMsg != "" {
		rc.Error = errMsg
	} else {
		rc.Jwt = userJWT
	}
	return rc.Encode(akp)
}

// randomHex returns a hex-encoded random string of nbytes of entropy. Hex keeps
// the value free of any character that could need escaping in the NATS config or
// the instance-config JSON it travels through.
func randomHex(nbytes int) (string, error) {
	b := make([]byte, nbytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
