// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"

	nats "github.com/nats-io/nats.go"

	"github.com/devicechain-io/dc-microservice/core"
)

// GatewayReportsSubject carries a child's configuration reports through its gateway.
func GatewayReportsSubject(instanceId, tenant, gateway, child string) string {
	return GatewayDeviceSubject(instanceId, tenant, gateway, child, SegmentReports)
}

// GatewayDesiredSubject carries a child's configuration revision through its gateway.
func GatewayDesiredSubject(instanceId, tenant, gateway, child string) string {
	return GatewayDeviceSubject(instanceId, tenant, gateway, child, SegmentDesired)
}

func GatewayReportsWildcard(instanceId string) string {
	return GatewayReportsSubject(instanceId, "*", "*", "*")
}

func GatewayDesiredWildcard(instanceId string) string {
	return GatewayDesiredSubject(instanceId, "*", "*", "*")
}

// ParseGatewayReportSubject identifies the reporting gateway and its claimed child.
// The broker authenticates the gateway. The caller must verify the assignment.
func ParseGatewayReportSubject(instanceId, subject string) (tenant, gateway, child string, ok bool) {
	tenant, ok = ParseTenantFromSubject(subject)
	gateway, child, valid := ParseGatewayChildSubject(subject, SegmentReports)
	if !ok || !valid || !validGatewayRoute(instanceId, tenant, gateway, child) ||
		subject != GatewayReportsSubject(instanceId, tenant, gateway, child) {
		return "", "", "", false
	}
	return tenant, gateway, child, true
}

// MatchesGatewayDesiredSubject checks the concrete destination even when the
// subscription covers all children of this gateway.
func MatchesGatewayDesiredSubject(subject, instanceId, tenant, gateway, child string) bool {
	return validGatewayRoute(instanceId, tenant, gateway, child) &&
		subject == GatewayDesiredSubject(instanceId, tenant, gateway, child)
}

func validGatewayRoute(instanceId, tenant, gateway, child string) bool {
	for _, token := range []string{instanceId, tenant, gateway, child} {
		if core.ValidateToken(token) != nil {
			return false
		}
	}
	return gateway != child
}

// SubscribeGatewayReports distributes live child reports across the area's replicas.
// The agent must retry until a committed result is confirmed.
func SubscribeGatewayReports(nc *nats.Conn, instanceId, area string,
	handle func(ctx context.Context, subject string, body []byte)) error {
	return subscribeOnce(nc, GatewayReportsWildcard(instanceId), area+"-gateway-reports", handle)
}
