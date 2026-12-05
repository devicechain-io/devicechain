// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-event-management/processor"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/governance"
	"github.com/devicechain-io/dc-microservice/readingquota"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/rs/zerolog/log"
)

var readingQuotaServer *http.Server

func configureReadingQuota(peers *svcclient.Peers) error {
	readingQuotaServer = nil
	addr, dir := os.Getenv("DC_READING_QUOTA_LISTEN"), os.Getenv("DC_READING_QUOTA_AUTHORITY_DIR")
	if addr == "" && dir == "" {
		return nil
	}
	if err := readingquota.RequireReplayActivation(); err != nil {
		log.Info().Msg("Ignoring reading quota authority settings until failed-event replay is activated")
		return nil
	}
	if addr == "" || dir == "" {
		return errors.New("reading quota requires a listener and mounted authority directory")
	}
	identity, err := tls.LoadX509KeyPair(filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key"))
	if err != nil {
		return err
	}
	roots, err := readingquota.LoadTrustPool(filepath.Join(dir, "source-ca.crt"))
	if err != nil {
		return err
	}
	ceilings := filepath.Join(dir, "ceilings")
	if info, err := os.Stat(ceilings); err != nil || !info.IsDir() {
		return errors.New("reading quota requires a mounted versioned ceiling source")
	}
	seam, err := peers.UserManagement(auth.TenantRead)
	if err != nil {
		return err
	}
	directory := governance.NewTenantLifecycleResolver(seam.Client, seam.URL)
	readingQuotaServer, err = processor.NewReadingQuotaServer(addr, Microservice.InstanceId, identity, roots,
		Api, mountedReplayCeiling(ceilings), directory.GoneOrUnverified)
	return err
}

// The authorization authority publishes a versioned document for each tenant
// in this read-only directory. The version is set by that authority. Policy
// reads are fresh, including the read under the account lock after failover.
func mountedReplayCeiling(dir string) processor.ReplayCeilingSource {
	return func(ctx context.Context, tenant string) model.ReplayQuotaCeiling {
		scoped, ok := core.TenantFromContext(ctx)
		if !ok || scoped != tenant || core.ValidateToken(tenant) != nil {
			return model.ReplayQuotaCeiling{}
		}
		file, err := os.Open(filepath.Join(dir, tenant+".json"))
		if err != nil {
			return model.ReplayQuotaCeiling{}
		}
		defer file.Close()
		var policy model.ReplayQuotaCeiling
		lim := &io.LimitedReader{R: file, N: 4097}
		dec := json.NewDecoder(lim)
		dec.DisallowUnknownFields()
		if dec.Decode(&policy) != nil || dec.Decode(new(any)) != io.EOF || lim.N == 0 ||
			policy.Version <= 0 || policy.Burst < 0 || policy.RatePerSecond < 0 || math.IsInf(policy.RatePerSecond, 0) {
			return model.ReplayQuotaCeiling{}
		}
		return policy
	}
}

func startReadingQuota() error {
	server := readingQuotaServer
	if server == nil {
		return nil
	}
	listener, err := net.Listen("tcp", server.Addr)
	if err != nil {
		return err
	}
	go func() {
		if err := server.ServeTLS(listener, "", ""); !errors.Is(err, http.ErrServerClosed) {
			log.Error().Err(err).Msg("Reading quota control listener stopped")
		}
	}()
	return nil
}
