// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"errors"
	"strings"
	"testing"

	"github.com/fatih/color"
)

const sampleDockerPort = "80/tcp -> 0.0.0.0:8080\n80/tcp -> [::]:8080\n443/tcp -> 0.0.0.0:8443\n31883/tcp -> 0.0.0.0:11883\n6443/tcp -> 127.0.0.1:41999\n"

func TestParseDockerPort(t *testing.T) {
	if p, ok := parseDockerPort(sampleDockerPort, 31883); !ok || p != 11883 {
		t.Fatalf("got %d %v", p, ok)
	}
	if _, ok := parseDockerPort(sampleDockerPort, 9999); ok {
		t.Fatal("unpublished port must not resolve")
	}
	if _, ok := parseDockerPort("garbage", 80); ok {
		t.Fatal("garbage must not resolve")
	}
}

func TestConsoleURL(t *testing.T) {
	old := dockerPortOutput
	defer func() { dockerPortOutput = old }()
	dockerPortOutput = func(string) (string, error) { return sampleDockerPort, nil }
	if got := ConsoleURL("kind-x", "http", "localhost"); got != "http://localhost:8080/" {
		t.Errorf("got %s", got)
	}
	if got := ConsoleURL("kind-x", "https", "localhost"); got != "https://localhost:8443/" {
		t.Errorf("got %s", got)
	}
	if got := ConsoleURL("gke-x", "http", "localhost"); got != "http://localhost/" {
		t.Errorf("non-kind context must fall back, got %s", got)
	}
	dockerPortOutput = func(string) (string, error) { return "", errors.New("no docker") }
	if got := ConsoleURL("kind-x", "http", "localhost"); got != "http://localhost/" {
		t.Errorf("got %s", got)
	}
	dockerPortOutput = func(string) (string, error) { return "80/tcp -> 0.0.0.0:80\n443/tcp -> 0.0.0.0:443\n", nil }
	if got := ConsoleURL("kind-x", "http", "localhost"); got != "http://localhost/" {
		t.Errorf("got %s", got)
	}
	if got := ConsoleURL("kind-x", "https", "localhost"); got != "https://localhost/" {
		t.Errorf("got %s", got)
	}
}

func TestReportPublishedConsoleURLs(t *testing.T) {
	noColor := color.NoColor
	defer func() { color.NoColor = noColor }()
	color.NoColor = true
	old := dockerPortOutput
	defer func() { dockerPortOutput = old }()
	dockerPortOutput = func(string) (string, error) { return sampleDockerPort, nil }
	for _, tc := range []struct{ scheme, host, url, mapping string }{
		{"http", "localhost", "http://localhost:8080/", ""},
		{"https", "dev.local", "https://dev.local:8443/", `"127.0.0.1 dev.local" to /etc/hosts`},
	} {
		t.Run(tc.scheme, func(t *testing.T) {
			st := aWritableState()
			st.KubeContext = "kind-x"
			st.Values = map[string]string{"ingressHost": tc.host, "scheme": tc.scheme}
			out := captureStdout(t, func() {
				if err := stepReport(t.Context(), st); err != nil {
					t.Fatal(err)
				}
			})
			if tc.mapping != "" && !strings.Contains(out, tc.mapping) {
				t.Errorf("missing hosts entry %q in report:\n%s", tc.mapping, out)
			}
			for _, want := range []string{
				"Console: " + tc.url + "\n",
				"GraphQL: " + tc.url + "api/<area>/graphql\n",
				"Open the web console at " + tc.url + " and sign in.",
			} {
				if !strings.Contains(out, want) {
					t.Errorf("missing %q in report:\n%s", want, out)
				}
			}
		})
	}
}

// With the Gateway only on Traefik's NodePort no console address answers, so the closing
// line names none.
func TestReportWithoutADirectRouteNamesNoSignInAddress(t *testing.T) {
	noColor := color.NoColor
	defer func() { color.NoColor = noColor }()
	color.NoColor = true
	st := aWritableState()
	st.KubeContext = "kind-x"
	st.Values = map[string]string{"ingressHost": "dev.local", "scheme": "https"}
	st.GatewayNodePortOnly = true
	out := captureStdout(t, func() {
		if err := stepReport(t.Context(), st); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, "DeviceChain is up.\n") || strings.Contains(out, "Open the web console at") {
		t.Errorf("closing line on an instance with no direct route:\n%s", out)
	}
}
