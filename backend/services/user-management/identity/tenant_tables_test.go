// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-user-management/internal/iamtest"
)

func init() { sqlitetest.Prepare = iamtest.Tables }
