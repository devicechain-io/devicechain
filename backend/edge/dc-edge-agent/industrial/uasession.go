// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package industrial

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"slices"
	"time"

	"github.com/gopcua/opcua/id"
	"github.com/gopcua/opcua/ua"
	"github.com/gopcua/opcua/uacp"
	"github.com/gopcua/opcua/uapolicy"
	"github.com/gopcua/opcua/uasc"
	"golang.org/x/time/rate"

	"github.com/devicechain-io/dc-edge-agent/config"
)

const (
	uaTimeout     = 5 * time.Second
	uaKeyLifetime = time.Hour
	// uaCloseTime is how long a session has to be closed when its plan has ended. Then the
	// connection is cut. A server keeps a session that was not closed until it times out.
	uaCloseTime = time.Second
	// maxReadNodes is the most points in one request. With the namespaces that makes 100 nodes,
	// which is where some servers draw the line.
	maxReadNodes = 99
)

var errNamespacesChanged = errors.New("the server's namespaces changed")

// uaConn is one connection to an OPC UA server, with what the site said about that server.
type uaConn struct {
	*net.TCPConn
	endpoint *config.IndustrialEndpoint
	identity *uaIdentity
	may      func() error
	unlink   func() bool
}

func (c *uaConn) Close() error {
	c.unlink()
	return c.TCPConn.Close()
}

// uaSession is an encrypted session on one connection. It lives and dies with that connection.
//
// It is built from the library's lower layers on purpose. The library's own client opens
// connections by itself and starts again by itself; these layers only use the connection they are
// given, for renewing keys too. So nothing a server says can lead to another connection.
type uaSession struct {
	conn    *uaConn
	channel *uasc.SecureChannel
	limit   *rate.Limiter
	// broken has a value once the connection or a renewal of its keys failed.
	broken chan error
	token  *ua.NodeID
	// revised is how long the server keeps the session without a request.
	revised    time.Duration
	namespaces []string
	nodes      map[config.OPCUANode]*ua.NodeID
}

// openSession takes the connection over: it is closed when this fails or the session is closed.
func openSession(ctx context.Context, conn *uaConn, limit *rate.Limiter, idle time.Duration) (_ *uaSession, err error) {
	s := &uaSession{conn: conn, limit: limit, broken: make(chan error, 1)}
	defer func() {
		if err != nil {
			s.close()
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, 2*uaTimeout)
	defer cancel()
	who, policy := conn.identity, config.OPCUAPolicies[conn.endpoint.OPCUA.SecurityPolicy]
	url := "opc.tcp://" + conn.endpoint.Address + conn.endpoint.OPCUA.Path
	transport, err := uacp.NewConn(conn.TCPConn, nil)
	if err != nil {
		return nil, err
	}
	if err = transport.Handshake(ctx, url); err != nil {
		return nil, err
	}
	s.channel, err = uasc.NewSecureChannel(url, transport, &uasc.Config{
		SecurityPolicyURI: policy,
		SecurityMode:      ua.MessageSecurityModeSignAndEncrypt,
		Certificate:       slices.Clip(who.client.Raw),
		LocalKey:          who.key,
		// The channel is encrypted for this certificate and takes no answer signed by another.
		RemoteCertificate: slices.Clip(who.server.Raw),
		Thumbprint:        uapolicy.Thumbprint(who.server.Raw),
		Lifetime:          uint32(uaKeyLifetime / time.Millisecond),
		RequestTimeout:    uaTimeout,
	}, s.broken)
	if err != nil {
		return nil, err
	}
	if err = s.channel.Open(ctx); err != nil {
		return nil, fmt.Errorf("secure channel: %w", err)
	}
	if err = s.logIn(ctx, url, policy, idle); err != nil {
		return nil, fmt.Errorf("session: %w", err)
	}
	if s.namespaces, _, err = s.request(ctx, nil); err != nil {
		return nil, err
	}
	s.nodes = map[config.OPCUANode]*ua.NodeID{}
	for _, n := range conn.endpoint.OPCUA.Nodes {
		// A name the server lists twice, or not at all, leaves its nodes without an address.
		at := slices.Index(s.namespaces, n.Namespace)
		if at < 0 || at > 1<<16-1 || slices.Contains(s.namespaces[at+1:], n.Namespace) {
			continue
		}
		if s.nodes[n], err = n.At(uint16(at)); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *uaSession) logIn(ctx context.Context, url, policy string, idle time.Duration) error {
	who := s.conn.identity
	nonce := make([]byte, 32)
	_, _ = rand.Read(nonce) // never fails
	created, err := ask[*ua.CreateSessionResponse](ctx, s, &ua.CreateSessionRequest{
		ClientDescription: &ua.ApplicationDescription{
			ApplicationURI:  who.client.URIs[0].String(),
			ProductURI:      "urn:devicechain:edge-agent",
			ApplicationName: ua.NewLocalizedText("DeviceChain edge agent"),
			ApplicationType: ua.ApplicationTypeClient,
		},
		EndpointURL:             url,
		SessionName:             "DeviceChain " + s.conn.endpoint.Name,
		ClientNonce:             nonce,
		ClientCertificate:       slices.Clip(who.client.Raw),
		RequestedSessionTimeout: float64(idle / time.Millisecond),
	})
	if err != nil {
		return err
	}
	leaf, err := uapolicy.ParseCertificate(created.ServerCertificate)
	if err != nil || !leaf.Equal(who.server) || created.ServerSignature == nil {
		return errors.New("the server does not show the certificate the site expects")
	}
	if err := s.channel.VerifySessionSignature(who.server.Raw, nonce, created.ServerSignature.Signature); err != nil {
		return err
	}
	s.token = created.AuthenticationToken
	if ms := created.RevisedSessionTimeout; ms > 0 { // not for NaN
		s.revised = time.Duration(min(ms, float64(time.Hour/time.Millisecond))) * time.Millisecond
	}

	user, err := s.user(created, policy)
	if err != nil {
		return err
	}
	signature, algorithm, err := s.channel.NewSessionSignature(slices.Clip(who.server.Raw), created.ServerNonce)
	if err != nil {
		return err
	}
	_, err = ask[*ua.ActivateSessionResponse](ctx, s, &ua.ActivateSessionRequest{
		ClientSignature:    &ua.SignatureData{Algorithm: algorithm, Signature: signature},
		UserIdentityToken:  ua.NewExtensionObject(user),
		UserTokenSignature: &ua.SignatureData{},
	})
	return err
}

// user builds the login. The one thing taken from the server's list of endpoints is what it calls
// this kind of login; the addresses in that list are not looked at.
func (s *uaSession) user(created *ua.CreateSessionResponse, policy string) (any, error) {
	who, name := s.conn.identity, s.conn.endpoint.OPCUA.Username
	want := ua.UserTokenTypeAnonymous
	if name != "" {
		want = ua.UserTokenTypeUserName
	}
	for _, e := range created.ServerEndpoints {
		if e == nil || e.SecurityMode != ua.MessageSecurityModeSignAndEncrypt || e.SecurityPolicyURI != policy {
			continue
		}
		for _, t := range e.UserIdentityTokens {
			switch {
			case t == nil || t.TokenType != want:
			case name == "":
				return &ua.AnonymousIdentityToken{PolicyID: t.PolicyID}, nil
			case t.SecurityPolicyURI == "" || t.SecurityPolicyURI == policy:
				secret, algorithm, err := s.channel.EncryptUserPassword(policy, who.password, who.server.Raw, created.ServerNonce)
				return &ua.UserNameIdentityToken{PolicyID: t.PolicyID, UserName: name, Password: secret, EncryptionAlgorithm: algorithm}, err
			}
		}
	}
	return nil, errors.New("the server does not offer this kind of login with this security policy")
}

// read asks for the nodes and, in the same request, for the server's namespaces. If those are not
// the ones the addresses were worked out with, none of the answers can be trusted to be the node
// that was meant. A node without an address gets a Bad answer and is not asked for.
func (s *uaSession) read(ctx context.Context, nodes []config.OPCUANode) ([]*ua.DataValue, error) {
	values := make([]*ua.DataValue, len(nodes))
	wanted, places := []*ua.NodeID{}, []int{}
	for i, n := range nodes {
		if at := s.nodes[n]; at != nil {
			wanted, places = append(wanted, at), append(places, i)
		} else {
			values[i] = &ua.DataValue{Status: ua.StatusBadNodeIDUnknown}
		}
	}
	namespaces, answers, err := s.request(ctx, wanted)
	if err != nil {
		return nil, err
	}
	if !slices.Equal(namespaces, s.namespaces) {
		return nil, errNamespacesChanged
	}
	for i, place := range places {
		values[place] = answers[i]
	}
	return values, nil
}

var namespaceArray = ua.NewNumericNodeID(0, id.Server_NamespaceArray)

func (s *uaSession) request(ctx context.Context, nodes []*ua.NodeID) (namespaces []string, values []*ua.DataValue, err error) {
	req := &ua.ReadRequest{TimestampsToReturn: ua.TimestampsToReturnNeither} // MaxAge 0: no old value from a cache
	for _, n := range append([]*ua.NodeID{namespaceArray}, nodes...) {
		req.NodesToRead = append(req.NodesToRead, &ua.ReadValueID{NodeID: n, AttributeID: ua.AttributeIDValue, DataEncoding: &ua.QualifiedName{}})
	}
	if err := s.limit.Wait(ctx); err != nil {
		return nil, nil, err
	}
	res, err := ask[*ua.ReadResponse](ctx, s, req)
	if err != nil {
		return nil, nil, err
	}
	if len(res.Results) != len(req.NodesToRead) || slices.Contains(res.Results, nil) {
		return nil, nil, errors.New("the server did not answer for each node")
	}
	first := res.Results[0]
	if first.Status == ua.StatusOK && first.Value != nil {
		namespaces, _ = first.Value.Value().([]string)
	}
	if len(namespaces) == 0 {
		return nil, nil, errors.New("the server does not list its namespaces")
	}
	return namespaces, res.Results[1:], nil
}

// ask is the only way a request leaves. Permission is looked up for each one, except to close the
// session: that asks nothing of the equipment, and has to work when permission has ended.
func ask[T ua.Response](ctx context.Context, s *uaSession, req ua.Request) (answer T, err error) {
	if !s.allowed(req) {
		return answer, ErrNotAllowed
	}
	if _, closing := req.(*ua.CloseSessionRequest); !closing {
		if err := s.conn.may(); err != nil {
			return answer, err
		}
		if err := s.conn.identity.valid(time.Now()); err != nil {
			return answer, err
		}
	}
	err = s.channel.SendRequest(ctx, req, s.token, func(res ua.Response) error {
		var ok bool
		if answer, ok = res.(T); !ok {
			return fmt.Errorf("the server answered %T with %T", req, res)
		}
		return nil
	})
	return answer, err
}

// allowed lets a session begin and end, and lets values be read of the nodes on the site's list.
// Everything else OPC UA can do, writing and calling methods above all, stays here.
func (s *uaSession) allowed(req ua.Request) bool {
	switch r := req.(type) {
	case *ua.CreateSessionRequest, *ua.ActivateSessionRequest, *ua.CloseSessionRequest:
		return true
	case *ua.ReadRequest:
		return len(r.NodesToRead) <= 1+maxReadNodes && !slices.ContainsFunc(r.NodesToRead, func(v *ua.ReadValueID) bool {
			return v.AttributeID != ua.AttributeIDValue || v.NodeID.String() != namespaceArray.String() && !s.onList(v.NodeID)
		})
	}
	return false
}

func (s *uaSession) onList(at *ua.NodeID) bool {
	for _, n := range s.nodes {
		if n.String() == at.String() {
			return true
		}
	}
	return false
}

// close lets the server forget the session, when there is still a connection to say so on.
func (s *uaSession) close() {
	if s.token != nil {
		ctx, cancel := context.WithTimeout(context.Background(), uaCloseTime)
		_, _ = ask[*ua.CloseSessionResponse](ctx, s, &ua.CloseSessionRequest{DeleteSubscriptions: true})
		cancel()
	}
	if s.channel != nil {
		_ = s.channel.Close()
	}
	_ = s.conn.Close()
}
