// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"errors"
	"net/netip"
	"net/url"
	"path"
	"strings"
)

// EdgeOutput is a site-owned receiver. A nil setting disables new deliveries.
// Commit this value with the transition, including the file references only.
type EdgeOutput struct {
	Address        string `json:"address"` // literal IP:port
	Path           string `json:"path"`
	CAFile         string `json:"caFile"`
	SigningKeyFile string `json:"signingKeyFile"`
}

// Validate checks the operator's setting offline. Files are loaded at delivery.
func (o *EdgeOutput) Validate() error {
	if o == nil {
		return nil
	}
	to, err := netip.ParseAddrPort(o.Address)
	if err != nil || to.String() != o.Address || to.Port() == 0 {
		return errors.New("edge output requires a literal IP address and port")
	}
	if ip := to.Addr(); !ip.IsPrivate() || ip.Is4In6() || ip.Zone() != "" || isMetadata(ip) {
		return errors.New("edge output requires a private site address")
	}
	p := o.Path
	if !strings.HasPrefix(p, "/") || path.Clean(p) != p || (&url.URL{Path: p}).EscapedPath() != p {
		return errors.New("edge output requires a fixed absolute HTTPS path")
	}
	if strings.TrimSpace(o.CAFile) == "" || strings.TrimSpace(o.SigningKeyFile) == "" {
		return errors.New("edge output requires CA and signing key files")
	}
	return nil
}
