// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"errors"
	"math"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-notification-management/model"
)

// smsPolicy reads the chart's pod-local setting. Older pods see no new instance keys.
func smsPolicy(raw string) (*model.SMSPolicy, error) {
	if raw == "" {
		return nil, nil
	}
	var tenants map[string]map[string]json.RawMessage
	bad := errors.New("DC_SMS_PREVIEW_TENANTS requires tenant tokens with only origin and dailyLimit")
	if json.Unmarshal([]byte(raw), &tenants) != nil || tenants == nil {
		return nil, bad
	}
	if len(tenants) == 0 {
		return nil, nil
	}
	policy := &model.SMSPolicy{Tenants: make(map[string]model.SMSTenant)}
	for id, entry := range tenants {
		var t model.SMSTenant
		if core.ValidateToken(id) != nil || len(entry) != 2 || json.Unmarshal(entry["origin"], &t.Origin) != nil ||
			json.Unmarshal(entry["dailyLimit"], &t.DailyLimit) != nil || t.DailyLimit > math.MaxInt32 {
			return nil, bad
		}
		policy.Tenants[id] = t
		if _, ok := policy.Tenant(id); !ok {
			return nil, bad
		}
	}
	return policy, nil
}
