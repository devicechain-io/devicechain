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

// notServedLimits are the core/intent limit constants deliberately not served, each with why. Every
// limit an author can meet is served; what is listed here is derived from one that is.
var notServedLimits = map[string]string{
	"MaxMemberSetSize": "defined as MaxDevicesPerIntent, which is served: the bound on an encoded " +
		"member set, which a completed walk can never exceed, not a limit an author meets",
}
