// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/devicechain-io/dc-edge-agent/config"
	"github.com/devicechain-io/dc-microservice/egress"
	"github.com/devicechain-io/dc-microservice/httpsink"
	"github.com/devicechain-io/dc-microservice/webhooksig"
)

// The checkpoint adapter supplies the original binding, serial, event
// time and operator settings, even when replaying under a replacement plan.
type edgeDelivery struct {
	Installation string
	Epoch        string
	Generation   uint64
	Serial       uint64
	Output       config.EdgeOutput
	Kind         string
	Child        string
	Rule         string
	Time         time.Time
}

// One owner drains a site. Head returns the oldest committed delivery until
// Accept durably removes that exact head. Reopen on uncertain store errors.
type edgeOutputStore interface {
	Head() (edgeDelivery, bool, error)
	Accept(serial uint64) error
}

type edgeNotice struct {
	ID         string    `json:"id"`
	Transition string    `json:"transition"`
	Child      string    `json:"child"`
	Rule       string    `json:"rule"`
	Time       time.Time `json:"time"`
}

type edgeSender struct {
	store edgeOutputStore
	now   func() time.Time
	open  func(config.EdgeOutput) (http.RoundTripper, string, error)
	next  time.Time
	delay time.Duration
}

func newEdgeSender(store edgeOutputStore, now func() time.Time) *edgeSender {
	return &edgeSender{store: store, now: now, open: openEdgeReceiver}
}

// Step is called serially by the owner. It returns the remaining wait on
// failure or early polling. An empty queue or a durable acceptance resets it.
func (s *edgeSender) Step(ctx context.Context) (time.Duration, error) {
	if wait := s.next.Sub(s.now()); wait > 0 {
		return wait, nil
	}
	d, ok, err := s.store.Head()
	if err == nil && ok {
		err = s.send(ctx, d)
		if err == nil {
			err = s.store.Accept(d.Serial)
		}
	}
	if err != nil {
		s.delay = min(max(time.Second, 2*s.delay), time.Minute)
		s.next = s.now().Add(s.delay)
		return s.delay, err
	}
	s.delay = 0
	s.next = time.Time{}
	return 0, nil
}

// The receiver must deduplicate by webhook-id before replying 2xx. A lost
// answer or an interruption before Accept replays the same signed body.
func (s *edgeSender) send(ctx context.Context, d edgeDelivery) error {
	var word string
	switch d.Kind {
	case "raised":
		word = "raised"
	case "cleared":
		word = "cleared"
	case "ended":
		word = "ended"
	}
	if word == "" || d.Installation == "" || d.Epoch == "" || d.Generation == 0 ||
		d.Serial == 0 || d.Child == "" || d.Rule == "" || d.Time.IsZero() {
		return errEdgeMismatch
	}
	// After disablement drains the checkpoint, serials may start again.
	id := fmt.Sprintf("%s:%s:%d:%d", d.Installation, d.Epoch, d.Generation, d.Serial)
	body, err := json.Marshal(edgeNotice{id, word, d.Child, d.Rule, d.Time.UTC()})
	if err != nil {
		return err
	}
	tr, secret, err := s.open(d.Output)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	client := &http.Client{Transport: edgeReply{tr}}
	return httpsink.Send(ctx, client, httpsink.Request{
		URL:            "https://" + d.Output.Address + d.Output.Path,
		Auth:           httpsink.Auth{Mode: httpsink.AuthNone},
		Body:           body,
		IdempotencyKey: id,
		SuppressBody:   true,
		Signing:        &httpsink.Signing{ID: id, At: s.now(), Secrets: []string{secret}},
	})
}

func openEdgeReceiver(o config.EdgeOutput) (http.RoundTripper, string, error) {
	if err := o.Validate(); err != nil {
		return nil, "", err
	}
	pem, err := os.ReadFile(o.CAFile)
	if err != nil {
		return nil, "", err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		return nil, "", errors.New("invalid edge receiver CA")
	}
	raw, err := os.ReadFile(o.SigningKeyFile)
	if err != nil {
		return nil, "", err
	}
	secret := strings.TrimSpace(string(raw))
	if err := webhooksig.ValidateSecret(secret); err != nil {
		return nil, "", err
	}
	ip := netip.MustParseAddrPort(o.Address).Addr()
	guard := egress.NewGuard([]netip.Prefix{netip.PrefixFrom(ip, ip.BitLen())})
	tr := guard.ListedTransport("site alarm receiver")
	tr.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	tr.DisableCompression = true
	tr.DisableKeepAlives = true
	tr.MaxResponseHeaderBytes = 16 << 10
	return tr, secret, nil
}

// httpsink ignores errors reading its diagnostic snippet. Require a complete,
// bounded answer before exposing a successful status to it.
type edgeReply struct{ http.RoundTripper }

const edgeReplyLimit = 4096

func (t edgeReply) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.RoundTripper.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	n, err := io.Copy(io.Discard, io.LimitReader(resp.Body, edgeReplyLimit+1))
	if err != nil {
		return nil, err
	}
	if n > edgeReplyLimit {
		return nil, errors.New("edge receiver answer too large")
	}
	resp.Body = http.NoBody
	return resp, nil
}
