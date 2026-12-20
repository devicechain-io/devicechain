// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/base32"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	cred "github.com/devicechain-io/dc-microservice/credential"
	"github.com/devicechain-io/dc-microservice/credential/credentialtest"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-microservice/secrets"
	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/devicechain-io/dc-user-management/identity"
	"github.com/devicechain-io/dc-user-management/providerdb"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Use a real dedicated manager, signing key, enrollment rows and sealed
// factors. Only the attempt store and the port-forward endpoint are local.
func enrollmentHandler(t *testing.T) (identity.ProviderOperator, http.Handler, string) {
	t.Helper()
	ctx := t.Context()
	db := sqlitetest.OpenMemory(t, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	sys := db.WithContext(core.WithSystemContext(ctx))
	require.NoError(t, sys.AutoMigrate(&rdb.AuditEvent{}, &rdb.PurgedTenant{}))
	for _, m := range providerdb.Migrations {
		require.NoError(t, m.Migrate(sys))
	}
	key := make([]byte, 32)
	_, err := rand.Read(key)
	require.NoError(t, err)
	store, err := secrets.NewFromConfig(ctx, config.SecretsConfiguration{RootKey: base64.StdEncoding.EncodeToString(key)}, db)
	require.NoError(t, err)
	p := validProviderPlan()
	op := identity.ProviderOperator{DB: sys, Store: store, Issuer: p.Issuer, Client: p.Client, Callback: p.Callback,
		First: p.First, Binding: p.binding(), Cluster: p.ClusterUID, Fingerprint: "fp", Operator: "operator"}
	temporary := rand.Text()
	require.NoError(t, op.Seed(ctx, "seed", temporary, false))

	srv, err := natsserver.NewServer(&natsserver.Options{Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: dctest.JetStreamStoreDir(t)})
	require.NoError(t, err)
	go srv.Start()
	t.Cleanup(srv.Shutdown)
	require.True(t, srv.ReadyForConnections(5*time.Second))
	ms := &core.Microservice{InstanceId: "enroll", FunctionalArea: providerdb.Area, Readiness: core.NewReadinessGate()}
	ms.Readiness.MarkReadyWithoutAuthSurface()
	ms.InstanceConfiguration.Infrastructure.Nats.Hostname = "127.0.0.1"
	ms.InstanceConfiguration.Infrastructure.Nats.Port = uint32(srv.Addr().(*net.TCPAddr).Port)
	broker := &messaging.NatsManager{Microservice: ms}
	require.NoError(t, broker.ExecuteInitialize(ctx))
	t.Cleanup(broker.Conn().Close)
	lock, err := broker.NewDistributedLock(5 * time.Second)
	require.NoError(t, err)
	sessions, err := broker.KeyValueStore(identity.RefreshBucket, identity.RefreshBucket, auth.DefaultRefreshTTL)
	require.NoError(t, err)
	fresh, err := broker.KeyValueLeaderReads(identity.RefreshBucket, sessions)
	require.NoError(t, err)
	checker, err := cred.NewChecker(credentialtest.NewStore(), map[cred.Kind]cred.Policy{
		cred.KindIdentity: identity.CredentialPolicies[cred.KindIdentity],
		cred.KindTotp:     identity.CredentialPolicies[cred.KindTotp],
	})
	require.NoError(t, err)
	m := identity.NewProviderManager(ms, &rdb.RdbManager{Database: db}, lock, store, 0, 0, p.Issuer, checker)
	require.NoError(t, m.Initialize(ctx, fresh, nil))
	mux := http.NewServeMux()
	require.NoError(t, m.RegisterProviderEnrollment(mux))
	return op, mux, temporary
}

func testEnrollmentClient(t *testing.T, handler http.Handler) enrollmentClient {
	t.Helper()
	s := httptest.NewTLSServer(handler)
	t.Cleanup(s.Close)
	roots := x509.NewCertPool()
	roots.AddCert(s.Certificate())
	return newEnrollmentClient(&url.URL{Host: "example.com"}, roots, s.Listener.Addr().(*net.TCPAddr).Port)
}

func TestEnrollmentTLS(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("NO_PROXY", "")
	var calls atomic.Int32
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Host != "example.com" || r.TLS.ServerName != "example.com" {
			t.Error("issuer lost in port-forward")
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer s.Close()
	roots := x509.NewCertPool()
	roots.AddCert(s.Certificate())
	post := func(host string, trust *x509.CertPool) error {
		c := newEnrollmentClient(&url.URL{Host: host}, trust, s.Listener.Addr().(*net.TCPAddr).Port)
		require.Nil(t, c.http.Transport.(*http.Transport).Proxy)
		_, err := c.post(t.Context(), "a", []byte("temporary"), nil, nil)
		return err
	}
	require.ErrorIs(t, post("wrong.invalid", roots), errEnrollConnection)
	require.ErrorIs(t, post("example.com", x509.NewCertPool()), errEnrollConnection)
	require.Zero(t, calls.Load())
	require.ErrorIs(t, post("example.com", roots), errEnrollRefused)
	require.EqualValues(t, 1, calls.Load())
}

func TestEnrollmentRedirect(t *testing.T) {
	var calls atomic.Int32
	c := testEnrollmentClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			http.Redirect(w, r, "/unexpected", http.StatusFound)
		} else {
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	_, err := c.post(t.Context(), "a", []byte("temporary"), nil, nil)
	require.ErrorIs(t, err, errEnrollConnection)
	require.EqualValues(t, 1, calls.Load())
}

func TestEnrollmentKubeRedirect(t *testing.T) {
	var forwarded, redirected atomic.Bool
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/namespaces/kube-system":
			io.WriteString(w, `{"metadata":{"uid":"target"}}`)
		case "/api/v1/namespaces/fleet/pods":
			if r.URL.Query().Get("labelSelector") != "app.kubernetes.io/name=devicechain-fleet-identity" {
				t.Error("wrong pod selector")
			}
			io.WriteString(w, `{"items":[{"metadata":{"name":"um"},"status":{"phase":"Running",
				"conditions":[{"type":"Ready","status":"True"}],
				"containerStatuses":[{"name":"user-management","state":{"running":{}}}]}}]}`)
		case "/api/v1/namespaces/fleet/pods/um/portforward":
			forwarded.Store(true)
			http.Redirect(w, r, "/unexpected", http.StatusFound)
		default:
			redirected.Store(true)
			http.NotFound(w, r)
		}
	}))
	defer s.Close()
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})
	cfg := validKubeconfig("    certificate-authority-data: "+base64.StdEncoding.EncodeToString(ca)+"\n", "    token: fixture\n")
	writeKubeconfig(t, strings.Replace(cfg, "https://127.0.0.1:1", s.URL, 1))
	o := ProviderEnrollment{Context: "prod", Namespace: "fleet"}
	_, _, err := o.forward(t.Context(), "other")
	require.Error(t, err)
	require.False(t, forwarded.Load())
	_, _, err = o.forward(t.Context(), "target")
	require.Error(t, err)
	require.True(t, forwarded.Load())
	require.False(t, redirected.Load())
}

func TestEnrollmentRedaction(t *testing.T) {
	const secret = "never-echo-this-value-12345678"
	for _, status := range []int{200, 403, 500} {
		c := testEnrollmentClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			fmt.Fprintf(w, `{"seed":%q}`, secret)
		}))
		var terminal bytes.Buffer
		err := (ProviderEnrollment{}).enroll(t.Context(), c, enrollmentUI{terminal: &terminal, read: func() ([]byte, error) {
			return []byte(secret), nil
		}})
		require.Error(t, err)
		require.NotContains(t, err.Error()+terminal.String(), secret)
	}
}

func TestEnrollmentRestartAndLostConfirm(t *testing.T) {
	op, handler, temp := enrollmentHandler(t)
	ctx := t.Context()
	var loseReply atomic.Bool
	c := testEnrollmentClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if loseReply.Load() {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, r)
			if rec.Code != http.StatusOK {
				t.Error("confirmation did not commit")
			}
			panic(http.ErrAbortHandler)
		}
		handler.ServeHTTP(w, r)
	}))
	first, err := c.post(ctx, op.First, []byte(temp), nil, nil)
	require.NoError(t, err)
	// A local interruption after begin leaves the temporary valid.
	o := ProviderEnrollment{Subject: op.First}
	var terminal bytes.Buffer
	step := 0
	ui := enrollmentUI{terminal: &terminal, read: func() ([]byte, error) {
		step++
		if step == 1 {
			return []byte(temp), nil
		}
		return nil, errors.New("interrupted")
	}}
	require.ErrorIs(t, o.enroll(ctx, c, ui), errEnrollInterrupted)
	require.NotContains(t, terminal.String(), string(first))
	require.NotContains(t, terminal.String(), temp)
	password := rand.Text()
	step = 0
	terminal.Reset()
	ui.read = func() ([]byte, error) {
		step++
		switch step {
		case 1:
			return []byte(temp), nil
		case 2, 3:
			return []byte(password), nil
		}
		key := strings.Split(terminal.String(), "\n")[2]
		seed, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(key)
		require.NoError(t, err)
		loseReply.Store(true)
		return []byte(cred.GenerateTOTP(seed, time.Now())), nil
	}
	err = o.enroll(ctx, c, ui)
	require.ErrorIs(t, err, errEnrollUnknown)
	require.ErrorContains(t, err, "signing in")
	require.ErrorContains(t, err, "recovery codes are lost")
	require.NotContains(t, terminal.String()+err.Error(), password)
	loseReply.Store(false)
	require.NoError(t, op.Resolve(ctx, op.First, true, true, func(string) error { return nil }))
	for _, email := range []string{op.First, "unknown@example.org"} {
		_, err := c.post(ctx, email, []byte(temp), nil, nil)
		require.ErrorIs(t, err, errEnrollRefused)
	}
}

func TestEnrollmentExpiry(t *testing.T) {
	op, handler, temp := enrollmentHandler(t)
	c := testEnrollmentClient(t, handler)
	seed, err := c.post(t.Context(), op.First, []byte(temp), nil, nil)
	require.NoError(t, err)
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.TrimSpace(string(seed)))
	require.NoError(t, err)
	require.NoError(t, op.DB.Exec("UPDATE provider_enrollments SET expires_at = ?", time.Now().Add(-time.Hour)).Error)
	_, err = c.post(t.Context(), op.First, []byte(temp), []byte(rand.Text()), []byte(cred.GenerateTOTP(key, time.Now())))
	require.ErrorIs(t, err, errEnrollRefused)
	_, err = c.post(t.Context(), op.First, []byte(temp), nil, nil)
	require.ErrorIs(t, err, errEnrollRefused)
	require.Error(t, op.Resolve(t.Context(), op.First, true, true, func(string) error { return nil }))
}

func TestEnrollmentInputFailure(t *testing.T) {
	v := []byte(rand.Text())
	ui := enrollmentUI{terminal: io.Discard, read: func() ([]byte, error) { return v, errors.New("secret") }}
	require.ErrorIs(t, (ProviderEnrollment{}).enroll(t.Context(), enrollmentClient{}, ui), errEnrollInterrupted)
	require.Equal(t, make([]byte, len(v)), v)
}

// The read ends only at Enter. An interrupt must end the prompt at once and turn the echo back
// on, and what is typed afterwards must not stay in memory.
func TestEnrollmentInterruptAtPrompt(t *testing.T) {
	ctx, interrupt := context.WithCancel(t.Context())
	typed, enter, restored := []byte(rand.Text()), make(chan struct{}), 0
	ui := enrollmentUI{
		terminal: io.Discard,
		read: func() ([]byte, error) {
			interrupt()
			<-enter
			return typed, nil
		},
		restore: func() { restored++ },
	}
	done := make(chan error, 1)
	go func() {
		_, err := ui.prompt(ctx, "New password")
		done <- err
	}()
	select {
	case err := <-done:
		require.ErrorIs(t, err, errEnrollInterrupted)
	case <-time.After(10 * time.Second):
		close(enter)
		t.Fatal("the prompt ignored the interrupt")
	}
	require.Equal(t, 1, restored)
	close(enter)
}
