// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Pattern: report a broker connection error without disclosing credentials
// Use: SanitizeNATSError
// Replaces: returning or logging raw NATS client errors
// Example: backend/services/event-sources/presence_wiring.go SanitizeNATSError protects disconnect logs
// Not for: classifying a broker error before reporting it
// Tags: NATS, credentials, diagnostics
package messaging

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/url"
	"strings"
	"syscall"

	"github.com/nats-io/nats.go"
)

const invalidNatsURL = "messaging: invalid NATS broker URL"

// withoutNatsUserinfo preserves the endpoints accepted by nats.Connect, which
// takes a comma-separated list and gives bare addresses a default scheme.
func withoutNatsUserinfo(raw string) (string, error) {
	servers := strings.Split(raw, ",")
	for i, rawServer := range servers {
		server := strings.TrimSpace(rawServer)
		if server == "" {
			continue
		}
		if !strings.Contains(server, "://") {
			server = "nats://" + server
		}
		parsed, err := url.Parse(server)
		if err != nil {
			return "", SanitizeNATSError(err)
		}
		parsed.User = nil
		servers[i] = parsed.String()
	}
	return strings.Join(servers, ","), nil
}

// natsBrokerAddresses reports only the server addresses from parseable URLs.
func natsBrokerAddresses(raw string) string {
	addresses := strings.Split(raw, ",")
	for i, server := range addresses {
		server = strings.TrimSpace(server)
		if !strings.Contains(server, "://") {
			server = "nats://" + server
		}
		parsed := natsDiagnosticURL(server)
		if parsed == nil {
			addresses[i] = invalidNatsURL
			continue
		}
		addresses[i] = parsed.Host
	}
	return strings.Join(addresses, ", ")
}

// SanitizeNATSError keeps known error identities and structured network diagnostics.
// Broker-supplied text can echo credentials from any URL, so omit opaque text and
// return fresh errors without a link back to the original message.
func SanitizeNATSError(err error) error {
	if err == nil {
		return nil
	}
	var parseErr *url.Error
	var opErr *net.OpError
	var dnsErr *net.DNSError
	var certErr *tls.CertificateVerificationError
	var invalidCert x509.CertificateInvalidError
	var unknownAuthority x509.UnknownAuthorityError
	var wrongHostname x509.HostnameError
	var errno syscall.Errno
	for _, safe := range []error{
		context.Canceled, context.DeadlineExceeded, io.EOF, io.ErrUnexpectedEOF,
		nats.ErrAuthorization, nats.ErrAuthExpired, nats.ErrAuthRevoked, nats.ErrAccountAuthExpired,
		nats.ErrConnectionClosed, nats.ErrDisconnected, nats.ErrStaleConnection, nats.ErrTimeout,
		nats.ErrNoServers, nats.ErrNoResponders, nats.ErrSecureConnRequired, nats.ErrSecureConnWanted,
		nats.ErrPermissionViolation, nats.ErrSlowConsumer, nats.ErrMaxSubscriptionsExceeded,
		nats.ErrMaxConnectionsExceeded, nats.ErrMaxAccountConnectionsExceeded,
		nats.ErrJetStreamNotEnabled, nats.ErrJetStreamNotEnabledForAccount,
	} {
		if errors.Is(err, safe) {
			return safe
		}
	}
	switch {
	case errors.As(err, &parseErr):
		return errors.New(invalidNatsURL)
	case errors.As(err, &invalidCert) && invalidCert.Reason == x509.Expired:
		return errors.New("NATS broker TLS certificate expired or not yet valid")
	case errors.As(err, &unknownAuthority):
		return errors.New("NATS broker TLS certificate signed by unknown authority")
	case errors.As(err, &wrongHostname):
		return errors.New("NATS broker TLS certificate hostname mismatch")
	case errors.As(err, &certErr):
		return errors.New("NATS broker TLS certificate verification failed")
	case errors.Is(err, nats.ErrTLS):
		return nats.ErrTLS
	case errors.As(err, &opErr):
		// Keep the dial error's type and safe cause. Startup names the broker separately.
		return &net.OpError{Op: "NATS network operation", Err: SanitizeNATSError(opErr.Err)}
	case errors.As(err, &dnsErr):
		return errors.New("NATS broker DNS lookup failed")
	case errors.As(err, &errno):
		return errno
	default:
		return errors.New("NATS broker error [details redacted]")
	}
}

// redactedNatsURL removes all userinfo: a username alone can be a broker token,
// which URL.Redacted would otherwise leave visible.
func redactedNatsURL(raw string) string {
	parsed := natsDiagnosticURL(raw)
	if parsed == nil {
		return invalidNatsURL
	}
	parsed.User = nil
	return parsed.Redacted()
}

func natsDiagnosticURL(raw string) *url.URL {
	_, rest, hasScheme := strings.Cut(raw, "://")
	// A delimiter before @ can make a malformed credential look like a host.
	if end := strings.IndexAny(rest, "/?#"); !hasScheme || end >= 0 && strings.Contains(rest[end:], "@") {
		return nil
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Hostname() == "" {
		return nil
	}
	return parsed
}
