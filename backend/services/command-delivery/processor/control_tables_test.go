// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"github.com/devicechain-io/dc-command-delivery/internal/cdtest"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
)

func init() { sqlitetest.Prepare = cdtest.Tables }
