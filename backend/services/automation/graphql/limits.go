// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import "github.com/devicechain-io/dc-microservice/intent"

// limitFields maps every served AutomationLimits field to the core/intent constant it serves.
//
// 🔴 EVERY VALUE IS A REFERENCE TO THE CONSTANT, NEVER A NUMBER. A limit served as a literal reads
// correctly on the day it is written and silently disagrees with the compiler the first time the
// constant moves. TestLimitFieldsServeTheirConstants parses this file and refuses a value that is
// anything but intent.<Name> for the field's own name, and TestEveryIntentLimitIsServed refuses a
// Max*, Min* or *Percent constant in core/intent that is neither here nor in notServedLimits.
var limitFields = map[string]int64{
	"maxIntentsPerTenant":          intent.MaxIntentsPerTenant,
	"maxDevicesPerIntent":          intent.MaxDevicesPerIntent,
	"minIntervalSeconds":           intent.MinIntervalSeconds,
	"maxIntervalSeconds":           intent.MaxIntervalSeconds,
	"maxLinesPerReconcile":         intent.MaxLinesPerReconcile,
	"maxActuationsPerDevicePerDay": intent.MaxActuationsPerDevicePerDay,
	"maxManualDwellSeconds":        intent.MaxManualDwellSeconds,
	"maxSpecBytes":                 intent.MaxSpecBytes,
	"maxTokenLen":                  intent.MaxTokenLen,
	"maxIntentValueBytes":          intent.MaxIntentValueBytes,
	"maxObservedDevicesPerTenant":  intent.MaxObservedDevicesPerTenant,
	"evaluationDutyCyclePercent":   intent.EvaluationDutyCyclePercent,
	"maxChunkBytes":                intent.MaxChunkBytes,
}

// notServedLimits lists internal compatibility bounds. The served maxDevicesPerIntent
// reports the ceiling at which this build admits specs.
var notServedLimits = map[string]string{
	"MaxCompatibleDevicesPerIntent": "bounds compatibility for stored specs and seam observations",
	"MaxMemberSetSize":              "bounds the encoded member sets a completed walk can store",
}
