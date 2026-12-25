// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import "github.com/devicechain-io/dc-microservice/controljournal"

// ControlWriterFloor registers the qualified command-delivery writers and raises the floor. Every start
// of the service does it, after its migrations (main.go, RdbSpec.AfterMigrations).
var ControlWriterFloor = controljournal.WriterFloor{Schema: "command-delivery", Check: checkRaisableWriters}
