// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Command certdevice is an LwM2M device that authenticates with a client certificate, for
// hack/x509-rig.sh. It registers once and prints the CoAP code it was answered ("register 2.01"),
// or "no session" and the reason when there was no answer to print.
//
// With -update-when FILE it then keeps its session until FILE exists, sends a registration Update
// ("update 2.04") and, when that did not find its registration, registers again.
package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"time"

	piondtls "github.com/pion/dtls/v3"
	coapdtls "github.com/plgd-dev/go-coap/v3/dtls"
	"github.com/plgd-dev/go-coap/v3/message"
	"github.com/plgd-dev/go-coap/v3/message/codes"
	"github.com/plgd-dev/go-coap/v3/options"
	udpclient "github.com/plgd-dev/go-coap/v3/udp/client"
)

func main() {
	addr := flag.String("addr", "", "host:port of the LwM2M service")
	name := flag.String("server-name", "", "name the server certificate must carry")
	ca := flag.String("ca", "", "PEM file of the CA the server certificate must chain to")
	cert := flag.String("cert", "", "PEM file of the client certificate")
	key := flag.String("key", "", "PEM file of the private key (PKCS #8, ECDSA); it need not match the certificate")
	updateWhen := flag.String("update-when", "", "send an Update once this file exists")
	flag.Parse()
	if err := run(*addr, *name, *ca, *cert, *key, *updateWhen); err != nil {
		fmt.Println("no session:", err)
		os.Exit(1)
	}
}

func run(addr, name, ca, cert, key, updateWhen string) error {
	roots := x509.NewCertPool()
	caPEM, err := os.ReadFile(ca)
	if err != nil {
		return err
	}
	if !roots.AppendCertsFromPEM(caPEM) {
		return errors.New("the CA file holds no certificate")
	}
	device, err := deviceCertificate(cert, key)
	if err != nil {
		return err
	}
	raddr, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return err
	}
	session, err := piondtls.Dial("udp", raddr, &piondtls.Config{
		Certificates: []tls.Certificate{device}, RootCAs: roots, ServerName: name,
		CipherSuites: []piondtls.CipherSuiteID{piondtls.TLS_ECDHE_ECDSA_WITH_AES_128_CCM_8},
	})
	if err != nil {
		return err
	}
	// The handshake is made here and not by the first request, whose error does not say why the
	// server refused. The rig tells a refusal from a server that is not there by this error.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := session.HandshakeContext(ctx); err != nil {
		_ = session.Close()
		return err
	}
	conn := coapdtls.Client(session, options.WithCloseSocket())
	defer func() { _ = conn.Close() }()

	location, err := post(conn, "register", "/rd")
	if err != nil || updateWhen == "" || location == "" {
		return err
	}
	for deadline := time.Now().Add(5 * time.Minute); ; time.Sleep(time.Second) {
		if _, err := os.Stat(updateWhen); err == nil {
			break
		}
		if time.Now().After(deadline) {
			return errors.New("waited five minutes to send the Update")
		}
	}
	if location, err = post(conn, "update", location); err != nil || location != "" {
		return err
	}
	_, err = post(conn, "register", "/rd")
	return err
}

// deviceCertificate pairs a certificate with a key WITHOUT checking that they belong together: a
// device that shows a certificate it does not hold the key of is one of the rig's defects.
func deviceCertificate(cert, key string) (tls.Certificate, error) {
	var out tls.Certificate
	certPEM, err := os.ReadFile(cert)
	if err != nil {
		return out, err
	}
	keyPEM, err := os.ReadFile(key)
	if err != nil {
		return out, err
	}
	certBlock, _ := pem.Decode(certPEM)
	keyBlock, _ := pem.Decode(keyPEM)
	if certBlock == nil || keyBlock == nil {
		return out, errors.New("the certificate or the key file is not PEM")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(keyBlock.Bytes)
	if err != nil {
		return out, err
	}
	private, ok := parsed.(*ecdsa.PrivateKey)
	if !ok {
		return out, errors.New("the key is not an ECDSA key")
	}
	return tls.Certificate{Certificate: [][]byte{certBlock.Bytes}, PrivateKey: private}, nil
}

// post sends one request, prints its answer, and returns the registration it is about: the new
// one after a Register, the same one after an Update that found it, "" when there is none.
func post(conn *udpclient.Conn, what, path string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	resp, err := conn.Post(ctx, path, message.TextPlain, nil,
		message.Option{ID: message.URIQuery, Value: []byte("ep=x509-rig")},
		message.Option{ID: message.URIQuery, Value: []byte("lt=300")})
	if err != nil {
		return "", fmt.Errorf("%s: %w", what, err)
	}
	fmt.Printf("%s %d.%02d\n", what, resp.Code()>>5, resp.Code()&0x1f)
	switch resp.Code() {
	case codes.Created:
		return resp.Options().LocationPath()
	case codes.Changed:
		return path, nil
	default:
		return "", nil
	}
}
