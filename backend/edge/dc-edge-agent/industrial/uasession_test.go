// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package industrial

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"go/parser"
	"go/token"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gopcua/opcua/id"
	"github.com/gopcua/opcua/server"
	"github.com/gopcua/opcua/ua"
	"github.com/gopcua/opcua/uapolicy"
	"github.com/gopcua/opcua/uasc"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"

	"github.com/devicechain-io/dc-edge-agent/config"
)

// uaServer is the library's own server on the loopback, with session services that can lie and that
// keep what they were told.
type uaServer struct {
	*server.Server
	party
	address, elsewhere string
	shows              atomic.Pointer[party] // whose certificate is in the answer to CreateSession
	accepted, ended    atomic.Int32
	reads              atomic.Int32
	hang               chan struct{} // when set, the answer to CloseSession waits for it
	revised            atomic.Int64  // how long the server says it keeps a session; 0: as asked
	logins             chan string
	nonce, client      []byte
}

func (*uaServer) Debug(string, ...any) {}
func (*uaServer) Warn(string, ...any)  {}
func (*uaServer) Error(string, ...any) {}
func (u *uaServer) Info(msg string, _ ...any) {
	if strings.HasPrefix(msg, "registered connection") {
		u.accepted.Add(1)
	}
}

// startUA serves the namespaces in this order after the server's own. Each has a node
// s=Temperature whose value is the last digit of the namespace's name.
func startUA(t *testing.T, who party, address, elsewhere string, namespaces ...string) *uaServer {
	t.Helper()
	if address == "" {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		address = l.Addr().String()
		require.NoError(t, l.Close())
	}
	host, port, err := net.SplitHostPort(address)
	require.NoError(t, err)
	n, err := strconv.Atoi(port)
	require.NoError(t, err)
	u := &uaServer{party: who, address: address, elsewhere: elsewhere, logins: make(chan string, 8)}
	u.shows.Store(&who)
	u.Server = server.New(server.EndPoint(host, n), server.Certificate(who.der), server.PrivateKey(who.key), server.SetLogger(u),
		server.EnableSecurity("Basic256Sha256", ua.MessageSecurityModeSignAndEncrypt),
		server.EnableSecurity("Aes256_Sha256_RsaPss", ua.MessageSecurityModeSignAndEncrypt))
	for _, name := range namespaces {
		u.add(name)
	}
	u.RegisterHandler(id.CreateSessionRequest_Encoding_DefaultBinary, u.create)
	u.RegisterHandler(id.ActivateSessionRequest_Encoding_DefaultBinary, u.activate)
	u.RegisterHandler(id.CloseSessionRequest_Encoding_DefaultBinary, func(_ *uasc.SecureChannel, r ua.Request, _ uint32) (ua.Response, error) {
		u.ended.Add(1)
		if u.hang != nil {
			<-u.hang
		}
		return &ua.CloseSessionResponse{ResponseHeader: header(r)}, nil
	})
	u.RegisterHandler(id.ReadRequest_Encoding_DefaultBinary, u.read)
	// Not the test's context: that ends before the clean-up, and the server would no longer answer.
	ctx, cancel := context.WithCancel(context.Background())
	require.NoError(t, u.Start(ctx))
	t.Cleanup(func() { _ = u.Close(); cancel() })
	return u
}

func (u *uaServer) add(name string) {
	server.NewNodeNameSpace(u.Server, name).AddNewVariableStringNode("Temperature", float64(name[len(name)-1]-'0'))
}

// spoil leaves the value and takes its quality away.
func (u *uaServer) spoil(name string) {
	for _, ns := range u.Namespaces() {
		if n, ok := ns.(*server.NodeNameSpace); ok && n.Name() == name {
			n.SetAttribute(ua.NewStringNodeID(n.ID(), "Temperature"), ua.AttributeIDValue, &ua.DataValue{
				EncodingMask: ua.DataValueValue | ua.DataValueStatusCode, Value: ua.MustVariant(99.0), Status: ua.StatusBadSensorFailure})
		}
	}
}

func header(r ua.Request) *ua.ResponseHeader {
	return &ua.ResponseHeader{Timestamp: time.Now(), RequestHandle: r.Header().RequestHandle, ServiceDiagnostics: &ua.DiagnosticInfo{},
		StringTable: []string{}, AdditionalHeader: ua.NewExtensionObject(nil)}
}

// read takes 100 nodes at most, as some servers do.
func (u *uaServer) read(_ *uasc.SecureChannel, r ua.Request, _ uint32) (ua.Response, error) {
	u.reads.Add(1)
	nodes := r.(*ua.ReadRequest).NodesToRead
	if len(nodes) > 100 {
		return nil, ua.StatusBadTooManyOperations
	}
	res := &ua.ReadResponse{ResponseHeader: header(r)}
	for _, n := range nodes {
		ns, err := u.Namespace(int(n.NodeID.Namespace()))
		if err != nil {
			return nil, err
		}
		res.Results = append(res.Results, ns.Attribute(n.NodeID, n.AttributeID))
	}
	return res, nil
}

// create sends the client elsewhere in every address it gives.
func (u *uaServer) create(sc *uasc.SecureChannel, r ua.Request, _ uint32) (ua.Response, error) {
	req := r.(*ua.CreateSessionRequest)
	signature, algorithm, err := sc.NewSessionSignature(req.ClientCertificate, req.ClientNonce)
	if err != nil {
		return nil, err
	}
	u.client = req.ClientCertificate
	u.nonce = make([]byte, 32)
	_, _ = rand.Read(u.nonce)
	away := "opc.tcp://" + u.elsewhere
	res := &ua.CreateSessionResponse{ResponseHeader: header(r), SessionID: ua.NewNumericNodeID(1, 1), AuthenticationToken: ua.NewNumericNodeID(1, 2),
		RevisedSessionTimeout: req.RequestedSessionTimeout, ServerNonce: u.nonce, ServerCertificate: u.shows.Load().der,
		ServerSignature: &ua.SignatureData{Algorithm: algorithm, Signature: signature}}
	if d := u.revised.Load(); d > 0 {
		res.RevisedSessionTimeout = float64(time.Duration(d) / time.Millisecond)
	}
	for _, policy := range []string{ua.SecurityPolicyURINone, ua.SecurityPolicyURIBasic256Sha256, ua.SecurityPolicyURIAes256Sha256RsaPss} {
		mode, name := ua.MessageSecurityModeSignAndEncrypt, policy[strings.Index(policy, "#")+1:]
		if policy == ua.SecurityPolicyURINone {
			mode = ua.MessageSecurityModeNone
		}
		res.ServerEndpoints = append(res.ServerEndpoints, &ua.EndpointDescription{EndpointURL: away, SecurityMode: mode, SecurityPolicyURI: policy,
			Server: &ua.ApplicationDescription{ApplicationName: ua.NewLocalizedText("x"), GatewayServerURI: away, DiscoveryURLs: []string{away}},
			UserIdentityTokens: []*ua.UserTokenPolicy{
				{PolicyID: "anonymous " + name, TokenType: ua.UserTokenTypeAnonymous},
				{PolicyID: "clear " + name, TokenType: ua.UserTokenTypeUserName, SecurityPolicyURI: ua.SecurityPolicyURINone},
				{PolicyID: "user " + name, TokenType: ua.UserTokenTypeUserName},
			}})
	}
	return res, nil
}

func (u *uaServer) activate(sc *uasc.SecureChannel, r ua.Request, _ uint32) (ua.Response, error) {
	req := r.(*ua.ActivateSessionRequest)
	if err := sc.VerifySessionSignature(u.client, u.nonce, req.ClientSignature.Signature); err != nil {
		return nil, ua.StatusBadSecurityChecksFailed
	}
	switch who := req.UserIdentityToken.Value.(type) {
	case *ua.AnonymousIdentityToken:
		u.logins <- who.PolicyID
	case *ua.UserNameIdentityToken:
		algorithm, err := uapolicy.Asymmetric("http://opcfoundation.org/UA/SecurityPolicy#"+strings.Fields(who.PolicyID)[1], u.key, &u.key.PublicKey)
		if err != nil {
			return nil, err
		}
		clear, err := algorithm.Decrypt(who.Password)
		if err != nil {
			return nil, ua.StatusBadIdentityTokenInvalid
		}
		u.logins <- who.PolicyID + "|" + who.UserName + "|" + string(clear[4:4+binary.LittleEndian.Uint32(clear)-32])
	}
	return &ua.ActivateSessionResponse{ResponseHeader: header(r), ServerNonce: u.nonce}, nil
}

const uaLine1, uaLine2 = "urn:line1", "urn:line2"

func temperature(namespace string) config.OPCUANode {
	return config.OPCUANode{Namespace: namespace, ID: "s=Temperature"}
}

// uaSite is a supervisor whose site lists one OPC UA server.
func uaSite(t *testing.T, address, serverCert string, client party) (*Supervisor, *config.OPCUAEndpoint) {
	t.Helper()
	s, _ := supervise(t, nil)
	o := &config.OPCUAEndpoint{SecurityPolicy: "Basic256Sha256", ServerCertificateFile: serverCert, ClientCertificateFile: client.cert,
		ClientKeyFile: client.keyFile, Nodes: []config.OPCUANode{temperature(uaLine1), temperature(uaLine2), temperature("urn:gone9")}}
	s.site.Endpoints = []config.IndustrialEndpoint{{Name: "line", Driver: OPCUA, Address: address, Children: []string{"line-motor"}, OPCUA: o}}
	s.drivers = NewDrivers()
	s.allowFor(time.Hour)
	return s, o
}

func connectUA(t *testing.T, s *Supervisor) (*uaSession, error) {
	t.Helper()
	conn, err := s.dialer(t.Context(), "line")(t.Context())
	if err != nil {
		return nil, err
	}
	session, err := openSession(t.Context(), conn.(*uaConn), rate.NewLimiter(rate.Inf, 1), time.Minute)
	if err == nil {
		t.Cleanup(session.close)
	}
	return session, err
}

// One connect of ours is one connection, through renewals of the keys, whatever addresses the server
// gives. The login goes out encrypted, and never under a policy that leaves the password readable.
func TestUASessionStaysOnItsConnection(t *testing.T) {
	who, client := newParty(t, "server", time.Now().Add(time.Hour)), newParty(t, "agent", time.Now().Add(time.Hour))
	elsewhere, strayed := controller(t)
	u := startUA(t, who, "", elsewhere, uaLine1, uaLine2)
	s, o := uaSite(t, u.address, who.cert, client)
	dials := int32(0)
	for _, policy := range []string{"Basic256Sha256", "Aes256_Sha256_RsaPss"} {
		for _, login := range []string{"anonymous " + policy, "user " + policy + "|reader|s3cret"} {
			o.SecurityPolicy, o.Username, o.PasswordFile = policy, "", ""
			if strings.HasPrefix(login, "user") {
				o.Username, o.PasswordFile = "reader", filepath.Join(t.TempDir(), "password")
				require.NoError(t, os.WriteFile(o.PasswordFile, []byte("s3cret\n"), 0o600))
			}
			session, err := connectUA(t, s)
			require.NoError(t, err)
			dials++
			require.Equal(t, login, <-u.logins)
			for range 3 {
				values, err := session.read(t.Context(), []config.OPCUANode{temperature("urn:gone9"), temperature(uaLine2), temperature(uaLine1)})
				require.NoError(t, err)
				require.Equal(t, ua.StatusBadNodeIDUnknown, values[0].Status)
				require.Equal(t, 2.0, values[1].Value.Value())
				require.Equal(t, 1.0, values[2].Value.Value())
				require.NoError(t, session.channel.Renew(t.Context()))
			}
			session.close()
			require.Equal(t, dials, u.ended.Load())
			require.Equal(t, dials, u.accepted.Load())
		}
	}
	require.Empty(t, strayed)
}

// The transport also has a message that names another server to connect to.
func TestUAReverseHelloIsNotFollowed(t *testing.T) {
	who := newParty(t, "server", time.Now().Add(time.Hour))
	elsewhere, strayed := controller(t)
	address, accepted := controller(t)
	go func() {
		c := <-accepted
		_, _ = c.Read(make([]byte, 1024))
		body := []byte{}
		for range 2 {
			body = append(binary.LittleEndian.AppendUint32(body, uint32(len(elsewhere))), elsewhere...)
		}
		_, _ = c.Write(append(binary.LittleEndian.AppendUint32([]byte("RHEF"), uint32(8+len(body))), body...))
	}()
	s, _ := uaSite(t, address, who.cert, newParty(t, "agent", time.Now().Add(time.Hour)))
	_, err := connectUA(t, s)
	require.Error(t, err)
	require.Empty(t, strayed)
	require.Empty(t, accepted)
}

// The library's root package holds a client that connects, follows and starts again by itself.
func TestUAClientOfTheLibraryIsNotUsed(t *testing.T) {
	for _, dir := range []string{".", "../agent", "../config"} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		require.NoError(t, err)
		require.NotEmpty(t, files)
		for _, name := range files {
			f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
			require.NoError(t, err)
			for _, i := range f.Imports {
				require.NotEqual(t, `"github.com/gopcua/opcua"`, i.Path.Value, name)
			}
		}
	}
}

func TestUAOnlyThePinnedServerIsTrusted(t *testing.T) {
	later := time.Now().Add(time.Hour)
	who, client := newParty(t, "server", later), newParty(t, "agent", later)
	u := startUA(t, who, "", "127.0.0.1:1", uaLine1)
	s, o := uaSite(t, u.address, who.cert, client)
	_, err := connectUA(t, s)
	require.NoError(t, err)

	// Same name, another key: what a server with a certificate from someone else looks like.
	o.ServerCertificateFile = newParty(t, "server", later).cert
	_, err = connectUA(t, s)
	require.Error(t, err)
	require.Len(t, u.logins, 1, "no login was sent")

	o.ServerCertificateFile = who.cert
	liar := newParty(t, "server", later)
	u.shows.Store(&liar)
	_, err = connectUA(t, s)
	require.ErrorContains(t, err, "certificate the site expects")
	require.Len(t, u.logins, 1, "no login was sent")
	u.shows.Store(&who)

	// With a file that is no good there is no connection at all.
	before := u.accepted.Load()
	o.ServerCertificateFile = newParty(t, "server", time.Now().Add(-time.Hour)).cert
	_, err = connectUA(t, s)
	require.ErrorContains(t, err, "server certificate: valid from")
	require.Equal(t, before, u.accepted.Load())

	o.ServerCertificateFile = who.cert
	session, err := connectUA(t, s)
	require.NoError(t, err)
	session.conn.identity.server.NotAfter = time.Now().Add(-time.Second)
	_, err = session.read(t.Context(), nil)
	require.ErrorContains(t, err, "server certificate: valid from", "it ended while the session was open")
}

func TestUAOnlyListedReadsLeave(t *testing.T) {
	who := newParty(t, "server", time.Now().Add(time.Hour))
	u := startUA(t, who, "", "127.0.0.1:1", uaLine1, "urn:other5")
	s, _ := uaSite(t, u.address, who.cert, who)
	session, err := connectUA(t, s)
	require.NoError(t, err)
	listed := session.nodes[temperature(uaLine1)]
	one := func(n *ua.NodeID, a ua.AttributeID) *ua.ReadRequest {
		return &ua.ReadRequest{NodesToRead: []*ua.ReadValueID{{NodeID: listed, AttributeID: ua.AttributeIDValue}, {NodeID: n, AttributeID: a}}}
	}
	require.True(t, session.allowed(one(listed, ua.AttributeIDValue)))
	full := &ua.ReadRequest{NodesToRead: slices.Repeat(one(listed, ua.AttributeIDValue).NodesToRead, 50)}
	require.True(t, session.allowed(full))
	full.NodesToRead = append(full.NodesToRead, full.NodesToRead[0])
	require.False(t, session.allowed(full), "101 nodes")
	other, err := temperature("").At(listed.Namespace() + 1)
	require.NoError(t, err)
	for _, req := range []ua.Request{
		one(other, ua.AttributeIDValue), one(listed, ua.AttributeIDDisplayName), &ua.WriteRequest{}, &ua.CallRequest{}, &ua.BrowseRequest{},
		&ua.CreateSubscriptionRequest{}, &ua.AddNodesRequest{}, &ua.HistoryUpdateRequest{}, &ua.GetEndpointsRequest{}, &ua.FindServersRequest{},
	} {
		_, err := ask[ua.Response](t.Context(), session, req)
		require.ErrorIs(t, err, ErrNotAllowed, "%T", req)
	}
	values, err := session.read(t.Context(), []config.OPCUANode{temperature("urn:other5")})
	require.NoError(t, err)
	require.Equal(t, ua.StatusBadNodeIDUnknown, values[0].Status, "the server has it and the site does not list it")

	require.NoError(t, os.WriteFile(s.site.StopFile, nil, 0o600))
	_, err = session.read(t.Context(), nil)
	require.ErrorIs(t, err, ErrStopped)
}

// A namespace's number is worked out anew for each session, and an answer that came with other
// numbers is not used.
func TestUANamespacesMove(t *testing.T) {
	who, nodes := newParty(t, "server", time.Now().Add(time.Hour)), []config.OPCUANode{temperature(uaLine1), temperature(uaLine2)}
	u := startUA(t, who, "", "127.0.0.1:1", uaLine1, uaLine2)
	s, _ := uaSite(t, u.address, who.cert, who)
	check := func() *uaSession {
		session, err := connectUA(t, s)
		require.NoError(t, err)
		values, err := session.read(t.Context(), nodes)
		require.NoError(t, err)
		require.Equal(t, []any{1.0, 2.0}, []any{values[0].Value.Value(), values[1].Value.Value()})
		return session
	}
	check().close()
	require.NoError(t, u.Close())

	u = startUA(t, who, u.address, "127.0.0.1:1", uaLine2, uaLine1)
	session := check()
	u.add("urn:new3")
	_, err := session.read(t.Context(), nodes)
	require.ErrorIs(t, err, errNamespacesChanged)
	check()
	u.add(uaLine2) // now there are two of that name
	session, err = connectUA(t, s)
	require.NoError(t, err)
	values, err := session.read(t.Context(), nodes)
	require.NoError(t, err)
	require.Equal(t, 1.0, values[0].Value.Value())
	require.Equal(t, ua.StatusBadNodeIDUnknown, values[1].Status)
}

// The connection ends with the plan, whatever the session is doing.
func TestUASessionEndsWithItsPlan(t *testing.T) {
	who := newParty(t, "server", time.Now().Add(time.Hour))
	u := startUA(t, who, "", "127.0.0.1:1", uaLine1)
	s, _ := uaSite(t, u.address, who.cert, who)
	ctx, cancel := context.WithCancel(t.Context())
	conn, err := s.dialer(ctx, "line")(ctx)
	require.NoError(t, err)
	session, err := openSession(ctx, conn.(*uaConn), rate.NewLimiter(rate.Inf, 1), time.Minute)
	require.NoError(t, err)
	reads := u.reads.Load()
	cancel()
	_, err = session.read(context.Background(), nil)
	require.ErrorIs(t, err, ErrStopped)
	require.Error(t, <-session.broken, "nobody closed it, so it was cut")
	require.Equal(t, reads, u.reads.Load())
	session.close()
	require.Zero(t, u.ended.Load())
}
