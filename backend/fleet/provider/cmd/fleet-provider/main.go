// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Command fleet-provider serves the Preview inventory and adoption planning API.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/hex"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/devicechain-io/dc-fleet/provider"
	"github.com/devicechain-io/dc-fleet/usage"
	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	corev1 "k8s.io/api/core/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/json"
)

const pollInterval = 15 * time.Second

type clusterReader struct {
	Project    string `json:"project"`
	ClusterID  string `json:"clusterId"`
	Kubeconfig string `json:"kubeconfig"`
	// Operate also sends this cluster's approved changes. Its kubeconfig then needs the
	// executor's requester role, not only read access.
	Operate bool `json:"operate,omitempty"`
}

func main() {
	if err := serve(installedRuntime()); err != nil {
		log.Fatal(err)
	}
}

func installedRuntime() serverRuntime {
	return serverRuntime{
		open: openDatabase, listen: (*http.Server).ListenAndServeTLS,
		assets: os.DirFS("/srv/fleet"), trust: os.DirFS("/etc/fleet-provider/trust"),
		standingURL: "https://devicechain-fleet-identity:9443",
		verifyObserver: func(ctx context.Context, db *gorm.DB) error {
			ctx, cancel := context.WithTimeout(ctx, pollInterval)
			defer cancel()
			return provider.VerifyObserverDatabase(ctx, db)
		},
	}
}

type serverRuntime struct {
	verifyObserver func(context.Context, *gorm.DB) error
	open           func(string) (*gorm.DB, func(), error)
	listen         func(*http.Server, string, string) error
	assets, trust  fs.FS
	standingURL    string
}

// The reader needs one connection for each slot and one to verify its login.
// Two readers overlap in a rollout, so the login's own limit must exceed twice this.
func newFleetPool(config pgx.ConnConfig) *sql.DB {
	pool := stdlib.OpenDB(config)
	if os.Getenv("DC_PROVIDER_MODE") == "inventory" {
		pool.SetMaxOpenConns(cap(readSlots) + 1)
	}
	return pool
}

func openDatabase(dsn string) (*gorm.DB, func(), error) {
	connConfig, err := parseFleetDBConfig(dsn)
	if err != nil {
		return nil, nil, err
	}
	pool := newFleetPool(*connConfig)
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		pool.Close()
		return nil, nil, errors.New("opening the fleet database failed")
	}
	// API-only chart installations have their own database contract.
	if os.Getenv("DC_PROVIDER_ORIGIN") != "" {
		if err := verifyConsoleDatabase(db); err != nil {
			pool.Close()
			return nil, nil, err
		}
	}
	return db, func() { pool.Close() }, nil
}

func serve(runtime serverRuntime) error {
	switch os.Getenv("DC_PROVIDER_MODE") {
	case "inventory":
		return serveInventory(context.Background(), runtime)
	case "":
	default:
		return errors.New("unknown fleet provider mode")
	}
	issuer := os.Getenv("DC_PROVIDER_ISSUER")
	release, dsn := os.Getenv("DC_PROVIDER_RELEASE"), os.Getenv("DC_PROVIDER_DB_DSN")
	cert, key := os.Getenv("DC_PROVIDER_TLS_CERT"), os.Getenv("DC_PROVIDER_TLS_KEY")
	if issuer == "" || release == "" || dsn == "" || cert == "" || key == "" {
		return errors.New("provider issuer, release, database and TLS settings are required")
	}
	validator, err := apiValidator()
	if err != nil {
		return err
	}
	adoptionKeys, err := loadAdoptionKeys()
	if err != nil {
		return err
	}
	db, closeDB, err := runtime.open(dsn)
	if err != nil {
		return err
	}
	defer closeDB()
	store := provider.NewPostgresStore(db).WithAdoptionKeys(adoptionKeys)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	handler, err := packagedHandler(ctx, db, store, validator, issuer, release, runtime.assets, runtime.trust, runtime.standingURL)
	if err != nil {
		return err
	}

	deliveries := map[clusterReader]*provider.Delivery{}
	build := func(target clusterReader, scheme *k8sruntime.Scheme) (client.Reader, error) {
		if target.Operate {
			delivery, err := provider.NewDelivery(store, target.Project, target.ClusterID, target.Kubeconfig, scheme, 3*pollInterval)
			if err != nil {
				return nil, err
			}
			deliveries[target] = delivery
		}
		return newReader(target, scheme)
	}
	launch := func(target clusterReader, reader client.Reader) {
		go observeCluster(ctx, store, target, reader)
		go collectUsage(ctx, usage.NewStore(db), target, reader)
		if delivery := deliveries[target]; delivery != nil {
			go deliverChanges(ctx, delivery)
		}
	}
	if err := startReaders(os.Getenv("DC_PROVIDER_CLUSTER_READERS"), build, launch); err != nil {
		return err
	}
	addr := os.Getenv("DC_PROVIDER_LISTEN")
	if addr == "" {
		addr = "127.0.0.1:9443"
	}
	server := &http.Server{
		Addr: addr, Handler: handler, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: time.Minute,
	}
	if pin, ok := os.LookupEnv("DC_PROVIDER_SERVING_PIN"); ok {
		pair, err := tls.LoadX509KeyPair(cert, key)
		if err != nil {
			return errors.New("provider serving key pair unavailable")
		}
		leaf, err := x509.ParseCertificate(pair.Certificate[0])
		origin, e := url.Parse(os.Getenv("DC_PROVIDER_ORIGIN"))
		if err != nil || e != nil || leaf.VerifyHostname(origin.Hostname()) != nil {
			return errors.New("provider serving hostname mismatch")
		}
		_, external := os.LookupEnv("DC_PROVIDER_EXTERNAL_ISSUER")
		if err = verifyServingPin(issuer, leaf.Raw, runtime.trust, external, pin); err != nil {
			return err
		}
		// Serve the checked pair from memory. Passing paths to ServeTLS
		// would open them a second time after verification.
		server.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{pair}}
		server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			now := time.Now()
			if now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			handler.ServeHTTP(w, r)
		})
		cert, key = "", ""
	}
	return runtime.listen(server, cert, key)
}

func parseFleetDBConfig(dsn string) (*pgx.ConnConfig, error) {
	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("invalid fleet database connection string")
	}
	// Keep the adoption keys in bind parameters even if the DSN asks pgx
	// to interpolate parameters into the SQL visible to other sessions.
	if config.DefaultQueryExecMode == pgx.QueryExecModeSimpleProtocol {
		config.DefaultQueryExecMode = pgx.QueryExecModeExec
	}
	return config, nil
}

func loadAdoptionKeys() (map[string]string, error) {
	keys, err := parseAdoptionKeys(os.Getenv("DC_PROVIDER_ADOPTION_KEYS"))
	if err != nil {
		return nil, err
	}
	if len(keys) == 0 {
		log.Print("WARNING: adoption-keys.json is missing or empty. Adoption requests will be refused once database row-level security is enabled.")
	}
	return keys, nil
}

func parseAdoptionKeys(raw string) (map[string]string, error) {
	if raw == "" {
		return nil, nil
	}
	var keys map[string]string
	if issues, err := json.UnmarshalStrict([]byte(raw), &keys); err != nil || len(issues) != 0 || keys == nil {
		return nil, errors.New("invalid provider adoption key configuration")
	}
	for project, key := range keys {
		decoded, err := hex.DecodeString(key)
		if err != nil || len(decoded) != 32 || strings.TrimSpace(project) == "" {
			return nil, errors.New("each provider adoption key must name a project and contain 32 hex-encoded bytes")
		}
	}
	return keys, nil
}

func startReaders(path string, build func(clusterReader, *k8sruntime.Scheme) (client.Reader, error), launch func(clusterReader, client.Reader)) error {
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return errors.New("reading provider cluster reader configuration failed")
	}
	var readers []clusterReader
	if issues, err := json.UnmarshalStrict(raw, &readers); err != nil || len(issues) != 0 || readers == nil {
		return errors.New("invalid provider cluster reader configuration")
	}
	scheme := k8sruntime.NewScheme()
	if err := errors.Join(dcv1beta1.AddToScheme(scheme), corev1.AddToScheme(scheme)); err != nil {
		return err
	}
	clients := make([]client.Reader, len(readers))
	for i, target := range readers {
		if strings.TrimSpace(target.Project) == "" || strings.TrimSpace(target.ClusterID) == "" || strings.TrimSpace(target.Kubeconfig) == "" {
			return errors.New("a cluster reader requires a project, registered cluster ID and kubeconfig")
		}
		clients[i], err = build(target, scheme)
		if err != nil {
			return err
		}
	}
	// No observer may publish until every configured client is ready.
	for i, target := range readers {
		launch(target, clients[i])
	}
	return nil
}

func newReader(target clusterReader, scheme *k8sruntime.Scheme) (client.Reader, error) {
	cfg, err := clientcmd.BuildConfigFromFlags("", target.Kubeconfig)
	if err != nil {
		return nil, errors.New("loading a provider cluster kubeconfig failed")
	}
	// Reading usage takes three small requests per day held. The default of 5 a second would
	// make the inventory, which shares this client, wait behind them.
	cfg.QPS, cfg.Burst = 50, 100
	reader, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		return nil, errors.New("creating a provider cluster reader failed")
	}
	return reader, nil
}

func observeCluster(ctx context.Context, store *provider.PostgresStore, target clusterReader, reader client.Reader) {
	tick := time.NewTicker(pollInterval)
	defer tick.Stop()
	for {
		start := time.Now().UTC()
		readCtx, cancel := context.WithTimeout(ctx, pollInterval/2)
		enrollment, instances := provider.ReadCluster(readCtx, reader)
		cancel()
		writeCtx, cancel := context.WithTimeout(ctx, pollInterval/2)
		if err := store.Observe(writeCtx, target.Project, target.ClusterID, start, enrollment, instances); err != nil {
			log.Print("recording a provider cluster observation failed")
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// collectUsage reads the usage reports of the cluster's instances. It starts one observation
// later than observeCluster, which finds the instances.
func collectUsage(ctx context.Context, store *usage.Store, target clusterReader, reader client.Reader) {
	wait := pollInterval
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = usage.CollectInterval
		if err := store.CollectCluster(ctx, target.Project, target.ClusterID, reader, provider.VerifiedRead); err != nil {
			log.Print("recording provider usage failed")
		}
	}
}

// deliverChanges logs what kept a change from advancing; the change itself records why it ended.
func deliverChanges(ctx context.Context, delivery *provider.Delivery) {
	tick := time.NewTicker(pollInterval)
	defer tick.Stop()
	for {
		passCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		if err := delivery.Run(passCtx); err != nil {
			log.Printf("delivering approved provider changes: %v", err)
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func apiValidator() (*auth.Validator, error) {
	_, console := os.LookupEnv("DC_PROVIDER_ORIGIN")
	var validator *auth.Validator
	if !console {
		for _, name := range []string{"DC_PROVIDER_SESSION_KEY", "DC_PROVIDER_PREVIOUS_KEY", "DC_PROVIDER_STANDING", "DC_PROVIDER_OIDC_CLIENT_ID", "DC_PROVIDER_EXTERNAL_ISSUER", "DC_PROVIDER_EXTERNAL_CLIENT_ID"} {
			if _, set := os.LookupEnv(name); set {
				return nil, errors.New("partial console configuration: DC_PROVIDER_ORIGIN is required")
			}
		}
		pem, err := os.ReadFile(os.Getenv("DC_PROVIDER_AUTH_PUBLIC_KEY"))
		if err != nil {
			return nil, errors.New("reading the provider token verification key failed")
		}
		if string(pem) == provider.PendingIdentityTrust {
			return nil, errors.New("provider identity requires browser sign-in and key trust configuration")
		}
		validator, err = auth.NewValidatorFromPEM(pem)
		if err != nil {
			return nil, errors.New("invalid provider token verification key")
		}
	}
	return validator, nil
}
