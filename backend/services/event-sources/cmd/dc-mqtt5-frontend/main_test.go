// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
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
	if s.listen != "127.0.0.1:1884" || s.opsListen != "127.0.0.1:8083" || s.natsURL != "nats://dc-nats:4222" {
		t.Fatalf("defaults: %+v", s)
	}
	env["DC_MQTT5_TLS_CERT_FILE"], env["DC_MQTT5_TLS_KEY_FILE"] = "c", "k"
	if s, err = readSettings(func(k string) string { return env[k] }); err != nil || s.listen != "127.0.0.1:8884" {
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

func TestSettingsRequireLoopbackAndDedicatedLogin(t *testing.T) {
	for key, invalid := range map[string]string{
		"DC_MQTT5_LISTEN":     ":1884",
		"DC_MQTT5_OPS_LISTEN": "0.0.0.0:8083",
		"DC_NATS_USER":        natsauth.ServiceUser,
	} {
		env := validEnv(t)
		env[key] = invalid
		_, err := readSettings(func(k string) string { return env[k] })
		require.ErrorContains(t, err, key)
	}
}

func TestQoS1SettingsRequireThePreviewLoginAndGenerationTogether(t *testing.T) {
	env := validEnv(t)
	read := func() (settings, error) {
		return readSettings(func(k string) string { return env[k] })
	}
	s, err := read()
	require.NoError(t, err)
	require.Empty(t, s.generation)
	env["DC_MQTT5_PREVIEW_GENERATION"] = "7"
	_, err = read()
	require.ErrorContains(t, err, "DC_MQTT5_LISTENER_PASSWORD")
	env["DC_MQTT5_LISTENER_PASSWORD"] = "queue-only"
	s, err = read()
	require.NoError(t, err)
	require.Equal(t, "7", s.generation)
}

type recordedEnabler struct{ generations []string }

func (r *recordedEnabler) EnableQoS1(_ *nats.Conn, generation string) error {
	r.generations = append(r.generations, generation)
	return nil
}

func TestQoS1IsEnabledOnlyWhenTheSettingsOptIn(t *testing.T) {
	connects := 0
	connect := func() (*nats.Conn, error) {
		connects++
		return &nats.Conn{}, nil
	}
	off := &recordedEnabler{}
	closeOff, err := enableQoS1(off, settings{}, connect)
	require.NoError(t, err)
	closeOff()
	require.Empty(t, off.generations)
	require.Zero(t, connects, "no opt-in, no Preview connection")

	on := &recordedEnabler{}
	_, err = enableQoS1(on, settings{generation: "7", previewPassword: "queue-only"}, connect)
	require.NoError(t, err)
	require.Equal(t, []string{"7"}, on.generations, "the opt-in binds the listener to its queue")
	require.Equal(t, 1, connects)

	_, err = enableQoS1(&recordedEnabler{}, settings{generation: "7"}, func() (*nats.Conn, error) {
		return nil, errors.New("authorization violation")
	})
	require.ErrorContains(t, err, "MQTT 5 Preview account")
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
