// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import "github.com/devicechain-io/dc-microservice/auth"

func evidenceBearer(validator func() *auth.Validator, policy func() *auth.PlanePolicy) auth.BearerAuth {
	return auth.BearerAuth{
		Plane:  auth.PlaneGraphQL,
		Verify: auth.AccessVerifier(validator),
		Policy: policy,
	}
}
