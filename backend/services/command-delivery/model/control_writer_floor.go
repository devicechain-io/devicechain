// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import "github.com/devicechain-io/dc-microservice/controljournal"

// ControlWriterFloor registers qualified command-delivery writers and raises the
// floor. Nothing calls it while enforcement is compiled off; the upgrade switch-on
// is its caller, once serving logins are distinct from the owner's.
var ControlWriterFloor = controljournal.WriterFloor{Schema: "command-delivery", Check: CheckControlWriterAdmission}
