// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package admin

import (
	"context"

	"github.com/devicechain-io/dc-microservice/rdb"
)

// withCleanHandoff stands in for Command Delivery, which an enforcing build asks to
// initialize a tenant's history before the tenant opens. A build that does not enforce
// never calls it.
func withCleanHandoff(s *Service) *Service {
	s.SetTenantCreationInitializer(func(context.Context, string, uint) (rdb.EvidencePlacement, error) {
		return rdb.EvidencePlacement{Known: true}, nil
	})
	return s
}
