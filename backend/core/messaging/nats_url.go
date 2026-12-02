// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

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
			return "", redactNatsParseError(err)
		}
		parsed.User = nil
		servers[i] = parsed.String()
	}
	return strings.Join(servers, ","), nil
}

// natsBrokerAddresses reports only the server addresses. Extract the authority
// without userinfo before parsing so a malformed credential or path cannot
// prevent us from reporting a valid host and port.
func natsBrokerAddresses(raw string) string {
	addresses := strings.Split(raw, ",")
	for i, server := range addresses {
		server = strings.TrimSpace(server)
		authority := server
		if _, rest, ok := strings.Cut(server, "://"); ok {
			authority = rest
		}
		if end := strings.IndexAny(authority, "/?#"); end >= 0 {
			authority = authority[:end]
		}
		host := authority[strings.LastIndexByte(authority, '@')+1:]
		parsed, err := url.Parse("nats://" + host)
		if err != nil || parsed.Hostname() == "" {
			addresses[i] = "[redacted]"
			continue
		}
		addresses[i] = parsed.Host
	}
	return strings.Join(addresses, ", ")
}

// redactNatsParseError preserves dial and handshake errors. A URL parse error quotes
// the raw input, so replace it entirely and report just its broker address.
func redactNatsParseError(err error) error {
	var parseErr *url.Error
	if errors.As(err, &parseErr) {
		return fmt.Errorf("messaging: invalid NATS broker URL for %s", natsBrokerAddresses(parseErr.URL))
	}
	return err
}

// redactedNatsURL removes all userinfo: a username alone can be a broker token,
// which URL.Redacted would otherwise leave visible. Never print a parse error,
// since it includes the original URL and its credentials; an unparseable URL is
// reported by its broker address alone.
func redactedNatsURL(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return natsBrokerAddresses(raw)
	}
	parsed.User = nil
	return parsed.Redacted()
}
