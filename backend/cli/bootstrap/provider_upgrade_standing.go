// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Prove the registered client and callback on this exact identity pod.
// Use the enrollment transport's loopback-only dial and no redirects.
// Require the expected leaf during the handshake, before sending a header.
func (r *providerRollout) upgradeStanding(ctx context.Context, port int) error {
	const name = "fleet-standing"
	fail := errors.New("private provider standing registration unverified")
	s, err := r.c.typed.CoreV1().Secrets(r.p.Namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil || s.Immutable == nil || !*s.Immutable || s.DeletionTimestamp != nil || len(s.Data["credential"]) == 0 ||
		string(s.UID)+"/"+s.ResourceVersion != r.versions[name] {
		return fail
	}
	cert := r.certs[0]
	c := newEnrollmentClient(r.routes[0].origin, cert.roots, port)
	c.http.Transport.(*http.Transport).TLSClientConfig.VerifyConnection = func(state tls.ConnectionState) error {
		if len(state.PeerCertificates) == 0 || !bytes.Equal(state.PeerCertificates[0].Raw, cert.leaf) {
			return fail
		}
		return nil
	}
	body, _ := json.Marshal(struct{ Client, Callback string }{r.p.Client, r.p.Callback})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.p.Issuer+"/private/fleet/standing", bytes.NewReader(body))
	if err != nil {
		return fail
	}
	req.Header.Set("Authorization", "Bearer "+string(s.Data["credential"]))
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return fail
	}
	defer resp.Body.Close()
	reply, err := io.ReadAll(io.LimitReader(resp.Body, 32))
	if err != nil || resp.StatusCode != http.StatusOK || string(reply) != "registered" {
		return fail
	}
	return nil
}
