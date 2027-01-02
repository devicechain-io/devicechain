// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package awscfg isolates SDK dependencies from non-AWS users of egress.
//
// Pattern: make an AWS request with explicit credentials through the tenant egress guard
// Use: New
// Replaces: a default AWS loader or a hand-built HTTP client with ambient routing or credentials
// Example: backend/services/outbound-connectors/publish/aws.go builds the SNS and SQS send configuration
// Not for: platform stores using workload identity or SDK defaults
package awscfg

import (
	"net/http"
	"net/url"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"

	"github.com/devicechain-io/dc-microservice/egress"
)

// New builds a literal SDK config. No ambient credentials, endpoint
// discovery from the pod, proxy, gzip inflation or forwarding signed redirects.
// Close idle connections on the returned transport when done.
func New(g *egress.Guard, region, accessID, secret string, endpoint *url.URL, maxBytes int64) (aws.Config, *http.Transport) {
	client, tr := g.AWSClient(maxBytes)
	cfg := aws.Config{
		Region: region,
		Credentials: aws.NewCredentialsCache(
			credentials.NewStaticCredentialsProvider(accessID, secret, "")),
		HTTPClient: client,
	}
	if endpoint != nil {
		cfg.BaseEndpoint = aws.String(endpoint.String())
	}
	return cfg, tr
}
