// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/devicechain-io/dc-microservice/x509trust"
	"github.com/nats-io/jwt/v2"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"
)

// WithRenewalBroker attaches the trusted system-account connection before Start.
func (c *CalloutResponder) WithRenewalBroker(conn *nats.Conn) {
	c.renewalBroker = conn
}

func (c *CalloutResponder) admitRenewal(ctx context.Context, req jwt.AuthorizationRequest, found *model.X509Connect,
	verified *x509trust.Verified, signed string, obs *calloutObs) error {
	conn := c.renewalBroker
	if conn == nil || !conn.IsConnected() || obs.reply == nil ||
		req.ClientInformation.ID == 0 || !nkeys.IsValidPublicServerKey(req.Server.ID) {
		return errors.New("the broker cannot confirm this certificate renewal")
	}
	sub, err := conn.SubscribeSync(natsauth.SysConnectSubject)
	if err != nil {
		return err
	}
	defer sub.Unsubscribe()
	if err := conn.FlushWithContext(ctx); err != nil {
		return err
	}
	// The claims' expiry was signed by the broker and rounded down to a second.
	// Keep the transaction alive through that reply window, even if the lookup
	// deadline ends first. A server with an out-of-bounds deadline cannot renew.
	remaining := time.Until(obs.brokerDeadline)
	if remaining <= 0 || remaining > model.DefaultRevocationResweepAfter {
		return errors.New("invalid certificate renewal admission deadline")
	}
	admissionCtx, cancel := context.WithDeadline(core.WithTenant(c.base, found.Device.TenantId), obs.brokerDeadline)
	defer cancel()
	admission := model.X509Admission{Server: req.Server.ID, Connection: req.ClientInformation.ID, Deadline: obs.brokerDeadline}
	confirmed := false
	err = c.api.CompleteX509Renewal(admissionCtx, found, verified, c.now(), &admission, func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := obs.reply(signed); err != nil {
			return err
		}
		obs.replied = true
		for {
			msg, err := sub.NextMsgWithContext(ctx)
			if err != nil {
				return err
			}
			var event struct {
				Server struct{ ID string }
				Client struct {
					ID   uint64
					MQTT string `json:"client_id"`
					Tags []string
				}
			}
			if json.Unmarshal(msg.Data, &event) == nil && event.Server.ID == admission.Server &&
				event.Client.ID == admission.Connection && event.Client.MQTT == req.ClientInformation.MQTT &&
				slices.Contains(event.Client.Tags, natsauth.X509CredentialTag(found.CredentialId)) {
				confirmed = true
				return nil
			}
		}
	})
	if err == nil && !confirmed {
		return errors.New("certificate renewal finished without broker confirmation")
	}
	return err
}

type renewalBrokerError struct {
	Description string
}

// NewCertificateSessionKicker uses the broker's native kick request. Version
// 1.11 event-sources never sees a credential-scoped kick or a new kick reason.
func NewCertificateSessionKicker(conn *nats.Conn, instance string, gather IssuerPinGather) func(context.Context, model.PendingCertificateRetirementKick) error {
	return func(ctx context.Context, row model.PendingCertificateRetirementKick) error {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		servers, err := gather(ctx)
		if err != nil {
			return err
		}
		if row.ServerId != nil && row.ConnectionId != nil {
			if !slices.Contains(servers, *row.ServerId) {
				return nil // The broker process that owned this connection has gone.
			}
			return kickRenewalConnection(ctx, conn, *row.ServerId, *row.ConnectionId)
		}
		if row.CredentialId == nil {
			return errors.New("certificate session kick has no generation")
		}
		for _, id := range servers {
			if err := kickCredentialSessions(ctx, conn, instance, id, row); err != nil {
				return err
			}
		}
		return nil
	}
}

func kickCredentialSessions(ctx context.Context, conn *nats.Conn, instance, serverID string,
	row model.PendingCertificateRetirementKick) error {
	tag := natsauth.X509CredentialTag(*row.CredentialId)
	offset := 0
	var matched []uint64
	for {
		var reply struct {
			Error *renewalBrokerError
			Data  *struct {
				Total       int
				NumConns    int `json:"num_connections"`
				Connections []struct {
					CID  uint64
					MQTT string `json:"mqtt_client"`
					Tags []string
				}
			}
		}
		subject := fmt.Sprintf("$SYS.REQ.SERVER.%s.CONNZ", serverID)
		body := fmt.Appendf(nil, `{"offset":%d,"limit":1024,"auth":true}`, offset)
		msg, err := conn.RequestWithContext(ctx, subject, body)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(msg.Data, &reply); err != nil {
			return err
		}
		if reply.Error != nil || reply.Data == nil {
			return fmt.Errorf("broker %s did not return a connection inventory", serverID)
		}
		for _, found := range reply.Data.Connections {
			if found.CID == 0 || !slices.Contains(found.Tags, tag) {
				continue
			}
			parts, err := messaging.ParseDeviceClientIDFor(instance, found.MQTT)
			if err == nil && parts.Tenant == row.TenantId && parts.DeviceToken == row.DeviceToken {
				matched = append(matched, found.CID)
			}
		}
		offset += reply.Data.NumConns
		if offset >= reply.Data.Total {
			break
		}
		if reply.Data.NumConns == 0 {
			return fmt.Errorf("broker %s returned an incomplete connection inventory", serverID)
		}
	}
	for _, cid := range matched {
		if err := kickRenewalConnection(ctx, conn, serverID, cid); err != nil {
			return err
		}
	}
	return nil
}

func kickRenewalConnection(ctx context.Context, conn *nats.Conn, serverID string, cid uint64) error {
	if !nkeys.IsValidPublicServerKey(serverID) || cid == 0 {
		return errors.New("certificate session kick has an invalid broker connection")
	}
	body := fmt.Appendf(nil, `{"cid":%d}`, cid)
	msg, err := conn.RequestWithContext(ctx, fmt.Sprintf("$SYS.REQ.SERVER.%s.KICK", serverID), body)
	if err != nil {
		return err
	}
	var reply struct{ Error *renewalBrokerError }
	if err := json.Unmarshal(msg.Data, &reply); err != nil {
		return err
	}
	if reply.Error != nil && !strings.Contains(strings.ToLower(reply.Error.Description), "no such client or leafnode id") {
		return errors.New(reply.Error.Description)
	}
	return nil
}
