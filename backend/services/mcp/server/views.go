// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"html"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Views: static, release-versioned HTML an MCP Apps host shows beside a tool's result
// (extension io.modelcontextprotocol/ui, specification 2026-01-26). A view draws the result
// the tool already returned. It holds no token, opens no connection and adds no authority: a
// button in it is a tools/call the host sends under the caller's own token, through every
// check a call from the model meets. That is also why no approve, reject or execute tool may
// ever exist here: a view's calls run without a prompt.
//
// 🔴 TEXT ONLY, AND NO ORIGIN. A device name reaches a DOM here. The scripts build nodes with
// createElement and textContent, never from markup; viewDocument's policy runs only our own
// script and style, by hash; and the resources declare no _meta.ui.csp, so the host's default
// (no external origin, no connection) applies. views_test.go holds all three.

const (
	uiExtension  = "io.modelcontextprotocol/ui"
	viewMIMEType = "text/html;profile=mcp-app"
	uiMetaKey    = "ui"
)

var (
	//go:embed views/view.css
	viewStyle string
	//go:embed views/bridge.js
	viewBridge string
	//go:embed views/telemetry-chart.js
	telemetryChartScript string
	//go:embed views/device-status.js
	deviceStatusScript string
	//go:embed views/proposal-review.js
	proposalReviewScript string
)

// View is one served view.
type View struct {
	Name, Title, Description string
	// Tools are the tools whose result it draws. A name no tool has yet is inert.
	Tools []string
	HTML  string
}

// URI is the resource a tool names in _meta.ui.resourceUri.
func (v View) URI() string { return "ui://devicechain/" + v.Name }

var platformViews = []View{
	{
		Name: "telemetry-chart", Title: "Telemetry chart",
		Description: "Preview. Draws the result of aggregate_measurements as a chart.",
		Tools:       []string{"aggregate_measurements"},
		HTML:        viewDocument("Telemetry chart", telemetryChartScript),
	},
	{
		Name: "device-status", Title: "Device status",
		Description: "Preview. Draws the result of get_device_status as a card.",
		Tools:       []string{"get_device_status"},
		HTML:        viewDocument("Device status", deviceStatusScript),
	},
	{
		Name: "proposal-review", Title: "Proposal review",
		Description: "Preview. Draws a proposal as a card that can submit it for approval. People approve or reject in the console only.",
		Tools:       []string{"propose_alarm_action", "propose_command", "propose_bulk_change", "propose_intent", "get_proposal"},
		HTML:        viewDocument("Proposal review", proposalReviewScript),
	},
}

// viewRoot is the element a view fills. document writes the console's address into it.
const viewRoot = `<main id="view"`

// document is the view as this server serves it: with the origin of its console, the only one
// a card opens a link to. That comes from the server's own configuration and stands outside
// the script, so the policy's hashes hold for every address.
func (v View) document(console string) string {
	return strings.Replace(v.HTML, viewRoot, viewRoot+` data-console="`+html.EscapeString(console)+`"`, 1)
}

// viewDocument assembles one self-contained document. The policy inside it is a second layer
// under the host's: an inline handler, a javascript: URL or a script element that text somehow
// became would match neither hash and would not run.
func viewDocument(title, script string) string {
	code := viewBridge + script
	policy := strings.Join([]string{"default-src 'none'", "script-src " + cspHash(code), "style-src " + cspHash(viewStyle),
		"base-uri 'none'", "form-action 'none'", "require-trusted-types-for 'script'", "trusted-types 'none'"}, "; ")
	return `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="` + policy + `">
<title>DeviceChain: ` + title + `</title>
<style>` + viewStyle + `</style>
</head>
<body>
` + viewRoot + `></main>
<script>` + code + `</script>
</body>
</html>
`
}

func cspHash(source string) string {
	sum := sha256.Sum256([]byte(source))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

// viewMeta is the _meta.ui member of a tool, or nil when no view draws it. It is the same for
// every client: one that renders no views ignores it and reads the text.
func viewMeta(tool string) map[string]any {
	for _, view := range platformViews {
		for _, name := range view.Tools {
			if name == tool {
				return map[string]any{"resourceUri": view.URI()}
			}
		}
	}
	return nil
}

// serverCapabilities adds the extension to what the SDK advertises by default.
func serverCapabilities() *mcp.ServerCapabilities {
	return &mcp.ServerCapabilities{Logging: &mcp.LoggingCapabilities{}, Extensions: map[string]any{uiExtension: map[string]any{}}}
}

// registerViews serves every view as a resource, the same bytes to every caller, with no
// downstream request.
func registerViews(s *mcp.Server, views []View, console string) {
	for _, view := range views {
		uri, text := view.URI(), view.document(console)
		s.AddResource(&mcp.Resource{URI: uri, Name: view.Name, Title: view.Title, Description: view.Description,
			MIMEType: viewMIMEType, Size: int64(len(text))},
			func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
				return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: uri, MIMEType: viewMIMEType, Text: text,
					Meta: mcp.Meta{uiMetaKey: map[string]any{"prefersBorder": true}}}}}, nil
			})
	}
}
