// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import "github.com/devicechain-io/dc-microservice/controljournal"

// ControlWriterFloor registers the qualified device-management writers and raises the floor. Every start
// of the service does it, after its migrations (main.go, RdbSpec.AfterMigrations).
var ControlWriterFloor = controljournal.WriterFloor{Schema: "device-management", Check: checkRaisableWriters}
