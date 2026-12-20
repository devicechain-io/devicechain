// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"
)

// ObserveShadowBoot uses only the callout's existing system connection.
// PING discovers addresses. It cannot supply the expected membership.
func (c *CalloutResponder) ObserveShadowBoot(ctx context.Context, look cj.ShadowLook, replicas int) (cj.ShadowBrokerObservation, error) {
	conn := c.renewalBroker
	if conn == nil || !conn.IsConnected() {
		return cj.ShadowBrokerObservation{}, errors.New("restore device-management's system connection and retry")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ids, err := NewCompleteSystemGather(conn, DefaultIssuerPinGatherWindow)(ctx)
	if err != nil {
		return cj.ShadowBrokerObservation{}, fmt.Errorf("restore all broker servers and retry discovery: %w", err)
	}
	return observeShadowServers(ctx, look, replicas, ids, conn.RequestWithContext)
}

type connzRequest func(context.Context, string, []byte) (*nats.Msg, error)

func observeShadowServers(ctx context.Context, look cj.ShadowLook, replicas int, ids []string, request connzRequest) (cj.ShadowBrokerObservation, error) {
	var none cj.ShadowBrokerObservation
	if look.BootID == "" || look.LookID == "" || replicas < 1 || len(ids) != replicas {
		return none, errors.New("incomplete broker membership or boot identity, check the StatefulSet and repeat the census")
	}
	out := cj.ShadowBrokerObservation{BootID: look.BootID, LookID: look.LookID, Servers: make(map[string]cj.ShadowServerObservation)}
	seen := make(map[string]bool)
	for _, id := range ids {
		if !nkeys.IsValidPublicServerKey(id) || seen[id] {
			return none, errors.New("invalid or repeated broker ID, wait for stable membership and retry")
		}
		seen[id] = true
		name, result, err := observeShadowServer(ctx, request, id, cj.CommandDelivery+"/"+look.BootID)
		if err != nil {
			return none, fmt.Errorf("check CONNZ access and connectivity to server %s and retry: %w", id, err)
		}
		if _, exists := out.Servers[name]; exists {
			return none, fmt.Errorf("multiple servers named %s, finish the broker rollout and retry", name)
		}
		out.Servers[name] = result
	}
	return out, nil
}

const (
	connzPage    = 256
	connzOverlap = 32
	connzGaps    = 64 // per server, so steady churn ends in a refusal
)

// observeShadowServer reads every open connection of one server. A connection that stays open
// for the whole walk cannot be missed, whatever else connects or leaves.
//
// Each answer is one snapshot sorted by connection ID, and IDs only grow. When an earlier
// connection leaves, every later one moves down a place, so walking by offset alone can step
// over one. No page count or total shows that. So a page counts only if it starts at or before
// the highest ID already covered; then it holds every open connection from there to its own
// last one. Otherwise step back and read again. The walk ends with a page that reaches the end
// of its own snapshot. This says nothing about messages the server has already accepted.
func observeShadowServer(ctx context.Context, request connzRequest, id, target string) (string, cj.ShadowServerObservation, error) {
	var name string
	var covered uint64
	result := cj.ShadowServerObservation{ID: id, Absent: true}
	for offset, gaps := 0, 0; ; {
		body := fmt.Appendf(nil, `{"offset":%d,"limit":%d,"sort":"cid"}`, offset, connzPage)
		msg, err := request(ctx, "$SYS.REQ.SERVER."+id+".CONNZ", body)
		if err != nil {
			return "", cj.ShadowServerObservation{}, err
		}
		var r struct {
			Server struct{ ID, Name string }
			Error  json.RawMessage
			Data   struct {
				ID                   string `json:"server_id"`
				Total, Offset, Limit *int
				Count                *int `json:"num_connections"`
				Connections          []struct {
					CID  uint64
					Name string
				}
			}
		}
		if msg == nil || json.Unmarshal(msg.Data, &r) != nil || r.Error != nil ||
			r.Server.ID != id || r.Server.Name == "" || r.Data.ID != id {
			return "", cj.ShadowServerObservation{}, errors.New("missing or mismatched server response")
		}
		d := r.Data
		if d.Total == nil || d.Offset == nil || d.Limit == nil || d.Count == nil || d.Connections == nil ||
			*d.Offset != offset || *d.Limit != connzPage || *d.Total < 0 ||
			*d.Count != len(d.Connections) || *d.Count != max(0, min(connzPage, *d.Total-offset)) {
			return "", cj.ShadowServerObservation{}, errors.New("incomplete connection page")
		}
		if name == "" {
			name = r.Server.Name
		} else if name != r.Server.Name {
			return "", cj.ShadowServerObservation{}, errors.New("server name changed during the scan")
		}
		var last uint64
		for _, conn := range d.Connections {
			if conn.CID <= last {
				return "", cj.ShadowServerObservation{}, errors.New("connection page repeated or out of order")
			}
			last = conn.CID
			if conn.Name == target {
				result.Absent = false
			}
		}
		if offset > 0 && (len(d.Connections) == 0 || d.Connections[0].CID > covered) {
			if gaps++; gaps > connzGaps {
				return "", cj.ShadowServerObservation{}, errors.New("connections changed too fast to read them all")
			}
			offset = max(0, min(offset, *d.Total)-connzPage/2)
			continue
		}
		covered = max(covered, last)
		if offset += *d.Count; offset == *d.Total {
			result.Connections = *d.Total
			return name, result, nil
		}
		offset -= connzOverlap
	}
}
