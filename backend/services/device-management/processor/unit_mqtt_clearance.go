// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-event-sources/presence"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"
)

// UnitMQTTAuthSettle is the deployed authorization.timeout (5s) plus a 30s margin.
// CONNZ includes sockets bound to APP even while MQTT session setup is still pending.
const UnitMQTTAuthSettle = 5*time.Second + 30*time.Second

// UnitMQTTBrokerCensus reads fresh qualified membership from the ready dc-nats
// StatefulSet and its running containers. User Management's owner-readiness
// census can supply this. Ordinal i names dc-nats-i. Server IDs come from NATS.
type UnitMQTTBrokerCensus func(context.Context) (cj.BrokerGeneration, error)

type mqttReplacementBoundary struct {
	model.ReplacementOwners
	look             func(context.Context) (cj.BrokerPin, error)
	observer, kicker *nats.Conn
	instance         string
}

// WithUnitMQTTClearance joins settled owner sends to the live broker proof.
// look must obtain a fresh pin from the authenticated publisher broker look
// on every call. An enrollment pin read back from storage is insufficient.
func WithUnitMQTTClearance(owners model.ReplacementOwners, look func(context.Context) (cj.BrokerPin, error),
	observer, kicker *nats.Conn, instance string) model.ReplacementBoundary {
	return mqttReplacementBoundary{owners, look, observer, kicker, instance}
}

func (m mqttReplacementBoundary) ClearMQTT(ctx context.Context, b unitswap.Binding, token string, check func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, UnitMQTTAuthSettle+2*time.Minute)
	defer cancel()
	census := func(ctx context.Context) (cj.BrokerGeneration, error) {
		if m.look == nil {
			return cj.BrokerGeneration{}, cj.ErrStoreUnavailable
		}
		pin, err := m.look(ctx)
		if err != nil {
			return cj.BrokerGeneration{}, err
		}
		return pin.Generation()
	}
	err := ClearUnitMQTT(ctx, census, m.observer, m.kicker, m.instance, b.Tenant, token, check)
	if ctx.Err() != nil {
		return fmt.Errorf("restore broker and census responsiveness, then resume replacement: %w", errors.Join(ctx.Err(), err))
	}
	return err
}

// ClearUnitMQTT kicks the outgoing unit and proves absence on every roster member.
// The caller must commit the credential fence before calling, keep it closed through
// the proof, and serialize this operation with replacement and tenant/token reuse.
// Call outside a database transaction with enough deadline for both walks and
// UnitMQTTAuthSettle between them. Observer reads topology, dc_sys issues kicks.
func ClearUnitMQTT(ctx context.Context, census UnitMQTTBrokerCensus, observer, kicker *nats.Conn, instance, tenant, deviceToken string, check func(context.Context) error) error {
	if observer == nil || kicker == nil {
		return errors.New("restore the broker observer and kick connections and resume replacement")
	}
	if check == nil {
		return errors.New("MQTT clearance requires the replacement lock check before it sends a kick")
	}
	kick := func(ctx context.Context, subject string, body []byte) (*nats.Msg, error) {
		// Check after observing the CID. If the lock session ends immediately
		// afterward, the request still names only that already observed socket.
		if err := check(ctx); err != nil {
			return nil, err
		}
		return kicker.RequestWithContext(ctx, subject, body)
	}
	return clearUnitMQTT(ctx, census, observer.RequestWithContext, kick, instance, tenant, deviceToken, UnitMQTTAuthSettle)
}

// unitMQTTRequestBound limits one broker request. The whole clearance holds a database connection
// and the replacement lock, so a stalled broker must cost one request, not the whole deadline.
var unitMQTTRequestBound = 10 * time.Second

func boundedConnz(request connzRequest) connzRequest {
	return func(ctx context.Context, subject string, body []byte) (*nats.Msg, error) {
		ctx, cancel := context.WithTimeout(ctx, unitMQTTRequestBound)
		defer cancel()
		return request(ctx, subject, body)
	}
}

func clearUnitMQTT(ctx context.Context, census UnitMQTTBrokerCensus, request, kick connzRequest, instance, tenant, deviceToken string, settle time.Duration) error {
	request, kick = boundedConnz(request), boundedConnz(kick)
	if _, bounded := ctx.Deadline(); !bounded || census == nil {
		return errors.New("MQTT clearance requires a caller deadline and an independent broker census")
	}
	clientID, err := messaging.DeviceClientID(instance, tenant, deviceToken)
	if err != nil {
		return err
	}
	before, err := census(ctx)
	if err != nil {
		return fmt.Errorf("restore the ready dc-nats StatefulSet census and resume replacement: %w", err)
	}
	before.Ordinals = slices.Clone(before.Ordinals)
	servers, err := unitMQTTTopology(ctx, before, request)
	if err != nil {
		return err
	}
	var kickErrors []error
	if err := scanUnitMQTT(ctx, before, servers, request, clientID, func(id, name string, cid uint64) {
		if err := presence.KickConnection(ctx, kick, id, cid); err != nil {
			kickErrors = append(kickErrors, fmt.Errorf("check kick access to %s and resume replacement: %w", name, err))
		}
	}); err != nil || len(kickErrors) > 0 {
		return errors.Join(append(kickErrors, err)...)
	}
	timer := time.NewTimer(settle)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
	}

	var live []string
	if err := scanUnitMQTT(ctx, before, servers, request, clientID, func(_, name string, _ uint64) {
		if !slices.Contains(live, name) {
			live = append(live, name)
		}
	}); err != nil {
		return err
	}
	current, err := unitMQTTTopology(ctx, before, request)
	if err != nil {
		return err
	}
	if !maps.Equal(servers, current) {
		return errors.New("broker server IDs changed. Wait for dc-nats to stabilize and resume replacement")
	}
	after, err := census(ctx)
	if err != nil {
		return fmt.Errorf("restore the ready dc-nats StatefulSet census and resume replacement: %w", err)
	}
	if before.StatefulSetUID != after.StatefulSetUID || before.Generation != after.Generation ||
		before.Revision != after.Revision || !slices.Equal(before.Ordinals, after.Ordinals) {
		return errors.New("broker pods or containers changed. Wait for dc-nats to stabilize and resume replacement")
	}
	if len(live) != 0 {
		return fmt.Errorf("the outgoing device still has MQTT connections on %s. Check credential disablement and resume replacement", strings.Join(live, ", "))
	}
	return ctx.Err()
}

func unitMQTTTopology(ctx context.Context, roster cj.BrokerGeneration, request connzRequest) (map[string]string, error) {
	if roster.StatefulSetUID == "" || roster.Generation < 1 || roster.Revision == "" || len(roster.Ordinals) == 0 {
		return nil, errors.New("dc-nats has no qualified broker roster. Restore the StatefulSet census and resume replacement")
	}
	pods, servers := map[string]string{}, map[string]string{}
	podUIDs, containers := map[string]bool{}, map[string]bool{}
	var ids, missing []string
	for i, member := range roster.Ordinals {
		name := fmt.Sprintf("dc-nats-%d", i)
		if member.PodUID == "" || member.ContainerID == "" || member.ContainerStartedAt.IsZero() ||
			podUIDs[member.PodUID] || containers[member.ContainerID] {
			return nil, fmt.Errorf("broker identity for %s is incomplete or repeated. Restore the StatefulSet census and resume replacement", name)
		}
		podUIDs[member.PodUID], containers[member.ContainerID] = true, true
		// The fan-out subject accepts an exact server-name filter. Probe every
		// expected name, regardless of the cluster size any broker reports.
		body := fmt.Appendf(nil, `{"server_name":%q,"exact_match":true}`, name)
		qctx, cancel := context.WithTimeout(ctx, DefaultIssuerPinGatherWindow)
		msg, err := request(qctx, issuerPinSysPing, body)
		cancel()
		var r topologyReport
		if err != nil || msg == nil || json.Unmarshal(msg.Data, &r) != nil || r.Error != nil ||
			r.Server.Name != name || r.Server.Metadata["dc_pod_uid"] != member.PodUID ||
			!nkeys.IsValidPublicServerKey(r.Server.ID) || member.ServerID != "" && member.ServerID != r.Server.ID {
			missing = append(missing, name)
			continue
		}
		pods[name], servers[name] = member.PodUID, r.Server.ID
		ids = append(ids, r.Server.ID)
	}
	if len(missing) != 0 {
		return nil, fmt.Errorf("%d of %d brokers answered with the expected identity. Restore %s and resume replacement",
			len(ids), len(roster.Ordinals), strings.Join(missing, ", "))
	}
	mesh, err := directServers(ctx, pods, func(context.Context) ([]string, error) { return ids, nil }, request)
	for name, id := range servers {
		if err != nil || mesh[id] != name {
			return nil, fmt.Errorf("%w. Restore routes among %s and resume replacement", errTopology, strings.Join(slices.Sorted(maps.Keys(pods)), ", "))
		}
	}
	return servers, err
}

func scanUnitMQTT(ctx context.Context, roster cj.BrokerGeneration, servers map[string]string, request connzRequest, clientID string, match func(id, name string, cid uint64)) error {
	var failures []error
	for i, member := range roster.Ordinals {
		name := fmt.Sprintf("dc-nats-%d", i)
		id, qualified := servers[name]
		if !qualified {
			continue // topology has already required every expected member
		}
		matches := map[uint64]bool{}
		got, observation, err := scanOpenConnections(ctx, request, id, natsauth.AppAccount, func(c connzConnection) {
			if messaging.DeviceClientIDMatches(c.MQTTClient, clientID) {
				matches[c.CID] = true
			}
		})
		if err == nil && (got != name || observation.PodUID != member.PodUID) {
			err = errTopology
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("restore CONNZ access to %s and resume replacement: %w", name, err))
			continue
		}
		for cid := range matches {
			match(id, name, cid)
		}
	}
	return errors.Join(failures...)
}
