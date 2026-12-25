// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/credential"
	"github.com/devicechain-io/dc-microservice/httptransport"
	"github.com/devicechain-io/dc-microservice/kv"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-user-management/config"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/identity"
	"github.com/devicechain-io/dc-user-management/providerdb"
)

// Keep provider dependencies local. None of the instance handler registries,
// internal listener, tenant workers or operator bootstrap run on this path.
type providerRuntime struct {
	ms         *core.Microservice
	inputs     *providerInputs
	issuer     string
	login      *config.ProviderLogin
	manager    *identity.Manager
	components []core.LifecycleComponent
	ops        *core.HttpServer
	https      *http.Server
}

func runProvider(cfg *config.ProviderIdentity) error {
	in, err := readProviderInputs(providerMount)
	if err != nil {
		return err
	}
	p := &providerRuntime{inputs: in, issuer: cfg.Issuer, login: cfg.Login}
	callbacks := core.NewNoOpLifecycleCallbacks()
	callbacks.Initializer.Postprocess = p.initialize
	callbacks.Starter.Postprocess = p.start
	callbacks.Stopper.Preprocess = p.stop
	callbacks.Terminator.Preprocess = p.terminate
	p.ms = core.NewStandaloneMicroservice(callbacks, "user-management", in.database, in.cfg)
	p.ms.Run()
	return nil
}

// Reject owner credentials before any connection. Check the marker on the
// same coordinates before initializing the verify-only manager.
func (p *providerRuntime) initialize(ctx context.Context) error {
	cfg := p.ms.InstanceConfiguration.Persistence.Rdb
	db, err := providerdb.Serving(p.ms, cfg)
	if err != nil {
		return err
	}
	pool := mscfg.MicroserviceDatastoreConfiguration{}
	guest := rdb.NewGuest(p.ms, "provider-preflight", cfg, pool)
	if err := guest.Initialize(ctx); err != nil {
		return err
	}
	defer guest.Close()
	if err := guest.Connect(ctx); err != nil {
		return err
	}
	var marker string
	if err := guest.DB(ctx).Raw(`SELECT COALESCE(pg_catalog.shobj_description(oid, 'pg_database'), '')
		FROM pg_catalog.pg_database WHERE datname = current_database()`).Row().Scan(&marker); err != nil {
		return err
	}
	if !p.acceptsDatabase(marker) {
		return errors.New("database is not marked for this provider identity realm")
	}
	if err := db.Initialize(ctx); err != nil {
		return err
	}
	p.components = append(p.components, db)
	return p.initializeIdentity(ctx, db)
}

func (p *providerRuntime) acceptsDatabase(marker string) bool {
	return marker == providerdb.Marker(p.issuer)
}

func (p *providerRuntime) initializeIdentity(ctx context.Context, db *rdb.RdbManager) error {
	storeIAM := iam.NewStore(db)
	var client *iam.ProviderClient
	if p.login != nil {
		client = &iam.ProviderClient{ClientID: p.login.ClientID, Callback: p.login.Callback}
	}
	if err := storeIAM.CheckProviderRealm(ctx, client); err != nil {
		return err
	}
	store, err := secrets.NewFromConfig(ctx, p.ms.InstanceConfiguration.Infrastructure.Secrets, db.Database)
	if err != nil {
		return err
	}
	// The deployed manager creates its own IDENTITY buckets, but only
	// verifies the APP lock. This broker has no instance reconciliation Job.
	// Provision that one bucket, never the instance stream inventory.
	admin := messaging.NewBrokerAdmin(&core.Microservice{
		InstanceId: p.ms.InstanceId, InstanceConfiguration: p.ms.InstanceConfiguration,
	})
	if err := admin.ExecuteInitialize(ctx); err != nil {
		return err
	}
	defer admin.Close()
	declaration, _ := kv.Lookup(kv.BucketLocks)
	if _, err := admin.KeyValueStore(kv.BucketLocks, messaging.LockBucketName(p.ms.InstanceId), declaration.TTL); err != nil {
		return err
	}
	broker := messaging.NewNatsManager(p.ms, core.NewNoOpLifecycleCallbacks(),
		func(*messaging.NatsManager) error { return nil })
	broker.UseIdentityLogin(p.inputs.password)
	if err := broker.Initialize(ctx); err != nil {
		return err
	}
	p.components = append(p.components, broker)
	sessions, err := broker.KeyValueStore(identity.RefreshBucket, identity.RefreshBucket, auth.DefaultRefreshTTL)
	if err != nil {
		return err
	}
	fresh, err := broker.KeyValueLeaderReads(identity.RefreshBucket, sessions)
	if err != nil {
		return err
	}
	codesBucket, err := broker.KeyValueStore(identity.AuthCodeBucket, identity.AuthCodeBucket, identity.AuthCodeTTL)
	if err != nil {
		return err
	}
	codes, err := broker.KeyValueLeaderReads(identity.AuthCodeBucket, codesBucket)
	if err != nil {
		return err
	}
	challenges, err := broker.KeyValueStore(kv.BucketMfaChallenges, kv.BucketMfaChallenges, identity.MfaChallengeTTL)
	if err != nil {
		return err
	}
	lock, err := broker.NewDistributedLock(declaration.TTL)
	if err != nil {
		return err
	}
	attempts, err := broker.CredentialAttemptStore()
	if err != nil {
		return err
	}
	checker, err := credential.NewChecker(attempts, map[credential.Kind]credential.Policy{
		credential.KindIdentity: identity.CredentialPolicies[credential.KindIdentity],
		credential.KindTotp:     identity.CredentialPolicies[credential.KindTotp],
	})
	if err != nil {
		return err
	}
	manager := identity.NewProviderManager(p.ms, db, lock, store, auth.DefaultAccessTTL, auth.DefaultRefreshTTL, p.issuer, checker)
	if err := manager.Initialize(ctx, fresh, codes); err != nil {
		return err
	}
	configureMfa(manager, challenges, newMfaMetrics(p.ms), func(context.Context) string { return p.issuer })
	p.manager = manager
	// Sign-in needs the signing keys, stores and second-factor checks installed above.
	handler, err := providerHandler(ctx, manager, p.login)
	if err != nil {
		return err
	}
	for _, worker := range []core.LifecycleComponent{
		identity.NewMfaSourceFailureSweeper(p.ms, storeIAM, mfaSweepInterval, core.NewNoOpLifecycleCallbacks()),
		manager.NewSigningKeyFollowTask(0, 8*24*time.Hour),
	} {
		if err := worker.Initialize(ctx); err != nil {
			return err
		}
		p.components = append(p.components, worker)
	}

	p.ms.AddReadinessCondition("provider sessions", func() error {
		if !broker.Conn().IsConnected() {
			return errors.New("provider broker disconnected")
		}
		_, err := sessions.Status()
		return err
	})
	if pin, ok := os.LookupEnv("DC_PROVIDER_SERVING_PIN"); ok {
		p.ms.AddReadinessCondition("provider issuer", func() error {
			return issuerReady(p.issuer, p.inputs.cert, pin, "127.0.0.1:9443")
		})
	}
	p.ms.RegisterProbes(p.ms.Readiness)
	p.ops = p.ms.NewOpsServer()
	p.https = &http.Server{
		Addr: ":9443", Handler: handler,
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{p.inputs.cert}},
		ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: time.Minute,
	}
	if !p.ms.MarkReady(manager.Validator()) {
		return errors.New("provider identity validator unavailable")
	}
	return nil
}

// providerHandler serves the public keys, and sign-in only when a console client is
// configured. A configured client that is missing from the realm stops startup.
func providerHandler(ctx context.Context, manager *identity.Manager, login *config.ProviderLogin) (http.Handler, error) {
	mux := http.NewServeMux()
	registerPublicKeys(mux, manager)
	if login != nil {
		if err := manager.RegisterProviderOpenID(ctx, mux, login.ClientID, login.Callback); err != nil {
			return nil, fmt.Errorf("provider sign-in: %w", err)
		}
		if err := manager.RegisterProviderEnrollment(mux); err != nil {
			return nil, fmt.Errorf("provider enrollment: %w", err)
		}
	}
	if err := registerPrivateStanding(mux, login, manager.IdentitySessionStanding); err != nil {
		return nil, err
	}
	return mux, nil
}

func (p *providerRuntime) start(ctx context.Context) error {
	for _, component := range p.components {
		if err := component.Start(ctx); err != nil {
			return err
		}
	}
	listener, err := net.Listen("tcp", p.https.Addr)
	if err != nil {
		return err
	}
	if err := p.ops.Start(); err != nil {
		listener.Close()
		return err
	}
	go func() {
		if err := p.https.ServeTLS(listener, "", ""); !errors.Is(err, http.ErrServerClosed) {
			p.ms.FailNow(err)
		}
	}()
	return nil
}

func (p *providerRuntime) stop(ctx context.Context) error {
	err := errors.Join(p.https.Shutdown(ctx), p.ops.Shutdown(ctx))
	for _, component := range slices.Backward(p.components) {
		err = errors.Join(err, component.Stop(ctx))
	}
	return err
}

func (p *providerRuntime) terminate(ctx context.Context) error {
	var err error
	for _, component := range slices.Backward(p.components) {
		err = errors.Join(err, component.Terminate(ctx))
	}
	return err
}

// The installer verified this exact leaf against the operator CA. Exercise
// the actual listener with issuer SNI, including on every replacement pod.
func issuerReady(issuer string, cert tls.Certificate, pin, addr string) error {
	fail := errors.New("provider issuer HTTPS verification failed")
	u, err := url.Parse(issuer)
	if err != nil || u.Host == "" || len(cert.Certificate) == 0 {
		return fail
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return fail
	}
	raw, _ := json.Marshal([]any{issuer, leaf.Raw})
	if fmt.Sprintf("%x", sha256.Sum256(raw)) != pin {
		return fail
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	tr := httptransport.New()
	tr.DisableKeepAlives = true
	tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}
	client := http.Client{Timeout: 800 * time.Millisecond, Transport: httptransport.PresentHost(tr, u.Host),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Get("https://" + addr + identity.OpenIDPath)
	if err != nil {
		return fail
	}
	defer resp.Body.Close()
	var doc struct {
		Issuer string
		JWKS   string `json:"jwks_uri"`
	}
	if resp.StatusCode != 200 || !resp.TLS.PeerCertificates[0].Equal(leaf) ||
		json.NewDecoder(resp.Body).Decode(&doc) != nil || doc.Issuer != issuer || doc.JWKS != issuer+identity.OAuthJwksPath {
		return fail
	}
	return nil
}
