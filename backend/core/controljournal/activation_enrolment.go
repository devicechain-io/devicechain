// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net/http"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/devicechain-io/dc-microservice/core"
)

const (
	OwnerMount       = "/var/run/devicechain/owner"
	OwnerAudience    = "devicechain/claims/v2/enrol"
	OwnerPort        = "8444"
	challengePurpose = "devicechain/claims/v2/possession\x00"
)

// OwnerHello makes no identity claim the issuer can trust on its own.
type OwnerHello struct {
	Area, PodName, PodUID string
	PublicKey             ed25519.PublicKey
}

// OwnerChallenge pins the live container UM observed before asking for
// possession. Nonce is single-use on the issuing replica.
type OwnerChallenge struct {
	Nonce string
	Boot  OwnerBoot
}

func (c OwnerChallenge) proofInput() ([]byte, error) {
	b, err := ownerBytes(c)
	return append([]byte(challengePurpose), b...), err
}

func (c OwnerChallenge) Verify(pub ed25519.PublicKey, proof []byte) bool {
	data, err := c.proofInput()
	return err == nil && len(pub) == ed25519.PublicKeySize && ed25519.Verify(pub, data, proof)
}

type OwnerAnswer struct {
	Nonce string
	Proof []byte
}

// OwnerResult carries PurposeKeyEndorsement evidence and the registry key that
// signed it. The key is trusted only because this TLS channel is. A collector
// takes its keys from the registry.
type OwnerResult struct {
	Issuer      ed25519.PublicKey
	Endorsement []byte
}

func DecodeEnrolment[T OwnerHello | PublisherHello | OwnerAnswer](data []byte, out *T) error {
	return decodeOwner(data, out)
}

// OwnerProcess holds one in-memory key for this process lifetime. A renewal
// can never move that key to a different container.
type OwnerProcess struct {
	key      ed25519.PrivateKey
	instance string
	hello    OwnerHello
	mu       sync.RWMutex
	boot     OwnerBoot
	current  OwnerEndorsement
	evidence []byte
	issuer   ed25519.PublicKey // the registry key that signed evidence
	task     *core.PeriodicTask
}

var (
	errProjection  = errors.New("claims: projected owner credential or TLS trust unavailable")
	errExchange    = errors.New("claims: enrolment TLS exchange failed")
	errRefused     = errors.New("claims: workload or possession proof refused")
	ErrOwnerIssuer = errors.New("claims: owner issuer unavailable")
)

// NewOwner makes this process's key. Without a projected credential enrolment is
// off, and Start and Stop do nothing.
func NewOwner(ms *core.Microservice, area string) *OwnerProcess {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		log.Warn().Msg("Claims owner key unavailable")
		return nil
	}
	p := &OwnerProcess{key: key, hello: OwnerHello{Area: area, PodUID: os.Getenv("DC_POD_UID"), PodName: os.Getenv("DC_OWNER_POD_NAME"), PublicKey: pub}}
	if p.hello.PodName != "" {
		p.instance = ms.InstanceId
		p.task = core.NewPeriodicTask(area, "claims_owner_enrolment", 30*time.Second, p.renew, core.NewNoOpLifecycleCallbacks(), ms.NewPeriodicTaskMetrics("claims_owner_enrolment"))
	}
	return p
}

// KeyID identifies this process even before the first endorsement. Renewal
// endorses this same key. A container restart always generates another.
func (p *OwnerProcess) KeyID() string {
	if p == nil {
		return ""
	}
	return ActivationKeyID(p.hello.PublicKey)
}

// Start begins background renewal and waits for none. The first pass comes one interval
// later, because an owner is endorsed only once its pod is ready. A pass that fails is
// logged and tried again: it gates no startup, readiness, traffic or SHADOW work.
func (p *OwnerProcess) Start(ctx context.Context) error {
	if p == nil || p.task == nil {
		return nil
	}
	if err := p.task.Initialize(ctx); err != nil {
		return err
	}
	return p.task.Start(ctx)
}

// Stop waits for a renewal in flight, which its context cancels.
func (p *OwnerProcess) Stop(ctx context.Context) error {
	if p == nil || p.task == nil {
		return nil
	}
	return p.task.Stop(ctx)
}

func ownerChannel(ctx context.Context, run func(context.Context, *http.Client, string, string) error) error {
	ca, err := os.ReadFile(OwnerMount + "/ca.crt")
	roots := x509.NewCertPool()
	if err != nil || !roots.AppendCertsFromPEM(ca) {
		return errProjection
	}
	token, err := os.ReadFile(OwnerMount + "/token")
	if err != nil || len(token) == 0 {
		return errProjection
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return run(ctx, client, "https://user-management:"+OwnerPort, string(token))
}

func (p *OwnerProcess) renew(ctx context.Context) error {
	err := ownerChannel(ctx, p.exchange)
	if errors.Is(err, ErrOwnerIssuer) {
		// The normal state until the first activation creates a signing key. An
		// endorsement held from before still expires on its own.
		return nil
	}
	return err
}

func postOwner[T OwnerChallenge | OwnerResult | PublisherChallenge](ctx context.Context, client *http.Client, url, token string, body []byte, result *T) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil || req.URL.Scheme != "https" {
		return errExchange
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return errExchange
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusServiceUnavailable {
		return ErrOwnerIssuer
	}
	if resp.StatusCode != http.StatusOK {
		return errRefused
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxOwnerBytes+1))
	if err != nil || decodeOwner(data, result) != nil {
		return errExchange
	}
	return nil
}

func (p *OwnerProcess) exchange(ctx context.Context, client *http.Client, base, token string) error {
	data, err := ownerBytes(p.hello)
	if err != nil {
		return err
	}
	var challenge OwnerChallenge
	if err := postOwner(ctx, client, base+"/challenge", token, data, &challenge); err != nil {
		return err
	}
	b := challenge.Boot
	if challenge.Nonce == "" || !b.valid() || b.Instance != p.instance || b.Area != p.hello.Area || b.PodUID != p.hello.PodUID || b.PodName != p.hello.PodName ||
		b.KeyID != ActivationKeyID(p.hello.PublicKey) || !p.sameContainer(b) {
		return ErrOwnerProof
	}
	input, err := challenge.proofInput()
	if err != nil {
		return err
	}
	answer, err := ownerBytes(OwnerAnswer{Nonce: challenge.Nonce, Proof: ed25519.Sign(p.key, input)})
	if err != nil {
		return err
	}
	var result OwnerResult
	if err := postOwner(ctx, client, base+"/endorse", token, answer, &result); err != nil {
		return err
	}
	return p.install(b, result)
}

func (p *OwnerProcess) install(b OwnerBoot, result OwnerResult) error {
	c, err := VerifyOwnerEndorsement(b, result.Endorsement, func(string) (ed25519.PublicKey, error) { return result.Issuer, nil }, time.Now())
	if err != nil {
		return err
	}
	p.mu.Lock()
	p.boot, p.current, p.evidence, p.issuer = b, c, result.Endorsement, result.Issuer
	p.mu.Unlock()
	return nil
}

// sameContainer compares with the boot last endorsed. An unverified challenge never sets it,
// so one wrong answer cannot lock renewal out. A new release may carry the same image digest
// and leave this container running: only the release may change.
func (p *OwnerProcess) sameContainer(b OwnerBoot) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	b.Release = p.boot.Release
	return p.boot == (OwnerBoot{}) || b == p.boot
}

// Endorsement returns only public evidence. Availability does not authorize
// any operation. The collector must still check the live boot.
func (p *OwnerProcess) Endorsement(now time.Time) ([]byte, error) {
	_, _, evidence, err := p.endorsed(now)
	return evidence, err
}

// endorsed reads one consistent state, and only while the endorsement is current.
func (p *OwnerProcess) endorsed(now time.Time) (OwnerBoot, ed25519.PublicKey, []byte, error) {
	if p == nil {
		return OwnerBoot{}, nil, nil, ErrOwnerProof
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	if !p.current.valid(p.boot, now) {
		return OwnerBoot{}, nil, nil, ErrOwnerProof
	}
	return p.boot, p.issuer, bytes.Clone(p.evidence), nil
}

// NewOwnerForTest lets cross-module tests exercise the real answer handlers
// without a projected volume. Never install a fixture issuer on a live process.
func NewOwnerForTest(t testing.TB, boot OwnerBoot, issuer ed25519.PrivateKey) (*OwnerProcess, OwnerBoot) {
	t.Helper()
	if !testing.Testing() {
		panic("owner fixture outside tests")
	}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p := &OwnerProcess{key: key, instance: boot.Instance, hello: OwnerHello{Area: boot.Area, PodName: boot.PodName, PodUID: boot.PodUID, PublicKey: pub}}
	boot.KeyID = p.KeyID()
	now := time.Now()
	statement, err := EndorseOwner(boot, pub, now, now.Add(OwnerLifetime))
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := SignActivationEvidence(PurposeKeyEndorsement, issuer, statement)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.install(boot, OwnerResult{Issuer: issuer.Public().(ed25519.PublicKey), Endorsement: evidence}); err != nil {
		t.Fatal(err)
	}
	return p, boot
}
