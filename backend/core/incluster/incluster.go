// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package incluster makes single requests to the Kubernetes API with a credential the chart
// projected into a pod, without a Kubernetes client library in the service.
//
// Pattern: call the Kubernetes API from a service with a projected ServiceAccount token
// Use: Open, Cluster.Do
// Replaces: reading token, ca.crt and namespace by hand and building an http.Client around them
// Example: backend/services/event-management/usagepublish/configmaps.go incluster.Open(getenv, mount)
// Not for: the operator and dcctl, which use controller-runtime and client-go
// Tags: kubernetes, serviceaccount, configmap, pod list
package incluster

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/devicechain-io/dc-microservice/httptransport"
)

// Cluster is the projected credential as it was when Open read it. Kubernetes replaces the
// token while a pod runs, so open one for each piece of work and close it afterwards.
type Cluster struct {
	base, token string
	client      *http.Client
}

// Open reads namespace, token and ca.crt from dir. It fails outside a cluster.
func Open(getenv func(string) string, dir string) (*Cluster, error) {
	host, port := getenv("KUBERNETES_SERVICE_HOST"), getenv("KUBERNETES_SERVICE_PORT")
	if host == "" || port == "" {
		return nil, errors.New("not running in a Kubernetes cluster")
	}
	namespace, nsErr := os.ReadFile(filepath.Join(dir, "namespace"))
	token, tokenErr := os.ReadFile(filepath.Join(dir, "token"))
	ca, caErr := os.ReadFile(filepath.Join(dir, "ca.crt"))
	if err := errors.Join(nsErr, tokenErr, caErr); err != nil {
		return nil, err
	}
	ns, bearer := strings.TrimSpace(string(namespace)), strings.TrimSpace(string(token))
	roots := x509.NewCertPool()
	if ns == "" || bearer == "" || !roots.AppendCertsFromPEM(ca) {
		return nil, errors.New("invalid in-cluster credential")
	}
	transport := httptransport.New()
	transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	return &Cluster{
		base:  "https://" + net.JoinHostPort(host, port) + "/api/v1/namespaces/" + url.PathEscape(ns) + "/",
		token: bearer,
		client: &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
	}, nil
}

// Do sends one request for a core/v1 path inside the pod's own namespace, such as
// "pods?limit=500". The caller closes the response body.
func (c *Cluster) Do(ctx context.Context, method, path, contentType string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	return c.client.Do(req)
}

// Close releases the connections.
func (c *Cluster) Close() { c.client.CloseIdleConnections() }
