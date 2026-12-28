// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"net/url"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/rs/zerolog/log"
)

func wireFleetOTA(api *model.Api, infra config.InfrastructureConfiguration, getenv func(string) string) error {
	return wireFleetOTAWarning(api, infra, getenv, func(what, msg string) {
		log.Warn().Str("what", what).Msg(msg)
	})
}

// wireFleetOTAWarning is wireFleetOTA with the warning sink named, so a test can read what an operator
// would be told without swapping the global logger.
func wireFleetOTAWarning(api *model.Api, infra config.InfrastructureConfiguration, getenv func(string) string, warn func(what, msg string)) error {
	raw := getenv("DC_FLEET_OTA_PEER_URL")
	if raw == "" {
		return nil // update-management is not installed: firmware rollouts are not offered, by design.
	}
	target := fleetPeerURL(infra, raw, "DC_FLEET_OTA_PEER_URL", auth.FleetOTACaller, "firmware rollouts", warn)
	if target == "" {
		return nil
	}
	peer := model.NewFleetOTAPeer(infra.UserManagement, target)
	api.OTAHandoff = peer
	api.OTAEligibility = model.FleetOTAEligibilityReader(peer.Seam)
	if getenv("DC_FLEET_OTA_ADMISSION") == "4" {
		return model.RegisterFleetOTA()
	}
	return nil
}

// fleetPeerURL returns the peer's address when it and the caller's credential are usable, or "". Each
// refusal says what is missing and never its value, so an operator can see why the feature is
// unavailable without the log carrying a URL or a credential.
func fleetPeerURL(infra config.InfrastructureConfiguration, raw, variable, caller, feature string, warn func(what, msg string)) string {
	if raw == "" {
		return ""
	}
	target, err := url.Parse(raw)
	if err != nil || target.Hostname() == "" || target.Scheme != "http" || target.User != nil {
		warn(variable, feature+" are unavailable: the peer's address is not a plain http URL with a host and no credentials")
		return ""
	}
	if err := svcclient.BoundMintReady(infra, caller); err != nil {
		warn(caller, feature+" are unavailable: the "+caller+" credential is not mounted or not readable")
		return ""
	}
	return target.String()
}
