// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package downlink

import (
	"fmt"

	"github.com/devicechain-io/dc-microservice/cmddownlink"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/plgd-dev/go-coap/v3/mux"
	"github.com/plgd-dev/go-coap/v3/udp"
)

// deviceSession is a real go-coap connection to a port nothing serves. An enforcing build
// prepares each command's datagrams on the concrete connection type before it asks for the
// confirmation, which fakeConn cannot stand in for. Nothing is written to it: these tests'
// executors do no I/O.
var deviceSession = func() mux.Conn {
	conn, err := udp.Dial("127.0.0.1:9")
	if err != nil {
		panic(err)
	}
	return conn
}()

// sessionFor answers a lookup whose test only needs some live session.
func sessionFor(conn mux.Conn) mux.Conn {
	if _, fake := conn.(*fakeConn); fake {
		return deviceSession
	}
	return conn
}

// drainedNonce is the dispatch a drained command's outcome names for the fakeClaimer: the
// claim's, or on an enforcing build the confirmation's that follows each claim.
func drainedNonce(n int) string {
	if control.Enforced {
		return confirmation(fmt.Sprintf("confirmed-nonce-%d", n))
	}
	return fmt.Sprintf("claim-nonce-%d", n)
}

// confirmation is what command-delivery answers for a tenant that does not enforce: an
// enforcing build tags the fresh nonce, which keeps the ordinary CoAP exchange.
func confirmation(nonce string) string {
	if control.Enforced {
		return cmddownlink.ShadowDispatchPrefix + nonce
	}
	return nonce
}
