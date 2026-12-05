// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Command fleet-provider serves the Preview inventory and adoption planning API.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"slices"
	"time"

	"github.com/devicechain-io/dc-fleet/provider"
	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-microservice/auth"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const pollInterval = 15 * time.Second

type clusterReader struct {
	Project    string `json:"project"`
	ClusterID  string `json:"clusterId"`
	Kubeconfig string `json:"kubeconfig"`
}

func main() {
	if err := serve(); err != nil {
		log.Fatal(err)
	}
}

func serve() error {
	issuer, audience := os.Getenv("DC_PROVIDER_ISSUER"), os.Getenv("DC_PROVIDER_AUDIENCE")
	release, dsn := os.Getenv("DC_PROVIDER_RELEASE"), os.Getenv("DC_PROVIDER_DB_DSN")
	cert, key := os.Getenv("DC_PROVIDER_TLS_CERT"), os.Getenv("DC_PROVIDER_TLS_KEY")
	if issuer == "" || audience == "" || release == "" || dsn == "" || cert == "" || key == "" {
		return errors.New("provider issuer, audience, release, database and TLS settings are required")
	}
	pem, err := os.ReadFile(os.Getenv("DC_PROVIDER_AUTH_PUBLIC_KEY"))
	if err != nil {
		return errors.New("reading the provider token verification key failed")
	}
	validator, err := auth.NewValidatorFromPEM(pem)
	if err != nil {
		return errors.New("invalid provider token verification key")
	}
	verify := func(_ context.Context, token string) (provider.Actor, error) {
		claims, err := validator.ValidateIdentity(token)
		if err != nil || claims.Issuer != issuer || !slices.Contains(claims.Audience, audience) {
			return provider.Actor{}, errors.New("token is invalid for the provider audience")
		}
		return provider.Actor{Issuer: claims.Issuer, Subject: claims.Subject}, nil
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return errors.New("opening the fleet database failed")
	}
	store := provider.NewPostgresStore(db)
	handler, err := provider.NewHandler(store, verify, provider.BuildCatalog(release), 3*pollInterval)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := startReaders(ctx, store, os.Getenv("DC_PROVIDER_CLUSTER_READERS")); err != nil {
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
	return server.ListenAndServeTLS(cert, key)
}

func startReaders(ctx context.Context, store *provider.PostgresStore, path string) error {
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return errors.New("reading provider cluster reader configuration failed")
	}
	var readers []clusterReader
	if err := json.Unmarshal(raw, &readers); err != nil {
		return errors.New("invalid provider cluster reader configuration")
	}
	scheme := runtime.NewScheme()
	if err := dcv1beta1.AddToScheme(scheme); err != nil {
		return err
	}
	for _, target := range readers {
		if target.Project == "" || target.ClusterID == "" || target.Kubeconfig == "" {
			return errors.New("a cluster reader requires a project, registered cluster ID and kubeconfig")
		}
		cfg, err := clientcmd.BuildConfigFromFlags("", target.Kubeconfig)
		if err != nil {
			return errors.New("loading a provider cluster kubeconfig failed")
		}
		reader, err := client.New(cfg, client.Options{Scheme: scheme})
		if err != nil {
			return errors.New("creating a provider cluster reader failed")
		}
		go observeCluster(ctx, store, target, reader)
	}
	return nil
}

func observeCluster(ctx context.Context, store *provider.PostgresStore, target clusterReader, reader client.Reader) {
	tick := time.NewTicker(pollInterval)
	defer tick.Stop()
	for {
		start := time.Now().UTC()
		readCtx, cancel := context.WithTimeout(ctx, pollInterval/2)
		enrollment := &dcv1beta1.ExecutorEnrollment{}
		instances := &dcv1beta1.InstanceList{}
		if err := reader.Get(readCtx, client.ObjectKey{Name: "cluster"}, enrollment); err != nil {
			enrollment, instances = nil, nil
		} else if err := reader.List(readCtx, instances); err != nil {
			instances = nil
		}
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
