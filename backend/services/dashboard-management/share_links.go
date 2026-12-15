// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"net"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/devicechain-io/dc-dashboard-management/model"
	"github.com/devicechain-io/dc-dashboard-management/sharecheck"
	"github.com/devicechain-io/dc-microservice/auth"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/credential"
	"github.com/devicechain-io/dc-microservice/sharelink"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/rs/zerolog/log"
)

// Public dashboard share links (Preview) are OFF unless the operator names the tenants they are
// for. Both settings are environment variables of dashboard-management alone (set through
// functionalAreas.dashboard-management.extraEnv), never keys of the shared instance document:
// a pod of the previous release parses that document and would refuse a key it does not know.
const (
	// envShareLinkTenants is a comma-separated list of tenant tokens. Empty or unset: off.
	envShareLinkTenants = "DC_DASHBOARD_SHARE_LINK_TENANTS"
	// envShareLinkEpoch is the key epoch (credential.DeriveShareLinkKey). Moving it ends every
	// link issued under the previous one, which is the step to take after restoring a backup.
	envShareLinkEpoch = "DC_DASHBOARD_SHARE_LINK_EPOCH"
	// eventManagementHost is event-management's Service name in the instance namespace. The
	// instance document has no event-management coordinate, and adding one would be a key the
	// previous release refuses.
	eventManagementHost = "event-management"
)

// parseShareLinkTenants reads the tenant list, refusing anything that is not a list of tenant
// tokens so a typo fails the start rather than silently enabling nothing.
func parseShareLinkTenants(raw string) (map[string]bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	tenants := map[string]bool{}
	for _, t := range strings.Split(raw, ",") {
		t = strings.TrimSpace(t)
		if core.ValidateToken(t) != nil {
			return nil, fmt.Errorf("%s must be a comma-separated list of tenant tokens, got %q", envShareLinkTenants, raw)
		}
		tenants[t] = true
	}
	return tenants, nil
}

// The reader adds its own port. Accept a bare IP or DNS name, including a final root dot.
var sharePeerDNS = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*\.?$`)

// wireShareLinks enables share links for the configured tenants and serves the public endpoint.
// With no tenant configured it registers nothing: the path then answers 404 like any other.
func wireShareLinks(infra mscfg.InfrastructureConfiguration) error {
	tenants, err := parseShareLinkTenants(os.Getenv(envShareLinkTenants))
	if err != nil {
		return err
	}
	if len(tenants) == 0 {
		return nil
	}
	epoch := strings.TrimSpace(os.Getenv(envShareLinkEpoch))
	if epoch == "" {
		epoch = "1"
	}
	root, err := infra.Secrets.DecodedRootKey()
	if err != nil {
		return fmt.Errorf("dashboard share links: %w", err)
	}
	key, err := credential.DeriveShareLinkKey(root, epoch)
	if err != nil {
		return fmt.Errorf("dashboard share links: %w", err)
	}
	trusted, err := infra.Http.TrustedProxyPrefixes()
	if err != nil {
		return fmt.Errorf("dashboard share links: %w", err)
	}
	if len(trusted) == 0 {
		return fmt.Errorf("dashboard share links are enabled (%s) but infrastructure.http.trustedProxies is empty: "+
			"set it to the ingress controller's CIDR ranges (dcctl --trusted-proxies, or "+
			"instance.config.infrastructure.http.trustedProxies in the Helm values)", envShareLinkTenants)
	}
	peers := svcclient.NewPeers(infra, Microservice.FunctionalArea)
	if err := peers.Ready(); err != nil {
		return fmt.Errorf("dashboard share links are enabled but cannot reach their peers: %w", err)
	}
	host := infra.DeviceManagement.Hostname
	if net.ParseIP(host) == nil && (len(strings.TrimSuffix(host, ".")) > 253 || !sharePeerDNS.MatchString(host)) {
		return fmt.Errorf("dashboard share links require infrastructure.deviceManagement.hostname to be a DNS name or IP address")
	}
	reader := func(host string) string {
		return "http://" + net.JoinHostPort(host, strconv.Itoa(sharelink.InternalPort))
	}
	sharePeers := &sharecheck.SharePeers{
		Issuer:         peers.Client(auth.MemberVerify),
		Readers:        peers.Client(auth.ShareLinkRead),
		IssuerURL:      "http://" + infra.UserManagement.InternalAddr() + sharelink.MemberVerifyPath,
		EligibilityURL: reader(host) + sharelink.EligibilityPath,
		ReadingsURL:    reader(eventManagementHost) + sharelink.ReadingsPath,
	}
	Api.ShareLinks = &model.ShareLinkPolicy{
		Tenants: tenants, Key: key, Issuers: sharePeers, Owners: sharePeers, Readings: sharePeers,
	}
	Microservice.Mux().Handle(sharelink.PublicPath, Api.PublicShareHandler(trusted))
	names := make([]string, 0, len(tenants))
	for t := range tenants {
		names = append(names, t)
	}
	sort.Strings(names)
	log.Info().Strs("tenants", names).Str("keyId", key.KeyId()).Msg("Dashboard share links enabled (Preview).")
	return nil
}
