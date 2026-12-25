// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	coreauth "github.com/devicechain-io/dc-microservice/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// allActScopes is a token that sees every tool.
const allActScopes = coreauth.ScopeReadOnly + " " + coreauth.ScopeActAlarms + " " + coreauth.ScopeActCommands

// The wire: the ui:// resources a client lists are the views, byte for byte and with the MIME
// type a host looks for; every tool names its view; and none of it reaches the upstream.
func TestServedViewsAreTheAssembledFilesAndNothingElse(t *testing.T) {
	ctx := context.Background()
	cs, hits := skillSession(t, "acme", allActScopes, true)
	require.Contains(t, cs.InitializeResult().Capabilities.Extensions, uiExtension)

	want := map[string]View{}
	for _, view := range platformViews {
		want[view.URI()] = view
	}
	resources, err := cs.ListResources(ctx, nil)
	require.NoError(t, err)
	for _, r := range resources.Resources {
		if !strings.HasPrefix(r.URI, "ui://") {
			continue
		}
		view, ok := want[r.URI]
		require.True(t, ok, "%s is not a platform view", r.URI)
		delete(want, r.URI)
		require.Equal(t, viewMIMEType, r.MIMEType)
		got, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: r.URI})
		require.NoError(t, err)
		require.Len(t, got.Contents, 1)
		require.Equal(t, viewMIMEType, got.Contents[0].MIMEType)
		require.Equal(t, view.document(""), got.Contents[0].Text)
		// No csp member: the host's default policy, no external origin at all, then applies.
		require.Equal(t, map[string]any{"prefersBorder": true}, got.Contents[0].Meta[uiMetaKey])
	}
	require.Empty(t, want, "views that are not served")

	tools, err := cs.ListTools(ctx, nil)
	require.NoError(t, err)
	for _, tool := range tools.Tools {
		var uri any
		if ui, ok := tool.Meta[uiMetaKey].(map[string]any); ok {
			uri = ui["resourceUri"]
		}
		if declared := viewMeta(tool.Name); declared != nil {
			require.Equal(t, declared["resourceUri"], uri, tool.Name)
		} else {
			require.Nil(t, uri, tool.Name)
		}
	}
	require.Zero(t, hits.Load(), "reading views reached the GraphQL upstream")
}

// The one address a card may open is the console's, and it is in the view's own document: a tool
// result comes through the host, which could replace it.
func TestAServedViewKnowsItsConsole(t *testing.T) {
	served := func(resource string) string {
		got, err := consoleSession(t, resource, "http://127.0.0.1:0").ReadResource(context.Background(), &mcp.ReadResourceParams{URI: "ui://devicechain/proposal-review"})
		require.NoError(t, err)
		return got.Contents[0].Text
	}
	require.Contains(t, served("https://iot.example.com/api/mcp"), `<main id="view" data-console="https://iot.example.com"></main>`)
	require.Contains(t, served("https://mcp.example.com"), `<main id="view" data-console=""></main>`)
	require.Contains(t, View{HTML: viewDocument("", "")}.document(`"><b>`), `data-console="&#34;&gt;&lt;b&gt;"`)
}

// The assembled bytes are pinned, so a change to a view is seen in review; the browser-side
// tests (frontend/apps/console/src/mcp-views) load these same files. DC_UPDATE_VIEWS=1 writes them.
func TestViewsArePinned(t *testing.T) {
	for _, view := range platformViews {
		path := filepath.Join("testdata", "views", view.Name+".html")
		if os.Getenv("DC_UPDATE_VIEWS") != "" {
			require.NoError(t, os.WriteFile(path, []byte(view.document("https://iot.example.com")), 0o644))
		}
		pinned, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, string(pinned), view.document("https://iot.example.com"), "%s changed; rerun with DC_UPDATE_VIEWS=1", path)
	}
}

var (
	viewHash   = regexp.MustCompile(`'sha256-[A-Za-z0-9+/=]{44}'`)
	viewOrigin = regexp.MustCompile(`(?i)(https?:|wss?:)?//[a-z0-9]|@import|url\(|\bimport\b\s*[('"{]`)
	viewSink   = regexp.MustCompile(`innerHTML|outerHTML|insertAdjacentHTML|document\.write|\beval\b|Function\(|srcdoc|DOMParser|createContextualFragment|\bon[a-z]+\s*=\s*["']|setAttribute\(['"]on|\bfetch\b|XMLHttpRequest|WebSocket|sendBeacon|localStorage|ui/message|ui/update-model-context|\.(title|href|src)\s*=`)
	viewAction = regexp.MustCompile(`(?i)['"](approve|reject|execute|start|promote|abort)_[a-z_]+['"]`)
	toolCall   = regexp.MustCompile(`'((?:get|list|query|aggregate|propose)_[a-z_]+)'`)
)

// viewProblems is what a view's source may not hold. Two origin-like strings are allowed: the
// SVG namespace, which names an element type and is never fetched, and a base64 hash. So is
// parsing an address, which opens nothing.
func viewProblems(source string, served []string) []string {
	var problems []string
	source = strings.ReplaceAll(source, "new URL(value)", "")
	source = viewHash.ReplaceAllString(strings.ReplaceAll(source, "'http://www.w3.org/2000/svg'", ""), "")
	for what, pattern := range map[string]*regexp.Regexp{"an external origin": viewOrigin, "a banned sink": viewSink, "a deciding tool": viewAction} {
		if m := pattern.FindString(source); m != "" {
			problems = append(problems, what+": "+m)
		}
	}
	for _, m := range toolCall.FindAllStringSubmatch(source, -1) {
		if !slices.Contains(served, m[1]) {
			problems = append(problems, "a tool this server does not have: "+m[1])
		}
	}
	return problems
}

func TestViewSourcesHoldNoOriginSinkOrDecidingTool(t *testing.T) {
	served := append(registeredToolNames(t), laterProposalTools...)
	for _, name := range served {
		require.NotRegexp(t, `approve|reject|execute`, name, "a view's calls run without a prompt, so no such tool may exist")
	}
	for _, view := range platformViews {
		require.Empty(t, viewProblems(view.HTML, served), view.Name)
		require.NotRegexp(t, adrPattern, view.HTML, view.Name)
	}
	// Negative controls: each planted line must be reported.
	for _, planted := range []string{`<script src="https://cdn.example.com/x.js">`, `el.innerHTML = name`, `<b onclick="x()">`,
		`url(//x.example/a.png)`, `callTool('approve_proposal', {})`, `callTool('get_secret', {})`, `request('ui/message', {})`, `@import "x.css"`, `fetch(u)`} {
		require.NotEmpty(t, viewProblems(planted, served), planted)
	}
}

// laterProposalTools are names the review card knows and this server may not serve yet.
var laterProposalTools = []string{"propose_bulk_change", "propose_intent"}

// The policy in a document admits its own script and style only. Changing either after the
// hashes were made must break it, which is what proves the hashes are of the served text.
func TestViewPolicyPinsItsOwnScriptAndStyle(t *testing.T) {
	inner := func(html, tag string) string {
		_, rest, ok := strings.Cut(html, "<"+tag+">")
		require.True(t, ok)
		body, _, ok := strings.Cut(rest, "</"+tag+">")
		require.True(t, ok)
		return body
	}
	for _, view := range platformViews {
		require.Equal(t, 1, strings.Count(view.HTML, "<script"), view.Name)
		require.Contains(t, view.HTML, "script-src "+cspHash(inner(view.HTML, "script")), view.Name)
		require.Contains(t, view.HTML, "style-src "+cspHash(inner(view.HTML, "style")), view.Name)
		require.NotContains(t, view.HTML, "unsafe-inline", view.Name)
	}
}

// aggregateUpstream answers the trend and the unit read separately; an empty units body fails it.
func aggregateUpstream(t *testing.T, buckets, units string) *Tools {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if raw, _ := io.ReadAll(r.Body); strings.Contains(string(raw), "bucketedMeasurements") {
			_, _ = w.Write([]byte(`{"data":{"bucketedMeasurements":` + buckets + `}}`))
			return
		}
		if units == "" {
			_, _ = w.Write([]byte(`{"errors":[{"message":"forbidden"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":{"latestMeasurements":` + units + `}}`))
	}))
	t.Cleanup(srv.Close)
	return NewTools(testClient(srv.URL))
}

func TestAggregateSaysItsWindowAndUnits(t *testing.T) {
	const buckets = `[{"bucketStart":"2026-12-24T00:00:00Z","name":"<b>temp</b>","avg":20.5,"count":6}]`
	in := AggregateMeasurementsInput{DeviceToken: "d1", StartTime: "2026-12-24T00:00:00Z", IntervalSeconds: 3600}
	call := func(tools *Tools) AggregateMeasurementsOutput {
		_, out, err := tools.AggregateMeasurements(context.Background(), authedReq("t"), in)
		require.NoError(t, err)
		return out
	}
	out := call(aggregateUpstream(t, buckets, `[{"name":"<b>temp</b>","unit":"Cel"},{"name":"other","unit":"V"},{"name":"bare","unit":""}]`))
	require.Len(t, out.Units, 1, "only units of metrics in the answer")
	require.Equal(t, &Marked{Value: "Cel", Source: SourceOperator}, out.Units[0].Untrusted.Unit)
	require.Equal(t, "d1", out.Window.DeviceToken)
	require.NotEmpty(t, out.Window.EndTime, "an omitted end is said, as the time of the answer")
	require.False(t, out.UnitsUnavailable)

	out = call(aggregateUpstream(t, buckets, ""))
	require.Len(t, out.Buckets, 1, "a failed unit read must not fail the trend")
	require.True(t, out.UnitsUnavailable)

	out = call(aggregateUpstream(t, `[]`, ""))
	require.False(t, out.UnitsUnavailable, "no readings, so no unit was looked for")
}
