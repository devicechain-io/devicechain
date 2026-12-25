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
	// Each refusal below says what is missing and never its value, so an operator can see why firmware
	// rollouts are unavailable without the log carrying a URL or a credential.
	target, err := url.Parse(raw)
	if err != nil || target.Hostname() == "" || target.Scheme != "http" || target.User != nil {
		warn("DC_FLEET_OTA_PEER_URL", "firmware rollouts are unavailable: the update-management address is not a plain http URL with a host and no credentials")
		return nil
	}
	if err := svcclient.BoundMintReady(infra, auth.FleetOTACaller); err != nil {
		warn(auth.FleetOTACaller, "firmware rollouts are unavailable: the fleet-ota credential is not mounted or not readable")
		return nil
	}
	peer := model.NewFleetOTAPeer(infra.UserManagement, target.String())
	api.OTAHandoff = peer
	api.OTAEligibility = model.FleetOTAEligibilityReader(peer.Seam)
	if getenv("DC_FLEET_OTA_ADMISSION") == "4" {
		return model.RegisterFleetOTA()
	}
	return nil
}
