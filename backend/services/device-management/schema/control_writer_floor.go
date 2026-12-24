// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import "github.com/devicechain-io/dc-microservice/controljournal"

// ControlWriterFloor registers qualified device-management writers and raises
// the floor. Nothing calls it while enforcement is compiled off; the upgrade
// switch-on is its caller, once serving logins are distinct from the owner's.
var ControlWriterFloor = controljournal.WriterFloor{Schema: "device-management", Check: CheckControlWriterAdmission}
