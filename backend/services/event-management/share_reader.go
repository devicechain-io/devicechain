// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"net/http"
	"os"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/sharelink"
)

var (
	shareReaderMux    *http.ServeMux
	shareReaderServer *core.HttpServer
)

func wireShareReader() error {
	tenants, err := core.ParseShareLinkTenants(os.Getenv(core.ShareLinkTenantsEnv))
	if err != nil || len(tenants) == 0 {
		return err
	}
	shareReaderMux = http.NewServeMux()
	shareReaderMux.Handle(sharelink.MeasurementsPath, sharelink.Peer(sharelink.Validator(Microservice.Readiness),
		tenants, sharelink.ReadDocument, "readings", sharelink.Read.Valid, Api.ShareMeasurements))
	shareReaderServer = core.NewHttpServerForHandler(sharelink.InternalPort, shareReaderMux)
	return nil
}
