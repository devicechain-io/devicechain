// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/egress"
	"github.com/devicechain-io/dc-microservice/httpsink"
	"github.com/devicechain-io/dc-notification-management/model"
	"github.com/stretchr/testify/require"
)

const (
	smsTo    = "+15550100123"
	smsFrom  = "+15550100456"
	smsToken = "not-a-real-token"
)

// smsProvider is a local TLS server standing in for the provider. No test contacts a real one.
type smsProvider struct {
	*httptest.Server
	mu     sync.Mutex
	paths  []string
	forms  []url.Values
	auth   []string
	answer func(w http.ResponseWriter, call int)
}

func newSMSProvider(t *testing.T, answer func(w http.ResponseWriter, call int)) *smsProvider {
	t.Helper()
	p := &smsProvider{answer: answer}
	p.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		user, password, _ := r.BasicAuth()
		p.mu.Lock()
		p.paths = append(p.paths, r.Method+" "+r.URL.RequestURI()+" "+r.Header.Get("Content-Type"))
		p.forms = append(p.forms, r.PostForm)
		p.auth = append(p.auth, user+"|"+password)
		call := len(p.forms)
		p.mu.Unlock()
		if p.answer == nil {
			w.WriteHeader(http.StatusCreated)
			return
		}
		p.answer(w, call)
	}))
	t.Cleanup(p.Close)
	return p
}

func (p *smsProvider) posts() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.forms)
}

// adapter dials p through the real egress guard, with the test server's address allowed.
func (p *smsProvider) adapter() *smsAdapter {
	transport := egress.NewGuard([]netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}).Transport()
	roots := x509.NewCertPool()
	roots.AddCert(p.Certificate())
	transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	return &smsAdapter{client: &http.Client{Transport: transport}}
}

func smsSecret(t *testing.T, origin string) string {
	t.Helper()
	c, err := model.NewSMSCredential(`{"accountId":"AC1","authToken":"`+smsToken+`","from":"`+smsFrom+`","to":"`+smsTo+
		`","consent":true}`, origin, "ana@example.com", time.Now())
	require.NoError(t, err)
	sealed, err := c.Seal()
	require.NoError(t, err)
	return sealed
}

func requireNoSMSSecret(t *testing.T, text string) {
	t.Helper()
	for _, secret := range []string{"5550100", smsToken, "AC1", "Basic"} {
		require.NotContains(t, text, secret)
	}
}

func TestSMSAdapterPostsOneForm(t *testing.T) {
	p := newSMSProvider(t, nil)
	require.NoError(t, p.adapter().Deliver(context.Background(), enabledChannel("phone", "sms"), smsSecret(t, p.URL), nil,
		renderNotification(raisedEvent("CRITICAL"))))
	require.Equal(t, []string{"POST /2010-04-01/Accounts/AC1/Messages.json application/x-www-form-urlencoded"}, p.paths)
	require.Equal(t, []string{"AC1|" + smsToken}, p.auth)
	require.Equal(t, []url.Values{{"From": {smsFrom}, "To": {smsTo}, "Body": {"Critical: alarm raised, k"}}}, p.forms)
}

// What the provider answers decides whether the message may have gone, and nothing it says back
// reaches the error.
func TestSMSAdapterReadsTheAnswer(t *testing.T) {
	status := func(code int) func(http.ResponseWriter, int) {
		return func(w http.ResponseWriter, _ int) {
			w.WriteHeader(code)
			_, _ = w.Write([]byte("cannot text " + smsTo + " for AC1 with Basic " + smsToken))
		}
	}
	hangUp := func(w http.ResponseWriter, _ int) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
	}
	for name, tc := range map[string]struct {
		answer func(http.ResponseWriter, int)
		want   error
	}{
		"bad request":     {status(400), errSMSRejected},
		"bad credentials": {status(401), errSMSRejected},
		"too many":        {status(429), errSMSRejected},
		"timeout answer":  {status(408), errSMSUnconfirmed},
		"server error":    {status(500), errSMSUnconfirmed},
		"bad gateway":     {status(502), errSMSUnconfirmed},
		"no answer":       {hangUp, errSMSUnconfirmed},
	} {
		t.Run(name, func(t *testing.T) {
			p := newSMSProvider(t, tc.answer)
			err := p.adapter().Deliver(context.Background(), enabledChannel("phone", "sms"), smsSecret(t, p.URL), nil,
				renderNotification(raisedEvent("CRITICAL")))
			require.ErrorIs(t, err, tc.want)
			requireNoSMSSecret(t, err.Error())
			require.Equal(t, 1, p.posts())
		})
	}
}

func TestSMSAdapterTimeoutIsUnconfirmed(t *testing.T) {
	release := make(chan struct{})
	p := newSMSProvider(t, func(http.ResponseWriter, int) { <-release })
	defer close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	err := p.adapter().Deliver(ctx, enabledChannel("phone", "sms"), smsSecret(t, p.URL), nil, renderNotification(raisedEvent("CRITICAL")))
	require.ErrorIs(t, err, errSMSUnconfirmed)
	requireNoSMSSecret(t, err.Error())
}

// A redirect is an answer, not a second address for the number and the credentials.
func TestSMSAdapterDoesNotFollowARedirect(t *testing.T) {
	for _, code := range []int{302, 307, 308} {
		var target string
		p := newSMSProvider(t, func(w http.ResponseWriter, call int) {
			if call == 1 {
				w.Header().Set("Location", target)
				w.WriteHeader(code)
			}
		})
		target = p.URL + "/elsewhere"
		err := p.adapter().Deliver(context.Background(), enabledChannel("phone", "sms"), smsSecret(t, p.URL), nil,
			renderNotification(raisedEvent("CRITICAL")))
		require.ErrorIs(t, err, errSMSRejected)
		require.Equal(t, 1, p.posts(), "the redirect of status %d was followed", code)
	}
}

// A connection kept from an earlier text that breaks under the next one must not make net/http send
// that one again.
func TestSMSAdapterIsNotRepeatedByTheHTTPClient(t *testing.T) {
	p := newSMSProvider(t, func(w http.ResponseWriter, call int) {
		if call == 1 {
			w.WriteHeader(http.StatusCreated)
			return
		}
		if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
			_ = conn.Close()
		}
	})
	a, secret := p.adapter(), smsSecret(t, p.URL)
	msg := renderNotification(raisedEvent("CRITICAL"))
	require.NoError(t, a.Deliver(context.Background(), enabledChannel("phone", "sms"), secret, nil, msg))
	require.ErrorIs(t, a.Deliver(context.Background(), enabledChannel("phone", "sms"), secret, nil, msg), errSMSUnconfirmed)
	require.Equal(t, 2, p.posts())
}

// The operator's egress allowances apply: without one, a provider on a private address is refused
// before anything is sent.
func TestSMSAdapterDialsThroughTheEgressGuard(t *testing.T) {
	p := newSMSProvider(t, nil)
	a := &smsAdapter{client: egressClient(egress.NewGuard(nil))}
	err := a.Deliver(context.Background(), enabledChannel("phone", "sms"), smsSecret(t, p.URL), nil,
		renderNotification(raisedEvent("CRITICAL")))
	require.ErrorIs(t, err, egress.ErrBlocked)
	requireNoSMSSecret(t, err.Error())
	require.Zero(t, p.posts())
}

func TestSMSAdapterRefusesBeforeSending(t *testing.T) {
	p := newSMSProvider(t, nil)
	good := smsSecret(t, p.URL)
	badConfig := channelWith("phone", "sms", `{"to":"`+smsTo+`"}`)
	for name, tc := range map[string]struct {
		channel    *model.NotificationChannel
		secret     string
		recipients []string
		want       error
	}{
		"no secret":        {enabledChannel("phone", "sms"), "", nil, httpsink.ErrAuthRefused},
		"unchecked secret": {enabledChannel("phone", "sms"), smsToken, nil, httpsink.ErrAuthRefused},
		"a rule recipient": {enabledChannel("phone", "sms"), good, []string{smsTo}, httpsink.ErrAuthRefused},
		"number in config": {badConfig, good, nil, errSMSRejected},
	} {
		t.Run(name, func(t *testing.T) {
			err := p.adapter().Deliver(context.Background(), tc.channel, tc.secret, tc.recipients, renderNotification(raisedEvent("CRITICAL")))
			require.ErrorIs(t, err, tc.want)
			requireNoSMSSecret(t, err.Error())
		})
	}
	require.Zero(t, p.posts())
}

func TestSMSRegistration(t *testing.T) {
	api := &model.Api{}
	registry := func() map[string]ChannelAdapter {
		return NewPolicyNotifier(api, nil, 1, time.Second, nil, nil, NotifyMetrics{}).adapters
	}
	require.NotContains(t, registry(), model.ChannelTypeSMS)
	api.SMS = &model.SMSPolicy{Tenants: map[string]model.SMSTenant{"acme": {Origin: "https://sms.example.com", DailyLimit: 1}}}
	require.IsType(t, &smsAdapter{}, registry()[model.ChannelTypeSMS])
}
