// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/nats-io/nkeys"
	"github.com/prometheus/client_golang/prometheus"
)

func validEnv(t *testing.T) map[string]string {
	t.Helper()
	seed, _, err := natsauth.GenerateXKey()
	if err != nil {
		t.Fatal(err)
	}
	_, responder, err := natsauth.GenerateXKey()
	if err != nil {
		t.Fatal(err)
	}
	acct, err := nkeys.CreateAccount()
	if err != nil {
		t.Fatal(err)
	}
	issuer, err := acct.PublicKey()
	if err != nil {
		t.Fatal(err)
	}
	return map[string]string{
		"DC_INSTANCE_ID": "inst-1", "DC_NATS_USER": natsauth.MQTT5FrontendUser, "DC_NATS_PASSWORD": "pw",
		"DC_MQTT5_XKEY_SEED": seed, "DC_MQTT5_RESPONDER_XKEY_PUBLIC": responder, "DC_MQTT5_ISSUER_PUBLIC": issuer,
	}
}

func TestSettingsDefaults(t *testing.T) {
	env := validEnv(t)
	s, err := readSettings(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if s.listen != ":1884" || s.opsListen != ":8083" || s.natsURL != "nats://dc-nats:4222" {
		t.Fatalf("defaults: %+v", s)
	}
	env["DC_MQTT5_TLS_CERT_FILE"], env["DC_MQTT5_TLS_KEY_FILE"] = "c", "k"
	if s, err = readSettings(func(k string) string { return env[k] }); err != nil || s.listen != ":8884" {
		t.Fatalf("TLS default listen: %q, %v", s.listen, err)
	}
}

// 🔴 FAIL CLOSED: every required value, and each half-configured pair, stops the process.
func TestSettingsRefuseWhatIsMissingOrWrong(t *testing.T) {
	for key, bad := range map[string]string{
		"DC_INSTANCE_ID":                 "",
		"DC_NATS_USER":                   "",
		"DC_NATS_PASSWORD":               "",
		"DC_MQTT5_XKEY_SEED":             "SUAnotacurveseed",
		"DC_MQTT5_RESPONDER_XKEY_PUBLIC": "ABADKEY",
		"DC_MQTT5_ISSUER_PUBLIC":         "XNOTANACCOUNT",
		"DC_MQTT5_TLS_CERT_FILE":         "cert-without-key",
	} {
		env := validEnv(t)
		env[key] = bad
		_, err := readSettings(func(k string) string { return env[k] })
		if err == nil {
			t.Errorf("%s=%q was accepted", key, bad)
			continue
		}
		if !strings.Contains(err.Error(), strings.TrimSuffix(key, "_FILE")) && key != "DC_NATS_PASSWORD" {
			t.Errorf("%s: the refusal does not name it: %v", key, err)
		}
	}
}

func TestPublicPreviewRequiresBothTLSConnections(t *testing.T) {
	env := validEnv(t)
	env["DC_MQTT5_PUBLIC"] = "true"
	env["DC_NATS_CA_FILE"] = "/broker/ca.crt"
	read := func() error {
		_, err := readSettings(func(k string) string { return env[k] })
		return err
	}
	if err := read(); err == nil {
		t.Fatal("public configuration accepted a plaintext device listener")
	}
	env["DC_MQTT5_TLS_CERT_FILE"], env["DC_MQTT5_TLS_KEY_FILE"] = "c", "k"
	delete(env, "DC_NATS_CA_FILE")
	if err := read(); err == nil {
		t.Fatal("public configuration accepted a plaintext broker connection")
	}
	env["DC_NATS_CA_FILE"] = "/broker/ca.crt"
	if err := read(); err != nil {
		t.Fatal(err)
	}
}

func TestReadinessFollowsVerifiedDependencies(t *testing.T) {
	ready := false
	mux := opsMux(prometheus.NewRegistry(), func() bool { return ready })
	for _, want := range []int{http.StatusServiceUnavailable, http.StatusOK, http.StatusServiceUnavailable} {
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if rr.Code != want {
			t.Fatalf("ready=%v returned %d, want %d", ready, rr.Code, want)
		}
		ready = !ready
	}
}
