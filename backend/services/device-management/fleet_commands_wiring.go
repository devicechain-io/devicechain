// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"github.com/rs/zerolog/log"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
)

// wireFleetCommands connects bulk commands to command-delivery. Without it the kind is not offered.
func wireFleetCommands(api *model.Api, infra config.InfrastructureConfiguration, getenv func(string) string) error {
	warn := func(what, msg string) { log.Warn().Str("what", what).Msg(msg) }
	target := fleetPeerURL(infra, getenv("DC_FLEET_COMMANDS_PEER_URL"), "DC_FLEET_COMMANDS_PEER_URL", auth.FleetCommandsCaller, "bulk commands", warn)
	if target == "" {
		return nil
	}
	api.CommandHandoff = model.NewFleetCommandPeer(infra.UserManagement, target)
	return model.RegisterFleetCommands()
}
