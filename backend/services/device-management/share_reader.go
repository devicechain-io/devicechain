// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"

	"github.com/devicechain-io/dc-device-management/internal/shareaccess"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/sharelink"
)

func wireShareReader() error {
	tenants, err := core.ParseShareLinkTenants(os.Getenv(core.ShareLinkTenantsEnv))
	if err != nil || len(tenants) == 0 {
		return err
	}
	reader := shareaccess.Reader{RDB: Api.RDB}
	Microservice.Mux().Handle(sharelink.EligibilityPath, sharelink.Peer(sharelink.Validator(Microservice.Readiness),
		tenants, sharelink.VerifyDocument, "eligible", sharelink.Eligibility.Valid, reader.Eligible))
	return nil
}
