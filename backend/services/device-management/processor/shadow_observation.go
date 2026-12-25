// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"
)

// WithPublisherObserver attaches the dedicated observer before Start. The
// presence and renewal login must never be used to inspect topology.
func (c *CalloutResponder) WithPublisherObserver(conn *nats.Conn) {
	c.publisherObserver = conn
}

// ObserveShadowBoot uses only the census observer.
// PING discovers addresses. It cannot supply the expected membership.
func (c *CalloutResponder) ObserveShadowBoot(ctx context.Context, look cj.ShadowLook, pods map[string]string) (cj.ShadowBrokerObservation, error) {
	conn := c.publisherObserver
	if conn == nil || !conn.IsConnected() {
		return cj.ShadowBrokerObservation{}, errors.New("restore the publisher observer connection and retry")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return scanShadowBrokers(ctx, look, pods, NewCompleteSystemGather(conn, DefaultIssuerPinGatherWindow), conn.RequestWithContext)
}

var errTopology = errors.New("broker topology or pod identity could not be qualified")

// ObservePublisherBrokers shares the clearance topology scan. Enrolment can
// run with a connected publisher, so only an Absent look claims CONNZ absence.
func (c *CalloutResponder) ObservePublisherBrokers(ctx context.Context, q cj.PublisherBrokerLook) (cj.ShadowBrokerObservation, error) {
	if q.Absent {
		return c.ObserveShadowBoot(ctx, q.Look, q.Pods)
	}
	conn := c.publisherObserver
	if conn == nil || !conn.IsConnected() {
		return cj.ShadowBrokerObservation{}, cj.ErrStoreUnavailable
	}
	members, err := directServers(ctx, q.Pods, NewCompleteSystemGather(conn, DefaultIssuerPinGatherWindow), conn.RequestWithContext)
	if err != nil || ctx.Err() != nil {
		return cj.ShadowBrokerObservation{}, cj.ErrStoreUnavailable
	}
	out := cj.ShadowBrokerObservation{BootID: q.Look.BootID, LookID: q.Look.LookID, Direct: true,
		Servers: make(map[string]cj.ShadowServerObservation, len(members))}
	for id, name := range members {
		out.Servers[name] = cj.ShadowServerObservation{ID: id, PodUID: q.Pods[name]}
	}
	return out, nil
}

func scanShadowBrokers(ctx context.Context, look cj.ShadowLook, pods map[string]string, gather IssuerPinGather, request connzRequest) (cj.ShadowBrokerObservation, error) {
	var none cj.ShadowBrokerObservation
	before, err := directServers(ctx, pods, gather, request)
	if err != nil {
		return none, err
	}
	ids := make([]string, 0, len(before))
	for id := range before {
		ids = append(ids, id)
	}
	result, err := observeShadowServers(ctx, look, len(pods), ids, request)
	if err != nil {
		return none, err
	}
	after, err := directServers(ctx, pods, gather, request)
	if err != nil || !maps.Equal(before, after) || ctx.Err() != nil {
		return none, errTopology
	}
	for name, s := range result.Servers {
		if before[s.ID] != name || pods[name] != s.PodUID {
			return none, errTopology
		}
	}
	result.Direct = true
	if err := result.Check(look, pods); err != nil {
		return none, err
	}
	return result, nil
}

type topologyReport struct {
	Server struct {
		ID, Name string
		Metadata map[string]string
	}
	Error json.RawMessage
	Data  struct {
		ID        string `json:"server_id"`
		Leafnodes *int
		Leafs     []json.RawMessage
		Name      string
		Inbound   map[string]json.RawMessage `json:"inbound_gateways"`
		Outbound  map[string]json.RawMessage `json:"outbound_gateways"`
		Count     *int                       `json:"num_routes"`
		Routes    []struct {
			ID   string `json:"remote_id"`
			Name string `json:"remote_name"`
		}
	}
}

// PING supplies addresses only. Require a full mesh of expected peers
// (pooled routes can repeat), no gateways and no leaf connections.
func directServers(ctx context.Context, pods map[string]string, gather IssuerPinGather, request connzRequest) (map[string]string, error) {
	ids, err := gather(ctx)
	if err != nil || len(ids) == 0 || len(ids) != len(pods) {
		return nil, errTopology
	}
	members := map[string]string{}
	routes := map[string]topologyReport{}
	for _, id := range ids {
		if !nkeys.IsValidPublicServerKey(id) || members[id] != "" {
			return nil, errTopology
		}
		for _, kind := range []string{"LEAFZ", "GATEWAYZ", "ROUTEZ"} {
			msg, err := request(ctx, "$SYS.REQ.SERVER."+id+"."+kind, []byte("{}"))
			var r topologyReport
			if err != nil || msg == nil || json.Unmarshal(msg.Data, &r) != nil || r.Error != nil || r.Server.ID != id || r.Data.ID != id ||
				r.Server.Name == "" || pods[r.Server.Name] == "" || pods[r.Server.Name] != r.Server.Metadata["dc_pod_uid"] ||
				(members[id] != "" && members[id] != r.Server.Name) {
				return nil, errTopology
			}
			members[id] = r.Server.Name
			d := r.Data
			switch kind {
			case "LEAFZ":
				if d.Leafnodes == nil || *d.Leafnodes != 0 || d.Leafs == nil || len(d.Leafs) != 0 {
					return nil, errTopology
				}
			case "GATEWAYZ":
				if d.Name != "" || d.Inbound == nil || d.Outbound == nil || len(d.Inbound)+len(d.Outbound) != 0 {
					return nil, errTopology
				}
			case "ROUTEZ":
				if d.Count == nil || d.Routes == nil || *d.Count != len(d.Routes) {
					return nil, errTopology
				}
				routes[id] = r
			}
		}
	}
	for id, r := range routes {
		peers := map[string]bool{}
		for _, peer := range r.Data.Routes {
			if peer.ID == id || peer.Name == "" || members[peer.ID] != peer.Name {
				return nil, errTopology
			}
			peers[peer.ID] = true
		}
		if len(peers) != len(ids)-1 {
			return nil, errTopology
		}
	}
	return members, nil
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

type connzConnection struct {
	CID        uint64
	Name       string
	MQTTClient string `json:"mqtt_client"`
}

func observeShadowServer(ctx context.Context, request connzRequest, id, target string) (string, cj.ShadowServerObservation, error) {
	found := false
	name, result, err := scanOpenConnections(ctx, request, id, "", func(c connzConnection) {
		found = found || c.Name == target
	})
	result.Absent = err == nil && !found
	return name, result, err
}

// scanOpenConnections reads every open connection in the selected account (or all accounts). A connection that stays open
// for the whole walk cannot be missed, whatever else connects or leaves.
//
// Each answer is one snapshot sorted by connection ID, and IDs only grow. When an earlier
// connection leaves, every later one moves down a place, so walking by offset alone can step
// over one. No page count or total shows that. So a page counts only if it starts at or before
// the highest ID already covered; then it holds every open connection from there to its own
// last one. Otherwise step back and read again. The walk ends with a page that reaches the end
// of its own snapshot. This says nothing about messages the server has already accepted.
func scanOpenConnections(ctx context.Context, request connzRequest, id, account string, visit func(connzConnection)) (string, cj.ShadowServerObservation, error) {
	var name string
	var covered uint64
	result := cj.ShadowServerObservation{ID: id}
	for offset, gaps := 0, 0; ; {
		body := fmt.Appendf(nil, `{"offset":%d,"limit":%d,"sort":"cid","acc":%q}`, offset, connzPage, account)
		msg, err := request(ctx, "$SYS.REQ.SERVER."+id+".CONNZ", body)
		if err != nil {
			return "", cj.ShadowServerObservation{}, err
		}
		var r struct {
			Server struct {
				ID, Name string
				Metadata map[string]string
			}
			Error json.RawMessage
			Data  struct {
				ID                   string `json:"server_id"`
				Total, Offset, Limit *int
				Count                *int `json:"num_connections"`
				Connections          []connzConnection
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
		uid := r.Server.Metadata["dc_pod_uid"]
		if uid == "" || (name != "" && result.PodUID != uid) {
			return "", cj.ShadowServerObservation{}, errTopology
		}
		if name == "" {
			result.PodUID = uid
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
			visit(conn)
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
