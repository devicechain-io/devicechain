// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/devicechain-io/dc-dashboard-management/model"
	"github.com/devicechain-io/dc-dashboard-management/sharecheck"
	"github.com/devicechain-io/dc-microservice/auth"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/sharelink"
	"github.com/devicechain-io/dc-microservice/svcclient"
)

func wireShareLinks(infra mscfg.InfrastructureConfiguration) error {
	tenants, err := core.ParseShareLinkTenants(os.Getenv(core.ShareLinkTenantsEnv))
	if err != nil || len(tenants) == 0 {
		return err
	}
	trusted, err := infra.Http.TrustedProxyPrefixes()
	if err != nil {
		return err
	}
	key, err := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(os.Getenv("DC_DASHBOARD_SHARE_LINK_KEY")))
	if err != nil || len(key) != 32 {
		return errors.New("DC_DASHBOARD_SHARE_LINK_KEY must contain a base64-encoded 32-byte key when share links are enabled")
	}
	peers := svcclient.NewPeers(infra, Microservice.FunctionalArea)
	devices, err := peers.Seam(infra.DeviceManagement.Endpoint(), auth.DeviceRead)
	if err != nil {
		return fmt.Errorf("dashboard share links require device-management: %w", err)
	}
	events, err := url.Parse(strings.TrimSpace(os.Getenv("DC_DASHBOARD_SHARE_LINK_EVENT_URL")))
	if err != nil || events.Hostname() == "" || (events.Scheme != "http" && events.Scheme != "https") ||
		events.User != nil || events.Path != sharelink.MeasurementsPath || events.RawQuery != "" || events.Fragment != "" {
		return errors.New("DC_DASHBOARD_SHARE_LINK_EVENT_URL must identify the internal share-measurements endpoint")
	}
	issuers := sharecheck.NewIssuers(peers.Client(auth.MemberVerify),
		"http://"+infra.UserManagement.InternalAddr()+auth.MemberVerifyPath)
	Api.ShareLinkPolicy = &model.ShareLinkPolicy{
		AllowedTenants: tenants, Key: key, Issuers: issuers, Targets: sharecheck.New(devices.Client, devices.URL),
	}
	internalDeviceAddr := net.JoinHostPort(infra.DeviceManagement.Hostname, strconv.Itoa(sharelink.InternalPort))
	reader := sharecheck.NewPublicReader(peers.Client(auth.ShareLinkRead),
		"http://"+internalDeviceAddr+sharelink.EligibilityPath, events.String())
	Microservice.Mux().Handle(sharelink.PublicPath, Api.PublicShareHandler(reader, trusted))
	return nil
}
