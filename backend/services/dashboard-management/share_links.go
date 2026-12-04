// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/base64"
	"errors"
	"os"
	"strings"

	"github.com/devicechain-io/dc-dashboard-management/model"
	"github.com/devicechain-io/dc-dashboard-management/sharecheck"
	"github.com/devicechain-io/dc-microservice/auth"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/rs/zerolog/log"
)

func wireShareLinks(infra mscfg.InfrastructureConfiguration) error {
	configured := strings.TrimSpace(os.Getenv("DC_DASHBOARD_SHARE_LINK_TENANTS"))
	if configured == "" {
		return nil
	}
	tenants := make(map[string]bool)
	for _, tenant := range strings.Split(configured, ",") {
		tenant = strings.TrimSpace(tenant)
		if core.ValidateToken(tenant) != nil {
			return errors.New("DC_DASHBOARD_SHARE_LINK_TENANTS must contain comma-separated tenant tokens")
		}
		tenants[tenant] = true
	}
	key, err := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(os.Getenv("DC_DASHBOARD_SHARE_LINK_KEY")))
	if err != nil || len(key) != 32 {
		return errors.New("DC_DASHBOARD_SHARE_LINK_KEY must contain a base64-encoded 32-byte key when share links are enabled")
	}
	peers := svcclient.NewPeers(infra, Microservice.FunctionalArea)
	devices, err := peers.Seam(infra.DeviceManagement.Endpoint(), auth.DeviceRead)
	if err != nil {
		log.Warn().Err(err).Msg("Dashboard share links unavailable")
		return nil
	}
	issuers := sharecheck.NewIssuers(peers.Client(auth.MemberVerify),
		"http://"+infra.UserManagement.InternalAddr()+auth.MemberVerifyPath)
	Api.ShareLinkPolicy = &model.ShareLinkPolicy{
		AllowedTenants: tenants, Key: key, Issuers: issuers, Targets: sharecheck.New(devices.Client, devices.URL),
	}
	return nil
}
