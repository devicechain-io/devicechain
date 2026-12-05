// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"net/http"
	"os"

	"github.com/devicechain-io/dc-device-management/internal/shareaccess"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/sharelink"
)

var (
	shareReaderMux     *http.ServeMux
	shareReaderServer  *core.HttpServer
	shareReaderTenants map[string]bool
)

func wireShareReader() error {
	tenants, err := core.ParseShareLinkTenants(os.Getenv(core.ShareLinkTenantsEnv))
	if err != nil || len(tenants) == 0 {
		return err
	}
	reader := shareaccess.Reader{RDB: Api.RDB}
	shareReaderTenants = tenants
	shareReaderMux = http.NewServeMux()
	shareReaderMux.Handle(sharelink.EligibilityPath, sharelink.Peer(sharelink.Validator(Microservice.Readiness),
		tenants, sharelink.VerifyDocument, "eligible", sharelink.Eligibility.Valid, reader.Eligible))
	return nil
}

// startShareReader builds the peer listener and starts it. It is called from the start path,
// never from initialize: an HttpServer cannot be restarted after Shutdown, so each start builds
// its own around the mux wireShareReader registered once.
func startShareReader() error {
	if shareReaderMux == nil {
		return nil
	}
	shareReaderServer = core.NewHttpServerForHandler(sharelink.InternalPort, shareReaderMux)
	return shareReaderServer.Start()
}
