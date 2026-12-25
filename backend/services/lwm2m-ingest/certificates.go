// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/ecdsa"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"

	"github.com/devicechain-io/dc-event-sources/credcheck"
	"github.com/devicechain-io/dc-lwm2m-ingest/config"
	"github.com/devicechain-io/dc-lwm2m-ingest/registry"
	"github.com/devicechain-io/dc-microservice/core"
)

// ServerCertificateDirEnv names the directory holding the certificate this service presents to a
// device that authenticates with one. The chart sets it from the area's serverCertificateSecret.
// It is not a configuration key because a pod of an earlier release refuses a key it does not know.
const ServerCertificateDirEnv = "LWM2M_INGEST_SERVER_CERTIFICATE_DIR"

// loadServerCertificate reads the server's certificate, or answers nil when none is configured.
// A certificate identity without one stops the start: the device could never connect, and the
// pod would look healthy.
func loadServerCertificate(cfg *config.Lwm2mConfiguration, getenv func(string) string) (*core.ServerCertificate, error) {
	dir := getenv(ServerCertificateDirEnv)
	if dir == "" {
		if len(cfg.Certificates()) > 0 {
			return nil, errors.New("an LwM2M identity authenticates with a client certificate, but this service has no certificate of its own: set functionalAreas.lwm2m-ingest.serverCertificateSecret")
		}
		return nil, nil
	}
	cert, err := core.LoadServerCertificate(dir)
	if err != nil {
		return nil, fmt.Errorf("reading the LwM2M server certificate: %w", err)
	}
	current, err := cert.Get()
	if err != nil {
		return nil, err
	}
	if _, ok := current.PrivateKey.(*ecdsa.PrivateKey); !ok {
		return nil, errors.New("the LwM2M server certificate must have an ECDSA key: the cipher suites LwM2M devices use accept no other")
	}
	return cert, nil
}

// certificateChecker asks device-management about a presented chain, uncached: a registration and
// its updates are rare, and a revocation should take effect at the next one.
func certificateChecker(client credcheck.GraphQLClient, url string) registry.CertificateChecker {
	dm := credcheck.NewCertificateDM(client, url)
	return func(ctx context.Context, tenant, deviceToken string, chain [][]byte) (bool, error) {
		var out strings.Builder
		for _, der := range chain {
			out.Write(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
		}
		return dm.Check(ctx, tenant, credcheck.Presented{Device: deviceToken, Id: out.String()})
	}
}
