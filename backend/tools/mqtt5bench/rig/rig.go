// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package rig assembles the spike's broker side: an embedded nats-server configured the way the
// deployed one is (APP account, auth callout delegating every non-exempt login, the 3.1.1 MQTT
// gateway, JetStream), device-management's REAL callout responder answering both the broker and the
// MQTT 5 front end, and the capture stream the device-events path writes to.
package rig

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-device-management/processor"
	dmtest "github.com/devicechain-io/dc-device-management/test"
	"github.com/devicechain-io/dc-microservice/credential"
	"github.com/devicechain-io/dc-microservice/credential/credentialtest"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/devicechain-io/dc-mqtt5-frontend/frontend"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"golang.org/x/crypto/bcrypt"
)

// Instance is the instance id every subject and client id in the rig carries.
const Instance = "inst-1"

// FrontendUser is the front end's own broker login: callout-exempt like the service login, but
// WITHOUT the service login's publish deny on the device namespace — the front end is what asserts
// device identity now, as the gateway does. The rig configures it with the permission block the
// deployed login carries (natsauth.MQTT5FrontendPermissions), so every test through the rig also
// proves that block is enough.
var FrontendUser = natsauth.MQTT5FrontendUser

// Options shape the broker.
type Options struct {
	Dir        string // JetStream store and config file
	MQTTPort   int    // -1 for any
	ClientPort int    // -1 for any
}

// Broker is the running rig.
type Broker struct {
	Server       *natsserver.Server
	Creds        natsauth.Credentials
	FrontendPass string
	Service      *nats.Conn // the service login (device-management's)
	Responder    *processor.CalloutResponder
	frontendSeal *natsauth.XKeyCodec
	responderKey string
}

// Start runs the broker and the responder over api.
func Start(o Options, api model.DeviceManagementApi) (*Broker, error) {
	creds, err := natsauth.GenerateCredentials()
	if err != nil {
		return nil, err
	}
	frontendSeed, frontendPublic, err := natsauth.GenerateXKey()
	if err != nil {
		return nil, err
	}
	frontendSeal, err := natsauth.NewXKeyCodec(frontendSeed)
	if err != nil {
		return nil, err
	}
	responderSeed, responderPublic, err := natsauth.GenerateXKey()
	if err != nil {
		return nil, err
	}
	frontPass := "front-" + creds.ServicePassword[:16]
	svcHash, err := bcrypt.GenerateFromPassword([]byte(creds.ServicePassword), bcrypt.MinCost)
	if err != nil {
		return nil, err
	}
	frontHash, err := bcrypt.GenerateFromPassword([]byte(frontPass), bcrypt.MinCost)
	if err != nil {
		return nil, err
	}
	deny := `"` + strings.Join(append(natsauth.ServicePublishDeny(), messaging.MQTT5AuthorizeSubject(Instance)), `","`) + `"`
	frontPerms, err := natsauth.MQTT5FrontendPermissions(Instance, false)
	if err != nil {
		return nil, err
	}
	var frontPermsJSON bytes.Buffer
	enc := json.NewEncoder(&frontPermsJSON)
	// The NATS config parser needs literal > wildcards, as in the deployed broker.
	enc.SetEscapeHTML(false)
	if err := enc.Encode(frontPerms); err != nil {
		return nil, err
	}
	conf := filepath.Join(o.Dir, "nats.conf")
	body := fmt.Sprintf(`
		host: "127.0.0.1"
		port: %d
		server_name: "mqtt5-spike"
		max_payload: 1MB
		jetstream { store_dir: %q }
		mqtt { host: "127.0.0.1", port: %d }
		system_account: SYS
		accounts {
		  APP { jetstream: enabled, users: [
		    {user: %q, password: %q, permissions: { publish: { deny: [%s] } }},
		    {user: %q, password: %q, permissions: %s}
		  ] }
		  SYS {}
		}
		authorization {
		  timeout: 5
		  auth_callout { issuer: %q, auth_users: [%q, %q], account: "APP" }
		}
	`, o.ClientPort, filepath.Join(o.Dir, "js"), o.MQTTPort,
		natsauth.ServiceUser, string(svcHash), deny,
		FrontendUser, string(frontHash), strings.TrimSpace(frontPermsJSON.String()),
		creds.IssuerPublic, natsauth.ServiceUser, FrontendUser)
	if err := os.WriteFile(conf, []byte(body), 0o600); err != nil {
		return nil, err
	}
	opts, err := natsserver.ProcessConfigFile(conf)
	if err != nil {
		return nil, err
	}
	opts.NoLog, opts.NoSigs = true, true
	srv, err := natsserver.NewServer(opts)
	if err != nil {
		return nil, err
	}
	go srv.Start()
	if !srv.ReadyForConnections(20 * time.Second) {
		srv.Shutdown()
		return nil, fmt.Errorf("broker not ready")
	}
	b := &Broker{Server: srv, Creds: creds, FrontendPass: frontPass,
		frontendSeal: frontendSeal, responderKey: responderPublic}
	ok := false
	defer func() {
		if !ok {
			b.Close()
		}
	}()
	b.Service, err = nats.Connect(srv.ClientURL(), nats.UserInfo(natsauth.ServiceUser, creds.ServicePassword))
	if err != nil {
		return nil, err
	}
	checker, err := credential.NewChecker(credentialtest.NewStore(), processor.DeviceCredentialPolicies,
		credential.WithDeviceSecretKey(dmtest.DeviceSecretKey()))
	if err != nil {
		return nil, err
	}
	b.Responder, err = processor.NewCalloutResponder(b.Service, api, checker, creds.IssuerSeed, Instance, nil,
		func(context.Context, string) error { return nil })
	if err != nil {
		return nil, err
	}
	if err := b.Responder.Start(); err != nil {
		return nil, err
	}
	js, err := b.Service.JetStream()
	if err != nil {
		return nil, err
	}
	if _, err := js.CreateKeyValue(&nats.KeyValueConfig{Bucket: messaging.LockBucketName(Instance), TTL: 30 * time.Second}); err != nil {
		return nil, err
	}
	if _, err := b.Responder.ServeFrontend(responderSeed, frontendPublic); err != nil {
		return nil, err
	}
	ok = true
	return b, nil
}

// CaptureStream declares the device-events capture stream (file, R1) on the subjects the platform
// declares for it.
func (b *Broker) CaptureStream(maxBytes int64) (string, error) {
	js, err := b.Service.JetStream()
	if err != nil {
		return "", err
	}
	name := Instance + "_device-events-capture"
	_, err = js.AddStream(&nats.StreamConfig{Name: name, Subjects: messaging.DeviceEventsSubjects(Instance),
		Storage: nats.FileStorage, Retention: nats.LimitsPolicy, Discard: nats.DiscardOld, MaxBytes: maxBytes})
	return name, err
}

// FrontendConn opens the front end's broker connection.
func (b *Broker) FrontendConn() (*nats.Conn, error) {
	return nats.Connect(b.Server.ClientURL(), nats.UserInfo(FrontendUser, b.FrontendPass),
		nats.CustomInboxPrefix(messaging.InboxPrefix(messaging.MQTT5FrontendPrincipal)))
}

// Authorizer builds the front-end side of the rig's sealed authorization channel.
func (b *Broker) Authorizer(nc *nats.Conn) *frontend.CalloutAuthorizer {
	return &frontend.CalloutAuthorizer{NC: nc, Instance: Instance, IssuerPublic: b.Creds.IssuerPublic, Account: "APP",
		Seal: b.frontendSeal, ResponderPublic: b.responderKey}
}

// MQTTPort is the 3.1.1 gateway's bound port.
func (b *Broker) MQTTPort() (int, error) {
	vz, err := b.Server.Varz(nil)
	if err != nil {
		return 0, err
	}
	if vz.MQTT.Port <= 0 {
		return 0, fmt.Errorf("no MQTT port bound")
	}
	return vz.MQTT.Port, nil
}

// Close stops everything.
func (b *Broker) Close() {
	if b.Responder != nil {
		_ = b.Responder.Stop()
	}
	if b.Service != nil {
		b.Service.Close()
	}
	b.Server.Shutdown()
}

// ClientID is the client id the platform requires of a device.
func ClientID(tenant, device string) string { return Instance + ":" + tenant + ":" + device }
