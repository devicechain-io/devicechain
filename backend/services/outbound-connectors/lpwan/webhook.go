// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package lpwan

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/cmddownlink"
	"github.com/devicechain-io/dc-microservice/egress"
	"github.com/devicechain-io/dc-microservice/integrationcodec"

	"github.com/devicechain-io/dc-outbound-connectors/connectorspec"
)

// Webhook sends HTTP downlinks through the guarded transport.
type Webhook struct {
	client *http.Client
	rand   func([]byte) (int, error)
}

// NewWebhook builds the client over the egress guard's transport. Redirects are never followed.
func NewWebhook(g *egress.Guard) *Webhook {
	if g == nil {
		g = egress.NewGuard(nil)
	}
	return NewWebhookWithTransport(g.Transport())
}

// NewWebhookWithTransport is NewWebhook over a given transport (tests).
func NewWebhookWithTransport(rt http.RoundTripper) *Webhook {
	return &Webhook{client: &http.Client{
		Transport:     rt,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, rand: rand.Read}
}

var errWebhookHeader = &SendError{Reach: cmddownlink.ReachUnsent, Text: connectorspec.ErrWebhookHeader.Error()}

// Enqueue sends a rendered webhook request under the adapter's context deadline.
func (c *Webhook) Enqueue(ctx context.Context, t connectorspec.LoRaWANDownlinkTarget, deviceID string, p Params, expires time.Time) (string, error) {
	request, err := c.prepareEnqueue(ctx, t, deviceID, p, expires)
	if err != nil {
		return "", err
	}
	return request.send(ctx, false, time.Time{})
}

func (c *Webhook) prepareEnqueue(ctx context.Context, t connectorspec.LoRaWANDownlinkTarget, deviceID string, p Params, _ time.Time) (preparedEnqueue, error) {
	if t.NetworkServer != connectorspec.NetworkServerWebhook || t.Webhook == nil || t.BaseURL == nil {
		return preparedEnqueue{}, &SendError{Reach: cmddownlink.ReachUnsent, Text: fmt.Sprintf("the network server type %q has no downlink client in this build", t.NetworkServer)}
	}
	rawEUI, err := hex.DecodeString(deviceID)
	if err != nil || len(rawEUI) != 8 {
		return preparedEnqueue{}, &SendError{Reach: cmddownlink.ReachUnsent, Text: "the device has no valid DevEUI"}
	}
	var raw [16]byte
	if n, err := c.rand(raw[:]); err != nil || n != len(raw) {
		return preparedEnqueue{}, &SendError{Reach: cmddownlink.ReachUnsent, Text: "could not name the downlink"}
	}
	key := integrationcodec.DownlinkCorrelationPrefix + hex.EncodeToString(raw[:])
	rendered, err := t.Webhook.Render(connectorspec.DownlinkValues{DevEUI: deviceID, FPort: p.FPort, Payload: p.Data, Confirmed: p.Confirmed, CorrelationID: key})
	if err != nil {
		return preparedEnqueue{}, &SendError{Reach: cmddownlink.ReachUnsent, Text: "could not render the downlink request"}
	}
	return c.prepareRendered(ctx, t, rendered, key)
}

func (c *Webhook) prepareRendered(ctx context.Context, t connectorspec.LoRaWANDownlinkTarget, rendered connectorspec.RenderedRequest, key string) (preparedEnqueue, error) {
	if err := connectorspec.ValidateWebhookHeaders(t.Webhook.AuthHeader, rendered.Headers); err != nil {
		return preparedEnqueue{}, errWebhookHeader
	}
	if t.Webhook.ContentType == "application/json" && rendered.Body != "" && !json.Valid([]byte(rendered.Body)) {
		return preparedEnqueue{}, &SendError{Reach: cmddownlink.ReachUnsent, Text: "the downlink request did not render valid JSON"}
	}
	u, err := connectorspec.JoinWebhookURL(t.BaseURL, rendered.URL)
	if err != nil || u.Scheme != t.BaseURL.Scheme || u.Host != t.BaseURL.Host {
		return preparedEnqueue{}, &SendError{Reach: cmddownlink.ReachUnsent, Text: "could not build the downlink URL"}
	}
	req, err := http.NewRequestWithContext(ctx, t.Webhook.Method, u.String(), strings.NewReader(rendered.Body))
	if err != nil {
		return preparedEnqueue{}, &SendError{Reach: cmddownlink.ReachUnsent, Text: "could not build the request"}
	}
	if rendered.Body != "" {
		req.Header.Set("Content-Type", t.Webhook.ContentType)
	}
	req.Header.Set("Accept", "*/*")
	for k, v := range rendered.Headers {
		req.Header.Set(k, v)
	}
	req.Header.Set(t.Webhook.AuthHeader, t.Webhook.AuthPrefix+t.APIKey)
	return preparedEnqueue{request: req, client: c.client, queueID: key, classify: classifyWebhookResponse}, nil
}

func classifyWebhookResponse(status int, data []byte, readErr error, key string) (string, error) {
	switch {
	case status >= 200 && status < 300:
		// The response body has no queue-id contract. Any 2xx is acceptance.
		return key, nil
	case status >= 500 || status < 400 || status == http.StatusRequestTimeout ||
		status == 499 || readErr != nil:
		return "", &SendError{Reach: cmddownlink.ReachUnanswered,
			Text: fmt.Sprintf("the network server did not accept the downlink cleanly (HTTP %d); it may have been queued", status)}
	default:
		return "", &SendError{Reach: cmddownlink.ReachUnsent, Rejected: true,
			Text: fmt.Sprintf("the network server refused the downlink (HTTP %d)", status)}
	}
}
