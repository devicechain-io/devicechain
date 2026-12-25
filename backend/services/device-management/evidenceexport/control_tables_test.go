// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package evidenceexport

import (
	"github.com/devicechain-io/dc-microservice/controljournal/controltest"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
)

func init() { sqlitetest.Prepare = controltest.Tables }
